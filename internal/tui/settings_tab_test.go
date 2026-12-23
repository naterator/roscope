//go:build !plan9

package tui

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/naterator/roscope/internal/theme"
	"github.com/naterator/roscope/pkg/roscope"
)

func settingsTabTestAssertFrame(t *testing.T, name string, lines []string, w, h int, noColor bool) {
	t.Helper()
	if len(lines) != h {
		t.Fatalf("%s: height=%d, want %d", name, len(lines), h)
	}
	frame := strings.Join(lines, "\n")
	for i, line := range lines {
		if cw := ansi.StringWidth(line); cw != w {
			t.Errorf("%s: row %d width=%d, want %d: %q", name, i, cw, w, line)
		}
	}
	if noColor && strings.Contains(frame, "\x1b[") {
		t.Errorf("%s: NoColor frame contains ANSI escapes: %q", name, frame)
	}
}

func settingsTabTestCtrl(r rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: r, Mod: tea.ModCtrl}
}

func settingsTabTestFindRow(t *testing.T, rows []settingsRow, key string) settingsRow {
	t.Helper()
	for _, r := range rows {
		if r.key == key {
			return r
		}
	}
	t.Fatalf("settings row %q not found in %+v", key, rows)
	return settingsRow{}
}

func TestSettingsTabGroupsRowsAndGeometry(t *testing.T) {
	cfgPath, s := syntheticConfigAndSession(t)
	colorModel := NewModel(context.Background(), Options{
		Session:    s,
		ConfigPath: cfgPath,
		ThemeID:    "default",
		ColorMode:  "always",
		Profile:    colorprofile.TrueColor,
	})
	defer colorModel.cancel()
	colorModel.openSettings(false)

	rows := colorModel.settingsRows()
	if len(rows) < 8 {
		t.Fatalf("expected grouped home settings rows, got %+v", rows)
	}
	if rows[0].key != "theme" {
		t.Fatalf("Theme must stay at index 0 for existing navigation, got %q", rows[0].key)
	}
	wantGroups := []string{"Appearance", "Startup", "Telemetry & Graphs", "Advanced", "Files & Inputs"}
	for _, group := range wantGroups {
		found := false
		for _, r := range rows {
			if r.group == group {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing settings group %q in %+v", group, rows)
		}
	}
	themeRow := settingsTabTestFindRow(t, rows, "theme")
	if !strings.Contains(strings.ToLower(themeRow.value), "default") {
		t.Errorf("theme row value = %q, want effective default name", themeRow.value)
	}
	if got := settingsTabTestFindRow(t, rows, "color").value; got != "auto" {
		t.Errorf("color row value = %q, want auto", got)
	}
	if got := settingsTabTestFindRow(t, rows, "tui.default").value; got != "Disabled" {
		t.Errorf("tui.default row value = %q, want Disabled", got)
	}
	if got := settingsTabTestFindRow(t, rows, "metrics_interval").value; got != "2s" {
		t.Errorf("metrics_interval row value = %q, want 2s", got)
	}
	if got := settingsTabTestFindRow(t, rows, "@meta.config").value; got != cfgPath {
		t.Errorf("@meta.config value = %q, want %q", got, cfgPath)
	}
	if got := settingsTabTestFindRow(t, rows, "@meta.logdir").value; got != s.LogDir() {
		t.Errorf("@meta.logdir value = %q, want %q", got, s.LogDir())
	}
	if got := settingsTabTestFindRow(t, rows, "@meta.inputs").value; got != "file-based" {
		t.Errorf("@meta.inputs value = %q, want file-based", got)
	}

	sizes := []struct {
		name string
		w, h int
	}{
		{"40x12", 40, 12},
		{"80x24", 80, 24},
		{"120x40", 120, 40},
	}
	for _, noColor := range []bool{false, true} {
		m := colorModel
		if noColor {
			m = NewModel(context.Background(), Options{
				Session:    s,
				ConfigPath: cfgPath,
				NoColor:    true,
			})
			defer m.cancel()
			m.openSettings(false)
		}
		for _, sz := range sizes {
			// Top of the list: Appearance, Startup, and Telemetry & Graphs.
			m.settings.selected = 0
			lines := m.renderSettingsTab(sz.w, sz.h)
			modeName := "TrueColor"
			if noColor {
				modeName = "NoColor"
			}
			settingsTabTestAssertFrame(t, "settings tab "+modeName+" "+sz.name, lines, sz.w, sz.h, noColor)
			top := ansi.Strip(strings.Join(lines, "\n"))
			topWants := []string{
				"Settings", "Appearance", "Theme", "Color output", "Startup",
				"TUI by default", "Telemetry & Graphs",
			}
			if sz.w >= 80 {
				topWants = append(topWants, "Metrics poll interval")
			} else {
				topWants = append(topWants, "Metrics poll")
			}
			for _, want := range topWants {
				if !strings.Contains(top, want) {
					t.Errorf("settings tab %s %s top missing %q\n%s", modeName, sz.name, want, top)
				}
			}

			// Bottom of the list: Advanced and read-only Files & Inputs metadata.
			m.settings.selected = len(m.settingsRows()) - 1
			lines = m.renderSettingsTab(sz.w, sz.h)
			settingsTabTestAssertFrame(t, "settings tab bottom "+modeName+" "+sz.name, lines, sz.w, sz.h, noColor)
			bottom := ansi.Strip(strings.Join(lines, "\n"))
			bottomWants := []string{
				"Settings", "Advanced", "Files & Inputs",
				"Config file", "Log directory", "Inputs", "file-based",
			}
			if sz.w >= 80 {
				bottomWants = append(bottomWants, "View effective configuration")
			} else {
				bottomWants = append(bottomWants, "View effective")
			}
			for _, want := range bottomWants {
				if !strings.Contains(bottom, want) {
					t.Errorf("settings tab %s %s bottom missing %q\n%s", modeName, sz.name, want, bottom)
				}
			}
			if !strings.Contains(bottom, "›") {
				t.Errorf("settings tab %s %s missing selected-row marker\n%s", modeName, sz.name, bottom)
			}

			// Wide terminals show every group and metadata row together.
			if sz.w >= 80 {
				m.settings.selected = 0
				lines = m.renderSettingsTab(sz.w, sz.h)
				all := ansi.Strip(strings.Join(lines, "\n"))
				for _, want := range []string{
					"Appearance", "Startup", "Telemetry & Graphs", "Advanced",
					"Files & Inputs", "Config file", "Log directory", "Inputs",
				} {
					if !strings.Contains(all, want) {
						t.Errorf("settings tab %s %s missing %q\n%s", modeName, sz.name, want, all)
					}
				}
			}
		}
	}
}

func TestSettingsTabMetadataDefaultsAndFilter(t *testing.T) {
	m := NewModel(context.Background(), Options{NoColor: true})
	defer m.cancel()
	m.openSettings(false)
	rows := m.settingsRows()
	if got := settingsTabTestFindRow(t, rows, "@meta.config").value; got != "Not configured" {
		t.Errorf("@meta.config default = %q, want Not configured", got)
	}
	if got := settingsTabTestFindRow(t, rows, "@meta.logdir").value; got != "None (API-only)" {
		t.Errorf("@meta.logdir default = %q, want None (API-only)", got)
	}
	if got := settingsTabTestFindRow(t, rows, "@meta.inputs").value; got != "None" {
		t.Errorf("@meta.inputs default = %q, want None", got)
	}
	frame := ansi.Strip(strings.Join(m.renderSettingsTab(80, 24), "\n"))
	for _, want := range []string{"Not configured", "None (API-only)", "Inputs"} {
		if !strings.Contains(frame, want) {
			t.Errorf("default metadata frame missing %q\n%s", want, frame)
		}
	}

	// Filtering narrows rows and renders the subtle filter line; Enter on a
	// read-only metadata row is a safe no-op.
	m.settings.filter = "config"
	filtered := m.settingsRows()
	foundConfigMeta := false
	for _, r := range filtered {
		if r.key == "@meta.config" {
			foundConfigMeta = true
		}
	}
	if !foundConfigMeta {
		t.Fatalf("filter config omitted @meta.config: %+v", filtered)
	}
	for i, r := range filtered {
		if r.key == "@meta.config" {
			m.settings.selected = i
		}
	}
	filterFrame := ansi.Strip(strings.Join(m.renderSettingsTab(80, 24), "\n"))
	if !strings.Contains(filterFrame, "› config") {
		t.Errorf("settings tab missing subtle filter input line\n%s", filterFrame)
	}
	beforeView := m.settings.view
	beforeSelected := m.settings.selected
	m.settingsConfirm()
	if !m.SettingsOpen() || m.settings.view != beforeView || m.settings.selected != beforeSelected {
		t.Errorf("Enter on metadata row changed settings state: view=%s selected=%d", m.settings.view, m.settings.selected)
	}
	if m.settingsHasModal() {
		t.Error("metadata row must not open a modal")
	}
}

func TestSettingsModalThemePickerPreviewRollbackAndShape(t *testing.T) {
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
	m.openSettings(false)
	if m.settingsHasModal() {
		t.Fatal("settings home should not report an open modal")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.settings == nil || m.settings.view != "picker" || m.settings.key != "theme" {
		t.Fatalf("Enter on Theme did not open theme picker: %+v", m.settings)
	}
	if !m.settingsHasModal() {
		t.Fatal("settingsHasModal() = false inside picker")
	}

	for _, sz := range []struct {
		name string
		w, h int
	}{
		{"40x12", 40, 12},
		{"80x24", 80, 24},
		{"120x40", 120, 40},
	} {
		panel := m.renderSettingsModal(sz.w, sz.h)
		if panel == "" {
			t.Fatalf("%s: empty theme picker panel", sz.name)
		}
		lines := strings.Split(panel, "\n")
		maxH := (sz.h * 3) / 4
		if len(lines) > maxH {
			t.Errorf("%s: panel height=%d exceeds 75%% cap %d", sz.name, len(lines), maxH)
		}
		firstW := ansi.StringWidth(lines[0])
		if firstW <= 0 || firstW > sz.w {
			t.Errorf("%s: panel width=%d outside 1..%d", sz.name, firstW, sz.w)
		}
		for i, line := range lines {
			if cw := ansi.StringWidth(line); cw != firstW {
				t.Errorf("%s: panel row %d width=%d want %d", sz.name, i, cw, firstW)
			}
		}
		if !strings.Contains(panel, "\x1b[") {
			t.Errorf("%s: TrueColor theme picker missing ANSI styling", sz.name)
		}
		stripped := ansi.Strip(panel)
		for _, want := range []string{"Theme", "esc cancel", "Type to filter", "preview", "Enter save"} {
			if !strings.Contains(stripped, want) {
				t.Errorf("%s: theme picker missing %q\n%s", sz.name, want, stripped)
			}
		}
		if strings.Count(strings.ToLower(stripped), "esc cancel") != 1 {
			t.Errorf("%s: expected single esc cancel hint inside picker modal\n%s", sz.name, stripped)
		}
	}

	// Colored group headers: Dark/Light at the top of the theme list.
	panel := m.renderSettingsModal(40, 12)
	stripped := ansi.Strip(panel)
	if !strings.Contains(stripped, "Dark") || !strings.Contains(stripped, "Light") {
		t.Errorf("theme picker missing Dark/Light group headers\n%s", stripped)
	}
	// Swatch blocks appear beside unselected theme names in color mode.
	scDark, ok := theme.Lookup("default-dark")
	if !ok {
		t.Fatal("missing default-dark scheme")
	}
	swatch := m.settingsThemeSwatch(scDark, 4)
	if swatch == "" || !strings.Contains(swatch, "\x1b[") {
		t.Fatalf("expected colored swatch blocks, got %q", swatch)
	}
	if ansi.StringWidth(swatch) != 8 {
		t.Errorf("theme swatch width = %d, want 8 cells", ansi.StringWidth(swatch))
	}
	swatchRow := m.settingsModalOptionRow(settingsRow{
		key:    "default-dark",
		label:  "Default Dark",
		detail: "Glow-inspired bright headings on charcoal",
	}, false, 36)
	if !strings.Contains(swatchRow, swatch) {
		t.Fatalf("theme option row missing swatch blocks: %q", swatchRow)
	}
	if !strings.Contains(ansi.Strip(swatchRow), "Default Dark") {
		t.Errorf("theme option row missing label: %q", ansi.Strip(swatchRow))
	}
	selectedSwatchRow := m.settingsModalOptionRow(settingsRow{
		key:    "default-dark",
		label:  "Default Dark",
		detail: "Glow-inspired bright headings on charcoal",
	}, true, 36)
	if !strings.Contains(selectedSwatchRow, swatch) || !strings.Contains(ansi.Strip(selectedSwatchRow), "› Default Dark") {
		t.Errorf("selected theme option row missing swatch or marker: %q", selectedSwatchRow)
	}
	if cw := ansi.StringWidth(selectedSwatchRow); cw != 36 {
		t.Errorf("selected theme option row width = %d, want 36", cw)
	}
	darkHeader := m.settingsModalGroupHeader("Dark", 36)
	if !strings.Contains(darkHeader, "\x1b[") || !strings.Contains(ansi.Strip(darkHeader), "Dark") {
		t.Errorf("Dark group header not styled: %q", darkHeader)
	}
	lightHeader := m.settingsModalGroupHeader("Light", 36)
	terminalHeader := m.settingsModalGroupHeader("Terminal", 36)
	if darkHeader == lightHeader || lightHeader == terminalHeader || darkHeader == terminalHeader {
		t.Error("theme group headers should use distinct theme-coloured styles")
	}

	// Terminal group header appears when filtered to a terminal theme.
	m.settings.filter = "terminal-native"
	m.settings.selected = 0
	m.applySettingsPreview()
	termPanel := ansi.Strip(m.renderSettingsModal(40, 12))
	if !strings.Contains(termPanel, "Terminal") {
		t.Errorf("terminal theme filter missing Terminal group header\n%s", termPanel)
	}
	m.settings.filter = ""
	m.settings.selected = 0
	m.applySettingsPreview()

	// Moving down live-previews the next theme and repaints the Settings rows.
	beforeResolved := m.ResolvedThemeID()
	beforePanel := m.renderSettingsModal(80, 24)
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.ThemeID() != "default-light" || m.ResolvedThemeID() != "default-light" {
		t.Fatalf("live preview after two downs: id=%q resolved=%q", m.ThemeID(), m.ResolvedThemeID())
	}
	if beforeResolved == m.ResolvedThemeID() {
		t.Fatalf("live preview did not change theme from %q", beforeResolved)
	}
	afterPanel := m.renderSettingsModal(80, 24)
	if beforePanel == afterPanel {
		t.Error("theme picker panel did not repaint after live preview")
	}
	settingsRowsFrame := ansi.Strip(strings.Join(m.renderSettingsTab(80, 24), "\n"))
	if !strings.Contains(settingsRowsFrame, "Default Light") {
		t.Errorf("underlying Settings tab did not repaint with previewed theme\n%s", settingsRowsFrame)
	}
	// The modal panel composes cleanly over the full underlying TUI via scrim.
	base := m.RenderPlainOrStyled()
	composed := compositeModal(base, afterPanel, 80, 24, m.theme.ScrimBG, m.theme.ScrimFG, m.theme.NoColor)
	settingsTabTestAssertFrame(t, "composited settings picker", strings.Split(composed, "\n"), 80, 24, false)
	if !strings.Contains(ansi.Strip(composed), "Theme") {
		t.Error("composited picker frame missing modal panel")
	}

	// Esc restores the exact prior appearance with zero disk writes.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.SettingsOpen() || m.settings == nil || m.settings.view != "home" || m.settingsHasModal() {
		t.Fatalf("Esc did not return picker to Settings home: %+v", m.settings)
	}
	if m.ThemeID() != "default" || m.ResolvedThemeID() != "default-dark" || m.ColorMode() != "always" {
		t.Fatalf("Esc did not restore prior appearance: theme=%q resolved=%q color=%q", m.ThemeID(), m.ResolvedThemeID(), m.ColorMode())
	}
	afterCancel, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterCancel) != string(origBytes) {
		t.Fatal("Esc from theme picker modified config on disk")
	}

	// Direct :themes opens the floating picker and Esc closes it with zero writes.
	m.openSettings(true)
	if m.settings == nil || m.settings.view != "picker" || !m.settingsHasModal() {
		t.Fatalf("direct :themes did not open picker: %+v", m.settings)
	}
	m.Update(tea.PasteMsg{Content: "dracula"})
	if m.ResolvedThemeID() != "dracula" {
		t.Fatalf("direct picker preview = %q, want dracula", m.ResolvedThemeID())
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.SettingsOpen() || m.ResolvedThemeID() != "default-dark" {
		t.Fatalf("direct picker Esc: open=%v resolved=%q", m.SettingsOpen(), m.ResolvedThemeID())
	}
	afterDirectCancel, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterDirectCancel) != string(origBytes) {
		t.Fatal("Esc from direct :themes picker modified config on disk")
	}
}

func TestSettingsModalNoColorAndMetricsIntervalPersistence(t *testing.T) {
	cfgPath, s := syntheticConfigAndSession(t)
	origBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	comment := "# User custom comment must survive settings writes"
	if !strings.Contains(string(origBytes), comment) {
		t.Fatal("synthetic config missing expected comment")
	}

	noColorModel := NewModel(context.Background(), Options{
		Session:    s,
		ConfigPath: cfgPath,
		NoColor:    true,
	})
	defer noColorModel.cancel()
	noColorModel.openSettings(false)
	noColorModel.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	plainPanel := noColorModel.renderSettingsModal(80, 24)
	if plainPanel == "" || strings.Contains(plainPanel, "\x1b[") {
		t.Fatalf("NoColor picker panel must be non-empty and ANSI-free: %q", plainPanel)
	}
	plainLines := strings.Split(plainPanel, "\n")
	if len(plainLines) > (24*3)/4 {
		t.Errorf("NoColor picker height=%d exceeds 75%% cap", len(plainLines))
	}
	plainW := ansi.StringWidth(plainLines[0])
	for i, line := range plainLines {
		if cw := ansi.StringWidth(line); cw != plainW {
			t.Errorf("NoColor picker row %d width=%d want %d", i, cw, plainW)
		}
	}
	noColorModel.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	m := NewModel(context.Background(), Options{
		Session:    s,
		ConfigPath: cfgPath,
		ThemeID:    "default",
		ColorMode:  "always",
		Profile:    colorprofile.TrueColor,
	})
	defer m.cancel()
	m.openSettings(false)
	rows := m.settingsRows()
	metricsIdx := -1
	for i, r := range rows {
		if r.key == "metrics_interval" {
			metricsIdx = i
			break
		}
	}
	if metricsIdx < 0 {
		t.Fatal("metrics_interval row missing from Settings")
	}
	m.settings.selected = metricsIdx
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.settings == nil || m.settings.view != "picker" || m.settings.key != "metrics_interval" {
		t.Fatalf("Enter on Metrics poll interval did not open picker: %+v", m.settings)
	}
	m.Update(tea.PasteMsg{Content: "5s"})
	opts := m.settingsRows()
	if len(opts) != 1 || opts[0].key != "5s" {
		t.Fatalf("filtered metrics options = %+v, want only 5s", opts)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.settings == nil || m.settings.view != "home" {
		t.Fatalf("saving metrics_interval did not return home: %+v", m.settings)
	}
	if m.settings.selected != metricsIdx {
		t.Errorf("home selection after save = %d, want %d", m.settings.selected, metricsIdx)
	}
	if m.graphs == nil || m.graphs.pollInterval != 5*time.Second {
		t.Errorf("graphs.pollInterval = %v, want 5s after save", m.graphs.pollInterval)
	}
	saved, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), comment) {
		t.Fatalf("saving metrics_interval dropped YAML comment:\n%s", saved)
	}
	if !strings.Contains(string(saved), "metrics_interval: 5s") {
		t.Fatalf("saved config missing metrics_interval: 5s:\n%s", saved)
	}

	// Ctrl+R on the highlighted Metrics poll interval resets it to default and
	// updates the live Graphs cadence while preserving comments.
	m.Update(settingsTabTestCtrl('r'))
	if m.graphs.pollInterval != 2*time.Second {
		t.Errorf("graphs.pollInterval after reset = %v, want 2s", m.graphs.pollInterval)
	}
	resetBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(resetBytes), comment) {
		t.Fatalf("resetting metrics_interval dropped YAML comment:\n%s", resetBytes)
	}
	if strings.Contains(string(resetBytes), "metrics_interval:") {
		t.Fatalf("reset left metrics_interval in config:\n%s", resetBytes)
	}

	// Effective configuration opens a floating scrollable YAML modal and Enter
	// returns to Settings home without touching disk.
	rows = m.settingsRows()
	renderIdx := -1
	for i, r := range rows {
		if r.key == "@render" {
			renderIdx = i
			break
		}
	}
	if renderIdx < 0 {
		t.Fatal("@render row missing")
	}
	m.settings.selected = renderIdx
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.settings == nil || m.settings.view != "render" || !m.settingsHasModal() {
		t.Fatalf("Enter on View effective configuration did not open render modal: %+v", m.settings)
	}
	renderedAll := strings.Join(m.settings.renderedLines, "\n")
	for _, want := range []string{"theme:", "metrics_interval:", comment} {
		if !strings.Contains(renderedAll, want) {
			t.Errorf("effective render missing %q:\n%s", want, renderedAll)
		}
	}
	renderPanel := m.renderSettingsModal(100, 28)
	renderLines := strings.Split(renderPanel, "\n")
	if len(renderLines) > (28*3)/4 {
		t.Errorf("render modal height=%d exceeds 75%% cap", len(renderLines))
	}
	renderW := ansi.StringWidth(renderLines[0])
	pickerW, _, _ := settingsModalWidth(100)
	if renderW <= pickerW || renderW < 80 {
		t.Errorf("effective config modal width=%d should be wider than picker (%d) and >= 80 at w=100", renderW, pickerW)
	}
	if !strings.Contains(renderPanel, "\x1b[") {
		t.Error("effective config modal missing YAML syntax highlighting ANSI styles")
	}
	renderPlain := ansi.Strip(renderPanel)
	for _, want := range []string{"Effective Configuration", "esc back", "theme:"} {
		if !strings.Contains(renderPlain, want) {
			t.Errorf("render modal missing %q\n%s", want, renderPlain)
		}
	}
	if got := strings.Count(strings.ToLower(renderPlain), "esc back"); got != 1 {
		t.Errorf("effective config modal showed 'esc back' %d times, want 1\n%s", got, renderPlain)
	}

	// End-to-end scrolling through RenderPlainOrStyled must preserve scroll
	// position across backdrop renders (regression: renderSettingsTab used to
	// overwrite s.scroll on every frame).
	m.width, m.height = 100, 24
	beforeFull := ansi.Strip(m.RenderPlainOrStyled())
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	afterDown := ansi.Strip(m.RenderPlainOrStyled())
	if m.settings.scroll != 2 {
		t.Fatalf("scroll after 2 KeyDown + RenderPlainOrStyled = %d, want 2", m.settings.scroll)
	}
	if beforeFull == afterDown {
		t.Errorf("effective config modal did not advance after KeyDown")
	}
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	_ = m.RenderPlainOrStyled()
	if m.settings.scroll != 3 {
		t.Fatalf("scroll after MouseWheelDown + RenderPlainOrStyled = %d, want 3", m.settings.scroll)
	}
	// Jump to bottom ('G') to reveal trailing UI preferences, then top ('g').
	m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	renderBottom := ansi.Strip(m.RenderPlainOrStyled())
	if !strings.Contains(renderBottom, "metrics_interval:") || !strings.Contains(renderBottom, "tui:") {
		t.Errorf("scrolled effective render missing metrics_interval/tui\n%s", renderBottom)
	}
	m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	_ = m.RenderPlainOrStyled()
	if m.settings.scroll != 0 {
		t.Errorf("scroll after 'g' = %d, want 0", m.settings.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.settings == nil || m.settings.view != "home" || m.settingsHasModal() {
		t.Fatalf("Enter in render modal did not return home: %+v", m.settings)
	}
	afterRender, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterRender) != string(resetBytes) {
		t.Fatal("viewing effective configuration modified config on disk")
	}
}

func settingsTabTestSeedHealth(t *testing.T, s *roscope.Session, health []roscope.InputHealth) {
	t.Helper()
	v := reflect.ValueOf(s).Elem().FieldByName("lastHealth")
	if !v.IsValid() || !v.CanAddr() {
		t.Fatal("unable to address Session.lastHealth for deterministic test seeding")
	}
	reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem().Set(reflect.ValueOf(health))
}

func TestSourcesTabHealthStatesErrorsAndGeometry(t *testing.T) {
	cfgPath, s := syntheticConfigAndSession(t)
	t0 := time.Date(2026, 12, 20, 10, 12, 0, 0, time.UTC)
	t1 := time.Date(2026, 12, 20, 10, 42, 11, 0, time.UTC)
	longTLS := "x509: certificate signed by unknown authority while verifying router endpoint with long diagnostic detail spanning multiple wrapped lines"
	health := []roscope.InputHealth{
		{
			Name:          "edge-a-api",
			Type:          roscope.InputRouterOSAPI,
			Router:        "edge-a",
			State:         "connected",
			EarliestEvent: t0,
			LastEvent:     t1,
			GapCount:      2,
			DroppedCount:  1,
		},
		{
			Name:      "edge-b-rest",
			Type:      roscope.InputRouterOSREST,
			Router:    "edge-b",
			State:     "reconnecting",
			LastError: "dial tcp 192.0.2.10:443: i/o timeout",
		},
		{
			Name:      "edge-c-api",
			Type:      roscope.InputRouterOSAPI,
			Router:    "edge-c",
			State:     "tls-error",
			LastError: longTLS,
		},
		{
			Name:      "edge-d-file",
			Type:      roscope.InputFile,
			Router:    "edge-d",
			State:     "offline",
			LastError: "file not found: /var/log/edge-d.log",
		},
		{
			Name:  "local-file",
			Type:  roscope.InputFile,
			State: "ready",
		},
	}
	settingsTabTestSeedHealth(t, s, health)
	if got := s.InputHealth(); len(got) != len(health) || got[2].State != "tls-error" {
		t.Fatalf("seeded InputHealth = %+v", got)
	}

	colorModel := NewModel(context.Background(), Options{
		Session:    s,
		ConfigPath: cfgPath,
		ThemeID:    "default",
		ColorMode:  "always",
		Profile:    colorprofile.TrueColor,
	})
	defer colorModel.cancel()
	colorModel.mode = modeSources
	colorModel.activeTab = tabSources
	colorModel.diagnostics = []roscope.SourceDiagnostic{
		{Kind: "partial-history", File: "edge-a-api", Message: "partial history warning should be hidden"},
		{Kind: "auth", File: "edge-c-api", Message: "authentication failed for edge-c"},
		{Kind: "missing", File: "/var/log/edge-d.log", Message: "log file not found"},
	}

	sizes := []struct {
		name string
		w, h int
	}{
		{"40x12", 40, 12},
		{"80x24", 80, 24},
		{"120x40", 120, 40},
	}
	for _, noColor := range []bool{false, true} {
		m := colorModel
		if noColor {
			m = NewModel(context.Background(), Options{
				Session:    s,
				ConfigPath: cfgPath,
				NoColor:    true,
			})
			defer m.cancel()
			m.mode = modeSources
			m.activeTab = tabSources
			m.diagnostics = colorModel.diagnostics
		}
		modeName := "TrueColor"
		if noColor {
			modeName = "NoColor"
		}
		for _, sz := range sizes {
			var combined []string
			rawCombined := make([]string, 0, 8)
			allLines := m.sourcesTabLines(max(1, sz.w-2))
			visible := max(1, sz.h-1)
			scrollPositions := make([]int, 0, 8)
			for pos := 0; pos < len(allLines); pos += max(1, visible-1) {
				scrollPositions = append(scrollPositions, pos)
			}
			scrollPositions = append(scrollPositions, 1<<20)
			for idx, scroll := range scrollPositions {
				m.sourcesScroll = scroll
				lines := m.renderSourcesTab(sz.w, sz.h)
				settingsTabTestAssertFrame(t, "sources tab "+modeName+" "+sz.name, lines, sz.w, sz.h, noColor)
				raw := strings.Join(lines, "\n")
				plain := ansi.Strip(raw)
				combined = append(combined, plain)
				rawCombined = append(rawCombined, raw)
				if idx == 0 {
					for _, want := range []string{"Inputs & Router Health", "● connected", "edge-a"} {
						if !strings.Contains(plain, want) {
							t.Errorf("sources tab %s %s top missing %q\n%s", modeName, sz.name, want, plain)
						}
					}
				}
			}
			normalized := strings.Join(strings.Fields(strings.Join(combined, " ")), " ")
			for _, want := range []string{
				"Inputs & Router Health",
				"● connected", "edge-a", "buffer 10:12:00..10:42:11", "gaps=2", "dropped=1",
				"◌ reconnecting", "edge-b", "dial tcp 192.0.2.10:443: i/o timeout",
				"✕ tls-error", "edge-c", longTLS,
				"◌ offline", "edge-d", "file not found: /var/log/edge-d.log",
				"● ready", "local-file",
				"Recent Diagnostics", "[auth]", "[missing]",
				"authentication failed for edge-c", "log file not found",
			} {
				wantNorm := strings.Join(strings.Fields(want), " ")
				if !strings.Contains(normalized, wantNorm) {
					t.Errorf("sources tab %s %s missing %q across scroll frames\n%s", modeName, sz.name, want, normalized)
				}
			}
			if strings.Contains(normalized, "partial-history") || strings.Contains(normalized, "partial history warning") {
				t.Errorf("sources tab %s %s leaked partial-history diagnostic\n%s", modeName, sz.name, normalized)
			}
			if !noColor {
				rawAll := strings.Join(rawCombined, "\n")
				for _, styled := range []string{
					m.theme.RouterStyle("edge-a").Render("edge-a"),
					m.theme.StatusDotOK.Render("●"),
					m.theme.StatusDotWarn.Render("◌"),
					m.theme.StatusDotErr.Render("✕"),
					m.theme.OKText.Render("connected"),
					m.theme.WarnText.Render("reconnecting"),
					m.theme.ErrorText.Render("tls-error"),
				} {
					if !strings.Contains(rawAll, styled) {
						t.Errorf("sources tab TrueColor %s missing styled token %q", sz.name, ansi.Strip(styled))
					}
				}
			}
		}
	}

	// At 40x12 the long TLS error must wrap onto multiple ErrorText lines
	// without dropping any words.
	wrapped := sourcesWrapText(longTLS, max(8, 40-2-4))
	if len(wrapped) < 2 {
		t.Fatalf("long TLS error did not wrap at 40 columns: %q", wrapped)
	}
	if got, want := strings.Join(strings.Fields(strings.Join(wrapped, " ")), " "), strings.Join(strings.Fields(longTLS), " "); got != want {
		t.Errorf("wrapped TLS error dropped content:\n got: %s\nwant: %s", got, want)
	}
	allLines := colorModel.sourcesTabLines(38)
	for _, wl := range wrapped {
		needle := colorModel.theme.ErrorText.Render(wl)
		found := false
		for _, line := range allLines {
			if strings.Contains(line, needle) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("wrapped TLS error line %q missing ErrorText styling", wl)
		}
	}
}

func TestHighlightYAMLLine(t *testing.T) {
	colorTheme := BuildTheme(theme.Resolve("default-dark", true), false, colorprofile.TrueColor)
	noColorTheme := NewTheme(true)

	samples := []string{
		"# Resolved theme: default-dark",
		"version: 1",
		"clock_skew: 5s",
		"theme: default # inline comment",
		"header: '^(?P<timestamp>\\S+)'",
		"  - pattern: \"(?i)(https?://[^\\s?]+\\?)\"",
		"  - {level: CRIT, when: {topics: [critical]}}",
		"  default: false",
		"metrics_interval: off",
		"---",
		"",
	}

	for _, line := range samples {
		styled := highlightYAMLLine(line, colorTheme)
		if got := ansi.Strip(styled); got != line {
			t.Errorf("highlightYAMLLine altered text:\n got: %q\nwant: %q", got, line)
		}
		if line != "" && !strings.Contains(styled, "\x1b[") {
			t.Errorf("highlightYAMLLine emitted no ANSI styling for %q", line)
		}
		plain := highlightYAMLLine(line, noColorTheme)
		if plain != line || strings.Contains(plain, "\x1b[") {
			t.Errorf("highlightYAMLLine(NoColor) altered or styled %q -> %q", line, plain)
		}
	}

	// Verify distinct semantic styles for keys, strings, numbers, booleans, and comments.
	if got := highlightYAMLLine("# comment", colorTheme); !strings.Contains(got, colorTheme.Muted.Render("# comment")) {
		t.Errorf("comment not styled with Muted: %q", got)
	}
	if got := highlightYAMLLine("version: 1", colorTheme); !strings.Contains(got, colorTheme.Charts.RX.Render("version")) || !strings.Contains(got, colorTheme.WarnText.Render("1")) {
		t.Errorf("key/number styling unexpected: %q", got)
	}
	if got := highlightYAMLLine("header: 'abc'", colorTheme); !strings.Contains(got, colorTheme.OKText.Render("'abc'")) {
		t.Errorf("quoted string not styled with OKText: %q", got)
	}
	if got := highlightYAMLLine("  default: false", colorTheme); !strings.Contains(got, colorTheme.Charts.WG.Render("false")) {
		t.Errorf("boolean not styled with Charts.WG: %q", got)
	}
}
