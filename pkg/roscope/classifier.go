package roscope

import (
	"slices"
	"sort"
	"strings"
	"time"
)

func hidden(e Entry, f Filter) bool {
	return !f.IncludeAll && e.Disposition == DispositionHide && !(e.decision != nil && e.decision.Reveal && norm(f.Stream) == string(e.Stream))
}

// BuildDisplayRows applies the Filter and collapses grouped rows into DisplayRows,
// returning display rows plus accurate counters.
func (c *Config) BuildDisplayRows(entries []Entry, f Filter) ([]DisplayRow, int, int, int, int, map[string]int) {
	ruleCounts := make(map[string]int)
	var rows []DisplayRow
	groupIndex := make(map[string]int)

	totalMatchedStream := 0
	hiddenCount := 0
	groupedRaw := 0
	groupedDisplay := 0

	for _, e := range entries {
		if !c.matchesPreFilter(e, f) {
			continue
		}
		totalMatchedStream++
		ruleCounts[e.RuleID]++

		if hidden(e, f) {
			hiddenCount++
			continue
		}

		if !c.matchesSearchAndPostFilter(e, f) {
			continue
		}

		if !f.IncludeAll && e.Disposition == DispositionGroup && e.GroupKey != "" {
			groupedRaw++
			if idx, exists := groupIndex[e.GroupKey]; exists {
				row := &rows[idx]
				row.Count++
				if e.Timestamp.After(row.LastSeen) {
					row.LastSeen = e.Timestamp
				}
				if e.Timestamp.Before(row.FirstSeen) {
					row.FirstSeen = e.Timestamp
				}
				row.MemberIDs = append(row.MemberIDs, e.ID)
				if len(row.SampleLines) < 20 {
					row.SampleLines = append(row.SampleLines, e)
				}
				row.Summary = formatRowSummary(row.Entry, row.Count, f.ShowRawKeys)
				continue
			}
			groupedDisplay++
			groupIndex[e.GroupKey] = len(rows)
			rows = append(rows, DisplayRow{
				ID:          e.ID,
				Entry:       e,
				Count:       1,
				FirstSeen:   e.Timestamp,
				LastSeen:    e.Timestamp,
				Summary:     formatRowSummary(e, 1, f.ShowRawKeys),
				GroupKey:    e.GroupKey,
				MemberIDs:   []string{e.ID},
				SampleLines: []Entry{e},
			})
			continue
		}

		rows = append(rows, DisplayRow{
			ID:        e.ID,
			Entry:     e,
			Count:     1,
			FirstSeen: e.Timestamp,
			LastSeen:  e.Timestamp,
			Summary:   formatRowSummary(e, 1, f.ShowRawKeys),
			MemberIDs: []string{e.ID},
		})
	}

	return rows, totalMatchedStream, hiddenCount, groupedRaw, groupedDisplay, ruleCounts
}

func formatRowSummary(e Entry, count int, showRawKeys bool) string {
	if e.decision != nil && e.decision.Group != nil && e.decision.Group.Summary != "" {
		g := e.decision.Group
		return e.expand(g.Summary, count, g.Window)
	}
	if showRawKeys {
		return e.Display(e.Message, true)
	}
	return e.MaskedMessage
}

func inWindow(e Entry, f Filter) bool {
	if f.Since != nil && !e.Timestamp.IsZero() && e.Timestamp.Before(*f.Since) {
		return false
	}
	if f.Until != nil && !e.Timestamp.IsZero() && e.Timestamp.After(*f.Until) {
		return false
	}
	return true
}

func (c *Config) matchesPreFilter(e Entry, f Filter) bool {
	if !inWindow(e, f) {
		return false
	}
	site := strings.ToLower(strings.TrimSpace(f.Site))
	if site != "" && site != "all" && string(e.Site) != site {
		return false
	}
	router := c.NormalizeRouter(f.Router)
	if router != "" && router != "all" && e.Router != router {
		return false
	}
	if src := norm(f.Source); src != "" && src != "all" {
		kind := e.SourceKind
		if kind == "" {
			kind = InputFile
		}
		if src == "file" && kind != InputFile {
			return false
		}
		if src == "api" && kind != InputRouterOSAPI && kind != InputRouterOSREST {
			return false
		}
	}
	if inp := norm(f.Input); inp != "" && inp != "all" && e.InputName != "" && e.InputName != inp {
		return false
	}
	if !c.includesStream(e.Stream, f) {
		return false
	}
	if c.defaultView(f) && c.streams[e.Stream].MergeVisible && e.Disposition == DispositionHide && !f.IncludeAll {
		return false
	}
	return true
}

func (c *Config) defaultView(f Filter) bool {
	return norm(f.Stream) == "" || norm(f.Stream) == string(c.spec.DefaultStream)
}
func (c *Config) includesStream(stream Stream, f Filter) bool {
	if !c.defaultView(f) {
		return norm(f.Stream) == "all" || norm(f.Stream) == string(stream)
	}
	s := c.streams[stream]
	return stream == c.spec.DefaultStream || s.MergeVisible || s.IncludeIf != "" && c.Enabled(f, s.IncludeIf)
}

func (c *Config) matchesSearchAndPostFilter(e Entry, f Filter) bool {
	if topic := strings.ToLower(strings.TrimSpace(f.Topic)); topic != "" {
		matched := false
		for _, t := range e.Topics {
			if t == topic || strings.Contains(t, topic) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if sev := strings.ToLower(strings.TrimSpace(f.Severity)); sev != "" && sev != "all" {
		if !slices.Contains(c.severity[sev], e.Level) {
			return false
		}
	}
	if peer := strings.ToLower(strings.TrimSpace(f.Peer)); peer != "" {
		if !strings.EqualFold(e.WGPeer, peer) && !strings.Contains(strings.ToLower(e.Message), peer) {
			return false
		}
	}
	if search := strings.ToLower(strings.TrimSpace(f.Search)); search != "" {
		haystack := strings.ToLower(e.Router + " " + strings.Join(e.Topics, ",") + " " + e.MaskedMessage + " " + e.RuleID + " " + e.Account + " " + e.MAC + " " + e.Interface + " " + e.WGPeer)
		if !strings.Contains(haystack, search) {
			return false
		}
	}
	return true
}

// RankRemainingPatterns aggregates repeated visible patterns to surface the next noise candidates.
func (c *Config) RankRemainingPatterns(rows []DisplayRow, limit int) []PatternCount {
	type key struct {
		router  string
		topic   string
		pattern string
	}
	counts := make(map[key]int)
	for _, r := range rows {
		norm := r.Entry.MaskedMessage
		for _, n := range c.spec.Normalize {
			norm = n.re.ReplaceAllString(norm, n.Replacement)
		}
		if len(norm) > 100 {
			norm = norm[:100] + "…"
		}
		k := key{router: r.Entry.Router, topic: r.Entry.PrimaryTopic, pattern: norm}
		counts[k] += r.Count
	}
	out := make([]PatternCount, 0, len(counts))
	for k, n := range counts {
		out = append(out, PatternCount{Router: k.router, Topic: k.topic, Pattern: k.pattern, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		if out[i].Router != out[j].Router {
			return out[i].Router < out[j].Router
		}
		return out[i].Pattern < out[j].Pattern
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
