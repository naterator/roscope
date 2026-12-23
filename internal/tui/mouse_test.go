//go:build !plan9

package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/naterator/roscope/pkg/roscope"
)

func wave3dSession(t *testing.T) *roscope.Session {
	t.Helper()
	cfg, err := roscope.LoadConfig("../../config/example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	session, err := roscope.Open(context.Background(), roscope.Options{Config: cfg, LogDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func wave3dEntries(cfg *roscope.Config) []roscope.Entry {
	t0 := time.Date(2026, 12, 20, 14, 2, 11, 0, time.UTC)
	lines := []struct {
		file string
		line string
	}{
		{"alpha.log", t0.Format(time.RFC3339Nano) + " source=192.0.2.11 host=edge1.alpha.example.net tag=bridge,warning  ether2: packet containing an RA message received on an untrusted port from node [MAC: 02:AA:BB:CC:DD:01] - the packet has been dropped"},
		{"alpha.log", t0.Add(time.Second).Format(time.RFC3339Nano) + " source=192.0.2.11 host=edge1.alpha.example.net tag=bridge,warning  ether2: packet containing an RA message received on an untrusted port from node [MAC: 02:AA:BB:CC:DD:01] - the packet has been dropped"},
		{"bravo.log", t0.Add(2*time.Second).Format(time.RFC3339Nano) + " source=198.51.100.1 host=gw0.bravo.example.net tag=system,error,critical  login failure for user superadmin from 203.0.113.55 via ssh"},
		{"alpha.log", t0.Add(3*time.Second).Format(time.RFC3339Nano) + " source=192.0.2.10 host=edge0.alpha.example.net tag=script,error  DDNS fetch timed out"},
		{"alpha.log", t0.Add(4*time.Second).Format(time.RFC3339Nano) + " source=192.0.2.10 host=edge0.alpha.example.net tag=ospf,info  Neighbor returned to Full"},
		{"alpha.log", t0.Add(5*time.Second).Format(time.RFC3339Nano) + " source=192.0.2.10 host=edge0.alpha.example.net tag=system,info,account  user monitoring logged in from 192.0.2.9 via api"},
	}
	out := make([]roscope.Entry, 0, len(lines))
	for i, item := range lines {
		e := cfg.ParseLine(item.line, roscope.SourceLocation{File: item.file, LineNumber: i + 1})
		out = append(out, e)
	}
	return out
}

func wave3dModel(t *testing.T, w, h int, noColor bool) *Model {
	t.Helper()
	session := wave3dSession(t)
	m := NewModel(context.Background(), Options{
		Session:     session,
		WindowLabel: "30m",
		NoColor:     noColor,
		ConfigPath:  filepath.Join(t.TempDir(), "settings.yaml"),
	})
	m.SeedEntries(wave3dEntries(session.Config()))
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return m
}

func wave3dTabClickX(t *testing.T, m *Model, target tabID) int {
	t.Helper()
	width := max(1, m.width)
	contentW := viewContentWidth(width)
	x := 0
	if width >= 40 {
		x = 2
	}
	compact := contentW < 58
	sep := 2
	if compact {
		sep = 1
	}
	for _, spec := range topTabs {
		pillW := lipgloss.Width(ansi.Strip(m.renderTabPill(spec, compact)))
		if spec.ID == target {
			return x + pillW/2
		}
		x += pillW + sep
	}
	t.Fatalf("tab %d not found in topTabs", target)
	return 0
}

func TestHeaderFooterResponsiveLayout(t *testing.T) {
	sizes := []struct {
		name string
		w, h int
	}{
		{"40x12", 40, 12},
		{"80x24", 80, 24},
		{"120x40", 120, 40},
	}
	modes := []struct {
		name    string
		noColor bool
	}{
		{"TrueColor", false},
		{"NoColor", true},
	}
	for _, sz := range sizes {
		for _, mode := range modes {
			for _, paused := range []bool{false, true} {
				name := sz.name + "/" + mode.name
				if paused {
					name += "/Paused"
				}
				t.Run(name, func(t *testing.T) {
					m := wave3dModel(t, sz.w, sz.h, mode.noColor)
					m.paused = paused
					m.diagnostics = append(m.diagnostics, roscope.SourceDiagnostic{
						Kind:    "partial-history",
						File:    "alpha.log",
						Message: "partial-history: tail skipped",
					})
					contentW := viewContentWidth(sz.w)

					header := m.renderTabbedHeader(contentW)
					if len(header) != tuiHeaderLines {
						t.Fatalf("header lines = %d, want %d", len(header), tuiHeaderLines)
					}
					for i, row := range header {
						if cw := ansi.StringWidth(row); cw != contentW {
							t.Errorf("header row %d width=%d, want %d: %q", i, cw, contentW, row)
						}
						if mode.noColor && strings.Contains(row, "\x1b[") {
							t.Errorf("header row %d contains ANSI in NoColor mode: %q", i, row)
						}
					}
					headerText := ansi.Strip(strings.Join(header, "\n"))
					if mode.noColor && strings.Contains(strings.Join(header, "\n"), "\x1b[") {
						t.Errorf("NoColor header contains ANSI escapes")
					}
					if !mode.noColor && !strings.Contains(strings.Join(header, "\n"), "\x1b[") {
						t.Errorf("TrueColor header expected ANSI styling")
					}
					if paused {
						if !strings.Contains(headerText, "PAUSED") {
							t.Errorf("paused header missing PAUSED badge:\n%s", headerText)
						}
						if strings.Contains(headerText, "LIVE") {
							t.Errorf("paused header unexpectedly contains LIVE:\n%s", headerText)
						}
					} else if !strings.Contains(headerText, "LIVE") {
						t.Errorf("live header missing LIVE badge:\n%s", headerText)
					}
					if strings.Contains(headerText, "partial-history") {
						t.Errorf("header must not emit [partial-history] diagnostics:\n%s", headerText)
					}
					compact := contentW < 58
					for _, spec := range topTabs {
						label := spec.Label
						if compact {
							label = spec.ShortLabel
						}
						if !strings.Contains(headerText, label) {
							t.Errorf("header row 2 missing tab %q:\n%s", label, headerText)
						}
					}
					if got, want := ansi.Strip(header[2]), strings.Repeat("─", contentW); got != want {
						t.Errorf("header rule row mismatch: got %q, want %q", got, want)
					}

					footer := m.renderTabbedFooter(contentW)
					if len(footer) != tuiFooterLines {
						t.Fatalf("footer lines = %d, want %d", len(footer), tuiFooterLines)
					}
					for i, row := range footer {
						if cw := ansi.StringWidth(row); cw != contentW {
							t.Errorf("footer row %d width=%d, want %d: %q", i, cw, contentW, row)
						}
						if mode.noColor && strings.Contains(row, "\x1b[") {
							t.Errorf("footer row %d contains ANSI in NoColor mode: %q", i, row)
						}
					}
					footerText := ansi.Strip(strings.Join(footer, "\n"))
					if paused {
						if !strings.Contains(footerText, "● Paused") {
							t.Errorf("paused footer missing status:\n%s", footerText)
						}
					} else if !strings.Contains(footerText, "● Live") {
						t.Errorf("live footer missing status:\n%s", footerText)
					}
				})
			}
		}
	}
}

func TestHeaderFooterStatusAndContext(t *testing.T) {
	t.Run("LogsLiveHeaderAndFooter", func(t *testing.T) {
		m := wave3dModel(t, 120, 40, true)
		contentW := viewContentWidth(120)
		header := ansi.Strip(strings.Join(m.renderTabbedHeader(contentW), "\n"))
		for _, want := range []string{"◈ roscope", "LIVE", "Both sites · Interesting · 30m", "shortcuts", "commands"} {
			if !strings.Contains(header, want) {
				t.Errorf("header missing %q:\n%s", want, header)
			}
		}
		footer := ansi.Strip(strings.Join(m.renderTabbedFooter(contentW), "\n"))
		for _, want := range []string{"● Live", "visible", "grouped", "hidden", "search", "filters", "details", "commands", "quit"} {
			if !strings.Contains(footer, want) {
				t.Errorf("footer missing %q:\n%s", want, footer)
			}
		}
	})

	t.Run("ErrorNoticeLeaderPausedPrecedence", func(t *testing.T) {
		m := wave3dModel(t, 120, 40, true)
		contentW := viewContentWidth(120)

		m.errText = "upstream timeout"
		header := ansi.Strip(strings.Join(m.renderTabbedHeader(contentW), "\n"))
		if !strings.Contains(header, "ERR: upstream timeout") {
			t.Errorf("header missing error text:\n%s", header)
		}
		footer := ansi.Strip(strings.Join(m.renderTabbedFooter(contentW), "\n"))
		if !strings.Contains(footer, "● Error") || !strings.Contains(footer, "upstream timeout") {
			t.Errorf("footer missing error status:\n%s", footer)
		}

		m.noticeText = "settings saved"
		footer = ansi.Strip(strings.Join(m.renderTabbedFooter(contentW), "\n"))
		if !strings.Contains(footer, "● Error") {
			t.Errorf("error should take precedence over notice:\n%s", footer)
		}

		m.errText = ""
		footer = ansi.Strip(strings.Join(m.renderTabbedFooter(contentW), "\n"))
		if !strings.Contains(footer, "● settings saved") {
			t.Errorf("footer missing notice status:\n%s", footer)
		}

		m.leaderPending = true
		footer = ansi.Strip(strings.Join(m.renderTabbedFooter(contentW), "\n"))
		for _, want := range []string{"Ctrl+G", "p palette", "c settings", "h help", "Esc cancel"} {
			if !strings.Contains(footer, want) {
				t.Errorf("leader footer missing %q:\n%s", want, footer)
			}
		}

		m.leaderPending = false
		m.noticeText = ""
		m.paused = true
		m.backlog = []roscope.Entry{{}, {}}
		m.overflowCount = 3
		footer = ansi.Strip(strings.Join(m.renderTabbedFooter(contentW), "\n"))
		for _, want := range []string{"● Paused", "+2 backlog", "3 dropped"} {
			if !strings.Contains(footer, want) {
				t.Errorf("paused footer missing %q:\n%s", want, footer)
			}
		}
	})

	t.Run("LogsFilterChips", func(t *testing.T) {
		m := wave3dModel(t, 120, 40, true)
		m.filter.Stream = "all"
		m.filter.Severity = "warn"
		m.filter.Search = "ospf"
		m.filter.Toggles = map[string]bool{"include-dhcpv6-debug": true}
		contentW := viewContentWidth(120)
		row2 := ansi.Strip(m.renderTabbedHeader(contentW)[1])
		for _, want := range []string{"stream:all", "sev:warn", "/ospf", "+dhcpv6-debug"} {
			if !strings.Contains(row2, want) {
				t.Errorf("header row 2 missing chip %q: %q", want, row2)
			}
		}
	})

	t.Run("GraphsAndSourcesStats", func(t *testing.T) {
		m := wave3dModel(t, 120, 40, true)
		if err := m.goToTab(tabGraphs); err != nil {
			t.Fatal(err)
		}
		m.graphs.window = 5 * time.Minute
		m.graphs.pollInterval = 2 * time.Second
		contentW := viewContentWidth(120)
		header := m.renderTabbedHeader(contentW)
		row1 := ansi.Strip(header[0])
		row2 := ansi.Strip(header[1])
		if !strings.Contains(row1, "5/5 online") {
			t.Errorf("graphs header row 1 missing online count: %q", row1)
		}
		if !strings.Contains(row2, "5m · 2s") {
			t.Errorf("graphs header row 2 missing window/poll summary: %q", row2)
		}

		m.goToTab(tabSources)
		header = m.renderTabbedHeader(contentW)
		if !strings.Contains(ansi.Strip(header[0]), "5/5 online") {
			t.Errorf("sources header row 1 missing online count: %q", ansi.Strip(header[0]))
		}
		if strings.Contains(ansi.Strip(header[1]), "5m") {
			t.Errorf("sources header row 2 should not show graphs summary: %q", ansi.Strip(header[1]))
		}

		small := wave3dModel(t, 40, 12, true)
		small.goToTab(tabGraphs)
		if strings.Contains(ansi.Strip(small.renderTabbedHeader(viewContentWidth(40))[0]), "online") {
			t.Errorf("narrow header should omit online stats")
		}
	})

	t.Run("FooterContextHints", func(t *testing.T) {
		m := wave3dModel(t, 120, 40, true)
		contentW := viewContentWidth(120)
		footerText := func() string {
			return ansi.Strip(strings.Join(m.renderTabbedFooter(contentW), "\n"))
		}

		m.searchActive = true
		for _, want := range []string{"keep", "clear", "leave"} {
			if !strings.Contains(footerText(), want) {
				t.Errorf("search footer missing %q:\n%s", want, footerText())
			}
		}
		m.searchActive = false

		m.mode = modeDetails
		for _, want := range []string{"raw/masked", "back", "commands", "quit"} {
			if !strings.Contains(footerText(), want) {
				t.Errorf("details footer missing %q:\n%s", want, footerText())
			}
		}

		m.mode = modeFilter
		for _, want := range []string{"apply", "cancel", "next", "cycle"} {
			if !strings.Contains(footerText(), want) {
				t.Errorf("filter footer missing %q:\n%s", want, footerText())
			}
		}

		m.mode = modeHelp
		for _, want := range []string{"?/esc", "back", "scroll", "quit"} {
			if !strings.Contains(footerText(), want) {
				t.Errorf("help footer missing %q:\n%s", want, footerText())
			}
		}

		m.mode = modeList
		m.openPalette()
		for _, want := range []string{"move", "complete", "run", "close"} {
			if !strings.Contains(footerText(), want) {
				t.Errorf("palette footer missing %q:\n%s", want, footerText())
			}
		}
		m.palette = nil

		m.goToTab(tabSettings)
		for _, want := range []string{"change", "reset", "tabs", "commands"} {
			if !strings.Contains(footerText(), want) {
				t.Errorf("settings footer missing %q:\n%s", want, footerText())
			}
		}
		m.settings.view = "picker"
		for _, want := range []string{"preview", "save", "cancel"} {
			if !strings.Contains(footerText(), want) {
				t.Errorf("settings picker footer missing %q:\n%s", want, footerText())
			}
		}
		m.settings.view = "render"
		for _, want := range []string{"scroll", "back", "commands"} {
			if !strings.Contains(footerText(), want) {
				t.Errorf("settings render footer missing %q:\n%s", want, footerText())
			}
		}

		m.goToTab(tabGraphs)
		for _, want := range []string{"router", "iface/scroll", "drill", "window", "rate", "poll"} {
			if !strings.Contains(footerText(), want) {
				t.Errorf("graphs footer missing %q:\n%s", want, footerText())
			}
		}

		m.goToTab(tabSources)
		for _, want := range []string{"scroll", "tabs", "commands", "quit"} {
			if !strings.Contains(footerText(), want) {
				t.Errorf("sources tab footer missing %q:\n%s", want, footerText())
			}
		}

		m.goToTab(tabLogs)
		m.mode = modeSources
		for _, want := range []string{"scroll", "tabs", "commands", "quit"} {
			if !strings.Contains(footerText(), want) {
				t.Errorf("sources mode footer missing %q:\n%s", want, footerText())
			}
		}
	})
}

func TestMouseTabClicks(t *testing.T) {
	sizes := []struct {
		name string
		w, h int
	}{
		{"80x24", 80, 24},
		{"120x40", 120, 40},
		{"40x12", 40, 12},
	}
	for _, sz := range sizes {
		t.Run(sz.name, func(t *testing.T) {
			m := wave3dModel(t, sz.w, sz.h, true)
			for _, target := range []tabID{tabLogs, tabGraphs, tabSources, tabSettings} {
				x := wave3dTabClickX(t, m, target)
				m.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: 1})
				if got := m.ActiveTab(); got != target {
					t.Fatalf("click at x=%d selected tab %v, want %v", x, got, target)
				}
			}
			// Switching back to Logs also dismisses the settings overlay.
			x := wave3dTabClickX(t, m, tabLogs)
			m.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: 1})
			if got := m.ActiveTab(); got != tabLogs {
				t.Fatalf("click back to Logs selected %v", got)
			}
			if m.SettingsOpen() {
				t.Fatalf("settings overlay should close after switching to Logs")
			}

			// Non-left buttons and gutter/separator clicks are ignored.
			m.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseRight, X: wave3dTabClickX(t, m, tabGraphs), Y: 1})
			if got := m.ActiveTab(); got != tabLogs {
				t.Fatalf("right click changed tab to %v", got)
			}
			m.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: 0, Y: 1})
			if got := m.ActiveTab(); got != tabLogs {
				t.Fatalf("gutter click changed tab to %v", got)
			}
		})
	}
}

func TestMouseLogRowClicks(t *testing.T) {
	m := wave3dModel(t, 80, 24, true)
	rows := m.Rows()
	if len(rows) < 4 {
		t.Fatalf("expected at least 4 visible rows, got %d", len(rows))
	}
	if m.cursor != len(rows)-1 {
		t.Fatalf("seed cursor = %d, want %d", m.cursor, len(rows)-1)
	}

	// Row index 2 starts at Y == 4, so row 2 is Y == 6.
	m.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: 10, Y: 6})
	if m.cursor != 2 || m.SelectedID() != rows[2].ID {
		t.Fatalf("single click: cursor=%d id=%q, want cursor=2 id=%q", m.cursor, m.SelectedID(), rows[2].ID)
	}

	// Clicking another row moves the cursor, then clicking it again opens details.
	m.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: 10, Y: 7})
	if m.cursor != 3 || m.SelectedID() != rows[3].ID {
		t.Fatalf("single click row 3: cursor=%d id=%q", m.cursor, m.SelectedID())
	}
	m.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: 10, Y: 5})
	if m.cursor != 1 || m.mode != modeList {
		t.Fatalf("first click row 1: cursor=%d mode=%v", m.cursor, m.mode)
	}
	m.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: 10, Y: 5})
	if m.mode != modeDetails || m.detailScroll != 0 || m.detailRaw {
		t.Fatalf("double click row 1 did not open details: mode=%v scroll=%d raw=%v", m.mode, m.detailScroll, m.detailRaw)
	}

	// Details is modal: row clicks are ignored until Escape/back.
	m.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: 10, Y: 4})
	if m.mode != modeDetails || m.cursor != 1 {
		t.Fatalf("details modal should ignore row clicks: mode=%v cursor=%d", m.mode, m.cursor)
	}

	// Wide layout: table header, footer, and right preview pane are ignored.
	wide := wave3dModel(t, 120, 40, true)
	initialCursor := wide.cursor
	wide.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: 10, Y: 3})
	wide.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: 10, Y: 38})
	contentW := viewContentWidth(120)
	previewW := max(34, contentW/3)
	listW := contentW - previewW - 3
	wide.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: 2 + listW + 2, Y: 4})
	if wide.cursor != initialCursor {
		t.Fatalf("ignored region click moved cursor from %d to %d", initialCursor, wide.cursor)
	}
	wide.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: 10, Y: 4})
	if wide.cursor != wide.scroll {
		t.Fatalf("left list click: cursor=%d, want first visible row %d", wide.cursor, wide.scroll)
	}

	// Search input, palette, filter, and picker modals ignore row clicks.
	wide.searchActive = true
	wide.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: 10, Y: 5})
	if wide.cursor != wide.scroll {
		t.Fatalf("active search should ignore row click")
	}
	wide.searchActive = false

	wide.openPalette()
	wide.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: 10, Y: 5})
	if wide.cursor != wide.scroll {
		t.Fatalf("palette modal should ignore row click")
	}
	wide.palette = nil

	wide.mode = modeFilter
	wide.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: 10, Y: 5})
	if wide.cursor != wide.scroll {
		t.Fatalf("filter modal should ignore row click")
	}
	wide.mode = modeList

	wide.openSettings(false)
	wide.settings.view = "picker"
	wide.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: 10, Y: 5})
	if wide.cursor != wide.scroll {
		t.Fatalf("settings picker modal should ignore row click")
	}
	wide.settings = nil
}

func TestMouseWheelRouting(t *testing.T) {
	m := wave3dModel(t, 80, 24, true)
	if len(m.rows) < 2 {
		t.Fatalf("expected at least 2 rows for wheel test, got %d", len(m.rows))
	}

	// Logs list.
	m.moveCursor(-len(m.rows))
	if m.cursor != 0 {
		t.Fatalf("cursor=%d after moving to top", m.cursor)
	}
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.cursor != 1 || m.SelectedID() != m.rows[1].ID {
		t.Fatalf("wheel down on Logs: cursor=%d id=%q", m.cursor, m.SelectedID())
	}
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.cursor != 0 || m.SelectedID() != m.rows[0].ID {
		t.Fatalf("wheel up on Logs: cursor=%d id=%q", m.cursor, m.SelectedID())
	}
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.cursor != 0 {
		t.Fatalf("wheel up at top moved cursor to %d", m.cursor)
	}
	// Unsupported wheel button is a no-op.
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelLeft})
	if m.cursor != 0 {
		t.Fatalf("unsupported wheel button moved cursor to %d", m.cursor)
	}

	// Graphs.
	m.goToTab(tabGraphs)
	if m.graphs == nil {
		t.Fatal("graphs state is nil")
	}
	m.graphs.scroll = 0
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.graphs.scroll != 1 {
		t.Fatalf("wheel down on Graphs: scroll=%d", m.graphs.scroll)
	}
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.graphs.scroll != 2 {
		t.Fatalf("second wheel down on Graphs: scroll=%d", m.graphs.scroll)
	}
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.graphs.scroll != 1 {
		t.Fatalf("wheel up on Graphs: scroll=%d", m.graphs.scroll)
	}

	// Sources tab.
	m.goToTab(tabSources)
	if m.mode != modeSources {
		t.Fatalf("Sources tab mode=%v, want modeSources", m.mode)
	}
	m.sourcesScroll = 0
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.sourcesScroll != 1 {
		t.Fatalf("wheel down on Sources tab: scroll=%d", m.sourcesScroll)
	}
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.sourcesScroll != 0 {
		t.Fatalf("wheel up on Sources tab: scroll=%d", m.sourcesScroll)
	}

	// Sources overlay from Logs.
	m.goToTab(tabLogs)
	m.mode = modeSources
	m.sourcesScroll = 0
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.sourcesScroll != 1 {
		t.Fatalf("wheel down in Sources mode: scroll=%d", m.sourcesScroll)
	}
	m.mode = modeList

	// Details.
	m.mode = modeDetails
	m.detailScroll = 0
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.detailScroll != 2 {
		t.Fatalf("wheel down on Details: scroll=%d", m.detailScroll)
	}
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.detailScroll != 1 {
		t.Fatalf("wheel up on Details: scroll=%d", m.detailScroll)
	}
	m.detailScroll = 0
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.detailScroll != 0 {
		t.Fatalf("wheel up at top of Details: scroll=%d", m.detailScroll)
	}
	m.mode = modeList

	// Help.
	m.mode = modeHelp
	m.helpScroll = 0
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.helpScroll != 1 {
		t.Fatalf("wheel down on Help: scroll=%d", m.helpScroll)
	}
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.helpScroll != 0 {
		t.Fatalf("wheel up on Help: scroll=%d", m.helpScroll)
	}
	m.mode = modeList

	// Settings overlay.
	m.goToTab(tabSettings)
	if m.settings == nil {
		t.Fatal("expected settings overlay to open")
	}
	if len(m.settingsRows()) < 3 {
		t.Fatalf("expected at least 3 settings rows, got %d", len(m.settingsRows()))
	}
	m.settings.selected = 0
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.settings.selected != 1 {
		t.Fatalf("wheel down on Settings: selected=%d", m.settings.selected)
	}
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.settings.selected != 2 {
		t.Fatalf("second wheel down on Settings: selected=%d", m.settings.selected)
	}
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.settings.selected != 1 {
		t.Fatalf("wheel up on Settings: selected=%d", m.settings.selected)
	}
	m.settingsCancel()
	if m.settings != nil {
		t.Fatal("expected settings overlay to close")
	}

	// Command palette.
	m.openPalette()
	if m.palette == nil || len(m.palette.results) < 2 {
		t.Fatalf("expected palette with at least 2 results")
	}
	m.palette.selected = 0
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.palette.selected != 1 {
		t.Fatalf("wheel down on Palette: selected=%d", m.palette.selected)
	}
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.palette.selected != 0 {
		t.Fatalf("wheel up on Palette: selected=%d", m.palette.selected)
	}
	m.handleMouseWheel(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if want := len(m.palette.results) - 1; m.palette.selected != want {
		t.Fatalf("wheel up wrap on Palette: selected=%d, want %d", m.palette.selected, want)
	}
}

func TestLogsWrapPreviewToggleAndHorizontalScroll(t *testing.T) {
	cfg, err := roscope.LoadConfig("../../config/example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	longMsg := "ether2: packet containing an RA message received on an untrusted port from node [MAC: 02:00:5e:10:00:99] - the packet has been dropped TAIL_MARKER_XYZ"
	logLine := "2026-12-22T23:58:44.000+00:00 source=192.0.2.12 host=edge2.alpha.example.net tag=firewall,warning  " + longMsg + "\n"
	shortLine := "2026-12-22T23:58:45.000+00:00 source=192.0.2.12 host=edge2.alpha.example.net tag=system,warning  short alert\n"
	if err := os.WriteFile(filepath.Join(dir, "alpha.log"), []byte(logLine+shortLine), 0o600); err != nil {
		t.Fatal(err)
	}
	sess, err := roscope.Open(context.Background(), roscope.Options{Config: cfg, LogDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	m := NewModel(context.Background(), Options{Session: sess, NoColor: true})
	defer m.cancel()
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	res, err := sess.History(context.Background(), roscope.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	entries := make([]roscope.Entry, len(res.Rows))
	for i, r := range res.Rows {
		entries[i] = r.Entry
	}
	m.Update(historyLoadedMsg{entries: entries})
	// Select row 1 ("short alert") so the preview panel shows short alert rather than longMsg.
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})

	// 1. Default wide view shows Selected event preview panel and truncates longMsg in the table.
	frame := m.RenderPlainOrStyled()
	if !strings.Contains(frame, "Selected event") {
		t.Fatalf("expected right preview panel by default at w=120:\n%s", frame)
	}
	if strings.Contains(frame, "TAIL_MARKER_XYZ") {
		t.Fatalf("expected long message to be truncated before wrap/pan:\n%s", frame)
	}

	// 2. Press 'd' to hide the right preview panel (reclaims full width).
	m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	noPreviewFrame := m.RenderPlainOrStyled()
	if strings.Contains(noPreviewFrame, "Selected event") {
		t.Fatalf("pressing 'd' did not hide right preview panel:\n%s", noPreviewFrame)
	}
	if !strings.Contains(noPreviewFrame, "untrusted port from node") {
		t.Fatalf("hiding preview panel should reveal wider event text:\n%s", noPreviewFrame)
	}

	// 3. Press Right arrow to pan horizontally across the unwrapped Event column
	//    while keeping Time/Router/Level/Topic columns pinned.
	for i := 0; i < 12; i++ {
		m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	}
	pannedFrame := m.RenderPlainOrStyled()
	if !strings.Contains(pannedFrame, "Event (+") {
		t.Fatalf("expected horizontal offset indicator in Event header:\n%s", pannedFrame)
	}
	if !strings.Contains(pannedFrame, "TAIL_MARKER_XYZ") {
		t.Fatalf("panning right did not reveal TAIL_MARKER_XYZ:\n%s", pannedFrame)
	}
	if !strings.Contains(pannedFrame, "23:58:44") || !strings.Contains(pannedFrame, "edge2") {
		t.Fatalf("panning right should keep Time/Router columns pinned:\n%s", pannedFrame)
	}

	// Press Left arrow to pan back toward the start, and '0' to reset completely.
	beforeLeft := m.hScroll
	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.hScroll >= beforeLeft {
		t.Fatalf("Left arrow did not reduce hScroll: before=%d after=%d", beforeLeft, m.hScroll)
	}
	m.Update(tea.KeyPressMsg{Code: '0', Text: "0"})
	if m.hScroll != 0 {
		t.Fatalf("'0' did not reset hScroll to 0, got %d", m.hScroll)
	}

	// 4. Press 'w' to enable line wrapping — full long message is visible without panning.
	m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	if !m.wrapLines || m.hScroll != 0 {
		t.Fatalf("pressing 'w' should enable wrapLines and reset hScroll: wrap=%v hScroll=%d", m.wrapLines, m.hScroll)
	}
	wrappedFrame := m.RenderPlainOrStyled()
	if !strings.Contains(wrappedFrame, "Event (wrapped)") {
		t.Fatalf("wrapped frame missing Event (wrapped) header:\n%s", wrappedFrame)
	}
	if !strings.Contains(wrappedFrame, "TAIL_MARKER_XYZ") || !strings.Contains(wrappedFrame, "ether2: packet") {
		t.Fatalf("wrapped frame should show start and end of full log line:\n%s", wrappedFrame)
	}
	// Right arrow is disabled while wrapped (hScroll stays 0).
	m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	if m.hScroll != 0 {
		t.Fatalf("Right arrow should not pan while wrapped, got hScroll=%d", m.hScroll)
	}

	// Clicking a continuation line of wrapped row 0 selects row 0.
	m.Update(tea.MouseClickMsg{X: 40, Y: tuiHeaderLines + 2, Button: tea.MouseLeft})
	if m.cursor != 0 {
		t.Fatalf("clicking wrapped continuation line selected row %d, want 0", m.cursor)
	}

	// Press 'd' again to bring the right preview panel back and verify exact geometry
	// across standard terminal sizes.
	m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	for _, sz := range [][2]int{{40, 12}, {80, 24}, {120, 40}} {
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		out := m.RenderPlainOrStyled()
		lines := strings.Split(out, "\n")
		if len(lines) != sz[1] {
			t.Errorf("%dx%d wrapped frame height=%d want %d", sz[0], sz[1], len(lines), sz[1])
		}
		for i, l := range lines {
			if got := ansi.StringWidth(l); got != sz[0] {
				t.Errorf("%dx%d wrapped frame row %d width=%d want %d", sz[0], sz[1], i, got, sz[0])
			}
		}
	}
	// Toggle wrap off again and verify clean return.
	m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	if m.wrapLines {
		t.Fatal("second 'w' did not disable line wrapping")
	}
}

func TestLogsScrolledFollowIndicatorAndPauseInteraction(t *testing.T) {
	m := wave3dModel(t, 120, 30, true)
	if !m.isFollowing() || m.cursor != len(m.rows)-1 {
		t.Fatalf("expected initial live follow at last row: cursor=%d len=%d following=%v", m.cursor, len(m.rows), m.isFollowing())
	}
	contentW := viewContentWidth(120)
	liveFooter := ansi.Strip(strings.Join(m.renderTabbedFooter(contentW), "\n"))
	if !strings.Contains(liveFooter, "● Live") || strings.Contains(liveFooter, "● Scrolled") {
		t.Fatalf("expected ● Live footer at bottom:\n%s", liveFooter)
	}

	// Scrolling up disengages auto-follow and surfaces ● Scrolled + below count + G/end follow hint.
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	pinnedID := m.SelectedID()
	if m.isFollowing() || m.rowsBelowCursor() != 2 {
		t.Fatalf("expected scrolled state with 2 rows below, got following=%v below=%d", m.isFollowing(), m.rowsBelowCursor())
	}
	scrolledFooter := ansi.Strip(strings.Join(m.renderTabbedFooter(contentW), "\n"))
	for _, want := range []string{"● Scrolled", "2 below", "G/End to follow", "G/end", "follow"} {
		if !strings.Contains(scrolledFooter, want) {
			t.Errorf("scrolled footer missing %q:\n%s", want, scrolledFooter)
		}
	}

	// Incoming live event appends below WITHOUT moving selection away from pinnedID.
	cfg := m.session.Config()
	newEntry := cfg.ParseLine(
		"2026-12-20T00:05:00Z source=192.0.2.10 host=edge0.alpha.example.net tag=script,error  incoming while scrolled",
		roscope.SourceLocation{File: "alpha.log"},
	)
	m.Update(watchBatchMsg{open: true, event: roscope.WatchEvent{Entry: &newEntry}})
	if m.SelectedID() != pinnedID || m.rowsBelowCursor() != 3 {
		t.Fatalf("live event yanked selection while scrolled: id=%q want %q, below=%d want 3", m.SelectedID(), pinnedID, m.rowsBelowCursor())
	}

	// Pressing G (or Esc when not searching/paused) jumps back to latest and resumes live follow.
	m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	if !m.isFollowing() || m.cursor != len(m.rows)-1 {
		t.Fatalf("pressing G did not resume live follow: cursor=%d len=%d", m.cursor, len(m.rows))
	}
	// Verify Esc also jumps back when scrolled up with no search active.
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.isFollowing() {
		t.Fatal("expected scrolled up after Up")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.isFollowing() {
		t.Fatal("expected Esc while scrolled up to jump back to live follow")
	}

	// Pausing with Space freezes rows and buffers incoming events in backlog; resuming flushes & follows.
	beforeCount := len(m.rows)
	m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if !m.paused {
		t.Fatal("Space did not pause")
	}
	pausedEntry := cfg.ParseLine(
		"2026-12-20T00:06:00Z source=192.0.2.10 host=edge0.alpha.example.net tag=script,error  buffered while paused",
		roscope.SourceLocation{File: "alpha.log"},
	)
	m.Update(watchBatchMsg{open: true, event: roscope.WatchEvent{Entry: &pausedEntry}})
	if len(m.rows) != beforeCount || len(m.backlog) != 1 {
		t.Fatalf("paused snapshot mutated: rows=%d want %d, backlog=%d want 1", len(m.rows), beforeCount, len(m.backlog))
	}
	pausedFooter := ansi.Strip(strings.Join(m.renderTabbedFooter(contentW), "\n"))
	for _, want := range []string{"● Paused", "+1 backlog", "Space to resume", "resume"} {
		if !strings.Contains(pausedFooter, want) {
			t.Errorf("paused footer missing %q:\n%s", want, pausedFooter)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if m.paused || len(m.backlog) != 0 || !m.isFollowing() || len(m.rows) != beforeCount+1 {
		t.Fatalf("resume failed: paused=%v backlog=%d following=%v rows=%d", m.paused, len(m.backlog), m.isFollowing(), len(m.rows))
	}
}

func TestWrappedToggleAllBackfillsViewport(t *testing.T) {
	cfg, err := roscope.LoadConfig("../../config/example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// Seed enough interesting + hidden/grouped lines so All has far more rows than
	// Interesting and both exceed the viewport height.
	var sb strings.Builder
	base := time.Date(2026, 12, 23, 17, 50, 0, 0, time.UTC)
	for i := 0; i < 40; i++ {
		ts := base.Add(time.Duration(i*3) * time.Second).Format(time.RFC3339Nano)
		// Hidden routine monitoring line (visible only when IncludeAll=true).
		sb.WriteString(ts + " source=192.0.2.10 host=edge0.alpha.example.net tag=system,info,account  user monitoring logged in from 192.0.2.9 via api\n")
		sb.WriteString(ts + " source=192.0.2.10 host=edge0.alpha.example.net tag=system,info,account  user monitoring logged out from 192.0.2.9 via api\n")
		// Interesting visible warning line.
		sb.WriteString(fmt.Sprintf("%s source=192.0.2.10 host=edge0.alpha.example.net tag=firewall,warning  drop rule hit #%02d on ether1 from 203.0.113.%d\n", ts, i, (i%200)+1))
	}
	if err := os.WriteFile(filepath.Join(dir, "alpha.log"), []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	sess, err := roscope.Open(context.Background(), roscope.Options{Config: cfg, LogDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	m := NewModel(context.Background(), Options{Session: sess, NoColor: true})
	defer m.cancel()
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	res, err := sess.History(context.Background(), roscope.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	// Load all raw entries (not just visible rows) so toggling 'a' expands hidden rows.
	allRes, err := sess.History(context.Background(), roscope.Filter{IncludeAll: true})
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]roscope.Entry, len(allRes.Rows))
	for i, r := range allRes.Rows {
		raw[i] = r.Entry
	}
	m.Update(historyLoadedMsg{entries: raw})
	if len(m.rows) != len(res.Rows) || len(m.rows) < 30 {
		t.Fatalf("unexpected initial interesting row count: got %d want %d", len(m.rows), len(res.Rows))
	}

	// Enable line wrapping ('w'), toggle 'a' -> All, then toggle 'a' -> Interesting.
	m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	if !m.filter.IncludeAll || len(m.rows) <= len(res.Rows) {
		t.Fatalf("expected 'a' to expand rows: all=%v len=%d", m.filter.IncludeAll, len(m.rows))
	}
	m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	if m.filter.IncludeAll {
		t.Fatal("second 'a' did not return to Interesting mode")
	}

	// Viewport must be filled with rows (scroll pulled up from the last row),
	// NOT stuck at scroll == len(rows)-1 showing only a single line at the top!
	if m.scroll >= len(m.rows)-5 {
		t.Fatalf("wrapped toggle All->Interesting left viewport nearly empty: scroll=%d len=%d cursor=%d", m.scroll, len(m.rows), m.cursor)
	}
	if !m.isFollowing() {
		t.Fatalf("expected following to remain active at bottom after toggling All->Interesting: cursor=%d len=%d", m.cursor, len(m.rows))
	}
	frame := m.RenderPlainOrStyled()
	if strings.Count(frame, "drop rule hit #") < 10 {
		t.Fatalf("expected full viewport of interesting rows, got:\n%s", frame)
	}
}
