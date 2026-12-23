package roscope

import (
	"bufio"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// InputKind identifies the transport mechanism for a modular input.
type InputKind string

const (
	InputFile         InputKind = "file"
	InputRouterOSAPI  InputKind = "routeros-api"
	InputRouterOSREST InputKind = "routeros-rest"
)

// InputSpec declares one modular log input (file or live RouterOS endpoint) in YAML.
type InputSpec struct {
	Name                 string        `yaml:"name" json:"name"`
	Type                 InputKind     `yaml:"type" json:"type"`
	Router               string        `yaml:"router,omitempty" json:"router,omitempty"`
	Site                 Site          `yaml:"site,omitempty" json:"site,omitempty"`
	Stream               Stream        `yaml:"stream,omitempty" json:"stream,omitempty"`
	Path                 string        `yaml:"path,omitempty" json:"path,omitempty"`
	Format               InputFormat   `yaml:"format,omitempty" json:"format,omitempty"`
	Optional             bool          `yaml:"optional,omitempty" json:"optional,omitempty"`
	Address              string        `yaml:"address,omitempty" json:"address,omitempty"`
	TLSCertB64           string        `yaml:"tls_cert_b64,omitempty" json:"tls_cert_b64,omitempty"`
	ServerName           string        `yaml:"server_name,omitempty" json:"server_name,omitempty"`
	CredentialsRef       string        `yaml:"credentials_ref,omitempty" json:"credentials_ref,omitempty"`
	RecentEntries        int           `yaml:"recent_entries,omitempty" json:"recent_entries,omitempty"`
	Timezone             string        `yaml:"timezone,omitempty" json:"timezone,omitempty"`
	PollInterval         time.Duration `yaml:"poll_interval,omitempty" json:"poll_interval,omitempty"`
	FallbackREST         bool          `yaml:"fallback_rest,omitempty" json:"fallback_rest,omitempty"`
	AllowDuplicateStream bool          `yaml:"allow_duplicate_stream,omitempty" json:"allow_duplicate_stream,omitempty"`
}

func (s InputSpec) effectiveType() InputKind {
	if s.Type == "" {
		return InputFile
	}
	return s.Type
}

func (s InputSpec) location() *time.Location {
	tz := strings.TrimSpace(s.Timezone)
	if tz == "" || strings.EqualFold(tz, "utc") {
		return time.UTC
	}
	if strings.EqualFold(tz, "local") {
		return time.Local
	}
	if loc, err := time.LoadLocation(tz); err == nil {
		return loc
	}
	return time.UTC
}

// InputHealth reports per-input operational status for CLI diagnostics and TUI health views.
type InputHealth struct {
	Name          string    `json:"name"`
	Type          InputKind `json:"type"`
	Router        string    `json:"router,omitempty"`
	Site          Site      `json:"site,omitempty"`
	Stream        Stream    `json:"stream,omitempty"`
	State         string    `json:"state"` // ready, connected, connecting, reconnecting, auth-error, offline, error, idle
	LastEvent     time.Time `json:"last_event,omitempty"`
	EarliestEvent time.Time `json:"earliest_event,omitempty"`
	DroppedCount  int       `json:"dropped_count,omitempty"`
	GapCount      int       `json:"gap_count,omitempty"`
	LastError     string    `json:"last_error,omitempty"`
}

// InputEvent is emitted by a modular Input during Watch.
type InputEvent struct {
	Entry      *Entry
	Diagnostic *SourceDiagnostic
}

// Input is the modular transport interface shared by file sources and live RouterOS endpoints.
type Input interface {
	Spec() InputSpec
	Health() InputHealth
	Snapshot(ctx context.Context, limit int, f Filter) ([]Entry, []SourceDiagnostic, error)
	Watch(ctx context.Context, startAtEnd bool, out chan<- InputEvent) error
}

// SessionInputOptions carries injectable hooks for modular inputs.
type SessionInputOptions struct {
	LogDir            string
	PollInterval      time.Duration
	Now               func() time.Time
	ResolveCredential CredentialResolver
	DialTLS           DialTLSFunc
	HTTPClient        *http.Client
}

// fileInput implements Input for a single configured file (with dated rotation support)
// using syslog, raw RouterOS, or auto framing.
type fileInput struct {
	cfg          *Config
	spec         InputSpec
	logDir       string
	pollInterval time.Duration
	now          func() time.Time

	mu     sync.RWMutex
	health InputHealth
}

func newFileInput(cfg *Config, spec InputSpec, opts SessionInputOptions) *fileInput {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	poll := spec.PollInterval
	if poll <= 0 {
		poll = opts.PollInterval
	}
	if poll <= 0 {
		poll = 250 * time.Millisecond
	}
	return &fileInput{
		cfg:          cfg,
		spec:         spec,
		logDir:       opts.LogDir,
		pollInterval: poll,
		now:          nowFn,
		health: InputHealth{
			Name:   spec.Name,
			Type:   InputFile,
			Router: spec.Router,
			Site:   spec.Site,
			Stream: spec.Stream,
			State:  "ready",
		},
	}
}

func (fi *fileInput) Spec() InputSpec { return fi.spec }

func (fi *fileInput) Health() InputHealth {
	fi.mu.RLock()
	defer fi.mu.RUnlock()
	return fi.health
}

func (fi *fileInput) setHealth(fn func(*InputHealth)) {
	fi.mu.Lock()
	defer fi.mu.Unlock()
	fn(&fi.health)
}

func (fi *fileInput) resolvedPath() string {
	p := fi.spec.Path
	if expanded, err := expandHomePath(p, os.Getenv); err == nil {
		p = expanded
	}
	if filepath.IsAbs(p) || fi.logDir == "" {
		return p
	}
	return filepath.Join(fi.logDir, p)
}

func (fi *fileInput) discoverPaths(f Filter) ([]DiscoveredFile, []SourceDiagnostic, error) {
	activePath := fi.resolvedPath()
	dir := filepath.Dir(activePath)
	baseName := filepath.Base(activePath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if fi.spec.Optional && os.IsNotExist(err) {
			return nil, nil, nil
		}
		fi.setHealth(func(h *InputHealth) { h.State = "error"; h.LastError = err.Error() })
		return nil, nil, &Error{
			Op:      "discover_files",
			Code:    "dir_unreadable",
			Message: fmt.Sprintf("cannot read log directory %s", dir),
			Cause:   fmt.Errorf("%w: %v", ErrSourceUnavailable, err),
		}
	}

	var files []DiscoveredFile
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		if rotation.ReplaceAllString(name, "") != baseName {
			continue
		}
		dateTag := ""
		if m := rotation.FindStringSubmatch(name); m != nil {
			dateTag = m[1]
		}
		df := DiscoveredFile{
			Path:       filepath.Join(dir, name),
			BaseStream: strings.TrimSuffix(baseName, ".log"),
			Stream:     fi.spec.Stream,
			Site:       fi.spec.Site,
			Rotated:    dateTag != "",
			Compressed: dateTag != "" && strings.HasSuffix(name, ".gz"),
			DateTag:    dateTag,
		}
		if df.DateTag != "" {
			if dt, err := time.Parse("20060102", df.DateTag); err == nil {
				if f.Since != nil && dt.Add(48*time.Hour).Before(*f.Since) {
					continue
				}
				if f.Until != nil && dt.Add(-48*time.Hour).After(*f.Until) {
					continue
				}
			}
		}
		files = append(files, df)
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].DateTag != files[j].DateTag {
			if files[i].DateTag == "" {
				return false
			}
			if files[j].DateTag == "" {
				return true
			}
			return files[i].DateTag < files[j].DateTag
		}
		return files[i].Path < files[j].Path
	})

	var diags []SourceDiagnostic
	if len(files) == 0 && !fi.spec.Optional {
		fi.setHealth(func(h *InputHealth) { h.State = "offline"; h.LastError = "file not found: " + activePath })
		diags = append(diags, SourceDiagnostic{
			Time:    fi.now(),
			Kind:    "missing",
			File:    activePath,
			Message: fmt.Sprintf("log file %s not found", activePath),
		})
	}
	return files, diags, nil
}

func (fi *fileInput) Snapshot(ctx context.Context, limit int, f Filter) ([]Entry, []SourceDiagnostic, error) {
	files, diags, err := fi.discoverPaths(f)
	if err != nil {
		return nil, nil, err
	}
	now := fi.now()
	var entries []Entry
	overflowed := false

	for _, df := range files {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		fileEntries, fileDiags, rerr := fi.readSingleFile(ctx, df, f, now)
		diags = append(diags, fileDiags...)
		if rerr != nil {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			diags = append(diags, SourceDiagnostic{
				Time:    now,
				Kind:    "permission",
				File:    df.Path,
				Message: rerr.Error(),
			})
			continue
		}
		entries = append(entries, fileEntries...)
	}

	sortEntriesChronological(entries)
	if limit > 0 && len(entries) > limit {
		dropped := len(entries) - limit
		overflowed = true
		entries = entries[dropped:]
		fi.setHealth(func(h *InputHealth) { h.DroppedCount += dropped })
	}
	if overflowed {
		diags = append(diags, SourceDiagnostic{
			Time:    now,
			Kind:    "overflow",
			File:    fi.spec.Name,
			Message: fmt.Sprintf("input %s exceeded buffer limit %d; kept newest records", fi.spec.Name, limit),
		})
	}
	fi.setHealth(func(h *InputHealth) {
		if len(entries) > 0 {
			h.State = "ready"
			h.LastError = ""
			for _, e := range entries {
				if e.Timestamp.IsZero() {
					continue
				}
				if h.EarliestEvent.IsZero() || e.Timestamp.Before(h.EarliestEvent) {
					h.EarliestEvent = e.Timestamp
				}
				if e.Timestamp.After(h.LastEvent) {
					h.LastEvent = e.Timestamp
				}
			}
		}
	})
	return entries, diags, nil
}

func (fi *fileInput) readSingleFile(ctx context.Context, df DiscoveredFile, f Filter, now time.Time) ([]Entry, []SourceDiagnostic, error) {
	fh, err := os.Open(df.Path)
	if err != nil {
		return nil, nil, err
	}
	defer fh.Close()

	var reader io.Reader = fh
	if df.Compressed {
		gz, gerr := gzip.NewReader(fh)
		if gerr != nil {
			return nil, nil, fmt.Errorf("decompress %s: %w", df.Path, gerr)
		}
		defer gz.Close()
		reader = gz
	}

	br := bufio.NewReaderSize(reader, 64*1024)
	var entries []Entry
	lineNo := 0
	var offset int64
	for {
		if lineNo%512 == 0 && ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		line, rerr := br.ReadString('\n')
		if len(line) > 0 {
			lineNo++
			trimmed := strings.TrimRight(line, "\r\n")
			if strings.TrimSpace(trimmed) != "" {
				e := fi.cfg.ParseInputLine(trimmed, SourceLocation{
					File:       filepath.Base(df.Path),
					LineNumber: lineNo,
					ByteOffset: offset,
				}, fi.spec, now)
				if !e.Timestamp.IsZero() {
					if f.Since != nil && e.Timestamp.Before(*f.Since) {
						offset += int64(len(line))
						if rerr == io.EOF {
							break
						}
						continue
					}
					if f.Until != nil && e.Timestamp.After(*f.Until) {
						offset += int64(len(line))
						if rerr == io.EOF {
							break
						}
						continue
					}
				}
				entries = append(entries, e)
			}
			offset += int64(len(line))
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return entries, nil, rerr
		}
	}
	return entries, nil, nil
}

func (fi *fileInput) Watch(ctx context.Context, startAtEnd bool, out chan<- InputEvent) error {
	path := fi.resolvedPath()
	if fi.spec.Optional {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return nil
		}
	}
	ff, diag := fi.cfg.newFileFollowerWithInput(path, startAtEnd, &fi.spec, fi.now)
	defer ff.Close()
	if diag != nil {
		fi.setHealth(func(h *InputHealth) { h.State = "offline"; h.LastError = diag.Message })
		emitInputDiag(ctx, out, *diag)
	}
	pollOnce := func() bool {
		entries, diags := ff.Poll()
		for _, d := range diags {
			emitInputDiag(ctx, out, d)
		}
		for i := range entries {
			e := entries[i]
			fi.setHealth(func(h *InputHealth) {
				h.State = "connected"
				h.LastError = ""
				if !e.Timestamp.IsZero() {
					if h.EarliestEvent.IsZero() || e.Timestamp.Before(h.EarliestEvent) {
						h.EarliestEvent = e.Timestamp
					}
					if e.Timestamp.After(h.LastEvent) {
						h.LastEvent = e.Timestamp
					}
				}
			})
			if !sendInputEvent(ctx, out, InputEvent{Entry: &e}) {
				return false
			}
		}
		return true
	}
	if !pollOnce() {
		return ctx.Err()
	}
	ticker := time.NewTicker(fi.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if !pollOnce() {
				return ctx.Err()
			}
		}
	}
}

func sendInputEvent(ctx context.Context, out chan<- InputEvent, ev InputEvent) bool {
	select {
	case out <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

func emitInputDiag(ctx context.Context, out chan<- InputEvent, diag SourceDiagnostic) {
	dc := diag
	select {
	case out <- InputEvent{Diagnostic: &dc}:
	case <-ctx.Done():
	}
}

// MultiSource orchestrates any combination of modular file and live RouterOS inputs concurrently.
type MultiSource struct {
	cfg    *Config
	inputs []Input
}

// NewMultiSource constructs modular Input adapters for every active input matching f.
func NewMultiSource(cfg *Config, f Filter, opts SessionInputOptions) (*MultiSource, error) {
	specs := cfg.SelectInputs(f)
	inputs := make([]Input, 0, len(specs))
	for _, spec := range specs {
		switch spec.effectiveType() {
		case InputFile:
			inputs = append(inputs, newFileInput(cfg, spec, opts))
		case InputRouterOSAPI:
			inputs = append(inputs, newRouterOSAPIInput(cfg, spec, opts))
		case InputRouterOSREST:
			inputs = append(inputs, newRouterOSRESTInput(cfg, spec, opts))
		default:
			return nil, fmt.Errorf("%w: unsupported input type %q", ErrInvalidOption, spec.Type)
		}
	}
	return &MultiSource{cfg: cfg, inputs: inputs}, nil
}

// Health returns a snapshot of every managed input's health.
func (ms *MultiSource) Health() []InputHealth {
	out := make([]InputHealth, 0, len(ms.inputs))
	for _, inp := range ms.inputs {
		out = append(out, inp.Health())
	}
	return out
}

// Snapshot queries all selected inputs concurrently and merges entries deterministically.
func (ms *MultiSource) Snapshot(ctx context.Context, limit int, f Filter) ([]Entry, []string, []SourceDiagnostic, error) {
	type res struct {
		entries []Entry
		diags   []SourceDiagnostic
		name    string
		err     error
	}
	results := make([]res, len(ms.inputs))
	var wg sync.WaitGroup
	for i, inp := range ms.inputs {
		wg.Add(1)
		go func(idx int, in Input) {
			defer wg.Done()
			entries, diags, err := in.Snapshot(ctx, limit, f)
			results[idx] = res{entries: entries, diags: diags, name: in.Spec().Name, err: err}
		}(i, inp)
	}
	wg.Wait()

	var allEntries []Entry
	var allDiags []SourceDiagnostic
	var scanned []string
	for _, r := range results {
		if r.err != nil {
			if ctx.Err() != nil {
				return nil, nil, nil, ctx.Err()
			}
			// If every input failed with a hard error (e.g., unreadable log dir), surface it.
			if len(ms.inputs) == 1 {
				return nil, nil, nil, r.err
			}
			allDiags = append(allDiags, SourceDiagnostic{
				Time:    time.Now().UTC(),
				Kind:    "source",
				File:    r.name,
				Message: r.err.Error(),
			})
			continue
		}
		scanned = append(scanned, r.name)
		allEntries = append(allEntries, r.entries...)
		allDiags = append(allDiags, r.diags...)
	}

	sortEntriesDeterministic(allEntries)
	if len(ms.inputs) > 1 {
		allEntries, _ = DeduplicateEntries(allEntries, DefaultCrossSourceDedupWindow)
	}
	if limit > 0 && len(allEntries) > limit {
		allEntries = allEntries[len(allEntries)-limit:]
		allDiags = append(allDiags, SourceDiagnostic{
			Time:    time.Now().UTC(),
			Kind:    "overflow",
			Message: fmt.Sprintf("merged buffer exceeded %d records; kept newest entries", limit),
		})
	}
	for i := range allEntries {
		allEntries[i].ID = fmt.Sprintf("r-%06d", i+1)
	}
	return allEntries, scanned, allDiags, nil
}

// Watch starts every selected input in its own goroutine and fans events into out until ctx cancels.
func (ms *MultiSource) Watch(ctx context.Context, startAtEnd bool, out chan<- InputEvent) {
	var wg sync.WaitGroup
	for _, inp := range ms.inputs {
		wg.Add(1)
		go func(in Input) {
			defer wg.Done()
			_ = in.Watch(ctx, startAtEnd, out)
		}(inp)
	}
	wg.Wait()
}

func sortEntriesDeterministic(entries []Entry) {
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
		if entries[i].Router != entries[j].Router {
			return entries[i].Router < entries[j].Router
		}
		if entries[i].InputName != entries[j].InputName {
			return entries[i].InputName < entries[j].InputName
		}
		if entries[i].Location.File != entries[j].Location.File {
			return entries[i].Location.File < entries[j].Location.File
		}
		if entries[i].Location.LineNumber != entries[j].Location.LineNumber {
			return entries[i].Location.LineNumber < entries[j].Location.LineNumber
		}
		return entries[i].SourceRecordID < entries[j].SourceRecordID
	})
}
