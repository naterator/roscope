//go:build !plan9

package tui

import (
	"context"
	"fmt"
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

type paletteDialogSize struct {
	name string
	w, h int
}

var paletteDialogSizes = []paletteDialogSize{
	{"40x12", 40, 12},
	{"80x24", 80, 24},
	{"120x40", 120, 40},
	{"160x48", 160, 48},
}

func newPaletteTestModel(t *testing.T, noColor bool) *Model {
	t.Helper()
	dark := true
	opts := Options{DarkBackground: &dark}
	if noColor {
		opts.NoColor = true
		opts.Profile = colorprofile.NoTTY
	} else {
		opts.ThemeID = "default"
		opts.ColorMode = "always"
		opts.Profile = colorprofile.TrueColor
	}
	m := NewModel(context.Background(), opts)
	t.Cleanup(m.cancel)
	return m
}

func newSyntheticPaletteModel(t *testing.T, noColor bool, actions []Action) *Model {
	t.Helper()
	m := newPaletteTestModel(t, noColor)
	m.palette = &paletteState{originActions: actions}
	m.refreshPaletteResults()
	return m
}

func paletteTestActions() []Action {
	return []Action{
		{ID: "log.pause", Group: "Log View", GroupOrder: 1, Label: "Pause live tail", DisplayKeys: "Space"},
		{ID: "log.all", Group: "Log View", GroupOrder: 1, Label: "Show all rows (expand hidden & grouped)", DisplayKeys: "a"},
		{ID: "log.details", Group: "Log View", GroupOrder: 1, Label: "Inspect event details", DisplayKeys: "Enter"},
		{ID: "log.search", Group: "Log View", GroupOrder: 1, Label: "Search logs", DisplayKeys: "/"},
		{ID: "nav.up", Group: "Navigation", GroupOrder: 2, Label: "Previous event", DisplayKeys: "↑ / k"},
		{ID: "nav.down", Group: "Navigation", GroupOrder: 2, Label: "Next event", DisplayKeys: "↓ / j"},
		{ID: "nav.pgup", Group: "Navigation", GroupOrder: 2, Label: "Page up", DisplayKeys: "PgUp"},
		{ID: "nav.pgdown", Group: "Navigation", GroupOrder: 2, Label: "Page down", DisplayKeys: "PgDn"},
		{ID: "nav.first", Group: "Navigation", GroupOrder: 2, Label: "Jump to first event", DisplayKeys: "Home / g"},
		{ID: "nav.last", Group: "Navigation", GroupOrder: 2, Label: "Jump to latest event", DisplayKeys: "End / G"},
		{ID: "global.settings", Group: "Global", GroupOrder: 3, Label: "Open settings & themes", DisplayKeys: ""},
		{ID: "global.help", Group: "Global", GroupOrder: 3, Label: "Keyboard shortcuts", DisplayKeys: "?"},
		{ID: "global.quit", Group: "Global", GroupOrder: 3, Label: "Quit roscope", DisplayKeys: "q / Ctrl+Q"},
	}
}

func paletteLongTestActions() []Action {
	actions := paletteTestActions()
	return append(actions, Action{
		ID: "global.long", Group: "Global", GroupOrder: 3,
		Label: "Jump directly to the most recent critical authentication or flag event in the buffer", DisplayKeys: "palette",
	})
}

func paletteManyActions(count int) []Action {
	actions := make([]Action, 0, count+3)
	for i := 0; i < count; i++ {
		actions = append(actions, Action{
			ID:          fmt.Sprintf("cmd.%02d", i),
			Group:       "Commands",
			GroupOrder:  1,
			Label:       fmt.Sprintf("Command %02d", i),
			DisplayKeys: "c",
		})
	}
	for _, name := range []string{"alpha", "beta", "gamma"} {
		actions = append(actions, Action{
			ID:          "special." + name,
			Group:       "Special",
			GroupOrder:  2,
			Label:       "Unique " + name,
			DisplayKeys: "u",
		})
	}
	return actions
}

func assertPaletteModalLines(t *testing.T, name, panel string, wantW, wantH int) []string {
	t.Helper()
	lines := strings.Split(panel, "\n")
	if len(lines) != wantH {
		t.Fatalf("%s: panel height = %d, want %d\n%s", name, len(lines), wantH, ansi.Strip(panel))
	}
	for i, line := range lines {
		if cw := ansi.StringWidth(line); cw != wantW {
			t.Errorf("%s: panel row %d width = %d, want %d: %q", name, i, cw, wantW, ansi.Strip(line))
		}
	}
	return lines
}

func assertPaletteSurfaceFrame(t *testing.T, name, out string, w, h int, noColor bool) []string {
	t.Helper()
	rows := strings.Split(out, "\n")
	if len(rows) != h {
		t.Fatalf("%s: frame height = %d, want %d", name, len(rows), h)
	}
	for i, row := range rows {
		if cw := ansi.StringWidth(row); cw != w {
			t.Errorf("%s: frame row %d width = %d, want %d: %q", name, i, cw, w, ansi.Strip(row))
		}
	}
	if noColor && strings.Contains(out, "\x1b[") {
		t.Errorf("%s: NoColor frame contains ANSI escapes", name)
	}
	return rows
}

func trueColorBgSequence(c color.Color) string {
	if c == nil {
		return ""
	}
	rgba := color.RGBAModel.Convert(c).(color.RGBA)
	return fmt.Sprintf("48;2;%d;%d;%d", rgba.R, rgba.G, rgba.B)
}

func findPaletteLine(lines []string, match func(string) bool) int {
	for i, line := range lines {
		if match(ansi.Strip(line)) {
			return i
		}
	}
	return -1
}

func TestPaletteModalDimensionsAcrossSizes(t *testing.T) {
	longLabelW := ansi.StringWidth("Jump directly to the most recent critical authentication or flag event in the buffer")
	for _, sz := range paletteDialogSizes {
		t.Run(sz.name+"/short-commands", func(t *testing.T) {
			m := newSyntheticPaletteModel(t, true, paletteTestActions())
			p := m.palette
			actionMap := paletteActionMap(p)
			panelW, panelH, innerW, padX := paletteDimensions(sz.w, sz.h, p, actionMap)

			wantPadX := 2
			if sz.w < 30 {
				wantPadX = 0
			} else if sz.w < 48 {
				wantPadX = 1
			}
			if padX != wantPadX {
				t.Errorf("padX = %d, want %d", padX, wantPadX)
			}
			if innerW != panelW-2*padX {
				t.Errorf("innerW = %d, want panelW-2*padX = %d", innerW, panelW-2*padX)
			}
			if panelW > sz.w || panelW < 1 {
				t.Errorf("panelW = %d, want within [1,%d]", panelW, sz.w)
			}
			if innerW < 1 {
				t.Errorf("innerW = %d, want >= 1", innerW)
			}
			if sz.w >= 100 {
				if panelW < sz.w/2 {
					t.Errorf("panelW = %d, want >= w/2 = %d", panelW, sz.w/2)
				}
				if limit := (sz.w*65)/100 + 2; panelW > limit {
					t.Errorf("panelW = %d, want <= 65%%+2 = %d", panelW, limit)
				}
			}
			switch sz.w {
			case 160:
				if panelW != 80 {
					t.Errorf("short commands at w=160: panelW = %d, want ideal half = 80", panelW)
				}
			case 120:
				if panelW != 60 {
					t.Errorf("short commands at w=120: panelW = %d, want ideal half = 60", panelW)
				}
			case 80:
				if panelW < 46 || panelW > 56 {
					t.Errorf("short commands at w=80: panelW = %d, want 46..56", panelW)
				}
			case 40:
				if panelW < 38 || panelW > 40 {
					t.Errorf("short commands at w=40: panelW = %d, want 38..40", panelW)
				}
			}

			maxH := paletteMaxHeight(sz.h)
			if panelH > sz.h {
				t.Errorf("panelH = %d, want <= h = %d", panelH, sz.h)
			}
			if sz.h >= 12 && panelH > (sz.h*3)/4 {
				t.Errorf("panelH = %d, want <= 75%% of h = %d", panelH, (sz.h*3)/4)
			}
			if panelH > maxH {
				t.Errorf("panelH = %d, want <= maxH = %d", panelH, maxH)
			}
			if panelH < min(7, maxH) {
				t.Errorf("panelH = %d, want >= min(7,maxH) = %d", panelH, min(7, maxH))
			}

			panel := m.renderPaletteModal(sz.w, sz.h)
			assertPaletteModalLines(t, "short", panel, panelW, panelH)
		})

		t.Run(sz.name+"/long-command", func(t *testing.T) {
			m := newSyntheticPaletteModel(t, true, paletteLongTestActions())
			p := m.palette
			actionMap := paletteActionMap(p)
			panelW, panelH, _, _ := paletteDimensions(sz.w, sz.h, p, actionMap)
			if panelW > sz.w {
				t.Errorf("panelW = %d, want <= w = %d", panelW, sz.w)
			}
			if sz.w >= 100 {
				if panelW < sz.w/2 {
					t.Errorf("panelW = %d, want >= w/2 = %d", panelW, sz.w/2)
				}
				if limit := (sz.w*65)/100 + 2; panelW > limit {
					t.Errorf("panelW = %d, want <= 65%%+2 = %d", panelW, limit)
				}
			}
			wantNeeded := 2 + longLabelW + 2 + ansi.StringWidth("palette")
			switch sz.w {
			case 160:
				// ideal 80; needed 95 + 2*padX(4) = 99, capped at maxW = 104.
				if panelW != wantNeeded+4 {
					t.Errorf("long command at w=160: panelW = %d, want %d", panelW, wantNeeded+4)
				}
				if panelW <= 80 || panelW > 104 {
					t.Errorf("long command at w=160: panelW = %d, want > 80 and <= 104", panelW)
				}
			case 120:
				// maxW = 78 (65%%+2 style bound), expands only slightly from 60.
				if panelW != 78 {
					t.Errorf("long command at w=120: panelW = %d, want maxW = 78", panelW)
				}
			case 80:
				if panelW < 46 || panelW > 56 {
					t.Errorf("long command at w=80: panelW = %d, want 46..56", panelW)
				}
			case 40:
				if panelW < 38 || panelW > 40 {
					t.Errorf("long command at w=40: panelW = %d, want 38..40", panelW)
				}
			}
			maxH := paletteMaxHeight(sz.h)
			if panelH > sz.h || panelH > maxH {
				t.Errorf("panelH = %d, want <= min(h=%d, maxH=%d)", panelH, sz.h, maxH)
			}
			if sz.h >= 12 && panelH > (sz.h*3)/4 {
				t.Errorf("panelH = %d, want <= 75%% of h = %d", panelH, (sz.h*3)/4)
			}
			panel := m.renderPaletteModal(sz.w, sz.h)
			assertPaletteModalLines(t, "long", panel, panelW, panelH)
		})
	}

	// A single ultra-long filter must not blow the palette out to max width.
	for _, sz := range paletteDialogSizes {
		m := newSyntheticPaletteModel(t, true, paletteTestActions())
		m.palette.query = strings.Repeat("x", 240)
		m.refreshPaletteResults()
		panelW, _, _, _ := paletteDimensions(sz.w, sz.h, m.palette, paletteActionMap(m.palette))
		switch sz.w {
		case 160:
			if panelW != 80 {
				t.Errorf("long filter at w=160: panelW = %d, want capped back to ideal 80", panelW)
			}
		case 120:
			if panelW != 60 {
				t.Errorf("long filter at w=120: panelW = %d, want capped back to ideal 60", panelW)
			}
		case 80:
			if panelW < 46 || panelW > 56 {
				t.Errorf("long filter at w=80: panelW = %d, want 46..56", panelW)
			}
		case 40:
			if panelW < 38 || panelW > 40 {
				t.Errorf("long filter at w=40: panelW = %d, want 38..40", panelW)
			}
		}
	}
}

func TestPaletteModalFilteringShrinksHeight(t *testing.T) {
	for _, sz := range paletteDialogSizes {
		t.Run(sz.name, func(t *testing.T) {
			m := newSyntheticPaletteModel(t, true, paletteManyActions(40))
			m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
			p := m.palette
			actionMap := paletteActionMap(p)
			maxH := paletteMaxHeight(sz.h)

			_, fullH, _, _ := paletteDimensions(sz.w, sz.h, p, actionMap)
			if fullH != maxH {
				t.Fatalf("full palette height = %d, want maxH = %d", fullH, maxH)
			}

			p.query = "Unique alpha"
			m.refreshPaletteResults()
			if len(p.results) != 1 {
				t.Fatalf("query %q matched %d results, want 1", p.query, len(p.results))
			}
			w1, h1, _, _ := paletteDimensions(sz.w, sz.h, p, actionMap)
			if h1 >= maxH {
				t.Errorf("1-match height = %d, want below maxH = %d", h1, maxH)
			}
			if h1 != 7 {
				t.Errorf("1-match height = %d, want compact minimum 7", h1)
			}
			panel1 := m.renderPaletteModal(sz.w, sz.h)
			assertPaletteModalLines(t, "one-match", panel1, w1, h1)
			if stripped := ansi.Strip(panel1); !strings.Contains(stripped, "Unique alpha") || !strings.Contains(stripped, "Special") {
				t.Errorf("1-match panel missing command or group header:\n%s", stripped)
			}

			p.query = "Unique"
			m.refreshPaletteResults()
			if len(p.results) != 3 {
				t.Fatalf("query %q matched %d results, want 3", p.query, len(p.results))
			}
			w3, h3, _, _ := paletteDimensions(sz.w, sz.h, p, actionMap)
			if h3 >= maxH {
				t.Errorf("3-match height = %d, want below maxH = %d", h3, maxH)
			}
			if h3 != 8 {
				t.Errorf("3-match height = %d, want group header + 3 rows = 8", h3)
			}
			panel3 := m.renderPaletteModal(sz.w, sz.h)
			assertPaletteModalLines(t, "three-matches", panel3, w3, h3)
			stripped3 := ansi.Strip(panel3)
			for _, name := range []string{"Unique alpha", "Unique beta", "Unique gamma"} {
				if !strings.Contains(stripped3, name) {
					t.Errorf("3-match panel missing %q:\n%s", name, stripped3)
				}
			}

			p.query = ""
			m.refreshPaletteResults()
			_, restoredH, _, _ := paletteDimensions(sz.w, sz.h, p, actionMap)
			if restoredH != maxH {
				t.Errorf("cleared query height = %d, want maxH = %d", restoredH, maxH)
			}
		})
	}
}

func TestPaletteModalCompositeWithRealModel(t *testing.T) {
	cfgPath, session := syntheticConfigAndSession(t)
	dark := true
	colorModel := NewModel(context.Background(), Options{
		Session:        session,
		ConfigPath:     cfgPath,
		ThemeID:        "default",
		ColorMode:      "always",
		Profile:        colorprofile.TrueColor,
		DarkBackground: &dark,
	})
	defer colorModel.cancel()
	noColorModel := NewModel(context.Background(), Options{
		Session:    session,
		ConfigPath: cfgPath,
		NoColor:    true,
		Profile:    colorprofile.NoTTY,
	})
	defer noColorModel.cancel()

	panelBGSeq := trueColorBgSequence(colorModel.theme.PanelBG)
	scrimBGSeq := trueColorBgSequence(colorModel.theme.ScrimBG)
	selectionColor := hexToColor(colorModel.theme.Scheme.Palette.Selection)
	selectionSeq := trueColorBgSequence(selectionColor)
	if panelBGSeq == "" || scrimBGSeq == "" || panelBGSeq == scrimBGSeq {
		t.Fatalf("expected distinct non-nil panel/scrim backgrounds: panel=%q scrim=%q", panelBGSeq, scrimBGSeq)
	}
	if selectionSeq == "" {
		t.Fatal("expected non-nil selection background")
	}

	for _, sz := range paletteDialogSizes {
		t.Run(sz.name+"/TrueColor", func(t *testing.T) {
			colorModel.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
			colorModel.Update(makeCtrl('p'))
			if !colorModel.PaletteOpen() {
				t.Fatal("palette did not open")
			}
			defer colorModel.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

			p := colorModel.palette
			panelW, panelH, _, _ := paletteDimensions(sz.w, sz.h, p, paletteActionMap(p))
			panel := colorModel.renderPaletteModal(sz.w, sz.h)
			panelLines := assertPaletteModalLines(t, "real-color", panel, panelW, panelH)
			if !strings.Contains(panel, "\x1b[") {
				t.Fatal("color palette panel contains no ANSI escapes")
			}
			if !strings.Contains(panel, panelBGSeq) {
				t.Errorf("color palette panel missing PanelBG sequence %q", panelBGSeq)
			}
			// Selected command row must paint the full inner width with Selected style.
			selectedIdx := findPaletteLine(panelLines, func(line string) bool {
				return strings.Contains(line, "› ") && !strings.Contains(line, "Find a command") &&
					!strings.Contains(line, "Command Palette")
			})
			if selectedIdx < 0 {
				t.Fatalf("no selected command row found in panel:\n%s", ansi.Strip(panel))
			}
			if !strings.Contains(panelLines[selectedIdx], selectionSeq) {
				t.Errorf("selected row missing selection background %q: %q", selectionSeq, panelLines[selectedIdx])
			}

			base := colorModel.RenderPlainOrStyled()
			frame := compositeModal(base, panel, sz.w, sz.h,
				colorModel.theme.ScrimBG, colorModel.theme.ScrimFG, false)
			assertPaletteSurfaceFrame(t, "real-color", frame, sz.w, sz.h, false)
			stripped := ansi.Strip(frame)
			if !strings.Contains(stripped, "Command Palette") {
				t.Errorf("composited frame missing Command Palette title")
			}
			if !strings.Contains(frame, panelBGSeq) {
				t.Errorf("composited frame missing distinct PanelBG sequence %q", panelBGSeq)
			}
			if !strings.Contains(frame, scrimBGSeq) {
				t.Errorf("composited frame missing scrim background sequence %q", scrimBGSeq)
			}
		})

		t.Run(sz.name+"/NoColor", func(t *testing.T) {
			noColorModel.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
			noColorModel.Update(makeCtrl('p'))
			if !noColorModel.PaletteOpen() {
				t.Fatal("palette did not open in NoColor model")
			}
			defer noColorModel.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

			p := noColorModel.palette
			panelW, panelH, _, _ := paletteDimensions(sz.w, sz.h, p, paletteActionMap(p))
			panel := noColorModel.renderPaletteModal(sz.w, sz.h)
			if strings.Contains(panel, "\x1b[") {
				t.Fatalf("NoColor palette panel contains ANSI escapes:\n%q", panel)
			}
			assertPaletteModalLines(t, "real-nocolor", panel, panelW, panelH)

			base := noColorModel.RenderPlainOrStyled()
			frame := compositeModal(base, panel, sz.w, sz.h,
				noColorModel.theme.ScrimBG, noColorModel.theme.ScrimFG, noColorModel.theme.NoColor)
			assertPaletteSurfaceFrame(t, "real-nocolor", frame, sz.w, sz.h, true)
			if !strings.Contains(ansi.Strip(frame), "Command Palette") {
				t.Errorf("NoColor composited frame missing Command Palette title")
			}
			for _, border := range []string{"╭", "╮", "╰", "╯"} {
				if !strings.Contains(frame, border) {
					t.Errorf("NoColor composited frame missing border %q", border)
				}
			}
		})
	}
}

func TestPaletteModalTitleGroupsBadgesAndHighlight(t *testing.T) {
	m := newSyntheticPaletteModel(t, false, paletteTestActions())
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	panel := m.renderPaletteModal(120, 40)
	stripped := ansi.Strip(panel)
	lines := strings.Split(stripped, "\n")
	colorLines := strings.Split(panel, "\n")
	_, panelH, _, padX := paletteDimensions(120, 40, m.palette, paletteActionMap(m.palette))
	if len(lines) != panelH {
		t.Fatalf("panel height = %d, want %d", len(lines), panelH)
	}
	layout := paletteLayoutFor(panelH)
	if layout.listH < 13 {
		t.Fatalf("expected a tall list at 120x40 for group separators, listH = %d", layout.listH)
	}

	// Title row: "Command Palette" left, right-aligned "esc close".
	if !strings.HasPrefix(lines[1], strings.Repeat(" ", padX)+"Command Palette") {
		t.Errorf("title row missing left-aligned title: %q", lines[1])
	}
	if !strings.HasSuffix(strings.TrimRight(lines[1], " "), "esc close") {
		t.Errorf("title row missing right-aligned esc close: %q", lines[1])
	}

	// Search row: accent prompt + muted placeholder, painted with FieldBG.
	if !strings.Contains(lines[3], "› Find a command") {
		t.Errorf("search row missing placeholder prompt: %q", lines[3])
	}
	fieldSeq := trueColorBgSequence(m.theme.FieldBG)
	if fieldSeq == "" || !strings.Contains(colorLines[3], fieldSeq) {
		t.Errorf("search row missing FieldBG %q: %q", fieldSeq, colorLines[3])
	}

	// Group headers are indented by two spaces inside the padded panel and
	// separated by a blank row when the list is tall.
	for _, group := range []string{"Log View", "Navigation", "Global"} {
		idx := findPaletteLine(lines, func(line string) bool { return strings.TrimSpace(line) == group })
		if idx < 0 {
			t.Fatalf("group header %q missing from panel:\n%s", group, stripped)
		}
		wantPrefix := strings.Repeat(" ", padX) + "  " + group
		if !strings.HasPrefix(lines[idx], wantPrefix) {
			t.Errorf("group header %q = %q, want prefix %q", group, lines[idx], wantPrefix)
		}
		if idx == 0 || strings.TrimSpace(lines[idx-1]) != "" {
			t.Errorf("group header %q not preceded by blank separator in tall list: %q", group, lines[idx-1])
		}
	}

	// Shortcut badges are right-aligned to the inner width; empty DisplayKeys
	// falls back to "palette".
	badgeCases := []struct {
		label string
		badge string
	}{
		{"Pause live tail", "Space"},
		{"Previous event", "↑ / k"},
		{"Open settings & themes", "palette"},
		{"Quit roscope", "q / Ctrl+Q"},
	}
	for _, tc := range badgeCases {
		idx := findPaletteLine(lines, func(line string) bool { return strings.Contains(line, tc.label) })
		if idx < 0 {
			t.Fatalf("command %q missing from panel:\n%s", tc.label, stripped)
		}
		if !strings.HasSuffix(strings.TrimRight(lines[idx], " "), tc.badge) {
			t.Errorf("command %q row %q does not end with right-aligned badge %q", tc.label, lines[idx], tc.badge)
		}
		// The badge should sit at the right edge of innerW (padX trailing cells).
		trimmedLen := ansi.StringWidth(strings.TrimRight(lines[idx], " "))
		panelW := ansi.StringWidth(lines[idx])
		if trimmedLen == 0 || panelW-padX-trimmedLen != 0 {
			t.Errorf("command %q not right-aligned to inner width: trimmed=%d panelW=%d padX=%d row=%q",
				tc.label, trimmedLen, panelW, padX, lines[idx])
		}
	}

	// Selected first row is prefixed with "› " (after the leading group header).
	listStart := layoutIndex(layout)
	if !strings.HasPrefix(lines[listStart+1], strings.Repeat(" ", padX)+"› Pause live tail") {
		t.Errorf("first selected row not marked: %q", lines[listStart+1])
	}

	// At 80x24 the list is short (listH < 13) so group separators are omitted.
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	shortPanel := ansi.Strip(m.renderPaletteModal(80, 24))
	shortLines := strings.Split(shortPanel, "\n")
	navIdx := findPaletteLine(shortLines, func(line string) bool { return strings.TrimSpace(line) == "Navigation" })
	if navIdx < 0 {
		t.Fatalf("Navigation group header missing at 80x24:\n%s", shortPanel)
	}
	if navIdx == 0 || strings.TrimSpace(shortLines[navIdx-1]) == "" {
		t.Errorf("short list unexpectedly has blank separator before Navigation group: %q", shortLines[navIdx-1])
	}

	// Fuzzy highlighting styles unselected matched rows with Highlight, while
	// the selected row uses only the Selected background (no stray bg gaps).
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.theme.Highlight = lipgloss.NewStyle().Background(lipgloss.Color("#123456"))
	m.palette.query = "event"
	m.refreshPaletteResults()
	if len(m.palette.results) < 3 {
		t.Fatalf("query event matched %d results, want >= 3", len(m.palette.results))
	}
	hlPanel := m.renderPaletteModal(120, 40)
	hlLines := strings.Split(hlPanel, "\n")
	hlStripped := strings.Split(ansi.Strip(hlPanel), "\n")
	highlightSeq := "48;2;18;52;86"
	selectionSeq := trueColorBgSequence(hexToColor(m.theme.Scheme.Palette.Selection))
	hlLayout := paletteLayoutFor(len(hlLines))
	hlListStart := layoutIndex(hlLayout)
	hlListEnd := min(len(hlLines), hlListStart+hlLayout.listH)
	verifiedSelected := false
	verifiedUnselected := false
	for i := hlListStart; i < hlListEnd; i++ {
		raw := hlLines[i]
		text := hlStripped[i]
		if strings.Contains(text, "› ") {
			verifiedSelected = true
			if strings.Contains(raw, highlightSeq) {
				t.Errorf("selected row contains highlight background gap: %q", raw)
			}
			if !strings.Contains(raw, selectionSeq) {
				t.Errorf("selected row missing selection background %q: %q", selectionSeq, raw)
			}
			continue
		}
		if strings.Contains(text, "event") &&
			!strings.Contains(text, "Log View") && !strings.Contains(text, "Navigation") &&
			!strings.Contains(text, "Global") {
			verifiedUnselected = true
			if !strings.Contains(raw, highlightSeq) {
				t.Errorf("unselected matched row missing fuzzy highlight %q: %q", highlightSeq, raw)
			}
		}
	}
	if !verifiedSelected || !verifiedUnselected {
		t.Fatalf("highlight verification failed: selected=%v unselected=%v\n%s", verifiedSelected, verifiedUnselected, hlPanel)
	}
}

// layoutIndex returns the panel line index where the list viewport begins.
func layoutIndex(layout paletteLayoutSpec) int {
	idx := 0
	if layout.topPad {
		idx++
	}
	idx++ // title
	if layout.blankAfterTitle {
		idx++
	}
	if layout.search {
		idx++
	}
	if layout.spacerAfterSearch {
		idx++
	}
	return idx
}

func TestPaletteModalCenteredScrollingAndNavigation(t *testing.T) {
	actions := make([]Action, 0, 40)
	for i := 0; i < 40; i++ {
		actions = append(actions, Action{
			ID:          fmt.Sprintf("cmd.%02d", i),
			Group:       "Commands",
			GroupOrder:  1,
			Label:       fmt.Sprintf("Command %02d", i),
			DisplayKeys: "c",
		})
	}
	m := newSyntheticPaletteModel(t, true, actions)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	p := m.palette
	actionMap := paletteActionMap(p)
	_, panelH, _, padX := paletteDimensions(80, 24, p, actionMap)
	layout := paletteLayoutFor(panelH)
	listH := layout.listH
	if panelH != 18 || listH != 10 {
		t.Fatalf("80x24 palette geometry = panelH %d listH %d, want 18/10", panelH, listH)
	}
	listStart := layoutIndex(layout)

	// Move down 25 rows: selected row should stay centered in the list window.
	for i := 0; i < 25; i++ {
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	if p.selected != 25 {
		t.Fatalf("selected after 25 downs = %d, want 25", p.selected)
	}
	panel := ansi.Strip(m.renderPaletteModal(80, 24))
	lines := strings.Split(panel, "\n")
	if !strings.Contains(lines[listStart+0], "Command 20") || strings.Contains(lines[listStart+0], "Command 19") {
		t.Errorf("centered window start wrong at selected=25: %q", lines[listStart+0])
	}
	if !strings.HasPrefix(lines[listStart+5], strings.Repeat(" ", padX)+"› Command 25") {
		t.Errorf("selected row not centered at window offset 5: %q", lines[listStart+5])
	}
	if !strings.Contains(lines[listStart+9], "Command 29") {
		t.Errorf("centered window end wrong at selected=25: %q", lines[listStart+9])
	}

	// End jumps to the last result; window clamps to the tail.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	if p.selected != 39 {
		t.Fatalf("selected after End = %d, want 39", p.selected)
	}
	panel = ansi.Strip(m.renderPaletteModal(80, 24))
	lines = strings.Split(panel, "\n")
	if !strings.Contains(lines[listStart+0], "Command 30") {
		t.Errorf("tail window start at selected=39 = %q, want Command 30", lines[listStart+0])
	}
	if !strings.HasPrefix(lines[listStart+9], strings.Repeat(" ", padX)+"› Command 39") {
		t.Errorf("tail window selected row = %q, want › Command 39", lines[listStart+9])
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	if p.selected != 39 {
		t.Errorf("selected after PgDown at end = %d, want clamped 39", p.selected)
	}

	// Home jumps back to the first result; group header appears first.
	m.Update(tea.KeyPressMsg{Code: tea.KeyHome})
	if p.selected != 0 {
		t.Fatalf("selected after Home = %d, want 0", p.selected)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if p.selected != 0 {
		t.Errorf("selected after PgUp at start = %d, want clamped 0", p.selected)
	}
	panel = ansi.Strip(m.renderPaletteModal(80, 24))
	lines = strings.Split(panel, "\n")
	if strings.TrimSpace(lines[listStart+0]) != "Commands" {
		t.Errorf("head window first list row = %q, want group header Commands", lines[listStart+0])
	}
	if !strings.HasPrefix(lines[listStart+1], strings.Repeat(" ", padX)+"› Command 00") {
		t.Errorf("head window selected row = %q, want › Command 00", lines[listStart+1])
	}
	if !strings.Contains(lines[listStart+9], "Command 08") {
		t.Errorf("head window last row = %q, want Command 08", lines[listStart+9])
	}

	// PgDown/PgUp move by the visible palette page size.
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	if p.selected != listH {
		t.Errorf("selected after PgDown = %d, want page size %d", p.selected, listH)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	if p.selected != listH*2 {
		t.Errorf("selected after second PgDown = %d, want %d", p.selected, listH*2)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if p.selected != listH {
		t.Errorf("selected after PgUp = %d, want %d", p.selected, listH)
	}
}

func TestPaletteModalNoResultsAndTinySizes(t *testing.T) {
	m := newSyntheticPaletteModel(t, true, paletteTestActions())
	m.palette.query = "zzzz-no-match"
	m.refreshPaletteResults()
	if len(m.palette.results) != 0 {
		t.Fatalf("expected no matches, got %d", len(m.palette.results))
	}
	panelW, panelH, _, _ := paletteDimensions(80, 24, m.palette, paletteActionMap(m.palette))
	if panelH != 7 {
		t.Errorf("no-results panelH = %d, want compact 7", panelH)
	}
	panel := m.renderPaletteModal(80, 24)
	assertPaletteModalLines(t, "no-results", panel, panelW, panelH)
	stripped := ansi.Strip(panel)
	if !strings.Contains(stripped, "No matching commands for this view.") {
		t.Errorf("no-results message missing:\n%s", stripped)
	}
	if !strings.Contains(stripped, "› zzzz-no-match_") {
		t.Errorf("query text/cursor missing:\n%s", stripped)
	}

	// Tiny terminal heights stay clamped and never panic or overflow.
	for _, sz := range []paletteDialogSize{{"1x1", 1, 1}, {"20x6", 20, 6}, {"29x8", 29, 8}, {"30x9", 30, 9}, {"47x10", 47, 10}} {
		w, h, innerW, padX := paletteDimensions(sz.w, sz.h, m.palette, paletteActionMap(m.palette))
		if w < 1 || w > sz.w {
			t.Errorf("%s: panelW = %d, want 1..%d", sz.name, w, sz.w)
		}
		if h < 1 || h > sz.h {
			t.Errorf("%s: panelH = %d, want 1..%d", sz.name, h, sz.h)
		}
		if sz.h >= 12 && h > (sz.h*3)/4 {
			t.Errorf("%s: panelH = %d, want <= 75%% of h", sz.name, h)
		}
		if innerW < 1 || padX < 0 {
			t.Errorf("%s: innerW=%d padX=%d", sz.name, innerW, padX)
		}
		tiny := m.renderPaletteModal(sz.w, sz.h)
		assertPaletteModalLines(t, sz.name, tiny, w, h)
	}

	// Nil palette renders nothing.
	var nilPalette Model
	if got := nilPalette.renderPaletteModal(80, 24); got != "" {
		t.Errorf("nil palette renderPaletteModal = %q, want empty", got)
	}
}
