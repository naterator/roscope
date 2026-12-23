//go:build !plan9

package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/naterator/roscope/pkg/roscope"
)

// View renders the full alternate-screen Bubble Tea v2 frame, measuring display cells
// and padding every row to exact width × height so no stale glyphs remain.
func (m *Model) View() tea.View {
	content := m.RenderPlainOrStyled()
	v := tea.NewView(content)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

// RenderPlainOrStyled returns the exact rendered frame string (used by View and golden frame tests).
func (m *Model) RenderPlainOrStyled() string {
	m.normalizeSettingsTab()
	w := m.width
	h := m.height
	if w < 20 {
		w = 20
	}
	if h < 6 {
		h = 6
	}

	innerW := viewContentWidth(w)
	header := m.renderTabbedHeader(innerW)
	footer := m.renderTabbedFooter(innerW)
	bodyH := max(1, h-len(header)-len(footer))

	var body []string
	switch {
	case m.mode == modeHelp:
		body = m.renderHelpBody(innerW, bodyH)
	case m.mode == modeDetails:
		body = m.renderDetailsBody(innerW, bodyH)
	case m.mode == modeFilter:
		body = m.renderFilterBody(innerW, bodyH)
	case m.mode == modeSources && m.activeTab == tabLogs:
		body = m.renderSourcesTab(innerW, bodyH)
	default:
		switch m.activeTab {
		case tabGraphs:
			body = m.renderGraphsBody(innerW, bodyH)
		case tabSources:
			body = m.renderSourcesTab(innerW, bodyH)
		case tabSettings:
			m.ensureSettingsHome()
			body = m.renderSettingsTab(innerW, bodyH)
		default:
			body = m.renderListBody(innerW, bodyH)
		}
	}

	lines := make([]string, 0, h)
	lines = append(lines, header...)
	lines = append(lines, viewFitLines(body, innerW, bodyH)...)
	lines = append(lines, footer...)

	// Normalize to exact height and width in display cells, applying the
	// horizontal gutter only when the terminal is wide enough for it.
	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	for i := range lines {
		line := viewFit(lines[i], innerW)
		if innerW < w {
			lines[i] = "  " + line + "  "
		} else {
			lines[i] = line
		}
	}

	baseFrame := renderSurfaceMode(strings.Join(lines, "\n"), w, h, m.theme.CanvasBG, m.theme.TextFG, m.theme.NoColor)
	if m.palette != nil {
		modal := m.renderPaletteModal(w, h)
		return compositeModal(baseFrame, modal, w, h, m.theme.ScrimBG, m.theme.ScrimFG, m.theme.NoColor)
	}
	if m.settingsHasModal() {
		modal := m.renderSettingsModal(w, h)
		return compositeModal(baseFrame, modal, w, h, m.theme.ScrimBG, m.theme.ScrimFG, m.theme.NoColor)
	}
	return baseFrame
}

func (m *Model) renderListBody(w, h int) []string {
	var out []string
	if m.searchActive {
		searchLine := fmt.Sprintf("/ %s_", m.searchInput)
		out = append(out, m.theme.KeyHint.Render(searchLine))
		h--
		if h < 1 {
			h = 1
		}
	}

	if m.loading {
		out = append(out, m.theme.Muted.Render("Loading router logs..."))
		for len(out) < h {
			out = append(out, "")
		}
		return out
	}

	if len(m.rows) == 0 {
		msg := "No matching events. Press 'a' for all rows or 'f' to adjust filters."
		if len(m.rawEntries) == 0 {
			msg = "No log records loaded."
		}
		out = append(out, m.theme.Muted.Render(msg))
		for len(out) < h {
			out = append(out, "")
		}
		return out
	}

	// Responsive split preview at wide terminals (>= 102 cells) unless hidden via 'd'.
	if m.listShowsPreview(w) {
		previewW := max(34, w/3)
		listW := w - previewW - 3
		leftLines := m.renderTable(listW, h)
		rightLines := m.renderPreviewPanel(previewW, h)
		div := m.theme.Rule.Render(" │ ")
		for i := 0; i < h; i++ {
			l := ""
			if i < len(leftLines) {
				l = leftLines[i]
			}
			r := ""
			if i < len(rightLines) {
				r = rightLines[i]
			}
			out = append(out, fitCells(l, listW)+div+fitCells(r, previewW))
		}
		return out
	}

	out = append(out, m.renderTable(w, h)...)
	return out
}

func (m *Model) renderTable(w, h int) []string {
	var lines []string
	narrow := w < 52

	eventHdr := "Event"
	if m.wrapLines {
		eventHdr = "Event (wrapped)"
	} else if m.hScroll > 0 {
		eventHdr = fmt.Sprintf("Event (+%d)", m.hScroll)
	}

	if narrow {
		hdr := fmt.Sprintf("  %-5s %-5s %s", "Rtr", "Lvl", eventHdr)
		lines = append(lines, m.theme.TableHead.Render(hdr))
	} else {
		hdr := fmt.Sprintf("  %-8s %-7s %-5s %-10s %s", "Time UTC", "Router", "Level", "Topic", eventHdr)
		lines = append(lines, m.theme.TableHead.Render(hdr))
	}

	if h < 2 {
		return lines
	}

	prefixW := 36
	eventW := max(8, w-36)
	if narrow {
		prefixW = 14
		eventW = max(4, w-14)
	}
	contIndent := strings.Repeat(" ", prefixW)

	for i := m.scroll; i < len(m.rows) && len(lines) < h; i++ {
		r := m.rows[i]
		selected := i == m.cursor
		marker := "  "
		if selected {
			marker = "› "
		}

		var evChunks []string
		if m.wrapLines {
			evChunks = wrapLogCells(r.Summary, eventW)
		} else {
			evChunks = []string{sliceEventCells(r.Summary, m.hScroll, eventW)}
		}

		routerStyle := m.theme.RouterStyle(r.Entry.Router)
		var firstLine string
		if narrow {
			rtr := padOrTrunc(r.Entry.Router, 5)
			lvl := padOrTrunc(string(r.Entry.Level), 5)
			ev := padOrTrunc(evChunks[0], eventW)
			if selected {
				firstLine = m.theme.Selected.Render(fitCells(fmt.Sprintf("%s%s %s %s", marker, rtr, lvl, ev), w))
			} else {
				firstLine = fmt.Sprintf("%s%s %s %s", marker, routerStyle.Render(rtr), m.theme.levelStyle(r.Entry.Level).Render(lvl), ev)
			}
		} else {
			ts := formatTimeUTC(r.LastSeen)
			rtr := padOrTrunc(r.Entry.Router, 7)
			lvl := padOrTrunc(string(r.Entry.Level), 5)
			topic := padOrTrunc(r.Entry.PrimaryTopic, 10)
			ev := padOrTrunc(evChunks[0], eventW)
			if selected {
				firstLine = m.theme.Selected.Render(fitCells(fmt.Sprintf("%s%s %s %s %s %s", marker, ts, rtr, lvl, topic, ev), w))
			} else {
				firstLine = fmt.Sprintf("%s%s %s %s %s %s",
					marker,
					m.theme.Muted.Render(ts),
					routerStyle.Render(rtr),
					m.theme.levelStyle(r.Entry.Level).Render(lvl),
					m.theme.Muted.Render(topic),
					ev,
				)
			}
		}
		lines = append(lines, firstLine)

		for c := 1; c < len(evChunks) && len(lines) < h; c++ {
			cont := contIndent + padOrTrunc(evChunks[c], eventW)
			if selected {
				lines = append(lines, m.theme.Selected.Render(fitCells(cont, w)))
			} else {
				lines = append(lines, fitCells(cont, w))
			}
		}
	}

	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines
}

func (m *Model) renderPreviewPanel(w, h int) []string {
	sel := m.selectedRow()
	if sel == nil {
		return []string{m.theme.Muted.Render("No selection")}
	}
	e := sel.Entry
	lines := []string{
		m.theme.TableHead.Render("Selected event · " + sel.ID),
		fmt.Sprintf("Router   %s (%s)", e.Router, e.Site),
		fmt.Sprintf("Level    %s", e.Level),
		fmt.Sprintf("Topics   %s", strings.Join(e.Topics, ",")),
		fmt.Sprintf("Rule     %s", e.RuleID),
		fmt.Sprintf("Count    %d", sel.Count),
		fmt.Sprintf("Source   %s (%s)", e.SourceIP, e.ReportedHost),
	}
	if e.InputName != "" {
		lines = append(lines, fmt.Sprintf("Input    %s (%s)", e.InputName, e.SourceKind))
	}
	if e.Account != "" {
		lines = append(lines, fmt.Sprintf("Account  %s (%s)", e.Account, e.Transport))
	}
	if e.Interface != "" {
		lines = append(lines, fmt.Sprintf("Iface    %s", e.Interface))
	}
	if e.MAC != "" {
		lines = append(lines, fmt.Sprintf("MAC      %s", e.MAC))
	}
	if e.WGPeer != "" {
		lines = append(lines, fmt.Sprintf("WG Peer  %s (%s)", e.WGPeer, e.WGInterface))
	}
	lines = append(lines, "")
	lines = append(lines, m.theme.TableHead.Render("Reason"))
	lines = append(lines, wrapText(e.RuleReason, w)...)
	lines = append(lines, "")
	lines = append(lines, m.theme.TableHead.Render("Message"))
	lines = append(lines, wrapText(sel.Summary, w)...)

	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines
}

func (m *Model) renderDetailsBody(w, h int) []string {
	sel := m.selectedRow()
	if sel == nil {
		return []string{"No record selected. Press Esc to return."}
	}
	e := sel.Entry
	var lines []string
	lines = append(lines, m.theme.TableHead.Render(fmt.Sprintf("Event Details · %s  (Esc return, k toggle raw/masked)", sel.ID)))
	lines = append(lines, "")
	kv := func(k, v string) {
		if v == "" {
			v = "—"
		}
		if w <= 36 {
			lines = append(lines, m.theme.Muted.Render(k))
			lines = append(lines, "  "+roscope.SanitizeDisplay(v))
		} else {
			lines = append(lines, fmt.Sprintf("%-14s %s", k+":", roscope.SanitizeDisplay(v)))
		}
	}
	kv("First Seen", sel.FirstSeen.UTC().Format("2006-01-02T15:04:05.000Z"))
	kv("Last Seen", sel.LastSeen.UTC().Format("2006-01-02T15:04:05.000Z"))
	if e.ReceivedAt != nil {
		kv("Received At", e.ReceivedAt.UTC().Format("2006-01-02T15:04:05.000Z"))
	}
	if e.ClockSkew != nil {
		kv("Clock Skew", e.ClockSkew.String())
	}
	kv("Router", fmt.Sprintf("%s (%s)", e.Router, e.Site))
	if e.InputName != "" {
		kv("Input", fmt.Sprintf("%s (%s)", e.InputName, e.SourceKind))
	}
	kv("Sender / Host", fmt.Sprintf("%s / %s", e.SourceIP, e.ReportedHost))
	kv("Stream", string(e.Stream))
	kv("Level", string(e.Level))
	kv("Topics", strings.Join(e.Topics, ","))
	kv("Disposition", string(e.Disposition))
	kv("Matched Rule", e.RuleID)
	kv("Count", fmt.Sprintf("%d", sel.Count))
	kv("Rule Reason", e.RuleReason)
	kv("File Location", fmt.Sprintf("%s:%d", e.Location.File, e.Location.LineNumber))
	if e.Account != "" {
		kv("Account", fmt.Sprintf("%s (client=%s via=%s action=%s)", e.Account, e.ClientIP, e.Transport, e.Action))
	}
	if e.Interface != "" || e.MAC != "" {
		kv("L2/Interface", fmt.Sprintf("iface=%s mac=%s", e.Interface, e.MAC))
	}
	if e.WGPeer != "" {
		kv("WireGuard", fmt.Sprintf("%s peer=%s", e.WGInterface, e.WGPeer))
	}
	if len(e.IdentityFlags) > 0 {
		kv("Flags", strings.Join(e.IdentityFlags, ", "))
	}

	lines = append(lines, "")
	rawLabel := "Raw Line (masked keys; press k for raw)"
	rawVal := e.Display(e.RawLine, false)
	if m.detailRaw {
		rawLabel = "Raw Line (UNMASKED)"
		rawVal = e.Display(e.RawLine, true)
	}
	lines = append(lines, m.theme.TableHead.Render(rawLabel))
	lines = append(lines, wrapText(rawVal, w)...)

	if sel.Count > 1 && len(sel.SampleLines) > 0 {
		lines = append(lines, "")
		lines = append(lines, m.theme.TableHead.Render(fmt.Sprintf("Grouped Repeats (%d total, showing %d)", sel.Count, len(sel.SampleLines))))
		for _, sample := range sel.SampleLines {
			lines = append(lines, fmt.Sprintf("  %s  %s", formatTimeUTC(sample.Timestamp), sample.MaskedMessage))
		}
	}

	prev, next := m.nearbyContext(*sel, 4, 4)
	lines = append(lines, "")
	lines = append(lines, m.theme.TableHead.Render(fmt.Sprintf("Nearby Raw Context on %s", e.Router)))
	for _, p := range prev {
		lines = append(lines, fmt.Sprintf("  - %s [%s] %s", formatTimeUTC(p.Timestamp), p.RuleID, p.MaskedMessage))
	}
	lines = append(lines, fmt.Sprintf("  > %s [%s] %s", formatTimeUTC(e.Timestamp), e.RuleID, e.MaskedMessage))
	for _, n := range next {
		lines = append(lines, fmt.Sprintf("  + %s [%s] %s", formatTimeUTC(n.Timestamp), n.RuleID, n.MaskedMessage))
	}

	if m.detailScroll >= len(lines) {
		m.detailScroll = max(0, len(lines)-1)
	}
	end := min(len(lines), m.detailScroll+h)
	visible := lines[m.detailScroll:end]
	for len(visible) < h {
		visible = append(visible, "")
	}
	return visible
}

func (m *Model) renderFilterBody(w, h int) []string {
	orAll := func(v string) string {
		if v == "" {
			return "all"
		}
		return v
	}
	yn := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}

	type filterRow struct {
		idx   filterField
		label string
		val   string
	}
	fields := []filterRow{
		{fieldSite, "Site", orAll(m.draftFilter.Site)},
		{fieldRouter, "Router", orAll(m.draftFilter.Router)},
		{fieldStream, "Stream", orAll(m.draftFilter.Stream)},
		{fieldSeverity, "Severity", orAll(m.draftFilter.Severity)},
		{fieldTopic, "Topic (type)", m.draftFilter.Topic},
		{fieldPeer, "WG Peer (type)", m.draftFilter.Peer},
	}
	cfg := m.session.Config()
	for _, t := range cfg.Toggles() {
		fields = append(fields, filterRow{filterField(len(fields)), roscope.SanitizeDisplay(t.Label), yn(cfg.Enabled(m.draftFilter, t.Name))})
	}
	fields = append(fields, filterRow{filterField(len(fields)), "Show unmasked keys", yn(m.draftFilter.ShowRawKeys)})
	var lines []string
	lines = append(lines, m.theme.TableHead.Render("Filters (Tab/Arrows move, Space/Left/Right cycle, Enter apply, Esc cancel)"))
	lines = append(lines, "")
	if h > 2 && int(m.filterFocus) >= h-2 {
		fields = fields[int(m.filterFocus)-(h-3):]
	}
	for _, f := range fields {
		prefix := "  "
		if f.idx == m.filterFocus {
			prefix = "› "
		}
		val := f.val
		if val == "" {
			val = "—"
		}
		row := fmt.Sprintf("%s%-24s [%s]", prefix, f.label, val)
		if f.idx == m.filterFocus {
			row = m.theme.Selected.Render(fitCells(row, min(w, 60)))
		}
		lines = append(lines, row)
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines[:h]
}

func (m *Model) renderHelpBody(w, h int) []string {
	// Generate help entries directly from the unified Action Registry so shortcuts never drift.
	origin := m.returnMode
	if origin == modeHelp {
		origin = modeList
	}
	if origin == modeList {
		switch m.activeTab {
		case tabGraphs:
			origin = modeGraphs
		case tabSources:
			origin = modeSources
		case tabSettings:
			if m.settings != nil {
				origin = modeSettings
			}
		}
	}
	var entries []string
	entries = append(entries, fmt.Sprintf("%-16s %s", "Ctrl+P", "Command palette (all context actions)"))
	entries = append(entries, fmt.Sprintf("%-16s %s", "Ctrl+G c", "Open Settings & Themes"))
	for _, act := range m.allActionsForContext(origin) {
		if act.PaletteOnly {
			continue
		}
		key := act.DisplayKeys
		if key == "" {
			continue
		}
		entries = append(entries, fmt.Sprintf("%-16s %s", key, act.Label))
	}

	var lines []string
	lines = append(lines, m.theme.TableHead.Render("Keyboard Shortcuts (? or Esc to return, Ctrl+P for all actions)"))
	lines = append(lines, "")

	cols := 1
	if w >= 110 {
		cols = 3
	} else if w >= 72 {
		cols = 2
	}
	colW := w / cols
	perCol := (len(entries) + cols - 1) / cols
	for r := 0; r < perCol; r++ {
		var rowParts []string
		for c := 0; c < cols; c++ {
			idx := c*perCol + r
			cell := ""
			if idx < len(entries) {
				cell = entries[idx]
			}
			rowParts = append(rowParts, fitCells(cell, colW))
		}
		lines = append(lines, strings.Join(rowParts, ""))
	}

	if m.helpScroll >= len(lines) {
		m.helpScroll = max(0, len(lines)-1)
	}
	end := min(len(lines), m.helpScroll+h)
	vis := lines[m.helpScroll:end]
	for len(vis) < h {
		vis = append(vis, "")
	}
	return vis
}

func padOrTrunc(s string, width int) string {
	clean := roscope.SanitizeDisplay(s)
	cw := ansi.StringWidth(clean)
	if cw > width {
		if width <= 1 {
			return ansi.Truncate(clean, width, "")
		}
		return ansi.Truncate(clean, width, "…")
	}
	if cw < width {
		return clean + strings.Repeat(" ", width-cw)
	}
	return clean
}

func fitCells(s string, width int) string {
	cw := ansi.StringWidth(s)
	if cw > width {
		return ansi.Truncate(s, width, "")
	}
	if cw < width {
		return s + strings.Repeat(" ", width-cw)
	}
	return s
}

func sliceEventCells(s string, offset, width int) string {
	clean := roscope.SanitizeDisplay(s)
	if width <= 0 {
		return ""
	}
	if offset <= 0 {
		return padOrTrunc(clean, width)
	}
	totalW := ansi.StringWidth(clean)
	if offset >= totalW {
		return strings.Repeat(" ", width)
	}
	if totalW-offset > width && width > 1 {
		vis := ansi.Cut(clean, offset, offset+width-1)
		return padOrTrunc(vis+"…", width)
	}
	vis := ansi.Cut(clean, offset, offset+width)
	return padOrTrunc(vis, width)
}

// wrapLogCells wraps a sanitized log summary to at most width display cells
// per line without dropping characters, breaking on word boundaries first and
// splitting overlong unbroken tokens across lines.
func wrapLogCells(s string, width int) []string {
	if width < 4 {
		width = 4
	}
	clean := roscope.SanitizeDisplay(s)
	if clean == "" {
		return []string{""}
	}
	if ansi.StringWidth(clean) <= width {
		return []string{clean}
	}
	var out []string
	appendToken := func(tok string) {
		for ansi.StringWidth(tok) > width {
			part := ansi.Cut(tok, 0, width)
			if part == "" {
				break
			}
			out = append(out, part)
			tok = ansi.Cut(tok, width, ansi.StringWidth(tok))
		}
		if tok != "" {
			out = append(out, tok)
		}
	}
	cur := ""
	for _, word := range strings.Fields(clean) {
		ww := ansi.StringWidth(word)
		if cur == "" {
			if ww > width {
				appendToken(word)
			} else {
				cur = word
			}
			continue
		}
		if ansi.StringWidth(cur)+1+ww <= width {
			cur += " " + word
			continue
		}
		out = append(out, cur)
		cur = ""
		if ww > width {
			appendToken(word)
		} else {
			cur = word
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

func wrapText(s string, width int) []string {
	if width < 8 {
		width = 8
	}
	clean := roscope.SanitizeDisplay(s)
	if clean == "" {
		return []string{""}
	}
	var out []string
	words := strings.Fields(clean)
	cur := ""
	for _, word := range words {
		if cur == "" {
			if ansi.StringWidth(word) > width {
				out = append(out, ansi.Truncate(word, width, "…"))
			} else {
				cur = word
			}
			continue
		}
		if ansi.StringWidth(cur)+1+ansi.StringWidth(word) <= width {
			cur += " " + word
		} else {
			out = append(out, cur)
			if ansi.StringWidth(word) > width {
				out = append(out, ansi.Truncate(word, width, "…"))
				cur = ""
			} else {
				cur = word
			}
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}
