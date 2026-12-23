package roscope

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Classifier holds the state of a single replay or live tail.
type Classifier struct {
	cfg      *Config
	filter   Filter
	pending  map[pairKey][]pendingItem
	trackers map[string]*tracker
}
type pairKey struct {
	rule *pairSpec
	key  string
}
type pendingItem struct {
	entry *Entry
	left  bool
}
type tracker struct {
	last  *time.Time
	stats PrinterStats
}

func (c *Config) NewClassifier(f Filter) *Classifier {
	clf := &Classifier{cfg: c, filter: f}
	clf.reset()
	return clf
}
func (c *Classifier) reset() {
	c.pending = make(map[pairKey][]pendingItem)
	c.trackers = make(map[string]*tracker)
	for _, t := range c.cfg.spec.Trackers {
		c.trackers[t.Name] = &tracker{}
	}
}

func (c *Classifier) ClassifyBatch(entries []Entry) {
	c.reset()
	for i := range entries {
		e := &entries[i]
		if !e.Timestamp.IsZero() {
			c.flush(e.Timestamp, nil)
		}
		c.process(e, nil)
	}
	c.flush(time.Time{}, nil)
}

func (c *Classifier) flush(now time.Time, emit func(Entry) bool) bool {
	for key, list := range c.pending {
		keep := list[:0]
		for _, item := range list {
			if !now.IsZero() && now.Sub(item.entry.Timestamp) <= key.rule.Window {
				keep = append(keep, item)
				continue
			}
			d := &key.rule.UnmatchedRight
			if item.left {
				d = &key.rule.UnmatchedLeft
			}
			c.apply(item.entry, d, key.rule.Window)
			if emit != nil && !emit(*item.entry) {
				return false
			}
		}
		if len(keep) == 0 {
			delete(c.pending, key)
		} else {
			c.pending[key] = keep
		}
	}
	return true
}

// process uses the same one-to-one matching and ambiguity handling for batch and watch.
func (c *Classifier) process(e *Entry, emit func(Entry) bool) bool {
	if e.parsedLevel != "" {
		e.Level = e.parsedLevel
	}
	e.PairedWithID, e.GroupKey, e.AmbiguousPair = "", "", false
	for i := range c.cfg.spec.Pairs {
		q := &c.cfg.spec.Pairs[i]
		if !c.cfg.matches(&q.When, e, c.filter) {
			continue
		}
		left, right := c.cfg.matches(&q.Left, e, c.filter), c.cfg.matches(&q.Right, e, c.filter)
		if !left && !right {
			continue
		}
		if left && right {
			e.AmbiguousPair = true
			c.apply(e, &q.Ambiguous, q.Window)
			return emit == nil || emit(*e)
		}
		key := pairKey{q, e.key(q.By)}
		var matches []pendingItem
		list := c.pending[key]
		keep := list[:0]
		for _, v := range list {
			if v.left != left && absDuration(e.Timestamp.Sub(v.entry.Timestamp)) <= q.Window {
				matches = append(matches, v)
			} else {
				keep = append(keep, v)
			}
		}
		if len(matches) == 0 {
			c.pending[key] = append(keep, pendingItem{e, left})
			return true
		}
		if len(keep) == 0 {
			delete(c.pending, key)
		} else {
			c.pending[key] = keep
		}
		d := &q.Paired
		if len(matches) > 1 {
			e.AmbiguousPair = true
			d = &q.Ambiguous
		} else {
			e.PairedWithID = matches[0].entry.ID
			matches[0].entry.PairedWithID = e.ID
		}
		for _, v := range matches {
			v.entry.AmbiguousPair = e.AmbiguousPair
			c.apply(v.entry, d, q.Window)
			if emit != nil && !emit(*v.entry) {
				return false
			}
		}
		c.apply(e, d, q.Window)
		return emit == nil || emit(*e)
	}
	for i := range c.cfg.spec.Rules {
		r := &c.cfg.spec.Rules[i]
		if c.cfg.matches(&r.When, e, c.filter) {
			c.apply(e, &r.Decision, 0)
			break
		}
	}
	return emit == nil || emit(*e)
}

func (e *Entry) key(by []string) string {
	values := make([]string, len(by))
	for i, k := range by {
		v := strings.ReplaceAll(e.field(k), "%", "%25")
		values[i] = strings.ReplaceAll(v, "|", "%7C")
	}
	return strings.Join(values, "|")
}

var placeholder = regexp.MustCompile(`\$\{([a-zA-Z0-9_]+)\}`)

func (e *Entry) expand(template string, count int, window time.Duration) string {
	s := placeholder.ReplaceAllStringFunc(template, func(token string) string {
		name := token[2 : len(token)-1]
		switch name {
		case "window":
			return window.String()
		case "count":
			return fmt.Sprint(count)
		case "repeats":
			if count > 1 {
				return fmt.Sprintf(" ×%d", count)
			}
			return ""
		}
		return e.field(name)
	})
	return e.Display(s, false)
}

func (c *Classifier) apply(e *Entry, d *decision, window time.Duration) {
	e.decision = d
	e.RuleID, e.Disposition = d.ID, d.Disposition
	if d.Level != "" {
		e.Level = d.Level
	}
	if g := d.Group; g != nil {
		window = g.Window
		bucket := e.Timestamp.UTC().Truncate(window)
		stamp := bucket.Format(time.RFC3339Nano)
		if window == time.Hour {
			stamp = bucket.Format("2006-01-02T15")
		}
		prefix := g.Prefix
		if prefix == "" {
			prefix = d.ID
		}
		e.GroupKey = e.Display(prefix+"|"+e.key(g.By)+"|"+stamp, false)
	}
	e.RuleReason = e.expand(d.Reason, 1, window)
	if t := c.trackers[d.Start]; t != nil {
		t.stats.DisconnectCount++
		ts := e.Timestamp
		t.last = &ts
	}
	if t := c.trackers[d.End]; t != nil {
		t.stats.ReconnectCount++
		if t.last != nil && !e.Timestamp.Before(*t.last) {
			elapsed := e.Timestamp.Sub(*t.last)
			t.stats.TotalOffline += elapsed
			t.stats.MaxOffline = max(t.stats.MaxOffline, elapsed)
			t.last = nil
		}
	}
}

func (c *Classifier) results() (map[string]TrackerStats, *TrackerStats, *PrinterStats) {
	var legacy *TrackerStats
	var old *PrinterStats
	all := map[string]TrackerStats{}
	for _, t := range c.cfg.spec.Trackers {
		st := c.trackers[t.Name].stats
		if st.ReconnectCount > 0 {
			st.AverageOffline = st.TotalOffline / time.Duration(st.ReconnectCount)
		}
		row := TrackerStats{Label: t.Label, ReplayLabel: t.ReplayLabel, PrinterStats: st}
		if row.ReplayLabel == "" {
			row.ReplayLabel = t.Label
		}
		if t.Legacy {
			legacy = &row
			old = &st
		} else {
			all[t.Name] = row
		}
	}
	return all, legacy, old
}
