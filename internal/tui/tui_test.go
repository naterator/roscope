//go:build !plan9

package tui_test

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/naterator/roscope/internal/tui"
	"github.com/naterator/roscope/pkg/roscope"
)

func seedTestEntries(cfg *roscope.Config) []roscope.Entry {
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

func keyPress(text string, code rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: code, Text: text}
}

func TestResponsiveFramesWidthAndHeight(t *testing.T) {
	sizes := []struct {
		name string
		w, h int
	}{
		{"wide-120x40", 120, 40},
		{"std-80x24", 80, 24},
		{"narrow-40x12", 40, 12},
	}

	for _, sz := range sizes {
		t.Run(sz.name, func(t *testing.T) {
			session := fixtureSession(t)
			m := tui.NewModel(context.Background(), tui.Options{Session: session,
				WindowLabel: "30m",
				NoColor:     true,
			})
			m.SeedEntries(seedTestEntries(session.Config()))
			m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})

			frame := m.RenderPlainOrStyled()
			if strings.Contains(frame, "\x1b[") {
				t.Fatalf("NO_COLOR frame contained ANSI escapes")
			}
			rows := strings.Split(frame, "\n")
			if len(rows) != sz.h {
				t.Fatalf("frame height mismatch: got %d, want %d", len(rows), sz.h)
			}
			for i, r := range rows {
				if cw := ansi.StringWidth(r); cw != sz.w {
					t.Errorf("row %d cell width=%d, want %d: %q", i, cw, sz.w, r)
				}
			}
			if !strings.Contains(frame, "LIVE") {
				t.Errorf("missing LIVE status badge in frame")
			}
			if sz.w >= 102 && !strings.Contains(frame, "Selected event") {
				t.Errorf("expected split preview panel at width %d", sz.w)
			}
			if !strings.Contains(frame, "×2") && sz.w >= 80 {
				t.Errorf("expected grouped RA Guard repeat count ×2 in frame:\n%s", frame)
			}
		})
	}
}

func TestModelWorkflowPauseDetailsFilterAndHelp(t *testing.T) {
	session := fixtureSession(t)
	m := tui.NewModel(context.Background(), tui.Options{Session: session,
		WindowLabel: "30m",
		NoColor:     true,
	})
	m.SeedEntries(seedTestEntries(session.Config()))
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})

	// Initial visible rows: 4 (1 grouped RA Guard, 1 AUTH failure, 1 script error, 1 OSPF OK; monitoring hidden).
	if got := len(m.Rows()); got != 4 {
		t.Fatalf("expected 4 default visible rows, got %d", got)
	}

	// Move to first row (RA Guard group) and pause.
	m.Update(keyPress("g", 'g'))
	firstID := m.SelectedID()
	m.Update(keyPress(" ", tea.KeySpace))
	if !m.Paused() {
		t.Fatalf("expected paused=true after Space")
	}

	// Open details via Enter, verify mode and Esc returns to exact same row ID.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.ModeName() != "details" {
		t.Fatalf("expected details mode, got %s", m.ModeName())
	}
	detailFrame := m.RenderPlainOrStyled()
	if !strings.Contains(detailFrame, "group-ra-guard") || !strings.Contains(detailFrame, "Count:") {
		t.Errorf("details view missing rule explanation or count:\n%s", detailFrame)
	}
	// Scroll down inside details view to see Grouped Repeats and Nearby Raw Context.
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	scrolledDetail := m.RenderPlainOrStyled()
	if !strings.Contains(scrolledDetail, "Grouped Repeats (2 total") || !strings.Contains(scrolledDetail, "Nearby Raw Context on edge1") {
		t.Errorf("scrolled details view missing grouped repeats or context:\n%s", scrolledDetail)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.ModeName() != "list" || m.SelectedID() != firstID {
		t.Fatalf("Esc did not restore list selection: mode=%s id=%s want=%s", m.ModeName(), m.SelectedID(), firstID)
	}

	// Toggle 'a' (All) immediately shows monitoring line + ungrouped RA Guard lines (total 6).
	m.Update(keyPress("a", 'a'))
	if got := len(m.Rows()); got != 6 {
		t.Fatalf("expected 6 rows after pressing 'a', got %d", got)
	}
	m.Update(keyPress("a", 'a'))
	if got := len(m.Rows()); got != 4 {
		t.Fatalf("expected 4 rows after toggling 'a' back, got %d", got)
	}

	// Open help '?' and return with '?'.
	m.Update(keyPress("?", '?'))
	if m.ModeName() != "help" {
		t.Fatalf("expected help mode")
	}
	m.Update(keyPress("?", '?'))
	if m.ModeName() != "list" {
		t.Fatalf("expected list mode after closing help")
	}

	// Open filter modal 'f', cycle site to alpha, press Enter, verify bravo row filtered out.
	m.Update(keyPress("f", 'f'))
	if m.ModeName() != "filter" {
		t.Fatalf("expected filter mode")
	}
	m.Update(keyPress(" ", tea.KeySpace)) // Site: "" -> "alpha"
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.ModeName() != "list" {
		t.Fatalf("expected list mode after applying filter")
	}
	for _, r := range m.Rows() {
		if r.Entry.Site != "alpha" {
			t.Errorf("non-alpha row remained after site=alpha filter: %+v", r.Entry.Site)
		}
	}

	// Search '/' filters live and Esc clears.
	m.Update(keyPress("/", '/'))
	m.Update(keyPress("o", 'o'))
	m.Update(keyPress("s", 's'))
	m.Update(keyPress("p", 'p'))
	m.Update(keyPress("f", 'f'))
	if len(m.Rows()) != 1 || m.Rows()[0].Entry.PrimaryTopic != "ospf" {
		t.Fatalf("expected 1 ospf row after search, got %d", len(m.Rows()))
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if len(m.Rows()) != 3 {
		t.Fatalf("expected 3 alpha rows after clearing search, got %d", len(m.Rows()))
	}
}

func TestTabSwitchingPaletteAndSettingsIntegration(t *testing.T) {
	session := fixtureSession(t)
	m := tui.NewModel(context.Background(), tui.Options{
		Session:     session,
		WindowLabel: "30m",
		NoColor:     true,
	})
	m.SeedEntries(seedTestEntries(session.Config()))
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	if m.ModeName() != "list" {
		t.Fatalf("initial ModeName = %q, want list", m.ModeName())
	}
	if !strings.Contains(m.RenderPlainOrStyled(), "login failure") {
		t.Fatalf("Logs tab missing log content:\n%s", m.RenderPlainOrStyled())
	}
	v := m.View()
	if !v.AltScreen || v.MouseMode != tea.MouseModeCellMotion {
		t.Errorf("View altScreen=%v mouseMode=%v, want true/cell-motion", v.AltScreen, v.MouseMode)
	}

	// Direct number shortcuts across all four tabs.
	m.Update(keyPress("2", '2'))
	if m.ModeName() != "graphs" {
		t.Fatalf("2 -> ModeName %q, want graphs", m.ModeName())
	}
	if frame := m.RenderPlainOrStyled(); !strings.Contains(frame, "File-only mode") && !strings.Contains(frame, "Log Flow & Event Telemetry") {
		t.Fatalf("Graphs tab frame missing graphs body:\n%s", frame)
	}
	m.Update(keyPress("3", '3'))
	if m.ModeName() != "sources" {
		t.Fatalf("3 -> ModeName %q, want sources", m.ModeName())
	}
	if frame := m.RenderPlainOrStyled(); !strings.Contains(frame, "Inputs & Router Health") {
		t.Fatalf("Sources tab frame missing panel title:\n%s", frame)
	}
	m.Update(keyPress("4", '4'))
	if m.ModeName() != "settings" {
		t.Fatalf("4 -> ModeName %q, want settings", m.ModeName())
	}
	if frame := m.RenderPlainOrStyled(); !strings.Contains(frame, "Appearance") {
		t.Fatalf("Settings tab frame missing Appearance group:\n%s", frame)
	}
	m.Update(keyPress("1", '1'))
	if m.ModeName() != "list" {
		t.Fatalf("1 -> ModeName %q, want list", m.ModeName())
	}
	if frame := m.RenderPlainOrStyled(); !strings.Contains(frame, "login failure") {
		t.Fatalf("Logs tab frame missing content after returning:\n%s", frame)
	}

	// Tab and Shift+Tab cycle through every tab and wrap around.
	tab := tea.KeyPressMsg{Code: tea.KeyTab}
	shiftTab := tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	for _, want := range []string{"graphs", "sources", "settings", "list"} {
		m.Update(tab)
		if got := m.ModeName(); got != want {
			t.Fatalf("Tab -> ModeName %q, want %q", got, want)
		}
	}
	for _, want := range []string{"settings", "sources", "graphs", "list"} {
		m.Update(shiftTab)
		if got := m.ModeName(); got != want {
			t.Fatalf("Shift+Tab -> ModeName %q, want %q", got, want)
		}
	}

	// ':' opens the floating Command Palette centered over a dimmed scrim.
	m.Update(keyPress(":", ':'))
	if !m.PaletteOpen() || m.ModeName() != "palette" {
		t.Fatalf("':' palette open=%v mode=%q", m.PaletteOpen(), m.ModeName())
	}
	paletteFrame := m.RenderPlainOrStyled()
	rows := strings.Split(paletteFrame, "\n")
	if len(rows) != 24 {
		t.Fatalf("palette frame height=%d, want 24", len(rows))
	}
	for i, row := range rows {
		if cw := ansi.StringWidth(row); cw != 80 {
			t.Errorf("palette frame row %d width=%d, want 80", i, cw)
		}
	}
	if !strings.Contains(paletteFrame, "Command Palette") {
		t.Fatalf("palette frame missing title:\n%s", paletteFrame)
	}
	top, bottom := -1, -1
	for i, row := range rows {
		if top < 0 && strings.Contains(row, "╭") {
			top = i
		}
		if strings.Contains(row, "╰") {
			bottom = i
		}
	}
	if top < 0 || bottom < 0 {
		t.Fatalf("floating palette borders missing:\n%s", paletteFrame)
	}
	boxH := bottom - top + 1
	if wantTop := (24 - boxH) / 2; top != wantTop {
		t.Errorf("palette modal centered top=%d, want %d (boxH=%d)", top, wantTop, boxH)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.PaletteOpen() || m.ModeName() != "list" {
		t.Fatalf("Esc did not close palette: open=%v mode=%q", m.PaletteOpen(), m.ModeName())
	}

	// Ctrl+P opens the palette from anywhere.
	m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	if !m.PaletteOpen() || m.ModeName() != "palette" {
		t.Fatalf("Ctrl+P palette open=%v mode=%q", m.PaletteOpen(), m.ModeName())
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	// Ctrl+G c opens 4 Settings and Esc returns to the previous tab (Logs).
	m.Update(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	m.Update(keyPress("c", 'c'))
	if m.ModeName() != "settings" {
		t.Fatalf("Ctrl+G c -> ModeName %q, want settings", m.ModeName())
	}
	if frame := m.RenderPlainOrStyled(); !strings.Contains(frame, "Appearance") {
		t.Fatalf("Ctrl+G c frame missing Settings content:\n%s", frame)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.ModeName() != "list" {
		t.Fatalf("Esc from Settings returned to %q, want list", m.ModeName())
	}
	if frame := m.RenderPlainOrStyled(); !strings.Contains(frame, "login failure") {
		t.Fatalf("Logs frame missing after Esc from Settings:\n%s", frame)
	}
}

func fixtureSession(t *testing.T) *roscope.Session {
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
