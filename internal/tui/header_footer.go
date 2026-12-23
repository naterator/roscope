//go:build !plan9

package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/naterator/roscope/pkg/roscope"
)

const (
	tuiHeaderLines = 3
	tuiFooterLines = 2
)

// renderTabPill renders one top-level tab pill with full or compact labels.
func (m *Model) renderTabPill(spec tabSpec, compact bool) string {
	label := spec.Label
	if compact {
		label = spec.ShortLabel
	}
	if m.activeTab == spec.ID {
		plain := "▸ " + label + " "
		if m.theme.NoColor {
			return plain
		}
		return m.theme.TabActive.Render(plain)
	}
	plain := "  " + label + " "
	if m.theme.NoColor {
		return plain
	}
	return m.theme.TabInactive.Render(plain)
}

// renderTabbedHeader renders the exact 3-row qbitctl-style header fitted to w
// cells: branding/status row, tab bar with contextual right info, and rule.
func (m *Model) renderTabbedHeader(w int) []string {
	w = max(0, w)

	badgeText := "LIVE"
	badge := m.theme.LiveBadge.Render(" LIVE ")
	if m.paused {
		badgeText = "PAUSED"
		badge = m.theme.PauseBadge.Render(" PAUSED ")
	}
	if m.theme.NoColor {
		badge = badgeText
	}

	brand := m.theme.BrandIcon.Render("◈") + " " + m.theme.Header.Render("roscope")
	left := brand + "  " + badge
	if stats := m.hfStatText(w); stats != "" && lipgloss.Width(left)+2+lipgloss.Width(stats) <= w {
		left += "  " + m.theme.Muted.Render(stats)
	}

	row1 := left
	if w >= 60 && m.topView() != modeHelp {
		avail := max(0, w-lipgloss.Width(left)-2)
		keys := viewKeys(avail, m.theme.KeyHint, m.theme.Muted, "?", "shortcuts", "^P", "commands")
		row1 = viewRightAligned(w, left, keys)
	}

	compact := w < 58
	sep := "  "
	if compact {
		sep = " "
	}
	pills := make([]string, 0, len(topTabs))
	for _, spec := range topTabs {
		pills = append(pills, m.renderTabPill(spec, compact))
	}
	tabs := strings.Join(pills, sep)
	row2 := tabs
	if avail := w - lipgloss.Width(tabs) - 1; avail >= 16 {
		if right := m.hfRightInfo(); right != "" {
			right = viewFit(right, avail)
			if right != "" {
				row2 = viewRightAligned(w, tabs, right)
			}
		}
	}

	rule := m.theme.Rule.Render(strings.Repeat("─", w))
	return viewFitLines([]string{row1, row2, rule}, w, tuiHeaderLines)
}

// hfStatText returns the concise statistics shown in header row 1.
func (m *Model) hfStatText(w int) string {
	switch m.activeTab {
	case tabGraphs, tabSources:
		if w < 64 {
			return ""
		}
		total, online := 0, 0
		if m.session != nil {
			for _, ih := range m.session.InputHealth() {
				total++
				if ih.State == "connected" || ih.State == "ready" {
					online++
				}
			}
		}
		if total == 0 {
			return ""
		}
		return fmt.Sprintf("%d/%d online", online, total)
	case tabLogs:
		siteLabel := "All sites"
		if m.session != nil {
			if cfg := m.session.Config(); cfg != nil && len(cfg.Choices("site")) == 3 {
				siteLabel = "Both sites"
			}
		}
		if site := strings.ToLower(m.filter.Site); site != "" && site != "all" {
			siteLabel = strings.ToUpper(site[:1]) + site[1:]
		}
		if m.filter.Router != "" {
			siteLabel = m.filter.Router
		}
		modeLabel := "Interesting"
		if m.filter.IncludeAll {
			modeLabel = "All"
		}
		windowText := m.windowText
		if windowText == "" {
			windowText = "30m"
		}
		return siteLabel + " · " + modeLabel + " · " + windowText
	default:
		return ""
	}
}

// hfRightInfo returns the contextual right-hand text for header row 2.
func (m *Model) hfRightInfo() string {
	if m.errText != "" {
		return m.theme.ErrorText.Render("ERR: " + roscope.SanitizeDisplay(m.errText))
	}
	if degraded := m.hfDegradedInputs(); len(degraded) > 0 {
		return m.theme.WarnText.Render("inputs: " + strings.Join(degraded, ", "))
	}
	switch m.activeTab {
	case tabLogs:
		if chips := m.hfFilterChips(); len(chips) > 0 {
			return m.theme.Muted.Render(strings.Join(chips, "  "))
		}
	case tabGraphs:
		if m.graphs != nil {
			return m.theme.Muted.Render(hfDuration(m.graphs.window) + " · " + hfDuration(m.graphs.pollInterval))
		}
	}
	return ""
}

// hfDegradedInputs lists modular inputs whose health is degraded.
func (m *Model) hfDegradedInputs() []string {
	if m.session == nil {
		return nil
	}
	cfg := m.session.Config()
	if cfg == nil || !cfg.HasModularInputs() {
		return nil
	}
	var degraded []string
	for _, ih := range m.session.InputHealth() {
		switch ih.State {
		case "reconnecting", "auth-error", "tls-error", "offline", "error":
			degraded = append(degraded, roscope.SanitizeDisplay(ih.Name)+":"+ih.State)
		}
	}
	return degraded
}

// hfFilterChips returns the compact active log filter chips.
func (m *Model) hfFilterChips() []string {
	var chips []string
	if m.filter.Source != "" {
		chips = append(chips, "source:"+roscope.SanitizeDisplay(m.filter.Source))
	}
	if m.filter.Input != "" {
		chips = append(chips, "input:"+roscope.SanitizeDisplay(m.filter.Input))
	}
	if m.filter.Stream != "" {
		chips = append(chips, "stream:"+roscope.SanitizeDisplay(m.filter.Stream))
	}
	if m.filter.Topic != "" {
		chips = append(chips, "topic:"+roscope.SanitizeDisplay(m.filter.Topic))
	}
	if m.filter.Severity != "" {
		chips = append(chips, "sev:"+roscope.SanitizeDisplay(m.filter.Severity))
	}
	if m.filter.Peer != "" {
		chips = append(chips, "peer:"+roscope.SanitizeDisplay(m.filter.Peer))
	}
	if m.filter.Search != "" {
		chips = append(chips, "/"+roscope.SanitizeDisplay(m.filter.Search))
	}
	if m.session != nil {
		if cfg := m.session.Config(); cfg != nil {
			for _, t := range cfg.Toggles() {
				if cfg.Enabled(m.filter, t.Name) {
					chip := t.Chip
					if chip == "" {
						chip = "+" + t.Name
					}
					chips = append(chips, roscope.SanitizeDisplay(chip))
				}
			}
		}
	}
	return chips
}

// hfDuration formats graph windows and poll intervals compactly.
func hfDuration(d time.Duration) string {
	if d <= 0 {
		return "off"
	}
	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	if d%time.Second == 0 {
		return fmt.Sprintf("%ds", int(d/time.Second))
	}
	return d.String()
}

// renderTabbedFooter renders the exact 2-row qbitctl-style footer fitted to w
// cells: live status line and context-sensitive key hints.
func (m *Model) renderTabbedFooter(w int) []string {
	w = max(0, w)

	var status string
	switch {
	case m.leaderPending:
		status = m.theme.KeyHint.Render("Ctrl+G …  p palette   c settings   h help   Esc cancel")
	case m.errText != "":
		status = m.theme.StatusDotErr.Render("● Error") + "  " + m.theme.ErrorText.Render(roscope.SanitizeDisplay(m.errText))
	case m.noticeText != "":
		status = m.theme.StatusDotOK.Render("●") + " " + m.theme.WarnText.Render(roscope.SanitizeDisplay(m.noticeText))
	case m.paused:
		status = m.theme.StatusDotWarn.Render("● Paused")
		backlog := fmt.Sprintf("+%d backlog", len(m.backlog))
		if m.overflowCount > 0 {
			backlog += fmt.Sprintf(" · %d dropped", m.overflowCount)
		}
		backlog += " · Space to resume"
		status += "  " + m.theme.Muted.Render(backlog)
	case m.activeTab == tabLogs && !m.isFollowing():
		status = m.theme.StatusDotWarn.Render("● Scrolled")
		summary := fmt.Sprintf("%d visible · %d below · G/End to follow", len(m.rows), m.rowsBelowCursor())
		status += "  " + m.theme.Muted.Render(summary)
	default:
		status = m.theme.StatusDotOK.Render("● Live")
		summary := fmt.Sprintf("%d visible · %d grouped · %d hidden", len(m.rows), m.groupedCount, m.hiddenCount)
		status += "  " + m.theme.Muted.Render(summary)
	}

	hints := viewKeys(w, m.theme.KeyHint, m.theme.Muted, m.hfFooterKeyPairs()...)
	return viewFitLines([]string{status, hints}, w, tuiFooterLines)
}

// hfFooterKeyPairs returns alternating key/label pairs for the active view.
func (m *Model) hfFooterKeyPairs() []string {
	switch m.topView() {
	case modePalette:
		return []string{"↑/↓", "move", "tab", "complete", "enter", "run", "esc", "close"}
	case modeSettings:
		if m.settings != nil && m.settings.view == "picker" {
			return []string{"↑/↓", "preview", "enter", "save", "esc", "cancel", "^P", "commands", "q", "quit"}
		}
		if m.settings != nil && m.settings.view == "render" {
			return []string{"↑/↓", "scroll", "esc", "back", "^P", "commands", "q", "quit"}
		}
		return []string{"↑/↓", "move", "enter", "change", "^R", "reset", "tab", "tabs", "^P", "commands", "q", "quit"}
	case modeDetails:
		return []string{"esc", "back", "k", "raw/masked", "↑/↓", "scroll", "^P", "commands", "q", "quit"}
	case modeFilter:
		return []string{"enter", "apply", "esc", "cancel", "tab", "next", "space", "cycle"}
	case modeHelp:
		return []string{"?/esc", "back", "↑/↓", "scroll", "q", "quit"}
	case modeSources:
		return []string{"↑/↓", "scroll", "tab", "tabs", "^P", "commands", "q", "quit"}
	}
	switch m.activeTab {
	case tabSettings:
		return []string{"↑/↓", "move", "enter", "change", "^R", "reset", "tab", "tabs", "^P", "commands", "q", "quit"}
	case tabGraphs:
		if m.graphs != nil && m.graphs.zoomedPanel {
			return []string{"f/esc", "back", "p", "panel", "←/→", "router", "↑/↓", "iface/scroll", "t", "window", "m", "rate", "space", "pause", "r", "poll", "q", "quit"}
		}
		return []string{"←/→", "router", "p", "panel", "f", "zoom", "↑/↓", "iface/scroll", "enter", "drill", "t", "window", "m", "rate", "space", "pause", "r", "poll", "q", "quit"}
	case tabSources:
		return []string{"↑/↓", "scroll", "tab", "tabs", "^P", "commands", "q", "quit"}
	default:
		if m.searchActive {
			return []string{"enter", "keep", "esc", "clear", "^C", "leave"}
		}
		pauseLabel := "pause"
		if m.paused {
			pauseLabel = "resume"
		}
		var pairs []string
		if !m.paused && !m.isFollowing() {
			pairs = append(pairs, "G/end", "follow")
		}
		if m.wrapLines {
			return append(pairs, "/", "search", "f", "filters", "a", "all", "w", "unwrap", "d", "panel", "space", pauseLabel, "enter", "details", "^P", "commands", "q", "quit")
		}
		return append(pairs, "/", "search", "f", "filters", "a", "all", "w", "wrap", "d", "panel", "←/→", "pan", "space", pauseLabel, "enter", "details", "^P", "commands", "q", "quit")
	}
}
