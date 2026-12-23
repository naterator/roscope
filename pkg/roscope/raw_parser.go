package roscope

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// InputFormat controls how lines from a file or input are decoded.
type InputFormat string

const (
	FormatSyslog InputFormat = "syslog"
	FormatRaw    InputFormat = "raw"
	FormatAuto   InputFormat = "auto"
)

// RawLogRecord represents a structured log entry received from RouterOS API or REST.
type RawLogRecord struct {
	RecordID   string
	Time       string
	Topics     string
	Message    string
	Buffer     string
	ReceivedAt time.Time
}

var (
	// RFC3339 or ISO date+time raw RouterOS line:
	//   2026-12-20T14:00:01Z system,info,account user admin logged in
	//   2026-12-20 14:00:01 system,info,account user admin logged in
	rawISOExpr = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?)\s+(?:(?:memory|disk|echo|remote)\s+)?([a-zA-Z0-9,._-]+)\s+(.*)$`)

	// Classic RouterOS mmm/dd/yyyy HH:MM:SS or mmm/dd HH:MM:SS:
	//   dec/20/2026 14:00:01 system,info link up
	//   dec/20 14:00:01 system,info link up
	rawMonthDayExpr = regexp.MustCompile(`^([A-Za-z]{3}/\d{1,2}(?:/\d{4})?\s+\d{2}:\d{2}:\d{2})\s+(?:(?:memory|disk|echo|remote)\s+)?([a-zA-Z0-9,._-]+)\s+(.*)$`)

	// Same-day RouterOS HH:MM:SS:
	//   14:00:01 system,info link up
	rawTimeOnlyExpr = regexp.MustCompile(`^(\d{2}:\d{2}:\d{2})\s+(?:(?:memory|disk|echo|remote)\s+)?([a-zA-Z0-9,._-]+)\s+(.*)$`)
)

// ParseInputLine decodes a single text line using the input's configured framing format
// (syslog, raw RouterOS, or auto).
func (c *Config) ParseInputLine(raw string, loc SourceLocation, input InputSpec, now time.Time) Entry {
	format := input.Format
	if format == "" {
		format = FormatSyslog
	}
	switch format {
	case FormatRaw:
		return c.ParseRawLine(raw, loc, input, now)
	case FormatAuto:
		trimmedRight := strings.TrimRight(raw, "\r\n")
		if c.header != nil && c.header.MatchString(trimmedRight) {
			e := c.ParseLine(raw, loc)
			applyInputMetadata(&e, input)
			return e
		}
		return c.ParseRawLine(raw, loc, input, now)
	default:
		e := c.ParseLine(raw, loc)
		applyInputMetadata(&e, input)
		return e
	}
}

func applyInputMetadata(e *Entry, input InputSpec) {
	if input.Name != "" {
		e.InputName = input.Name
	}
	if input.Type != "" {
		e.SourceKind = input.Type
	} else if e.SourceKind == "" {
		e.SourceKind = InputFile
	}
	if input.Stream != "" && e.Stream == "" {
		e.Stream = input.Stream
	}
	if input.Site != "" && (e.Site == "" || e.Site == SiteUnknown) {
		e.Site = input.Site
	}
}

// ParseRawLine parses a raw RouterOS log line (without an rsyslog prefix) into a normalized Entry.
func (c *Config) ParseRawLine(raw string, loc SourceLocation, input InputSpec, now time.Time) Entry {
	trimmedRight := strings.TrimRight(raw, "\r\n")
	if now.IsZero() {
		now = time.Now().UTC()
	}
	locTZ := input.location()
	routerName, site, sourceIP, hostname := c.resolveInputRouter(input)
	stream := input.Stream
	if stream == "" {
		stream = c.spec.DefaultStream
	}

	entry := Entry{
		config:       c,
		SourceKind:   input.effectiveType(),
		InputName:    input.Name,
		Site:         site,
		Stream:       stream,
		Router:       routerName,
		SourceIP:     sourceIP,
		ReportedHost: hostname,
		RawLine:      trimmedRight,
		Location:     loc,
	}

	var tsStr, topicsStr, msg string
	switch {
	case rawISOExpr.MatchString(trimmedRight):
		m := rawISOExpr.FindStringSubmatch(trimmedRight)
		tsStr, topicsStr, msg = m[1], m[2], m[3]
	case rawMonthDayExpr.MatchString(trimmedRight):
		m := rawMonthDayExpr.FindStringSubmatch(trimmedRight)
		tsStr, topicsStr, msg = m[1], m[2], m[3]
	case rawTimeOnlyExpr.MatchString(trimmedRight):
		m := rawTimeOnlyExpr.FindStringSubmatch(trimmedRight)
		tsStr, topicsStr, msg = m[1], m[2], m[3]
	default:
		entry.Malformed = true
		entry.ParseError = "unrecognized raw RouterOS log format"
		entry.PrimaryTopic = "parse"
		entry.Message = strings.TrimSpace(trimmedRight)
		entry.MaskedMessage = entry.Display(entry.Message, false)
		entry.IdentityFlags = append(entry.IdentityFlags, "unknown-format")
		c.setLevel(&entry)
		return entry
	}

	ts, err := ParseRouterOSTime(tsStr, locTZ, now)
	if err != nil {
		entry.Malformed = true
		entry.ParseError = fmt.Sprintf("invalid RouterOS timestamp %q", tsStr)
		entry.IdentityFlags = append(entry.IdentityFlags, "invalid-timestamp")
	} else {
		entry.Timestamp = ts.UTC()
	}

	populateTopicsAndClassify(c, &entry, topicsStr, strings.TrimSpace(msg))
	return entry
}

// BuildStructuredEntry normalizes a structured RouterOS API or REST log record into an Entry.
// It never manufactures fake syslog headers or file offsets.
func (c *Config) BuildStructuredEntry(rec RawLogRecord, input InputSpec, now time.Time) Entry {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	recv := rec.ReceivedAt
	if recv.IsZero() {
		recv = now
	}
	recvUTC := recv.UTC()
	locTZ := input.location()
	routerName, site, sourceIP, hostname := c.resolveInputRouter(input)
	stream := input.Stream
	if stream == "" {
		stream = c.spec.DefaultStream
	}

	rawDisplay := strings.TrimSpace(fmt.Sprintf("%s %s %s", rec.Time, rec.Topics, rec.Message))
	entry := Entry{
		config:         c,
		SourceKind:     input.effectiveType(),
		InputName:      input.Name,
		SourceRecordID: rec.RecordID,
		ReceivedAt:     &recvUTC,
		Site:           site,
		Stream:         stream,
		Router:         routerName,
		SourceIP:       sourceIP,
		ReportedHost:   hostname,
		RawLine:        rawDisplay,
	}

	if strings.TrimSpace(rec.Time) != "" {
		ts, err := ParseRouterOSTime(rec.Time, locTZ, recvUTC)
		if err != nil {
			entry.Malformed = true
			entry.ParseError = fmt.Sprintf("invalid RouterOS timestamp %q", rec.Time)
			entry.IdentityFlags = append(entry.IdentityFlags, "invalid-timestamp")
		} else {
			entry.Timestamp = ts.UTC()
			if c.spec.ClockSkew > 0 {
				skew := recvUTC.Sub(entry.Timestamp)
				entry.ClockSkew = &skew
				if skew > c.spec.ClockSkew || skew < -c.spec.ClockSkew {
					// Only flag skew on live records when timestamps are full or close in time
					// (historical buffered snapshots legitimately predate receive time).
					if skew < -c.spec.ClockSkew {
						entry.HasClockSkew = true
						entry.IdentityFlags = append(entry.IdentityFlags, fmt.Sprintf("clock-skew:%s", skew.Round(time.Millisecond)))
					}
				}
			}
		}
	}

	populateTopicsAndClassify(c, &entry, rec.Topics, strings.TrimSpace(rec.Message))
	return entry
}

func populateTopicsAndClassify(c *Config, entry *Entry, tagRaw, msg string) {
	entry.Message = msg
	entry.MaskedMessage = entry.Display(msg, false)
	for _, part := range strings.Split(tagRaw, ",") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p != "" {
			entry.Topics = append(entry.Topics, p)
		}
	}
	if len(entry.Topics) == 0 {
		entry.Malformed = true
		entry.ParseError = "empty topics tag"
		entry.IdentityFlags = append(entry.IdentityFlags, "empty-topics")
	}
	entry.PrimaryTopic = "unknown"
	for i, t := range entry.Topics {
		if i == 0 {
			entry.PrimaryTopic = t
		}
		if !slices.Contains(c.spec.SkipTopics, t) {
			entry.PrimaryTopic = t
			break
		}
	}
	c.extract(entry)
	c.setLevel(entry)
}

func (c *Config) resolveInputRouter(input InputSpec) (routerName string, site Site, sourceIP, hostname string) {
	if r, ok := c.byName[norm(input.Router)]; ok {
		return r.Name, r.Site, r.SourceIP, r.Hostname
	}
	routerName = input.Router
	if routerName == "" {
		routerName = input.Name
	}
	if routerName == "" {
		routerName = "unknown"
	}
	site = input.Site
	if site == "" {
		site = SiteUnknown
	}
	return routerName, site, "", input.Address
}

// ParseRouterOSTime parses RouterOS timestamp formats using loc for zoneless/partial times
// and refNow for deterministic year/day rollover.
func ParseRouterOSTime(raw string, loc *time.Location, refNow time.Time) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, fmt.Errorf("empty timestamp")
	}
	if loc == nil {
		loc = time.UTC
	}
	if refNow.IsZero() {
		refNow = time.Now().UTC()
	}
	ref := refNow.In(loc)

	// 1. Full RFC3339 / RFC3339Nano
	if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return ts.UTC(), nil
	}
	// 2. ISO date + space + time (RouterOS 7.16+ style: "2026-12-20 14:00:01" or fractional)
	for _, layout := range []string{
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
	} {
		if ts, err := time.ParseInLocation(layout, s, loc); err == nil {
			return ts.UTC(), nil
		}
	}
	// 3. RouterOS "mmm/dd/yyyy HH:MM:SS" (case-insensitive month, e.g. "dec/20/2026 14:00:01")
	if strings.Contains(s, "/") {
		normalized := normalizeMonthPrefix(s)
		if ts, err := time.ParseInLocation("Jan/02/2006 15:04:05", normalized, loc); err == nil {
			return ts.UTC(), nil
		}
		if ts, err := time.ParseInLocation("Jan/2/2006 15:04:05", normalized, loc); err == nil {
			return ts.UTC(), nil
		}
		// 4. RouterOS "mmm/dd HH:MM:SS" (no year -> infer against ref with rollover)
		for _, layout := range []string{"Jan/02 15:04:05", "Jan/2 15:04:05"} {
			if parsed, err := time.ParseInLocation(layout, normalized, loc); err == nil {
				candidate := time.Date(ref.Year(), parsed.Month(), parsed.Day(), parsed.Hour(), parsed.Minute(), parsed.Second(), 0, loc)
				// If candidate is more than 24h in the future, it belongs to the previous year (Jan 1 rollover).
				if candidate.Sub(ref) > 24*time.Hour {
					candidate = time.Date(ref.Year()-1, parsed.Month(), parsed.Day(), parsed.Hour(), parsed.Minute(), parsed.Second(), 0, loc)
				}
				return candidate.UTC(), nil
			}
		}
	}
	// 5. Same-day time only: "HH:MM:SS"
	if len(s) == 8 && s[2] == ':' && s[5] == ':' {
		h, err1 := strconv.Atoi(s[0:2])
		m, err2 := strconv.Atoi(s[3:5])
		sec, err3 := strconv.Atoi(s[6:8])
		if err1 == nil && err2 == nil && err3 == nil && h >= 0 && h < 24 && m >= 0 && m < 60 && sec >= 0 && sec < 60 {
			candidate := time.Date(ref.Year(), ref.Month(), ref.Day(), h, m, sec, 0, loc)
			// Handle midnight rollover: if time appears > 6h ahead of ref, assume yesterday.
			if candidate.Sub(ref) > 6*time.Hour {
				candidate = candidate.AddDate(0, 0, -1)
			}
			return candidate.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized timestamp %q", raw)
}

func normalizeMonthPrefix(s string) string {
	if len(s) < 3 {
		return s
	}
	return strings.ToUpper(s[:1]) + strings.ToLower(s[1:3]) + s[3:]
}
