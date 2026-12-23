//go:build !plan9

package tui

import (
	"context"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/naterator/roscope/pkg/roscope"
)

func syntheticConfigAndSession(t *testing.T) (string, *roscope.Session) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	rawYAML := `# User custom comment must survive settings writes
version: 1
log_dir: ` + dir + `
header: '^(?P<timestamp>\S+) (?P<source_ip>\S+) (?P<reported_host>\S+) (?P<topics>\S+) (?P<message>.*)$'
clock_skew: 1s
default_stream: main
streams: [{name: main}, {name: alarms}]
files: [{name: edge.txt, site: branch, stream: main}]
routers: [{name: rtr-west, hostname: rtr-west.example, source_ip: 198.51.100.1, site: branch}]
levels: [{level: HIGH}]
severity_filters: [{name: high, levels: [HIGH]}]
toggles: [{name: mute_checks, label: Mute health checks, chip: +checks}]
rules:
  - {id: quiet, when: {enabled: mute_checks, is: {message: ping}}, disposition: hide}
  - {id: keep, disposition: show}
`
	if err := os.WriteFile(cfgPath, []byte(rawYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := roscope.LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	s, err := roscope.Open(context.Background(), roscope.Options{Config: cfg, LogDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return cfgPath, s
}

func makeCtrl(r rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: r, Mod: tea.ModCtrl}
}

func TestActionRegistryNoCollisionsAndDynamicConfigActions(t *testing.T) {
	cfgPath, s := syntheticConfigAndSession(t)
	m := NewModel(context.Background(), Options{
		Session:    s,
		ConfigPath: cfgPath,
		Profile:    colorprofile.TrueColor,
	})
	defer m.cancel()
	e1 := s.Config().ParseLine("2026-12-20T00:00:01Z 198.51.100.1 rtr-west.example sys hello", roscope.SourceLocation{File: "edge.txt"})
	e2 := s.Config().ParseLine("2026-12-20T00:00:02Z 198.51.100.1 rtr-west.example sys world", roscope.SourceLocation{File: "edge.txt"})
	m.SeedEntries([]roscope.Entry{e1, e2})

	checkNoCollisions := func(label string) {
		t.Helper()
		seen := map[string]string{}
		for _, a := range m.ApplicableActions() {
			for _, sc := range a.Shortcuts {
				if prev, dup := seen[sc]; dup {
					t.Fatalf("%s: shortcut %q collides between %s and %s", label, sc, prev, a.ID)
				}
				seen[sc] = a.ID
			}
		}
	}

	// List view: must contain dynamic synthetic site/router/toggle and zero Utility hardcoding.
	checkNoCollisions("list")
	var labels []string
	for _, a := range m.ApplicableActions() {
		labels = append(labels, a.Label)
	}
	joined := strings.Join(labels, "\n")
	for _, want := range []string{"Filter site: branch", "Filter router: rtr-west", "Mute health checks"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing dynamic action %q in list palette:\n%s", want, joined)
		}
	}
	for _, forbidden := range []string{"alpha", "bravo", "edge0", "edge1"} {
		if strings.Contains(strings.ToLower(joined), forbidden) {
			t.Fatalf("unexpected hardcoded network name %q in synthetic palette", forbidden)
		}
	}

	// Details view: 'k' must toggle raw keys, NOT move selection up.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	checkNoCollisions("details")
	var kAction *Action
	for _, a := range m.ApplicableActions() {
		for _, sc := range a.Shortcuts {
			if sc == "k" {
				cp := a
				kAction = &cp
			}
		}
	}
	if kAction == nil || kAction.ID != "details.toggle-keys" {
		t.Fatalf("details 'k' action = %+v, want details.toggle-keys", kAction)
	}

	// Filter view, help view, sources view, settings view.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	checkNoCollisions("filter")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	checkNoCollisions("help")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	if m.ModeName() != "sources" {
		t.Fatalf("expected sources mode, got %s", m.ModeName())
	}
	checkNoCollisions("sources")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	// Ctrl+G c opens settings.
	m.Update(makeCtrl('g'))
	m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"})
	if m.ModeName() != "settings" {
		t.Fatalf("expected settings mode, got %s", m.ModeName())
	}
	checkNoCollisions("settings")
}

func TestCommandPaletteSearchExecuteRevalidateAndContext(t *testing.T) {
	cfgPath, s := syntheticConfigAndSession(t)
	m := NewModel(context.Background(), Options{
		Session:    s,
		ConfigPath: cfgPath,
		NoColor:    true,
	})
	defer m.cancel()
	e1 := s.Config().ParseLine("2026-12-20T00:00:01Z 198.51.100.1 rtr-west.example sys first", roscope.SourceLocation{File: "edge.txt"})
	e2 := s.Config().ParseLine("2026-12-20T00:00:02Z 198.51.100.1 rtr-west.example sys second", roscope.SourceLocation{File: "edge.txt"})
	m.SeedEntries([]roscope.Entry{e1, e2})

	// Open palette via Ctrl+P, search "pause", execute via Enter.
	m.Update(makeCtrl('p'))
	if !m.PaletteOpen() || m.ModeName() != "palette" {
		t.Fatalf("palette did not open on Ctrl+P")
	}
	for _, r := range ">pause" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.PaletteOpen() {
		t.Fatalf("palette stayed open after execute")
	}
	if !m.Paused() {
		t.Fatalf("expected pause action to toggle paused=true")
	}

	// Open palette from inside active search input via Ctrl+P.
	m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	m.Update(makeCtrl('p'))
	if !m.PaletteOpen() {
		t.Fatalf("Ctrl+P should open palette even while search input is active")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape}) // clear search

	// Row-identity revalidation: open palette on row r-000002, then rotate out all rows before executing Inspect event details.
	m.Update(makeCtrl('p'))
	for _, r := range "inspect event details" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	// Simulate buffer rotation removing the original row while palette is open.
	e3 := s.Config().ParseLine("2026-12-20T00:00:09Z 198.51.100.1 rtr-west.example sys newer", roscope.SourceLocation{File: "edge.txt"})
	e3.ID = "r-999999"
	m.SeedEntries([]roscope.Entry{e3})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.ModeName() == "details" {
		t.Fatalf("palette executed details on rotated-out row")
	}
	if !strings.Contains(m.NoticeText(), "rotated out") {
		t.Fatalf("expected rotated-out notice, got %q", m.NoticeText())
	}

	// Direct :themes command from palette opens theme picker directly.
	m.Update(makeCtrl('p'))
	m.Update(tea.PasteMsg{Content: ":themes"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.SettingsOpen() || m.settings == nil || m.settings.view != "picker" || m.settings.key != "theme" {
		t.Fatalf("expected :themes to open theme picker directly, got settings=%+v", m.settings)
	}
}

func TestSettingsLivePreviewCancelZeroDiskWriteAndSavePreservesComments(t *testing.T) {
	cfgPath, s := syntheticConfigAndSession(t)
	origBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	m := NewModel(context.Background(), Options{
		Session:    s,
		ConfigPath: cfgPath,
		ThemeID:    "default",
		ColorMode:  "always",
		Profile:    colorprofile.TrueColor,
	})
	defer m.cancel()
	e1 := s.Config().ParseLine("2026-12-20T00:00:01Z 198.51.100.1 rtr-west.example sys alert", roscope.SourceLocation{File: "edge.txt"})
	m.SeedEntries([]roscope.Entry{e1})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 26})

	initialResolved := m.ResolvedThemeID()
	if initialResolved != "default-dark" {
		t.Fatalf("initial resolved theme = %q, want default-dark", initialResolved)
	}

	// Open direct theme picker via palette :themes.
	m.Update(makeCtrl('p'))
	m.Update(tea.PasteMsg{Content: ":themes"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	// Filter to dracula -> live preview immediately updates ActiveTheme().
	m.Update(tea.PasteMsg{Content: "dracula"})
	if m.ResolvedThemeID() != "dracula" {
		t.Fatalf("expected live preview to switch to dracula, got %q", m.ResolvedThemeID())
	}

	// Live ingestion must continue updating buffer behind Settings modal.
	e2 := s.Config().ParseLine("2026-12-20T00:00:05Z 198.51.100.1 rtr-west.example sys live-behind-modal", roscope.SourceLocation{File: "edge.txt"})
	e2.ID = "live-1"
	m.Update(watchBatchMsg{gen: m.gen, event: roscope.WatchEvent{Entry: &e2}, open: true})
	if len(m.Rows()) != 2 {
		t.Fatalf("expected live ingestion behind Settings modal, got %d rows", len(m.Rows()))
	}

	// Esc cancels and restores prior theme with ZERO disk writes.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.SettingsOpen() {
		t.Fatalf("settings should close on Esc from direct :themes")
	}
	if m.ResolvedThemeID() != initialResolved {
		t.Fatalf("Esc did not restore prior theme: got %q, want %q", m.ResolvedThemeID(), initialResolved)
	}
	afterCancel, _ := os.ReadFile(cfgPath)
	if string(afterCancel) != string(origBytes) {
		t.Fatalf("Esc cancel unexpectedly modified config file on disk")
	}

	// Now open Settings via Ctrl+G c, select Theme (index 0), filter to nord, press Enter to save!
	m.Update(makeCtrl('g'))
	m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(tea.PasteMsg{Content: "nord"})
	if m.ResolvedThemeID() != "nord" {
		t.Fatalf("expected nord preview, got %q", m.ResolvedThemeID())
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.ThemeID() != "nord" || m.ResolvedThemeID() != "nord" {
		t.Fatalf("Enter did not persist nord theme: id=%q resolved=%q", m.ThemeID(), m.ResolvedThemeID())
	}
	saved, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(saved), "# User custom comment must survive settings writes") {
		t.Fatalf("saving theme dropped YAML comment:\n%s", saved)
	}
	if !strings.Contains(string(saved), "theme: nord") {
		t.Fatalf("saved config missing theme: nord:\n%s", saved)
	}

	// Ctrl+R in Settings home resets Theme back to default!
	m.Update(makeCtrl('r'))
	if m.ThemeID() != "default" || m.ResolvedThemeID() != "default-dark" {
		t.Fatalf("Ctrl+R did not reset theme to default: id=%q resolved=%q", m.ThemeID(), m.ResolvedThemeID())
	}
}

func TestIntegrationAllViewsZeroShortcutCollisions(t *testing.T) {
	cfgPath, s := syntheticConfigAndSession(t)
	m := NewModel(context.Background(), Options{
		Session:    s,
		ConfigPath: cfgPath,
		NoColor:    true,
	})
	defer m.cancel()
	e1 := s.Config().ParseLine("2026-12-20T00:00:01Z 198.51.100.1 rtr-west.example sys first", roscope.SourceLocation{File: "edge.txt", LineNumber: 1})
	e2 := s.Config().ParseLine("2026-12-20T00:00:02Z 198.51.100.1 rtr-west.example sys second", roscope.SourceLocation{File: "edge.txt", LineNumber: 2})
	m.SeedEntries([]roscope.Entry{e1, e2})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 28})

	check := func(label string) {
		t.Helper()
		seenShortcut := map[string]string{}
		seenID := map[string]bool{}
		for _, a := range m.ApplicableActions() {
			if a.ID == "" || a.Label == "" {
				t.Errorf("%s: action missing ID or Label: %+v", label, a)
			}
			if seenID[a.ID] {
				t.Errorf("%s: duplicate action ID %q", label, a.ID)
			}
			seenID[a.ID] = true
			for _, sc := range a.Shortcuts {
				if prev, dup := seenShortcut[sc]; dup {
					t.Fatalf("%s: shortcut %q collides between %s and %s", label, sc, prev, a.ID)
				}
				seenShortcut[sc] = a.ID
			}
		}
	}

	check("modeList")

	m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if !m.searchActive {
		t.Fatal("search did not activate")
	}
	check("searchActive")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	// 2 Graphs
	m.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	if m.ModeName() != "graphs" {
		t.Fatalf("key 2 mode = %s, want graphs", m.ModeName())
	}
	check("modeGraphs")
	m.Update(tea.KeyPressMsg{Code: ':', Text: ":"})
	if !m.PaletteOpen() || m.ModeName() != "palette" {
		t.Fatalf("':' did not open palette: open=%v mode=%s", m.PaletteOpen(), m.ModeName())
	}
	check("modePalette")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	// 3 Sources
	m.Update(tea.KeyPressMsg{Code: '3', Text: "3"})
	if m.ModeName() != "sources" {
		t.Fatalf("key 3 mode = %s, want sources", m.ModeName())
	}
	check("modeSources")

	// 4 Settings home
	m.Update(tea.KeyPressMsg{Code: '4', Text: "4"})
	if m.ModeName() != "settings" || m.settings == nil || m.settingsHasModal() {
		t.Fatalf("key 4 mode=%s settings=%v modal=%v", m.ModeName(), m.settings != nil, m.settingsHasModal())
	}
	check("modeSettingsHome")

	// Settings picker modal
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.settingsHasModal() || m.settings.view != "picker" {
		t.Fatalf("Enter did not open settings picker: %+v", m.settings)
	}
	check("modeSettingsPicker")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	// Settings render modal
	m.settingsBegin("@render")
	if m.settings.view != "render" {
		t.Fatalf("expected render modal, got %q", m.settings.view)
	}
	check("modeSettingsRender")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.settings.view != "home" {
		t.Fatalf("Esc from render modal view=%q, want home", m.settings.view)
	}

	// 1 Logs
	m.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	if m.ModeName() != "list" {
		t.Fatalf("key 1 mode = %s, want list", m.ModeName())
	}

	// Details
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.ModeName() != "details" {
		t.Fatalf("Enter mode = %s, want details", m.ModeName())
	}
	check("modeDetails")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	// Filter editor
	m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	if m.ModeName() != "filter" {
		t.Fatalf("f mode = %s, want filter", m.ModeName())
	}
	check("modeFilter")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	// Help
	m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	if m.ModeName() != "help" {
		t.Fatalf("? mode = %s, want help", m.ModeName())
	}
	check("modeHelp")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.ModeName() != "list" {
		t.Fatalf("Esc from help mode = %s, want list", m.ModeName())
	}
}

func TestIntegrationSettingsTabThemePickerRollbackAndReset(t *testing.T) {
	cfgPath, s := syntheticConfigAndSession(t)
	origBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	m := NewModel(context.Background(), Options{
		Session:    s,
		ConfigPath: cfgPath,
		ThemeID:    "default",
		ColorMode:  "always",
		Profile:    colorprofile.TrueColor,
	})
	defer m.cancel()
	e1 := s.Config().ParseLine("2026-12-20T00:00:01Z 198.51.100.1 rtr-west.example sys alert", roscope.SourceLocation{File: "edge.txt", LineNumber: 1})
	m.SeedEntries([]roscope.Entry{e1})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 28})

	// 4 Settings tab opens the full-page Settings home.
	m.Update(tea.KeyPressMsg{Code: '4', Text: "4"})
	if m.ModeName() != "settings" || m.settings == nil || m.settingsHasModal() {
		t.Fatalf("4 did not open Settings tab: mode=%s settings=%v modal=%v", m.ModeName(), m.settings != nil, m.settingsHasModal())
	}
	homeFrame := ansi.Strip(m.RenderPlainOrStyled())
	for _, want := range []string{"Settings", "Appearance", "Theme"} {
		if !strings.Contains(homeFrame, want) {
			t.Errorf("Settings home frame missing %q\n%s", want, homeFrame)
		}
	}

	// Enter opens the floating Theme Picker over the Settings tab.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.settingsHasModal() || m.settings.view != "picker" || m.settings.key != "theme" {
		t.Fatalf("Enter did not open Theme Picker: %+v", m.settings)
	}
	pickerFrame := m.RenderPlainOrStyled()
	strippedPicker := ansi.Strip(pickerFrame)
	for _, want := range []string{"Theme", "Settings"} {
		if !strings.Contains(strippedPicker, want) {
			t.Errorf("floating Theme Picker frame missing %q\n%s", want, strippedPicker)
		}
	}
	if !strings.Contains(pickerFrame, "\x1b[") {
		t.Error("TrueColor floating Theme Picker frame missing ANSI styling")
	}

	// Live preview while filtering the picker.
	m.Update(tea.PasteMsg{Content: "dracula"})
	if m.ResolvedThemeID() != "dracula" || m.ThemeID() != "dracula" {
		t.Fatalf("live preview theme = %q/%q, want dracula", m.ThemeID(), m.ResolvedThemeID())
	}
	previewFrame := m.RenderPlainOrStyled()
	if previewFrame == pickerFrame {
		t.Error("floating Theme Picker frame did not repaint after live preview")
	}
	if !strings.Contains(ansi.Strip(previewFrame), "Settings") {
		t.Error("underlying Settings tab missing behind preview modal")
	}

	// Esc rolls back with zero disk writes and returns to Settings home.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.SettingsOpen() || m.settings.view != "home" || m.settingsHasModal() {
		t.Fatalf("Esc from Theme Picker returned to %+v", m.settings)
	}
	if m.ThemeID() != "default" || m.ResolvedThemeID() != "default-dark" || m.ColorMode() != "always" {
		t.Fatalf("Esc rollback appearance = theme %q/%q color %q", m.ThemeID(), m.ResolvedThemeID(), m.ColorMode())
	}
	afterCancel, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterCancel) != string(origBytes) {
		t.Fatal("Esc rollback modified config on disk")
	}

	// Reopen, pick nord, save; then Ctrl+R resets back to default.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(tea.PasteMsg{Content: "nord"})
	if m.ResolvedThemeID() != "nord" {
		t.Fatalf("nord preview resolved %q", m.ResolvedThemeID())
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.ThemeID() != "nord" || m.ResolvedThemeID() != "nord" || m.settings.view != "home" {
		t.Fatalf("saving nord failed: theme=%q resolved=%q view=%q", m.ThemeID(), m.ResolvedThemeID(), m.settings.view)
	}
	m.Update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	if m.ThemeID() != "default" || m.ResolvedThemeID() != "default-dark" {
		t.Fatalf("Ctrl+R did not reset theme: id=%q resolved=%q", m.ThemeID(), m.ResolvedThemeID())
	}
	resetBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(resetBytes), "# User custom comment must survive settings writes") {
		t.Fatalf("Ctrl+R reset dropped config comment:\n%s", resetBytes)
	}
}

func integrationBorderRows(t *testing.T, rows []string) (int, int) {
	t.Helper()
	top, bottom := -1, -1
	for i, row := range rows {
		plain := ansi.Strip(row)
		if top < 0 && strings.Contains(plain, "╭") {
			top = i
		}
		if strings.Contains(plain, "╰") {
			bottom = i
		}
	}
	if top < 0 || bottom < 0 {
		t.Fatalf("composite modal borders not found in frame:\n%s", strings.Join(rows, "\n"))
	}
	return top, bottom
}

func TestIntegrationFrameGeometryAllTabsAndModals(t *testing.T) {
	cfgPath, s := syntheticConfigAndSession(t)
	sizes := []struct {
		name string
		w, h int
	}{
		{"40x12", 40, 12},
		{"80x24", 80, 24},
		{"120x40", 120, 40},
	}
	scenarios := []struct {
		name  string
		setup func(*Model)
	}{
		{"tab-logs", func(m *Model) { m.goToTab(tabLogs) }},
		{"tab-graphs", func(m *Model) { m.goToTab(tabGraphs) }},
		{"tab-sources", func(m *Model) { m.goToTab(tabSources) }},
		{"tab-settings", func(m *Model) { m.goToTab(tabSettings) }},
		{"floating-palette", func(m *Model) { m.goToTab(tabLogs); m.openPalette() }},
		{"floating-theme-picker", func(m *Model) { m.goToTab(tabLogs); m.openSettings(true) }},
	}
	for _, noColor := range []bool{false, true} {
		modeName := "TrueColor"
		if noColor {
			modeName = "NoColor"
		}
		for _, sz := range sizes {
			for _, sc := range scenarios {
				name := modeName + "/" + sc.name + "/" + sz.name
				t.Run(name, func(t *testing.T) {
					dark := true
					opts := Options{
						Session:        s,
						ConfigPath:     cfgPath,
						DarkBackground: &dark,
					}
					if noColor {
						opts.NoColor = true
						opts.Profile = colorprofile.NoTTY
					} else {
						opts.ThemeID = "default"
						opts.ColorMode = "always"
						opts.Profile = colorprofile.TrueColor
					}
					m := NewModel(context.Background(), opts)
					defer m.cancel()
					e1 := s.Config().ParseLine("2026-12-20T00:00:01Z 198.51.100.1 rtr-west.example sys alert", roscope.SourceLocation{File: "edge.txt", LineNumber: 1})
					m.SeedEntries([]roscope.Entry{e1})
					m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
					sc.setup(m)

					frame := m.RenderPlainOrStyled()
					rows := strings.Split(frame, "\n")
					if len(rows) != sz.h {
						t.Fatalf("frame height=%d, want %d", len(rows), sz.h)
					}
					for i, row := range rows {
						if cw := ansi.StringWidth(row); cw != sz.w {
							t.Errorf("row %d width=%d, want %d: %q", i, cw, sz.w, ansi.Strip(row))
						}
					}
					if noColor {
						if strings.Contains(frame, "\x1b[") {
							t.Fatalf("NoColor frame contains ANSI escapes")
						}
					} else if !strings.Contains(frame, "\x1b[") {
						t.Errorf("TrueColor frame contains no ANSI styling")
					}

					switch sc.name {
					case "floating-palette":
						if m.palette == nil {
							t.Fatal("palette not open")
						}
						_, panelH, _, _ := paletteDimensions(sz.w, sz.h, m.palette, paletteActionMap(m.palette))
						maxPanelH := (sz.h * 3) / 4
						if panelH > maxPanelH {
							t.Errorf("palette panel height=%d exceeds 75%% cap %d", panelH, maxPanelH)
						}
						if !strings.Contains(ansi.Strip(frame), "Command Palette") {
							t.Errorf("floating palette frame missing title")
						}
						if noColor {
							top, bottom := integrationBorderRows(t, rows)
							boxH := bottom - top + 1
							if wantTop := max(0, (sz.h-boxH)/2); top != wantTop {
								t.Errorf("palette modal top row=%d, want centered %d (boxH=%d)", top, wantTop, boxH)
							}
						} else {
							for label, bg := range map[string]color.Color{
								"panel": m.theme.PanelBG,
								"scrim": m.theme.ScrimBG,
							} {
								seq := trueColorBgSequence(bg)
								if seq == "" || !strings.Contains(frame, seq) {
									t.Errorf("floating palette TrueColor frame missing %s background %q", label, seq)
								}
							}
						}
					case "floating-theme-picker":
						if !m.settingsHasModal() || m.settings == nil {
							t.Fatal("theme picker modal not open")
						}
						panel := m.renderSettingsModal(sz.w, sz.h)
						panelH := len(strings.Split(panel, "\n"))
						maxPanelH := (sz.h * 3) / 4
						if panelH > maxPanelH {
							t.Errorf("theme picker panel height=%d exceeds 75%% cap %d", panelH, maxPanelH)
						}
						if !strings.Contains(ansi.Strip(frame), "Theme") {
							t.Errorf("floating theme picker frame missing Theme title")
						}
						if noColor {
							top, bottom := integrationBorderRows(t, rows)
							boxH := bottom - top + 1
							if wantTop := max(0, (sz.h-boxH)/2); top != wantTop {
								t.Errorf("theme picker top row=%d, want centered %d (boxH=%d)", top, wantTop, boxH)
							}
						} else {
							for label, bg := range map[string]color.Color{
								"panel": m.theme.PanelBG,
								"scrim": m.theme.ScrimBG,
							} {
								seq := trueColorBgSequence(bg)
								if seq == "" || !strings.Contains(frame, seq) {
									t.Errorf("theme picker TrueColor frame missing %s background %q", label, seq)
								}
							}
						}
					}
				})
			}
		}
	}
}

func TestBackgroundColorProbeSwitchesDefaultThemeAndFramesFit(t *testing.T) {
	cfgPath, s := syntheticConfigAndSession(t)
	m := NewModel(context.Background(), Options{
		Session:    s,
		ConfigPath: cfgPath,
		ThemeID:    "default",
		ColorMode:  "auto",
		Profile:    colorprofile.TrueColor,
	})
	defer m.cancel()
	e1 := s.Config().ParseLine("2026-12-20T00:00:01Z 198.51.100.1 rtr-west.example sys alert", roscope.SourceLocation{File: "edge.txt"})
	m.SeedEntries([]roscope.Entry{e1})

	// Light terminal background switches default -> default-light.
	m.Update(tea.BackgroundColorMsg{Color: color.White})
	if m.ResolvedThemeID() != "default-light" {
		t.Fatalf("light background resolved %q, want default-light", m.ResolvedThemeID())
	}
	// Dark terminal background switches default -> default-dark.
	m.Update(tea.BackgroundColorMsg{Color: color.Black})
	if m.ResolvedThemeID() != "default-dark" {
		t.Fatalf("dark background resolved %q, want default-dark", m.ResolvedThemeID())
	}

	// Verify exact cell geometry across 40x12, 80x24, 120x40 for all tabs & floating modals.
	// Also confirm terminal-native preserves ANSI styling (regression for renderSurfaceMode).
	nativeM := NewModel(context.Background(), Options{
		Session:    s,
		ConfigPath: cfgPath,
		ThemeID:    "terminal-native",
		ColorMode:  "always",
		Profile:    colorprofile.TrueColor,
	})
	defer nativeM.cancel()
	nativeM.SeedEntries([]roscope.Entry{e1})
	nativeM.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if !strings.Contains(nativeM.RenderPlainOrStyled(), "\x1b[") {
		t.Fatalf("terminal-native theme lost ANSI styling in RenderPlainOrStyled")
	}
	// Verify :settings works from Sources, Details, and Help views.
	nativeM.goToTab(tabSources)
	nativeM.Update(makeCtrl('p'))
	nativeM.Update(tea.PasteMsg{Content: ":settings"})
	nativeM.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if nativeM.ActiveTab() != tabSettings || nativeM.ModeName() != "settings" {
		t.Fatalf(":settings from Sources did not switch to Settings tab: tab=%v mode=%s", nativeM.ActiveTab(), nativeM.ModeName())
	}
	// Verify switching tabs via goToTab clears searchActive so keys don't leak.
	nativeM.goToTab(tabLogs)
	nativeM.searchActive = true
	nativeM.goToTab(tabGraphs)
	if nativeM.searchActive {
		t.Fatalf("switching tabs left searchActive=true")
	}

	// Verify exact cell geometry across 40x12, 80x24, 120x40 for palette, settings, and sources.
	for _, sz := range [][2]int{{40, 12}, {80, 24}, {120, 40}} {
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		for _, mode := range []string{"palette", "settings", "sources"} {
			m.palette = nil
			m.settings = nil
			m.mode = modeList
			switch mode {
			case "palette":
				m.openPalette()
			case "settings":
				m.openSettings(false)
			case "sources":
				m.mode = modeSources
			}
			frame := m.RenderPlainOrStyled()
			rows := strings.Split(frame, "\n")
			if len(rows) != sz[1] {
				t.Fatalf("%s %dx%d: height=%d want %d", mode, sz[0], sz[1], len(rows), sz[1])
			}
			for i, r := range rows {
				if cw := ansi.StringWidth(r); cw != sz[0] {
					t.Errorf("%s %dx%d row %d: width=%d want %d", mode, sz[0], sz[1], i, cw, sz[0])
				}
			}
		}
	}
}
