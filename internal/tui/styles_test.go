//go:build !plan9

package tui

import (
	"context"
	"image/color"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/naterator/roscope/internal/theme"
	"github.com/naterator/roscope/pkg/roscope"
)

type styleTestEntry struct {
	name  string
	style lipgloss.Style
}

func styleTestAllStyles(th Theme) []styleTestEntry {
	entries := []styleTestEntry{
		{"Header", th.Header},
		{"LiveBadge", th.LiveBadge},
		{"PauseBadge", th.PauseBadge},
		{"Rule", th.Rule},
		{"TableHead", th.TableHead},
		{"Selected", th.Selected},
		{"Muted", th.Muted},
		{"KeyHint", th.KeyHint},
		{"StatusBar", th.StatusBar},
		{"DialogBox", th.DialogBox},
		{"DialogHead", th.DialogHead},
		{"Highlight", th.Highlight},
		{"ErrorText", th.ErrorText},
		{"WarnText", th.WarnText},
		{"OKText", th.OKText},
		{"AuthText", th.AuthText},
		{"FlagText", th.FlagText},
		{"NormalText", th.NormalText},
		{"TabActive", th.TabActive},
		{"TabInactive", th.TabInactive},
		{"PanelTitle", th.PanelTitle},
		{"BrandIcon", th.BrandIcon},
		{"FieldLabel", th.FieldLabel},
		{"FieldValue", th.FieldValue},
		{"ModalBorder", th.ModalBorder},
		{"StatusDotOK", th.StatusDotOK},
		{"StatusDotWarn", th.StatusDotWarn},
		{"StatusDotErr", th.StatusDotErr},
		{"Charts.RX", th.Charts.RX},
		{"Charts.TX", th.Charts.TX},
		{"Charts.CPUOk", th.Charts.CPUOk},
		{"Charts.CPUWarn", th.Charts.CPUWarn},
		{"Charts.CPUCrit", th.Charts.CPUCrit},
		{"Charts.Mem", th.Charts.Mem},
		{"Charts.Flows", th.Charts.Flows},
		{"Charts.WiFi", th.Charts.WiFi},
		{"Charts.WG", th.Charts.WG},
		{"Charts.Err", th.Charts.Err},
		{"Charts.Axis", th.Charts.Axis},
		{"Charts.Muted", th.Charts.Muted},
		{"Charts.Title", th.Charts.Title},
	}
	for i, rs := range th.RouterColors {
		entries = append(entries, styleTestEntry{"RouterColors[" + string(rune('0'+i)) + "]", rs})
	}
	return entries
}

func styleTestHasANSI(s lipgloss.Style) bool {
	return strings.Contains(s.Render("x"), "\x1b[")
}

func TestBuildThemeAllSchemesSurfaceChromeAndCharts(t *testing.T) {
	schemes := theme.List()
	if len(schemes) != 39 {
		t.Fatalf("theme.List() returned %d schemes, want 39", len(schemes))
	}
	seen := make(map[string]bool, len(schemes)+3)
	var targets []theme.Scheme
	add := func(sc theme.Scheme) {
		if seen[sc.ID] {
			return
		}
		seen[sc.ID] = true
		targets = append(targets, sc)
	}
	for _, sc := range schemes {
		add(sc)
	}
	for _, id := range []string{theme.DefaultDarkID, theme.DefaultLightID, "terminal-native"} {
		sc, ok := theme.Lookup(id)
		if !ok {
			t.Fatalf("theme.Lookup(%q) failed", id)
		}
		add(sc)
	}

	for _, sc := range targets {
		sc := sc
		t.Run(sc.ID, func(t *testing.T) {
			th := BuildTheme(sc, false, colorprofile.TrueColor)
			if th.NoColor {
				t.Fatal("NoColor = true for color theme")
			}
			if th.SchemeID != sc.ID {
				t.Errorf("SchemeID = %q, want %q", th.SchemeID, sc.ID)
			}
			terminal := sc.ID == "terminal-native" || sc.Kind == "terminal"
			if terminal {
				if th.CanvasBG != nil || th.PanelBG != nil || th.FieldBG != nil || th.ScrimBG != nil || th.ScrimFG != nil || th.TextFG != nil {
					t.Errorf("terminal-native must inherit terminal surfaces, got canvas=%v panel=%v field=%v scrim=%v/%v text=%v",
						th.CanvasBG, th.PanelBG, th.FieldBG, th.ScrimBG, th.ScrimFG, th.TextFG)
				}
				if th.Charts.NoColor {
					t.Error("terminal-native Charts.NoColor = true, want false")
				}
				wantCodes := [6]string{"6", "2", "5", "3", "4", "1"}
				for i, code := range wantCodes {
					want := lipgloss.NewStyle().Foreground(lipgloss.Color(code)).Render("x")
					if got := th.RouterColors[i].Render("x"); got != want {
						t.Errorf("RouterColors[%d] = %q, want ANSI %s style %q", i, got, code, want)
					}
				}
				chartCodes := []struct {
					name string
					s    lipgloss.Style
					code string
				}{
					{"RX", th.Charts.RX, "6"},
					{"TX", th.Charts.TX, "2"},
					{"CPUOk", th.Charts.CPUOk, "2"},
					{"CPUWarn", th.Charts.CPUWarn, "3"},
					{"CPUCrit", th.Charts.CPUCrit, "1"},
					{"Mem", th.Charts.Mem, "5"},
					{"Flows", th.Charts.Flows, "6"},
					{"WiFi", th.Charts.WiFi, "5"},
					{"WG", th.Charts.WG, "6"},
					{"Err", th.Charts.Err, "1"},
				}
				for _, tc := range chartCodes {
					want := lipgloss.NewStyle().Foreground(lipgloss.Color(tc.code)).Render("x")
					if got := tc.s.Render("x"); got != want {
						t.Errorf("Charts.%s = %q, want ANSI %s style %q", tc.name, got, tc.code, want)
					}
				}
				if got := th.FieldValue.Render("x"); got != "x" {
					t.Errorf("terminal-native FieldValue = %q, want plain inherited terminal text", got)
				}
				for _, tc := range []styleTestEntry{
					{"TabActive", th.TabActive},
					{"TabInactive", th.TabInactive},
					{"PanelTitle", th.PanelTitle},
					{"BrandIcon", th.BrandIcon},
					{"FieldLabel", th.FieldLabel},
					{"ModalBorder", th.ModalBorder},
					{"StatusDotOK", th.StatusDotOK},
					{"StatusDotWarn", th.StatusDotWarn},
					{"StatusDotErr", th.StatusDotErr},
					{"Charts.Axis", th.Charts.Axis},
					{"Charts.Muted", th.Charts.Muted},
					{"Charts.Title", th.Charts.Title},
				} {
					if !styleTestHasANSI(tc.style) {
						t.Errorf("%s = %q, want ANSI style", tc.name, tc.style.Render("x"))
					}
				}
				return
			}

			surfaces := []struct {
				name string
				got  color.Color
				want string
			}{
				{"CanvasBG", th.CanvasBG, sc.Canvas()},
				{"PanelBG", th.PanelBG, sc.Panel()},
				{"FieldBG", th.FieldBG, sc.Field()},
				{"ScrimBG", th.ScrimBG, sc.ScrimBackground()},
				{"ScrimFG", th.ScrimFG, sc.ScrimForeground()},
				{"TextFG", th.TextFG, sc.Palette.Text},
			}
			for _, tc := range surfaces {
				want := hexToColor(tc.want)
				if want == nil {
					t.Fatalf("%s: scheme %s returned invalid hex %q", tc.name, sc.ID, tc.want)
				}
				if tc.got == nil || tc.got != want {
					t.Errorf("%s = %#v, want %#v (%s)", tc.name, tc.got, want, tc.want)
				}
			}
			if th.Charts.NoColor {
				t.Error("Charts.NoColor = true for color theme")
			}
			for _, tc := range []styleTestEntry{
				{"TabActive", th.TabActive},
				{"TabInactive", th.TabInactive},
				{"PanelTitle", th.PanelTitle},
				{"BrandIcon", th.BrandIcon},
				{"FieldLabel", th.FieldLabel},
				{"FieldValue", th.FieldValue},
				{"ModalBorder", th.ModalBorder},
				{"StatusDotOK", th.StatusDotOK},
				{"StatusDotWarn", th.StatusDotWarn},
				{"StatusDotErr", th.StatusDotErr},
				{"Charts.Axis", th.Charts.Axis},
				{"Charts.Muted", th.Charts.Muted},
				{"Charts.Title", th.Charts.Title},
			} {
				if !styleTestHasANSI(tc.style) {
					t.Errorf("%s = %q, want styled color output", tc.name, tc.style.Render("x"))
				}
			}

			cp := sc.ChartColors()
			chartPalette := []struct {
				name string
				got  lipgloss.Style
				hex  string
			}{
				{"RX", th.Charts.RX, cp.RX},
				{"TX", th.Charts.TX, cp.TX},
				{"CPUOk", th.Charts.CPUOk, cp.CPUOk},
				{"CPUWarn", th.Charts.CPUWarn, cp.CPUWarn},
				{"CPUCrit", th.Charts.CPUCrit, cp.CPUCrit},
				{"Mem", th.Charts.Mem, cp.Mem},
				{"Flows", th.Charts.Flows, cp.Flows},
				{"WiFi", th.Charts.WiFi, cp.WiFi},
				{"WG", th.Charts.WG, cp.WG},
				{"Err", th.Charts.Err, cp.Err},
			}
			for _, tc := range chartPalette {
				want := lipgloss.NewStyle().Foreground(lipgloss.Color(tc.hex)).Render("x")
				if got := tc.got.Render("x"); got != want {
					t.Errorf("Charts.%s = %q, want %q from %s", tc.name, got, want, tc.hex)
				}
			}
			for i, hex := range cp.RouterRing {
				want := lipgloss.NewStyle().Foreground(lipgloss.Color(hex)).Render("x")
				if got := th.RouterColors[i].Render("x"); got != want {
					t.Errorf("RouterColors[%d] = %q, want %q from %s", i, got, want, hex)
				}
			}
		})
	}
}

func TestBuildThemeNoColorIsAnsiFree(t *testing.T) {
	for _, sc := range theme.List() {
		sc := sc
		t.Run(sc.ID, func(t *testing.T) {
			for _, tc := range []struct {
				name string
				th   Theme
			}{
				{"flag", BuildTheme(sc, true, colorprofile.TrueColor)},
				{"ascii", BuildTheme(sc, false, colorprofile.ASCII)},
				{"notty", BuildTheme(sc, false, colorprofile.NoTTY)},
			} {
				th := tc.th
				if !th.NoColor {
					t.Errorf("%s: NoColor = false", tc.name)
				}
				if th.Profile != colorprofile.NoTTY {
					t.Errorf("%s: Profile = %v, want NoTTY", tc.name, th.Profile)
				}
				if th.CanvasBG != nil || th.PanelBG != nil || th.FieldBG != nil || th.ScrimBG != nil || th.ScrimFG != nil || th.TextFG != nil {
					t.Errorf("%s: NoColor surfaces must be nil, got canvas=%v panel=%v field=%v scrim=%v/%v text=%v",
						tc.name, th.CanvasBG, th.PanelBG, th.FieldBG, th.ScrimBG, th.ScrimFG, th.TextFG)
				}
				if !th.Charts.NoColor {
					t.Errorf("%s: Charts.NoColor = false", tc.name)
				}
				for _, st := range styleTestAllStyles(th) {
					out := st.style.Render("test")
					if out != "test" || strings.Contains(out, "\x1b[") {
						t.Errorf("%s: %s = %q, want plain %q", tc.name, st.name, out, "test")
					}
				}
				helpers := []styleTestEntry{
					{"RouterStyle", th.RouterStyle("edge-a.example.net")},
					{"CPUStyle", th.CPUStyle(85)},
					{"TempStyle", th.TempStyle(75)},
					{"RSSIStyle", th.RSSIStyle(-90)},
				}
				for _, h := range helpers {
					out := h.style.Render("test")
					if out != "test" || strings.Contains(out, "\x1b[") {
						t.Errorf("%s: %s = %q, want plain %q", tc.name, h.name, out, "test")
					}
				}
			}
		})
	}
}

func TestThemeStatusThresholdHelpers(t *testing.T) {
	dark, _ := theme.Lookup(theme.DefaultDarkID)
	light, _ := theme.Lookup(theme.DefaultLightID)
	native, _ := theme.Lookup("terminal-native")
	cases := []struct {
		name string
		th   Theme
	}{
		{"default-dark", BuildTheme(dark, false, colorprofile.TrueColor)},
		{"default-light", BuildTheme(light, false, colorprofile.TrueColor)},
		{"terminal-native", BuildTheme(native, false, colorprofile.TrueColor)},
		{"nocolor", BuildTheme(dark, true, colorprofile.TrueColor)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.th
			cpuCases := []struct {
				pct  float64
				want lipgloss.Style
			}{
				{-5, th.Charts.CPUOk},
				{0, th.Charts.CPUOk},
				{49.9, th.Charts.CPUOk},
				{50, th.Charts.CPUWarn},
				{79.9, th.Charts.CPUWarn},
				{80, th.Charts.CPUCrit},
				{100, th.Charts.CPUCrit},
				{150, th.Charts.CPUCrit},
			}
			for _, c := range cpuCases {
				if got, want := th.CPUStyle(c.pct).Render("●"), c.want.Render("●"); got != want {
					t.Errorf("CPUStyle(%v) = %q, want %q", c.pct, got, want)
				}
			}
			tempCases := []struct {
				tempC float64
				want  lipgloss.Style
			}{
				{0, th.Charts.CPUOk},
				{54.9, th.Charts.CPUOk},
				{55, th.Charts.CPUWarn},
				{69.9, th.Charts.CPUWarn},
				{70, th.Charts.CPUCrit},
				{95, th.Charts.CPUCrit},
			}
			for _, c := range tempCases {
				if got, want := th.TempStyle(c.tempC).Render("●"), c.want.Render("●"); got != want {
					t.Errorf("TempStyle(%v) = %q, want %q", c.tempC, got, want)
				}
			}
			rssiCases := []struct {
				dbm  int
				want lipgloss.Style
			}{
				{-30, th.Charts.CPUOk},
				{-60, th.Charts.CPUOk},
				{-61, th.Charts.CPUWarn},
				{-72, th.Charts.CPUWarn},
				{-73, th.Charts.CPUCrit},
				{-95, th.Charts.CPUCrit},
			}
			for _, c := range rssiCases {
				if got, want := th.RSSIStyle(c.dbm).Render("●"), c.want.Render("●"); got != want {
					t.Errorf("RSSIStyle(%d) = %q, want %q", c.dbm, got, want)
				}
			}
		})
	}

	// On color themes the three bands must actually be visually distinct.
	darkTheme := BuildTheme(dark, false, colorprofile.TrueColor)
	if darkTheme.Charts.CPUOk.Render("x") == darkTheme.Charts.CPUWarn.Render("x") ||
		darkTheme.Charts.CPUWarn.Render("x") == darkTheme.Charts.CPUCrit.Render("x") {
		t.Error("dark theme CPU ok/warn/crit styles must be distinct")
	}
}

func TestThemeRouterStyleDeterministic(t *testing.T) {
	ids := []string{theme.DefaultDarkID, theme.DefaultLightID, "dracula", "terminal-native"}
	names := []string{
		"",
		"edge-a.example.net",
		"edge-b.example.net",
		"edge-c.example.net",
		"core-west.example.net",
		"rtr-west",
	}
	for _, id := range ids {
		sc, ok := theme.Lookup(id)
		if !ok {
			t.Fatalf("theme.Lookup(%q) failed", id)
		}
		th := BuildTheme(sc, false, colorprofile.TrueColor)
		for _, name := range names {
			first := th.RouterStyle(name).Render(name)
			second := th.RouterStyle(name).Render(name)
			if first != second {
				t.Errorf("%s: RouterStyle(%q) not deterministic: %q != %q", id, name, first, second)
			}
			if !strings.Contains(first, "\x1b[") {
				t.Errorf("%s: RouterStyle(%q) = %q, want ANSI style", id, name, first)
			}
			matched := false
			for _, rc := range th.RouterColors {
				if rc.Render(name) == first {
					matched = true
					break
				}
			}
			if !matched {
				t.Errorf("%s: RouterStyle(%q) did not use RouterColors", id, name)
			}
		}
	}

	sc, _ := theme.Lookup(theme.DefaultDarkID)
	plain := BuildTheme(sc, true, colorprofile.TrueColor)
	for _, name := range names {
		if got := plain.RouterStyle(name).Render(name); got != name || strings.Contains(got, "\x1b[") {
			t.Errorf("NoColor RouterStyle(%q) = %q, want plain %q", name, got, name)
		}
	}
}

func TestThemeTabAndFieldStyleRoles(t *testing.T) {
	sc, ok := theme.Lookup(theme.DefaultDarkID)
	if !ok {
		t.Fatal("missing default-dark theme")
	}
	th := BuildTheme(sc, false, colorprofile.TrueColor)
	p := sc.Palette

	wantTabActive := lipgloss.NewStyle().
		Foreground(lipgloss.Color(p.Text)).
		Background(lipgloss.Color(sc.Panel())).
		Bold(true).
		Render("1 Logs")
	if got := th.TabActive.Render("1 Logs"); got != wantTabActive {
		t.Errorf("TabActive = %q, want %q", got, wantTabActive)
	}
	wantLabel := lipgloss.NewStyle().
		Foreground(lipgloss.Color(p.Muted)).
		Background(lipgloss.Color(sc.Field())).
		Render("Theme")
	if got := th.FieldLabel.Render("Theme"); got != wantLabel {
		t.Errorf("FieldLabel = %q, want %q", got, wantLabel)
	}
	wantValue := lipgloss.NewStyle().
		Foreground(lipgloss.Color(p.Text)).
		Background(lipgloss.Color(sc.Panel())).
		Render("nord")
	if got := th.FieldValue.Render("nord"); got != wantValue {
		t.Errorf("FieldValue = %q, want %q", got, wantValue)
	}
}

func TestModelTabsAndGraphsStateInit(t *testing.T) {
	m := NewModel(context.Background(), Options{NoColor: true})
	defer m.cancel()
	if m.ActiveTab() != tabLogs {
		t.Fatalf("initial ActiveTab = %v, want tabLogs", m.ActiveTab())
	}
	if m.graphs == nil || m.graphs.store == nil || m.graphs.logFlow == nil {
		t.Fatal("graphs state must be initialized in NewModel")
	}
	if m.graphs.window != 5*time.Minute {
		t.Errorf("graphs.window = %v, want 5m", m.graphs.window)
	}
	if m.graphs.pollInterval != roscope.DefaultMetricsInterval {
		t.Errorf("graphs.pollInterval = %v, want %v", m.graphs.pollInterval, roscope.DefaultMetricsInterval)
	}
	if m.graphs.selectedRouter != 0 || m.graphs.selectedIface != 0 || m.graphs.drilldown || m.graphs.paused || m.graphs.scroll != 0 {
		t.Errorf("unexpected initial graphs state: %+v", *m.graphs)
	}

	m2 := NewModel(context.Background(), Options{NoColor: true, MetricsInterval: 5 * time.Second})
	defer m2.cancel()
	if m2.graphs.pollInterval != 5*time.Second {
		t.Errorf("graphs.pollInterval with option = %v, want 5s", m2.graphs.pollInterval)
	}

	m.goToTab(tabSources)
	if m.ActiveTab() != tabSources || m.ModeName() != "sources" {
		t.Fatalf("goToTab(sources): tab=%v mode=%s", m.ActiveTab(), m.ModeName())
	}
	m.goToTab(tabGraphs)
	if m.ActiveTab() != tabGraphs || m.returnTab != tabSources || m.ModeName() != "graphs" {
		t.Fatalf("goToTab(graphs): tab=%v return=%v mode=%s", m.ActiveTab(), m.returnTab, m.ModeName())
	}
	m.goToTab(tabLogs)
	if m.ActiveTab() != tabLogs || m.ModeName() != "list" {
		t.Fatalf("goToTab(logs): tab=%v mode=%s", m.ActiveTab(), m.ModeName())
	}

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	ms := NewModel(context.Background(), Options{NoColor: true, ConfigPath: cfgPath})
	defer ms.cancel()
	ms.goToTab(tabSettings)
	if ms.ActiveTab() != tabSettings || !ms.SettingsOpen() || ms.ModeName() != "settings" {
		t.Fatalf("goToTab(settings): tab=%v open=%v mode=%s", ms.ActiveTab(), ms.SettingsOpen(), ms.ModeName())
	}
	ms.goToTab(tabLogs)
	if ms.ActiveTab() != tabLogs || ms.SettingsOpen() {
		t.Fatalf("leaving settings tab: tab=%v open=%v", ms.ActiveTab(), ms.SettingsOpen())
	}
}
