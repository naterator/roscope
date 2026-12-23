package roscope

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var rotation = regexp.MustCompile(`-([0-9]{8})(?:\.gz)?$`)

// DiscoveredFile represents a current or rotated router log file on disk.
type DiscoveredFile struct {
	Path       string
	BaseStream string
	Stream     Stream
	Site       Site
	Rotated    bool
	Compressed bool
	DateTag    string // YYYYMMDD or "" for active file
}

// DiscoverFiles enumerates readable current and rotated router log files in dir.
func (c *Config) DiscoverFiles(dir string, f Filter) ([]DiscoveredFile, []SourceDiagnostic, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, &Error{
			Op:      "discover_files",
			Code:    "dir_unreadable",
			Message: fmt.Sprintf("cannot read log directory %s", dir),
			Cause:   fmt.Errorf("%w: %v", ErrSourceUnavailable, err),
		}
	}

	var files []DiscoveredFile
	var diags []SourceDiagnostic

	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		base := rotation.ReplaceAllString(name, "")
		file, ok := c.files[base]
		if !ok {
			continue
		}
		dateTag := ""
		if m := rotation.FindStringSubmatch(name); m != nil {
			dateTag = m[1]
		}
		df := DiscoveredFile{
			Path:       filepath.Join(dir, name),
			BaseStream: strings.TrimSuffix(base, ".log"),
			Stream:     file.Stream,
			Site:       file.Site,
			Rotated:    dateTag != "",
			Compressed: dateTag != "" && strings.HasSuffix(name, ".gz"),
			DateTag:    dateTag,
		}
		if !c.fileMatchesFilter(df, f) {
			continue
		}
		files = append(files, df)
	}

	sort.Slice(files, func(i, j int) bool {
		if files[i].DateTag != files[j].DateTag {
			if files[i].DateTag == "" {
				return false // active file last
			}
			if files[j].DateTag == "" {
				return true
			}
			return files[i].DateTag < files[j].DateTag
		}
		return files[i].Path < files[j].Path
	})

	if len(files) == 0 {
		diags = append(diags, SourceDiagnostic{
			Time:    time.Now().UTC(),
			Kind:    "missing",
			File:    dir,
			Message: fmt.Sprintf("no matching router log files found in %s", dir),
		})
	}
	return files, diags, nil
}

func (c *Config) fileMatchesFilter(df DiscoveredFile, f Filter) bool {
	site := strings.ToLower(strings.TrimSpace(f.Site))
	if site != "" && site != "all" && string(df.Site) != site {
		return false
	}
	router := c.NormalizeRouter(f.Router)
	if router != "" && router != "all" && c.byName[router].Site != df.Site {
		return false
	}
	if !c.includesStream(df.Stream, f) {
		return false
	}

	// Prune dated rotations clearly outside [Since, Until] (with 1-day margin for UTC boundary).
	if df.DateTag != "" {
		if dt, err := time.Parse("20060102", df.DateTag); err == nil {
			if f.Since != nil && dt.Add(48*time.Hour).Before(*f.Since) {
				return false
			}
			if f.Until != nil && dt.Add(-48*time.Hour).After(*f.Until) {
				return false
			}
		}
	}
	return true
}

// ReadAllFiles reads and merges entries from all discovered files in chronological order.
func (c *Config) ReadAllFiles(ctx context.Context, files []DiscoveredFile, maxEntries int) ([]Entry, []SourceDiagnostic, error) {
	return c.ReadWindow(ctx, files, maxEntries, Filter{})
}

// ReadWindow applies the requested dates before the history buffer limit.
func (c *Config) ReadWindow(ctx context.Context, files []DiscoveredFile, maxEntries int, window Filter) ([]Entry, []SourceDiagnostic, error) {
	var all []Entry
	var diags []SourceDiagnostic
	var overflowed bool

	for _, df := range files {
		if err := ctx.Err(); err != nil {
			return nil, diags, err
		}
		entries, fileDiags := c.readSingleFile(ctx, df, window)
		diags = append(diags, fileDiags...)
		all = append(all, entries...)
		if maxEntries > 0 && len(all) > maxEntries*2 {
			// Keep bounded memory by sorting and retaining newest maxEntries.
			sortEntriesChronological(all)
			all = all[len(all)-maxEntries:]
			overflowed = true
		}
	}

	if err := ctx.Err(); err != nil {
		return nil, diags, err
	}

	sortEntriesChronological(all)
	if maxEntries > 0 && len(all) > maxEntries {
		all = all[len(all)-maxEntries:]
		overflowed = true
	}
	if overflowed {
		diags = append(diags, SourceDiagnostic{
			Time:    time.Now().UTC(),
			Kind:    "overflow",
			Message: fmt.Sprintf("history buffer capped at %d newest lines; narrow --since to inspect older records", maxEntries),
		})
	}

	// Assign collision-free opaque snapshot IDs after chronological merge.
	for i := range all {
		all[i].ID = fmt.Sprintf("r-%06d", i+1)
	}
	return all, diags, nil
}

func (c *Config) readSingleFile(ctx context.Context, df DiscoveredFile, window Filter) ([]Entry, []SourceDiagnostic) {
	var diags []SourceDiagnostic
	f, err := os.Open(df.Path)
	if err != nil {
		kind := "missing"
		if os.IsPermission(err) {
			kind = "permission"
		}
		diags = append(diags, SourceDiagnostic{
			Time:    time.Now().UTC(),
			Kind:    kind,
			File:    df.Path,
			Message: fmt.Sprintf("cannot open %s: %v", df.Path, err),
		})
		return nil, diags
	}
	defer f.Close()

	var reader io.Reader = f
	if df.Compressed {
		gz, gerr := gzip.NewReader(f)
		if gerr != nil {
			diags = append(diags, SourceDiagnostic{
				Time:    time.Now().UTC(),
				Kind:    "parse",
				File:    df.Path,
				Message: fmt.Sprintf("invalid gzip archive %s: %v", df.Path, gerr),
			})
			return nil, diags
		}
		defer gz.Close()
		reader = gz
	}

	br := bufio.NewReaderSize(reader, 64*1024)
	var entries []Entry
	lineNo := 0
	var offset int64
	skewReported := 0

	for {
		if err := ctx.Err(); err != nil {
			break
		}
		line, rerr := br.ReadString('\n')
		if len(line) > 0 {
			lineNo++
			trimmed := strings.TrimRight(line, "\r\n")
			if strings.TrimSpace(trimmed) != "" {
				loc := SourceLocation{File: df.Path, LineNumber: lineNo, ByteOffset: offset}
				e := c.ParseLine(trimmed, loc)
				if e.HasClockSkew && skewReported < 3 {
					skewReported++
					diags = append(diags, SourceDiagnostic{
						Time:    time.Now().UTC(),
						Kind:    "skew",
						File:    df.Path,
						Message: fmt.Sprintf("clock skew detected at %s:%d (%s)", filepath.Base(df.Path), lineNo, strings.Join(e.IdentityFlags, ", ")),
					})
				}
				if inWindow(e, window) {
					entries = append(entries, e)
				}
			}
			offset += int64(len(line))
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				diags = append(diags, SourceDiagnostic{
					Time:    time.Now().UTC(),
					Kind:    "parse",
					File:    df.Path,
					Message: fmt.Sprintf("read error in %s at line %d: %v", df.Path, lineNo, rerr),
				})
			}
			break
		}
	}
	return entries, diags
}

func sortEntriesChronological(entries []Entry) {
	sort.SliceStable(entries, func(i, j int) bool {
		ti, tj := entries[i].Timestamp, entries[j].Timestamp
		if !ti.Equal(tj) {
			if ti.IsZero() {
				return false
			}
			if tj.IsZero() {
				return true
			}
			return ti.Before(tj)
		}
		if entries[i].Location.File != entries[j].Location.File {
			return entries[i].Location.File < entries[j].Location.File
		}
		return entries[i].Location.LineNumber < entries[j].Location.LineNumber
	})
}

// fileFollower tracks one active log file across rotation (inode swap) and truncation.
type fileFollower struct {
	cfg       *Config
	input     *InputSpec
	now       func() time.Time
	path      string
	file      *os.File
	dev       uint64
	ino       uint64
	offset    int64
	lineNo    int
	partial   string
	missingOK bool
}

func (c *Config) newFileFollower(path string, startAtEnd bool) (*fileFollower, *SourceDiagnostic) {
	return c.newFileFollowerWithInput(path, startAtEnd, nil, nil)
}

func (c *Config) newFileFollowerWithInput(path string, startAtEnd bool, input *InputSpec, now func() time.Time) (*fileFollower, *SourceDiagnostic) {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	ff := &fileFollower{path: path, cfg: c, input: input, now: now}
	diag := ff.openCurrent(startAtEnd)
	return ff, diag
}

func (ff *fileFollower) Close() {
	if ff.file != nil {
		_ = ff.file.Close()
		ff.file = nil
	}
}

func (ff *fileFollower) openCurrent(seekEnd bool) *SourceDiagnostic {
	f, err := os.Open(ff.path)
	if err != nil {
		kind := "missing"
		if os.IsPermission(err) {
			kind = "permission"
		}
		return &SourceDiagnostic{
			Time:    time.Now().UTC(),
			Kind:    kind,
			File:    ff.path,
			Message: fmt.Sprintf("waiting for %s: %v", ff.path, err),
		}
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return &SourceDiagnostic{
			Time:    time.Now().UTC(),
			Kind:    "permission",
			File:    ff.path,
			Message: fmt.Sprintf("cannot stat %s: %v", ff.path, err),
		}
	}
	dev, ino := fileID(info)
	ff.file = f
	ff.dev = dev
	ff.ino = ino
	ff.offset = 0
	ff.lineNo = 0
	ff.partial = ""
	if seekEnd {
		if pos, serr := f.Seek(0, io.SeekEnd); serr == nil {
			ff.offset = pos
		}
	}
	return nil
}

// Poll reads any newly appended complete lines, draining the old inode on rotation
// before switching to the replacement file, and handling truncation explicitly.
func (ff *fileFollower) Poll() ([]Entry, []SourceDiagnostic) {
	var out []Entry
	var diags []SourceDiagnostic

	if ff.file == nil {
		if d := ff.openCurrent(false); d != nil {
			if !ff.missingOK {
				ff.missingOK = true
				diags = append(diags, *d)
			}
			return nil, diags
		}
		ff.missingOK = false
		diags = append(diags, SourceDiagnostic{
			Time:    time.Now().UTC(),
			Kind:    "rotation",
			File:    ff.path,
			Message: fmt.Sprintf("opened log file %s", ff.path),
		})
	}

	// Drain any newly appended bytes from currently open inode first.
	entries, err := ff.readAvailable()
	out = append(out, entries...)
	if err != nil && !errors.Is(err, io.EOF) {
		diags = append(diags, SourceDiagnostic{
			Time:    time.Now().UTC(),
			Kind:    "parse",
			File:    ff.path,
			Message: fmt.Sprintf("read error on %s: %v", ff.path, err),
		})
	}

	// Check path stat to detect inode replacement (rotation) or truncation.
	pathInfo, statErr := os.Stat(ff.path)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			// File was moved away; drain old FD once more and wait for replacement.
			more, _ := ff.readAvailable()
			out = append(out, more...)
			return out, diags
		}
		diags = append(diags, SourceDiagnostic{
			Time:    time.Now().UTC(),
			Kind:    "permission",
			File:    ff.path,
			Message: fmt.Sprintf("stat failed for %s: %v", ff.path, statErr),
		})
		return out, diags
	}

	pathDev, pathIno := fileID(pathInfo)
	if pathDev != ff.dev || pathIno != ff.ino {
		// Rotation detected! Drain remaining lines from old inode before switching.
		more, _ := ff.readAvailable()
		out = append(out, more...)
		if strings.TrimSpace(ff.partial) != "" {
			ff.lineNo++
			out = append(out, ff.cfg.ParseLine(ff.partial, SourceLocation{File: ff.path, LineNumber: ff.lineNo, ByteOffset: ff.offset}))
			ff.partial = ""
		}
		_ = ff.file.Close()
		ff.file = nil
		if d := ff.openCurrent(false); d != nil {
			diags = append(diags, *d)
			return out, diags
		}
		diags = append(diags, SourceDiagnostic{
			Time:    time.Now().UTC(),
			Kind:    "rotation",
			File:    ff.path,
			Message: fmt.Sprintf("detected rotation of %s; drained old inode and switched to new file", filepath.Base(ff.path)),
		})
		// Immediately read any lines already in the new inode.
		fresh, _ := ff.readAvailable()
		out = append(out, fresh...)
		return out, diags
	}

	// Same inode: check for truncation (copytruncate).
	if pathInfo.Size() < ff.offset {
		if _, serr := ff.file.Seek(0, io.SeekStart); serr == nil {
			ff.offset = 0
			ff.lineNo = 0
			ff.partial = ""
			diags = append(diags, SourceDiagnostic{
				Time:    time.Now().UTC(),
				Kind:    "truncation",
				File:    ff.path,
				Message: fmt.Sprintf("detected truncation of %s; reset offset to start", filepath.Base(ff.path)),
			})
			fresh, _ := ff.readAvailable()
			out = append(out, fresh...)
		}
	}

	return out, diags
}

func (ff *fileFollower) readAvailable() ([]Entry, error) {
	if ff.file == nil {
		return nil, nil
	}
	if _, err := ff.file.Seek(ff.offset, io.SeekStart); err != nil {
		return nil, err
	}
	buf := make([]byte, 32*1024)
	var entries []Entry
	for {
		n, err := ff.file.Read(buf)
		if n > 0 {
			chunk := ff.partial + string(buf[:n])
			ff.offset += int64(n)
			for {
				idx := strings.IndexByte(chunk, '\n')
				if idx < 0 {
					break
				}
				line := strings.TrimRight(chunk[:idx], "\r")
				chunk = chunk[idx+1:]
				ff.lineNo++
				if strings.TrimSpace(line) != "" {
					loc := SourceLocation{File: ff.path, LineNumber: ff.lineNo, ByteOffset: ff.offset - int64(len(chunk)+idx+1)}
					if ff.input != nil {
						entries = append(entries, ff.cfg.ParseInputLine(line, loc, *ff.input, ff.now()))
					} else {
						entries = append(entries, ff.cfg.ParseLine(line, loc))
					}
				}
			}
			ff.partial = chunk
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return entries, nil
			}
			return entries, err
		}
		if n == 0 {
			return entries, nil
		}
	}
}
