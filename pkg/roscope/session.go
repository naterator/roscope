package roscope

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Session is the concurrent-safe public API facade shared by CLI, TUI, and Go callers.
// The caller that calls Open owns Close.
type Session struct {
	opts Options

	mu           sync.RWMutex
	closed       bool
	lastEntries  []Entry
	lastRows     map[string]DisplayRow
	activeMS     *MultiSource
	lastHealth   []InputHealth
	metricsStore *MetricsStore
}

// Open validates options and constructs a Session backed by opts.LogDir and/or modular inputs.
func Open(ctx context.Context, opts Options) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.Config == nil || (opts.Config.files == nil && len(opts.Config.inputs) == 0) {
		return nil, fmt.Errorf("%w: a validated config is required", ErrInvalidOption)
	}
	if strings.TrimSpace(opts.LogDir) == "" {
		opts.LogDir = opts.Config.spec.LogDir
	}
	if opts.MaxBuffer <= 0 {
		opts.MaxBuffer = 50000
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 250 * time.Millisecond
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Now().UTC() }
	}
	return &Session{
		opts:     opts,
		lastRows: make(map[string]DisplayRow),
	}, nil
}

func (s *Session) inputOpts() SessionInputOptions {
	return SessionInputOptions{
		LogDir:            s.opts.LogDir,
		PollInterval:      s.opts.PollInterval,
		Now:               s.opts.Now,
		ResolveCredential: s.opts.ResolveCredential,
		DialTLS:           s.opts.DialTLS,
		HTTPClient:        s.opts.HTTPClient,
	}
}

func (s *Session) useModular(f Filter) bool {
	return s.Config().HasModularInputs() || norm(f.Source) != "" || norm(f.Input) != ""
}

// InputHealth returns per-input health snapshots from the active Watch or most recent Snapshot.
func (s *Session) InputHealth() []InputHealth {
	s.mu.RLock()
	ms := s.activeMS
	last := s.lastHealth
	s.mu.RUnlock()
	if ms != nil {
		return ms.Health()
	}
	if len(last) > 0 {
		return append([]InputHealth(nil), last...)
	}
	inputs := s.Config().EffectiveInputs()
	out := make([]InputHealth, 0, len(inputs))
	for _, in := range inputs {
		state := "idle"
		if in.effectiveType() == InputFile {
			state = "ready"
		}
		out = append(out, InputHealth{
			Name:   in.Name,
			Type:   in.effectiveType(),
			Router: in.Router,
			Site:   in.Site,
			Stream: in.Stream,
			State:  state,
		})
	}
	return out
}

// LoadRawEntries loads raw entries across all configured sources (file and/or live RouterOS).
func (s *Session) LoadRawEntries(ctx context.Context, f Filter) ([]Entry, []string, []SourceDiagnostic, error) {
	if s.useModular(f) {
		ms, err := NewMultiSource(s.Config(), f, s.inputOpts())
		if err != nil {
			return nil, nil, nil, err
		}
		entries, scanned, diags, err := ms.Snapshot(ctx, s.opts.MaxBuffer, f)
		s.mu.Lock()
		s.lastHealth = ms.Health()
		s.mu.Unlock()
		return entries, scanned, diags, err
	}
	files, diags, err := s.Config().DiscoverFiles(s.opts.LogDir, f)
	if err != nil {
		return nil, nil, nil, err
	}
	entries, readDiags, err := s.Config().ReadWindow(ctx, files, s.opts.MaxBuffer, f)
	if err != nil {
		return nil, nil, nil, err
	}
	diags = append(diags, readDiags...)
	scanned := make([]string, 0, len(files))
	for _, df := range files {
		scanned = append(scanned, filepath.Base(df.Path))
	}
	return entries, scanned, diags, nil
}

// Close marks the session closed and releases cached snapshot memory.
func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.lastEntries = nil
	s.lastRows = nil
	return nil
}

func (s *Session) Config() *Config { return s.opts.Config }

// LogDir returns the configured log directory path.
func (s *Session) LogDir() string {
	return s.opts.LogDir
}

// History reads, parses, classifies, and filters current and rotated logs.
func (s *Session) History(ctx context.Context, f Filter) (QueryResult, error) {
	if err := ctx.Err(); err != nil {
		return QueryResult{}, err
	}
	if err := s.Config().Validate(f); err != nil {
		return QueryResult{}, err
	}
	entries, _, diags, err := s.LoadRawEntries(ctx, f)
	if err != nil {
		return QueryResult{}, err
	}

	clf := s.Config().NewClassifier(f)
	clf.ClassifyBatch(entries)

	rows, total, hidden, groupedRaw, groupedDisplay, ruleCounts := s.Config().BuildDisplayRows(entries, f)

	s.mu.Lock()
	if !s.closed {
		s.lastEntries = entries
		s.lastRows = make(map[string]DisplayRow, len(rows))
		for _, r := range rows {
			s.lastRows[r.ID] = r
		}
	}
	s.mu.Unlock()

	trackers, legacy, printer := clf.results()
	return QueryResult{
		Rows:               rows,
		TotalParsed:        total,
		VisibleCount:       len(rows),
		HiddenCount:        hidden,
		GroupedCount:       groupedDisplay,
		CollapsedCount:     groupedRaw - groupedDisplay,
		RuleCounts:         ruleCounts,
		Diagnostics:        diags,
		Trackers:           trackers,
		LegacyTracker:      legacy,
		PrinterDisconnects: printer,
	}, nil
}

// Get returns a DisplayRow by its snapshot ID from the last History call.
func (s *Session) Get(ctx context.Context, id string) (DisplayRow, error) {
	if err := ctx.Err(); err != nil {
		return DisplayRow{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return DisplayRow{}, &Error{Op: "get", Code: "session_closed", Message: "session is closed"}
	}
	row, ok := s.lastRows[id]
	if !ok {
		return DisplayRow{}, &Error{Op: "get", Code: "not_found", Message: fmt.Sprintf("row %q not found in current snapshot", id), Cause: ErrNotFound}
	}
	return row, nil
}

// Context returns the nearby raw entries from the same router around rowID.
func (s *Session) Context(ctx context.Context, rowID string, before, after int) (ContextWindow, error) {
	if err := ctx.Err(); err != nil {
		return ContextWindow{}, err
	}
	if before < 0 {
		before = 0
	}
	if after < 0 {
		after = 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return ContextWindow{}, &Error{Op: "context", Code: "session_closed", Message: "session is closed"}
	}
	target, ok := s.lastRows[rowID]
	if !ok {
		return ContextWindow{}, &Error{Op: "context", Code: "not_found", Message: fmt.Sprintf("row %q not found in current snapshot", rowID), Cause: ErrNotFound}
	}

	targetIdx := -1
	for i := range s.lastEntries {
		if s.lastEntries[i].ID == target.Entry.ID {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return ContextWindow{Target: target}, nil
	}

	var prev []Entry
	for i := targetIdx - 1; i >= 0 && len(prev) < before; i-- {
		if s.lastEntries[i].Router == target.Entry.Router {
			prev = append(prev, s.lastEntries[i])
		}
	}
	// Reverse prev to chronological order.
	for i, j := 0, len(prev)-1; i < j; i, j = i+1, j-1 {
		prev[i], prev[j] = prev[j], prev[i]
	}

	var next []Entry
	for i := targetIdx + 1; i < len(s.lastEntries) && len(next) < after; i++ {
		if s.lastEntries[i].Router == target.Entry.Router {
			next = append(next, s.lastEntries[i])
		}
	}
	return ContextWindow{Target: target, Before: prev, After: next}, nil
}

// Stats computes grouped counts by requested dimensions (router, site, rule, disposition, topic, level)
// and ranks the top remaining visible patterns.
func (s *Session) Stats(ctx context.Context, f Filter, groupBy []string) (StatsResult, error) {
	if err := ctx.Err(); err != nil {
		return StatsResult{}, err
	}
	if err := s.Config().Validate(f); err != nil {
		return StatsResult{}, err
	}
	if len(groupBy) == 0 {
		groupBy = []string{"router", "rule"}
	}
	normGroup := make([]string, 0, len(groupBy))
	for _, g := range groupBy {
		g = strings.ToLower(strings.TrimSpace(g))
		switch g {
		case "router", "site", "rule", "disposition", "topic", "level":
			normGroup = append(normGroup, g)
		default:
			return StatsResult{}, &Error{Op: "stats", Code: "invalid_group", Message: fmt.Sprintf("unknown group dimension %q (expected router, site, rule, disposition, topic, level)", g), Cause: ErrInvalidOption}
		}
	}

	entries, _, diags, err := s.LoadRawEntries(ctx, f)
	if err != nil {
		return StatsResult{}, err
	}

	clf := s.Config().NewClassifier(f)
	clf.ClassifyBatch(entries)

	rows, total, hidden, groupedRaw, groupedDisplay, _ := s.Config().BuildDisplayRows(entries, f)

	type aggKey struct {
		router      string
		site        Site
		ruleID      string
		disposition Disposition
		topic       string
		level       Level
	}
	counts := make(map[aggKey]int)
	for _, e := range entries {
		if !s.Config().matchesPreFilter(e, f) || !s.Config().matchesSearchAndPostFilter(e, f) {
			continue
		}
		var k aggKey
		for _, dim := range normGroup {
			switch dim {
			case "router":
				k.router = e.Router
			case "site":
				k.site = e.Site
			case "rule":
				k.ruleID = e.RuleID
			case "disposition":
				k.disposition = e.Disposition
			case "topic":
				k.topic = e.PrimaryTopic
			case "level":
				k.level = e.Level
			}
		}
		counts[k]++
	}

	statsRows := make([]StatsRow, 0, len(counts))
	for k, n := range counts {
		statsRows = append(statsRows, StatsRow{
			Router:      k.router,
			Site:        k.site,
			RuleID:      k.ruleID,
			Disposition: k.disposition,
			Topic:       k.topic,
			Level:       k.level,
			Count:       n,
		})
	}
	sort.Slice(statsRows, func(i, j int) bool {
		if statsRows[i].Count != statsRows[j].Count {
			return statsRows[i].Count > statsRows[j].Count
		}
		if statsRows[i].Router != statsRows[j].Router {
			return statsRows[i].Router < statsRows[j].Router
		}
		return statsRows[i].RuleID < statsRows[j].RuleID
	})

	reduction := 0.0
	if total > 0 {
		reduction = 100.0 * float64(total-len(rows)) / float64(total)
	}

	trackers, legacy, printer := clf.results()
	return StatsResult{
		GroupBy:            normGroup,
		TotalParsed:        total,
		VisibleRows:        len(rows),
		HiddenRows:         hidden,
		GroupedRawRows:     groupedRaw,
		GroupedDisplayRows: groupedDisplay,
		ReductionPercent:   reduction,
		Rows:               statsRows,
		TopRemaining:       s.Config().RankRemainingPatterns(rows, 15),
		Trackers:           trackers,
		LegacyTracker:      legacy,
		PrinterDisconnects: printer,
		Diagnostics:        diags,
	}, nil
}

// ReplayReport generates a dry replay evaluation report across all discovered logs.
func (s *Session) ReplayReport(ctx context.Context, f Filter) (ReplayReport, error) {
	if err := ctx.Err(); err != nil {
		return ReplayReport{}, err
	}
	if err := s.Config().Validate(f); err != nil {
		return ReplayReport{}, err
	}
	allFilter := f
	allFilter.Stream = "all"

	entries, scannedFiles, diags, err := s.LoadRawEntries(ctx, allFilter)
	if err != nil {
		return ReplayReport{}, err
	}

	clf := s.Config().NewClassifier(f)
	clf.ClassifyBatch(entries)

	generalRows, generalTotal, hiddenCount, groupedRaw, groupedDisplay, ruleCounts := s.Config().BuildDisplayRows(entries, f)

	trackers, legacy, printer := clf.results()
	report := ReplayReport{
		FlaggedLabel:       s.Config().spec.FlaggedLabel,
		CriticalLabel:      s.Config().spec.CriticalLabel,
		LogDir:             s.opts.LogDir,
		GeneratedAt:        s.opts.Now(),
		TotalLines:         len(entries),
		VisibleRows:        len(generalRows),
		HiddenLines:        hiddenCount,
		GroupedLines:       groupedRaw,
		GroupedDisplayRows: groupedDisplay,
		BySite:             make(map[string]int),
		ByRule:             ruleCounts,
		Trackers:           trackers,
		LegacyTracker:      legacy,
		PrinterDisconnects: printer,
		TopRemaining:       s.Config().RankRemainingPatterns(generalRows, 15),
		Diagnostics:        diags,
	}
	report.FilesScanned = append(report.FilesScanned, scannedFiles...)

	type siteRuleKey struct {
		site   Site
		ruleID string
		disp   Disposition
	}
	srCounts := make(map[siteRuleKey]int)
	counts := map[Stream]int{}
	for _, e := range entries {
		counts[e.Stream]++
		if e.Disposition == DispositionFlag {
			report.FlaggedCount++
		}
		if m := s.Config().spec.Critical; m != nil && s.Config().matches(m, &e, f) {
			report.CriticalCount++
		}
		if s.Config().matchesPreFilter(e, f) {
			report.BySite[string(e.Site)]++
			srCounts[siteRuleKey{site: e.Site, ruleID: e.RuleID, disp: e.Disposition}]++
		}
	}
	for _, st := range s.Config().spec.Streams {
		n := counts[st.Name]
		report.StreamSummary = append(report.StreamSummary, fmt.Sprintf("%s=%d", st.Name, n))
		switch st.ReportField {
		case "general_lines":
			report.GeneralLines = &n
		case "roaming_lines":
			report.RoamingLines = &n
		case "debug_lines":
			report.DebugLines = &n
		default:
			if report.StreamLines == nil {
				report.StreamLines = map[string]int{}
			}
			report.StreamLines[string(st.Name)] = n
		}
	}
	if generalTotal > 0 {
		report.ReductionPercent = 100.0 * float64(generalTotal-len(generalRows)) / float64(generalTotal)
	}
	for k, n := range srCounts {
		report.ByRuleAndSite = append(report.ByRuleAndSite, StatsRow{
			Site:        k.site,
			RuleID:      k.ruleID,
			Disposition: k.disp,
			Count:       n,
		})
	}
	sort.Slice(report.ByRuleAndSite, func(i, j int) bool {
		if report.ByRuleAndSite[i].Count != report.ByRuleAndSite[j].Count {
			return report.ByRuleAndSite[i].Count > report.ByRuleAndSite[j].Count
		}
		return report.ByRuleAndSite[i].RuleID < report.ByRuleAndSite[j].RuleID
	})
	return report, nil
}

// Watch streams live log updates across active router log files, handling rotation,
// truncation, pair buffering, and in-place grouping until ctx is canceled.
func (s *Session) Watch(ctx context.Context, f Filter, startAtEnd bool) (<-chan WatchEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.Config().Validate(f); err != nil {
		return nil, err
	}

	f.Toggles = maps.Clone(f.Toggles)
	if s.useModular(f) {
		return s.watchModular(ctx, f, startAtEnd)
	}
	targets := s.watchTargets(f)
	out := make(chan WatchEvent, 256)

	go func() {
		defer close(out)
		followers := make([]*fileFollower, 0, len(targets))
		for _, path := range targets {
			ff, diag := s.Config().newFileFollower(path, startAtEnd)
			followers = append(followers, ff)
			if diag != nil {
				select {
				case out <- WatchEvent{Diagnostic: diag}:
				case <-ctx.Done():
					for _, fl := range followers {
						fl.Close()
					}
					return
				}
			}
		}
		defer func() {
			for _, fl := range followers {
				fl.Close()
			}
		}()

		clf := s.Config().NewClassifier(f)

		groups := make(map[string]*DisplayRow)
		var groupOrder []string
		seq := 0

		emitEntry := func(e Entry) bool {
			if !s.Config().matchesPreFilter(e, f) {
				return true
			}
			if hidden(e, f) {
				select {
				case out <- WatchEvent{Hidden: true, RuleID: e.RuleID, Entry: &e}:
					return true
				case <-ctx.Done():
					return false
				}
			}
			if !s.Config().matchesSearchAndPostFilter(e, f) {
				return true
			}
			if !f.IncludeAll && e.Disposition == DispositionGroup && e.GroupKey != "" {
				if existing, ok := groups[e.GroupKey]; ok {
					existing.Count++
					if e.Timestamp.After(existing.LastSeen) {
						existing.LastSeen = e.Timestamp
					}
					if len(existing.MemberIDs) < 20 {
						existing.MemberIDs = append(existing.MemberIDs, e.ID)
					}
					if len(existing.SampleLines) < 20 {
						existing.SampleLines = append(existing.SampleLines, e)
					}
					existing.Summary = formatRowSummary(existing.Entry, existing.Count, f.ShowRawKeys)
					cp := *existing
					select {
					case out <- WatchEvent{Row: &cp, Updated: true, RuleID: e.RuleID, Entry: &e}:
						return true
					case <-ctx.Done():
						return false
					}
				}
				row := &DisplayRow{
					ID:          e.ID,
					Entry:       e,
					Count:       1,
					FirstSeen:   e.Timestamp,
					LastSeen:    e.Timestamp,
					Summary:     formatRowSummary(e, 1, f.ShowRawKeys),
					GroupKey:    e.GroupKey,
					MemberIDs:   []string{e.ID},
					SampleLines: []Entry{e},
				}
				if len(groupOrder) >= min(1024, s.opts.MaxBuffer) {
					delete(groups, groupOrder[0])
					groupOrder = groupOrder[1:]
				}
				groupOrder = append(groupOrder, e.GroupKey)
				groups[e.GroupKey] = row
				cp := *row
				select {
				case out <- WatchEvent{Row: &cp, RuleID: e.RuleID, Entry: &e}:
					return true
				case <-ctx.Done():
					return false
				}
			}
			row := &DisplayRow{
				ID:        e.ID,
				Entry:     e,
				Count:     1,
				FirstSeen: e.Timestamp,
				LastSeen:  e.Timestamp,
				Summary:   formatRowSummary(e, 1, f.ShowRawKeys),
				MemberIDs: []string{e.ID},
			}
			select {
			case out <- WatchEvent{Row: row, RuleID: e.RuleID, Entry: &e}:
				return true
			case <-ctx.Done():
				return false
			}
		}

		ticker := time.NewTicker(s.opts.PollInterval)
		defer ticker.Stop()

		pollOnce := func() bool {
			var batch []Entry
			for _, ff := range followers {
				entries, diags := ff.Poll()
				for _, d := range diags {
					dc := d
					select {
					case out <- WatchEvent{Diagnostic: &dc}:
					case <-ctx.Done():
						return false
					}
				}
				batch = append(batch, entries...)
			}
			if len(batch) > 1 {
				sortEntriesChronological(batch)
			}
			for _, e := range batch {
				seq++
				e.ID = fmt.Sprintf("w-%06d", seq)
				if !clf.process(&e, emitEntry) {
					return false
				}
			}
			return clf.flush(s.opts.Now(), emitEntry)
		}

		if !pollOnce() {
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !pollOnce() {
					return
				}
			}
		}
	}()

	return out, nil
}

func (s *Session) watchTargets(f Filter) []string {
	var targets []string
	for _, file := range s.Config().spec.Files {
		path := filepath.Join(s.opts.LogDir, file.Name)
		if file.Optional {
			if _, err := os.Stat(path); os.IsNotExist(err) {
				continue
			}
		}
		if s.Config().fileMatchesFilter(DiscoveredFile{Path: path, Stream: file.Stream, Site: file.Site}, f) {
			targets = append(targets, path)
		}
	}
	return targets
}

func (s *Session) watchModular(ctx context.Context, f Filter, startAtEnd bool) (<-chan WatchEvent, error) {
	ms, err := NewMultiSource(s.Config(), f, s.inputOpts())
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.activeMS = ms
	s.mu.Unlock()

	out := make(chan WatchEvent, 256)
	rawCh := make(chan InputEvent, 256)

	go func() {
		ms.Watch(ctx, startAtEnd, rawCh)
		close(rawCh)
	}()

	go func() {
		defer func() {
			s.mu.Lock()
			if s.activeMS == ms {
				s.lastHealth = ms.Health()
				s.activeMS = nil
			}
			s.mu.Unlock()
			close(out)
		}()

		clf := s.Config().NewClassifier(f)
		var dedup *CrossSourceDeduplicator
		if len(ms.inputs) > 1 {
			dedup = NewCrossSourceDeduplicator(DefaultCrossSourceDedupWindow)
			s.mu.RLock()
			if len(s.lastEntries) > 0 {
				dedup.Seed(s.lastEntries)
			}
			s.mu.RUnlock()
		}
		groups := make(map[string]*DisplayRow)
		var groupOrder []string
		seq := 0

		emitEntry := func(e Entry) bool {
			if !s.Config().matchesPreFilter(e, f) {
				return true
			}
			if hidden(e, f) {
				select {
				case out <- WatchEvent{Hidden: true, RuleID: e.RuleID, Entry: &e}:
					return true
				case <-ctx.Done():
					return false
				}
			}
			if !s.Config().matchesSearchAndPostFilter(e, f) {
				return true
			}
			if !f.IncludeAll && e.Disposition == DispositionGroup && e.GroupKey != "" {
				if existing, ok := groups[e.GroupKey]; ok {
					existing.Count++
					if e.Timestamp.After(existing.LastSeen) {
						existing.LastSeen = e.Timestamp
					}
					if len(existing.MemberIDs) < 20 {
						existing.MemberIDs = append(existing.MemberIDs, e.ID)
					}
					if len(existing.SampleLines) < 20 {
						existing.SampleLines = append(existing.SampleLines, e)
					}
					existing.Summary = formatRowSummary(existing.Entry, existing.Count, f.ShowRawKeys)
					cp := *existing
					select {
					case out <- WatchEvent{Row: &cp, Updated: true, RuleID: e.RuleID, Entry: &e}:
						return true
					case <-ctx.Done():
						return false
					}
				}
				row := &DisplayRow{
					ID:          e.ID,
					Entry:       e,
					Count:       1,
					FirstSeen:   e.Timestamp,
					LastSeen:    e.Timestamp,
					Summary:     formatRowSummary(e, 1, f.ShowRawKeys),
					GroupKey:    e.GroupKey,
					MemberIDs:   []string{e.ID},
					SampleLines: []Entry{e},
				}
				if len(groupOrder) >= min(1024, s.opts.MaxBuffer) {
					delete(groups, groupOrder[0])
					groupOrder = groupOrder[1:]
				}
				groupOrder = append(groupOrder, e.GroupKey)
				groups[e.GroupKey] = row
				cp := *row
				select {
				case out <- WatchEvent{Row: &cp, RuleID: e.RuleID, Entry: &e}:
					return true
				case <-ctx.Done():
					return false
				}
			}
			row := &DisplayRow{
				ID:        e.ID,
				Entry:     e,
				Count:     1,
				FirstSeen: e.Timestamp,
				LastSeen:  e.Timestamp,
				Summary:   formatRowSummary(e, 1, f.ShowRawKeys),
				MemberIDs: []string{e.ID},
			}
			select {
			case out <- WatchEvent{Row: row, RuleID: e.RuleID, Entry: &e}:
				return true
			case <-ctx.Done():
				return false
			}
		}

		flushTicker := time.NewTicker(s.opts.PollInterval)
		defer flushTicker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-rawCh:
				if !ok {
					_ = clf.flush(s.opts.Now(), emitEntry)
					return
				}
				if ev.Diagnostic != nil {
					dc := *ev.Diagnostic
					select {
					case out <- WatchEvent{Diagnostic: &dc}:
					case <-ctx.Done():
						return
					}
				}
				if ev.Entry != nil {
					e := *ev.Entry
					if dedup != nil && !dedup.Allow(e) {
						continue
					}
					seq++
					e.ID = fmt.Sprintf("w-%06d", seq)
					if !clf.process(&e, emitEntry) {
						return
					}
				}
			case <-flushTicker.C:
				if !clf.flush(s.opts.Now(), emitEntry) {
					return
				}
			}
		}
	}()

	return out, nil
}
