package roscope

import (
	"slices"
	"strings"
	"time"
)

const (
	// DefaultCrossSourceDedupWindow is the timestamp tolerance used when
	// matching identical events arriving from two different log sources
	// (for example, 1-second RouterOS API timestamps vs millisecond syslog).
	DefaultCrossSourceDedupWindow = 2 * time.Second

	maxCrossSourceDedupEntries = 4096
)

type dedupSlot struct {
	ts            time.Time
	primarySource string
	seenBy        map[string]bool
}

// CrossSourceDeduplicator suppresses identical log entries arriving from two or
// more distinct inputs within a tight timestamp tolerance while preserving
// repeated occurrences from the same input (1-to-1 multiplicity per source).
type CrossSourceDeduplicator struct {
	window  time.Duration
	bySig   map[string][]*dedupSlot
	order   []dedupOrderRef
	dropped int
}

type dedupOrderRef struct {
	sig  string
	slot *dedupSlot
}

// NewCrossSourceDeduplicator creates a bounded cross-source deduplicator.
func NewCrossSourceDeduplicator(window time.Duration) *CrossSourceDeduplicator {
	if window <= 0 {
		window = DefaultCrossSourceDedupWindow
	}
	return &CrossSourceDeduplicator{
		window: window,
		bySig:  make(map[string][]*dedupSlot),
	}
}

// Allow reports whether e should be kept (true) or suppressed as a duplicate of
// an identical event already accepted from a different input source (false).
func (d *CrossSourceDeduplicator) Allow(e Entry) bool {
	if d == nil {
		return true
	}
	src := entrySourceKey(e)
	sig := entryDedupSignature(e)
	if src == "" || sig == "" {
		return true
	}

	slots := d.bySig[sig]
	for _, slot := range slots {
		if slot.primarySource == src || slot.seenBy[src] {
			continue
		}
		if timestampsWithin(e.Timestamp, slot.ts, d.window) {
			slot.seenBy[src] = true
			d.dropped++
			return false
		}
	}

	slot := &dedupSlot{
		ts:            e.Timestamp,
		primarySource: src,
		seenBy:        map[string]bool{src: true},
	}
	d.bySig[sig] = append(d.bySig[sig], slot)
	d.order = append(d.order, dedupOrderRef{sig: sig, slot: slot})
	d.evictOld(e.Timestamp)
	return true
}

// Seed registers already-accepted entries (for example, from an initial snapshot)
// so subsequently streamed live events from another input are deduplicated against them.
func (d *CrossSourceDeduplicator) Seed(entries []Entry) {
	if d == nil {
		return
	}
	start := 0
	if len(entries) > maxCrossSourceDedupEntries {
		start = len(entries) - maxCrossSourceDedupEntries
	}
	for i := start; i < len(entries); i++ {
		_ = d.Allow(entries[i])
	}
}

// Dropped returns the count of duplicate entries suppressed across sources.
func (d *CrossSourceDeduplicator) Dropped() int {
	if d == nil {
		return 0
	}
	return d.dropped
}

// DeduplicateEntries removes cross-source duplicate entries from a sorted batch
// while preserving same-source repeats and original order.
func DeduplicateEntries(entries []Entry, window time.Duration) ([]Entry, int) {
	if len(entries) < 2 {
		return entries, 0
	}
	// Fast path: skip if every entry comes from the same input source.
	firstSrc := entrySourceKey(entries[0])
	multi := false
	for i := 1; i < len(entries); i++ {
		if entrySourceKey(entries[i]) != firstSrc {
			multi = true
			break
		}
	}
	if !multi {
		return entries, 0
	}

	dedup := NewCrossSourceDeduplicator(window)
	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if dedup.Allow(e) {
			out = append(out, e)
		}
	}
	return out, dedup.Dropped()
}

func (d *CrossSourceDeduplicator) evictOld(now time.Time) {
	for len(d.order) > maxCrossSourceDedupEntries {
		d.popOldest()
	}
	if now.IsZero() {
		return
	}
	// Keep a modest grace window (4x tolerance, min 30s) before time-based eviction
	// so slightly out-of-order deliveries between file tailing and live API still match.
	cutoff := now.Add(-max(30*time.Second, d.window*4))
	for len(d.order) > 0 {
		head := d.order[0].slot
		if head.ts.IsZero() || !head.ts.Before(cutoff) {
			break
		}
		d.popOldest()
	}
}

func (d *CrossSourceDeduplicator) popOldest() {
	if len(d.order) == 0 {
		return
	}
	ref := d.order[0]
	d.order = d.order[1:]
	slots := d.bySig[ref.sig]
	for i, s := range slots {
		if s == ref.slot {
			slots = append(slots[:i], slots[i+1:]...)
			break
		}
	}
	if len(slots) == 0 {
		delete(d.bySig, ref.sig)
	} else {
		d.bySig[ref.sig] = slots
	}
}

func entrySourceKey(e Entry) string {
	if name := strings.TrimSpace(e.InputName); name != "" {
		return "input:" + name
	}
	if f := strings.TrimSpace(e.Location.File); f != "" {
		return "file:" + f
	}
	return ""
}

func entryDedupSignature(e Entry) string {
	if e.Malformed {
		return ""
	}
	router := strings.ToLower(strings.TrimSpace(e.Router))
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = strings.TrimSpace(e.MaskedMessage)
	}
	if router == "" || (msg == "" && len(e.Topics) == 0) {
		return ""
	}
	topics := make([]string, 0, len(e.Topics))
	for _, t := range e.Topics {
		t = strings.ToLower(strings.TrimSpace(t))
		if t != "" {
			topics = append(topics, t)
		}
	}
	slices.Sort(topics)
	topics = slices.Compact(topics)
	return router + "\x00" + strings.Join(topics, ",") + "\x00" + msg
}

func timestampsWithin(a, b time.Time, window time.Duration) bool {
	if a.IsZero() || b.IsZero() {
		return false
	}
	diff := a.Sub(b)
	if diff < 0 {
		diff = -diff
	}
	return diff <= window
}
