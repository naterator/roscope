package roscope

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type Site string

const SiteUnknown Site = "unknown"

type Stream string

// Level is the normalized display level for a parsed log entry.
type Level string

const (
	LevelCritical Level = "CRIT"
	LevelError    Level = "ERROR"
	LevelWarn     Level = "WARN"
	LevelAuth     Level = "AUTH"
	LevelOK       Level = "OK"
	LevelInfo     Level = "INFO"
	LevelDebug    Level = "DEBUG"
	LevelFlag     Level = "FLAG"
)

// Disposition describes how the classifier treats a record in the default view.
type Disposition string

const (
	DispositionShow  Disposition = "show"
	DispositionHide  Disposition = "hide"
	DispositionGroup Disposition = "group"
	DispositionFlag  Disposition = "flag"
)

// RouterSpec defines expected identity metadata for a managed router.
type RouterSpec struct {
	Name     string
	Hostname string
	Site     Site
	SourceIP string `yaml:"source_ip"`
}

// Typed sentinel errors.
var (
	ErrInvalidOption     = errors.New("invalid option")
	ErrSourceUnavailable = errors.New("log source unavailable")
	ErrNotFound          = errors.New("record not found")
)

// Error is a structured domain error supporting errors.Is and errors.As.
type Error struct {
	Op      string
	Code    string
	Message string
	Cause   error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		if e.Cause != nil {
			return fmt.Sprintf("%s: %s: %v", e.Op, e.Message, e.Cause)
		}
		return fmt.Sprintf("%s: %s", e.Op, e.Message)
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s: %v", e.Op, e.Cause)
	}
	return e.Op
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// SourceLocation identifies where a raw line came from on disk.
type SourceLocation struct {
	File       string `json:"file"`
	LineNumber int    `json:"line_number"`
	ByteOffset int64  `json:"byte_offset"`
}

// Entry represents a single parsed RouterOS syslog record with classification metadata.
type Entry struct {
	config      *Config
	captures    map[string]string
	decision    *decision
	parsedLevel Level

	ID             string         `json:"id"`
	SourceKind     InputKind      `json:"source_kind,omitempty"`
	InputName      string         `json:"input_name,omitempty"`
	SourceRecordID string         `json:"source_record_id,omitempty"`
	Timestamp      time.Time      `json:"timestamp"`
	ReceivedAt     *time.Time     `json:"received_at,omitempty"`
	ClockSkew      *time.Duration `json:"clock_skew_ns,omitempty"`
	Site           Site           `json:"site"`
	Stream         Stream         `json:"stream"`
	Router         string         `json:"router"`
	SourceIP       string         `json:"source_ip"`
	ReportedHost   string         `json:"reported_host"`
	Topics         []string       `json:"topics"`
	PrimaryTopic   string         `json:"primary_topic"`
	Level          Level          `json:"level"`
	Message        string         `json:"message"`
	MaskedMessage  string         `json:"masked_message"`
	RawLine        string         `json:"raw_line"`
	Location       SourceLocation `json:"location"`

	// Extracted domain attributes (empty when absent).
	Account     string `json:"account,omitempty"`
	ClientIP    string `json:"client_ip,omitempty"`
	Transport   string `json:"transport,omitempty"`
	Action      string `json:"action,omitempty"`
	Interface   string `json:"interface,omitempty"`
	MAC         string `json:"mac,omitempty"`
	WGInterface string `json:"wg_interface,omitempty"`
	WGPeer      string `json:"wg_peer,omitempty"`
	ScriptName  string `json:"script_name,omitempty"`

	// Parser integrity flags.
	ParseError    string   `json:"parse_error,omitempty"`
	IdentityFlags []string `json:"identity_flags,omitempty"`
	HasMismatch   bool     `json:"has_mismatch,omitempty"`
	HasClockSkew  bool     `json:"has_clock_skew,omitempty"`
	Malformed     bool     `json:"malformed,omitempty"`
	PairedWithID  string   `json:"paired_with_id,omitempty"`
	AmbiguousPair bool     `json:"ambiguous_pair,omitempty"`

	// Classifier decision.
	RuleID      string      `json:"rule_id"`
	RuleReason  string      `json:"rule_reason"`
	Disposition Disposition `json:"disposition"`
	GroupKey    string      `json:"group_key,omitempty"`
}

// DisplayRow is a visible row (single entry or grouped aggregate) in CLI or TUI output.
type DisplayRow struct {
	ID          string    `json:"id"`
	Entry       Entry     `json:"entry"`
	Count       int       `json:"count"`
	FirstSeen   time.Time `json:"first_seen"`
	LastSeen    time.Time `json:"last_seen"`
	Summary     string    `json:"summary"`
	GroupKey    string    `json:"group_key,omitempty"`
	MemberIDs   []string  `json:"member_ids,omitempty"`
	SampleLines []Entry   `json:"sample_lines,omitempty"`
}

// SourceDiagnostic reports non-fatal operational issues such as gaps, skew, or permissions.
type SourceDiagnostic struct {
	Time    time.Time `json:"time"`
	Kind    string    `json:"kind"` // permission, missing, rotation, truncation, skew, parse, overflow
	File    string    `json:"file,omitempty"`
	Message string    `json:"message"`
}

// Filter controls which records appear in history, watch, stats, or TUI views.
type Filter struct {
	Site     string     `json:"site,omitempty"`
	Router   string     `json:"router,omitempty"`
	Topic    string     `json:"topic,omitempty"` // substring/exact topic match
	Severity string     `json:"severity,omitempty"`
	Peer     string     `json:"peer,omitempty"`   // WireGuard peer name
	Search   string     `json:"search,omitempty"` // case-insensitive text search across router/topic/message/rule
	Stream   string     `json:"stream,omitempty"`
	Source   string     `json:"source,omitempty"` // "", "all", "file", "api"
	Input    string     `json:"input,omitempty"`  // named input filter
	Since    *time.Time `json:"since,omitempty"`
	Until    *time.Time `json:"until,omitempty"`

	IncludeAll  bool            `json:"include_all,omitempty"`
	ShowRawKeys bool            `json:"show_raw_keys,omitempty"`
	Toggles     map[string]bool `json:"toggles,omitempty"`
}

// Options requires a validated policy. LogDir overrides its directory.
type Options struct {
	Config            *Config
	LogDir            string
	MaxBuffer         int
	PollInterval      time.Duration
	Now               func() time.Time
	ResolveCredential CredentialResolver
	DialTLS           DialTLSFunc
	HTTPClient        *http.Client
}

// QueryResult is the typed output of a History query.
type QueryResult struct {
	Rows               []DisplayRow            `json:"rows"`
	TotalParsed        int                     `json:"total_parsed"`
	VisibleCount       int                     `json:"visible_count"`
	HiddenCount        int                     `json:"hidden_count"`
	GroupedCount       int                     `json:"grouped_count"`
	CollapsedCount     int                     `json:"collapsed_count"`
	RuleCounts         map[string]int          `json:"rule_counts"`
	Diagnostics        []SourceDiagnostic      `json:"diagnostics,omitempty"`
	Trackers           map[string]TrackerStats `json:"trackers,omitempty"`
	LegacyTracker      *TrackerStats           `json:"-"`
	PrinterDisconnects *PrinterStats           `json:"printer_disconnects,omitempty"`
}

// TrackerStats stores durations between configured start and end events.
type TrackerStats struct {
	Label       string `json:"label"`
	ReplayLabel string `json:"-"`
	PrinterStats
}

// PrinterStats retains the original duration fields for existing consumers.
type PrinterStats struct {
	DisconnectCount int           `json:"disconnect_count"`
	ReconnectCount  int           `json:"reconnect_count"`
	TotalOffline    time.Duration `json:"total_offline_ns"`
	MaxOffline      time.Duration `json:"max_offline_ns"`
	AverageOffline  time.Duration `json:"average_offline_ns"`
}

// StatsRow is a single grouped counter row from Stats.
type StatsRow struct {
	Router      string      `json:"router,omitempty"`
	Site        Site        `json:"site,omitempty"`
	RuleID      string      `json:"rule_id,omitempty"`
	Disposition Disposition `json:"disposition,omitempty"`
	Topic       string      `json:"topic,omitempty"`
	Level       Level       `json:"level,omitempty"`
	Count       int         `json:"count"`
}

// StatsResult holds grouped statistics and noise ranking.
type StatsResult struct {
	GroupBy            []string                `json:"group_by"`
	TotalParsed        int                     `json:"total_parsed"`
	VisibleRows        int                     `json:"visible_rows"`
	HiddenRows         int                     `json:"hidden_rows"`
	GroupedRawRows     int                     `json:"grouped_raw_rows"`
	GroupedDisplayRows int                     `json:"grouped_display_rows"`
	ReductionPercent   float64                 `json:"reduction_percent"`
	Rows               []StatsRow              `json:"rows"`
	TopRemaining       []PatternCount          `json:"top_remaining,omitempty"`
	Trackers           map[string]TrackerStats `json:"trackers,omitempty"`
	LegacyTracker      *TrackerStats           `json:"-"`
	PrinterDisconnects *PrinterStats           `json:"printer_disconnects,omitempty"`
	Diagnostics        []SourceDiagnostic      `json:"diagnostics,omitempty"`
}

// PatternCount ranks repeated remaining visible messages for iterative noise review.
type PatternCount struct {
	Router  string `json:"router"`
	Topic   string `json:"topic"`
	Pattern string `json:"pattern"`
	Count   int    `json:"count"`
}

// ReplayReport summarizes a dry replay across log files for rollout evaluation.
type ReplayReport struct {
	FlaggedLabel       string                  `json:"-"`
	CriticalLabel      string                  `json:"-"`
	LogDir             string                  `json:"log_dir"`
	GeneratedAt        time.Time               `json:"generated_at"`
	FilesScanned       []string                `json:"files_scanned"`
	TotalLines         int                     `json:"total_lines"`
	StreamLines        map[string]int          `json:"stream_lines,omitempty"`
	StreamSummary      []string                `json:"-"`
	GeneralLines       *int                    `json:"general_lines,omitempty"`
	RoamingLines       *int                    `json:"roaming_lines,omitempty"`
	DebugLines         *int                    `json:"debug_lines,omitempty"`
	VisibleRows        int                     `json:"visible_rows"`
	HiddenLines        int                     `json:"hidden_lines"`
	GroupedLines       int                     `json:"grouped_lines"`
	GroupedDisplayRows int                     `json:"grouped_display_rows"`
	ReductionPercent   float64                 `json:"reduction_percent"`
	BySite             map[string]int          `json:"by_site"`
	ByRule             map[string]int          `json:"by_rule"`
	ByRuleAndSite      []StatsRow              `json:"by_rule_and_site"`
	FlaggedCount       int                     `json:"flagged_count"`
	CriticalCount      int                     `json:"critical_count"`
	Trackers           map[string]TrackerStats `json:"trackers,omitempty"`
	LegacyTracker      *TrackerStats           `json:"-"`
	PrinterDisconnects *PrinterStats           `json:"printer_disconnects,omitempty"`
	TopRemaining       []PatternCount          `json:"top_remaining"`
	Diagnostics        []SourceDiagnostic      `json:"diagnostics,omitempty"`
}

// WatchEvent is emitted by Session.Watch for live updates.
type WatchEvent struct {
	Row        *DisplayRow
	Updated    bool // true when updating an existing grouped row in place
	Hidden     bool // true when an event was classified hidden (increments hidden counter)
	RuleID     string
	Entry      *Entry
	Diagnostic *SourceDiagnostic
}

// ContextWindow holds a target entry and nearby raw entries from the same router.
type ContextWindow struct {
	Target DisplayRow `json:"target"`
	Before []Entry    `json:"before"`
	After  []Entry    `json:"after"`
}

// ParseDurationSpec parses extended durations including days ("7d", "1d", "2h", "30m") and "now".
func ParseDurationSpec(spec string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return time.Time{}, &Error{Op: "parse_time", Code: "empty_time", Message: "time specification is empty", Cause: ErrInvalidOption}
	}
	if strings.EqualFold(s, "now") {
		return now.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.UTC(), nil
	}
	if strings.HasSuffix(s, "d") {
		daysStr := strings.TrimSuffix(s, "d")
		var days int
		if _, err := fmt.Sscanf(daysStr, "%d", &days); err == nil && days >= 0 && fmt.Sprintf("%d", days) == daysStr {
			return now.UTC().Add(-time.Duration(days) * 24 * time.Hour), nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return time.Time{}, &Error{Op: "parse_time", Code: "invalid_time", Message: fmt.Sprintf("invalid time/duration %q (use RFC3339, YYYY-MM-DD, now, 30m, 2h, 7d)", spec), Cause: ErrInvalidOption}
	}
	return now.UTC().Add(-d), nil
}
