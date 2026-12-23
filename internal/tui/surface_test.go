//go:build !plan9

package tui

import (
	"image/color"
	"math"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type surfaceTestSize struct {
	name string
	w, h int
}

func surfaceTestSizes() []surfaceTestSize {
	return []surfaceTestSize{
		{"40x12", 40, 12},
		{"80x24", 80, 24},
		{"120x40", 120, 40},
	}
}

func assertSurfaceFrame(t *testing.T, name, out string, w, h int, noColor bool) {
	t.Helper()
	rows := strings.Split(out, "\n")
	if len(rows) != h {
		t.Fatalf("%s: height=%d, want %d", name, len(rows), h)
	}
	for i, row := range rows {
		if cw := ansi.StringWidth(row); cw != w {
			t.Errorf("%s: row %d width=%d, want %d: %q", name, i, cw, w, row)
		}
	}
	if noColor && strings.Contains(out, "\x1b[") {
		t.Errorf("%s: NoColor output contains ANSI escapes: %q", name, out)
	}
}

func TestSurfaceHexToColor(t *testing.T) {
	got := hexToColor("#1a2b3c")
	rgba, ok := got.(color.RGBA)
	if !ok {
		t.Fatalf("hexToColor(#1a2b3c) = %T, want color.RGBA", got)
	}
	want := color.RGBA{R: 0x1a, G: 0x2b, B: 0x3c, A: 255}
	if rgba != want {
		t.Errorf("hexToColor(#1a2b3c) = %#v, want %#v", rgba, want)
	}
	if got := hexToColor("#FFFFFF"); got != (color.RGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Errorf("hexToColor(#FFFFFF) = %#v", got)
	}
	for _, invalid := range []string{"", "#", "#fff", "#12345", "#1234567", "1a2b3c", "#12345g", "#zzzzzz"} {
		if got := hexToColor(invalid); got != nil {
			t.Errorf("hexToColor(%q) = %#v, want nil", invalid, got)
		}
	}
}

func TestSurfaceContentWidth(t *testing.T) {
	if got := viewContentWidth(40); got != 36 {
		t.Errorf("viewContentWidth(40) = %d, want 36", got)
	}
	if got := viewContentWidth(39); got != 39 {
		t.Errorf("viewContentWidth(39) = %d, want 39", got)
	}
	if got := viewContentWidth(120); got != 116 {
		t.Errorf("viewContentWidth(120) = %d, want 116", got)
	}
}

func TestSurfaceDimensions(t *testing.T) {
	bg := hexToColor("#0f172a")
	fg := hexToColor("#e2e8f0")
	if bg == nil || fg == nil {
		t.Fatal("expected valid hex colors")
	}
	content := strings.Join([]string{
		"roscope dashboard",
		"Router       CPU   Mem   RX / TX",
		"edge-a.lab  42%   61%   48.2 Mbps / 12.4 Mbps",
		"wide glyphs: 日本語 watchdog",
		strings.Repeat("overflow ", 20),
	}, "\n")
	styledContent := lipgloss.NewStyle().Foreground(lipgloss.Color("#f59e0b")).Render("styled line") + "\nsecond"

	for _, sz := range surfaceTestSizes() {
		t.Run(sz.name+"/TrueColor", func(t *testing.T) {
			out := renderSurface(content, sz.w, sz.h, bg, fg)
			assertSurfaceFrame(t, "renderSurface", out, sz.w, sz.h, false)
			if !strings.Contains(out, "\x1b[") {
				t.Error("expected ANSI color escapes in TrueColor renderSurface")
			}
		})
		t.Run(sz.name+"/NoColor", func(t *testing.T) {
			out := renderSurface(styledContent, sz.w, sz.h, nil, nil)
			assertSurfaceFrame(t, "renderSurface", out, sz.w, sz.h, true)
			if !strings.Contains(out, "styled line") {
				t.Error("expected stripped content text in NoColor renderSurface")
			}
		})
	}
}

func TestSurfaceLayoutHelpers(t *testing.T) {
	plain := lipgloss.NewStyle()

	if got := viewFit("hello", 5); got != "hello" {
		t.Errorf("viewFit exact = %q", got)
	}
	if got := viewFit("hello", 0); got != "" {
		t.Errorf("viewFit zero width = %q", got)
	}
	if got := viewFit("hello world", 5); ansi.StringWidth(got) != 5 || !strings.Contains(got, "…") {
		t.Errorf("viewFit truncated = %q (width %d)", got, ansi.StringWidth(got))
	}

	lines := viewFitLines([]string{"a", "longer than width"}, 6, 4)
	if len(lines) != 4 {
		t.Fatalf("viewFitLines height = %d, want 4", len(lines))
	}
	for i, line := range lines {
		if cw := ansi.StringWidth(line); cw != 6 {
			t.Errorf("viewFitLines row %d width = %d, want 6: %q", i, cw, line)
		}
	}
	if lines[0] != "a     " {
		t.Errorf("viewFitLines row 0 = %q", lines[0])
	}

	if got := viewColumn("ab", 5); got != "ab   " {
		t.Errorf("viewColumn = %q", got)
	}
	if got := viewColumn("abcdef", 4); ansi.StringWidth(got) != 4 {
		t.Errorf("viewColumn truncated width = %d: %q", ansi.StringWidth(got), got)
	}

	right := viewRightAligned(12, "L", "R")
	if ansi.StringWidth(right) != 12 || right[0] != 'L' || right[len(right)-1] != 'R' {
		t.Errorf("viewRightAligned = %q (width %d)", right, ansi.StringWidth(right))
	}
	if got := viewRightAligned(10, "a", ""); got != "a" {
		t.Errorf("viewRightAligned empty right = %q, want %q", got, "a")
	}

	if got := viewKeys(40, plain, plain, "q", "quit", "?", "help"); got != "q quit   ? help" {
		t.Errorf("viewKeys = %q", got)
	}
	if got := viewKeys(5, plain, plain, "q", "quit"); got != "" {
		t.Errorf("viewKeys narrow = %q, want empty", got)
	}
	styledKeys := viewKeys(40,
		lipgloss.NewStyle().Foreground(lipgloss.Color("#38bdf8")).Bold(true),
		lipgloss.NewStyle().Foreground(lipgloss.Color("#64748b")),
		"q", "quit")
	if ansi.Strip(styledKeys) != "q quit" || ansi.StringWidth(styledKeys) != 6 || !strings.Contains(styledKeys, "\x1b[") {
		t.Errorf("styled viewKeys = %q (width %d)", styledKeys, ansi.StringWidth(styledKeys))
	}

	panel := viewPanel("Title", plain, []string{"body", "second"}, 12, 4)
	if len(panel) != 4 {
		t.Fatalf("viewPanel height = %d, want 4", len(panel))
	}
	for i, line := range panel {
		if cw := ansi.StringWidth(line); cw != 12 {
			t.Errorf("viewPanel row %d width = %d, want 12: %q", i, cw, line)
		}
	}
	if !strings.Contains(panel[0], "Title") || !strings.Contains(panel[1], "body") {
		t.Errorf("viewPanel content missing: %q", panel)
	}
	styledPanel := viewPanel("Title",
		lipgloss.NewStyle().Foreground(lipgloss.Color("#e2e8f0")).Bold(true),
		[]string{lipgloss.NewStyle().Foreground(lipgloss.Color("#22c55e")).Render("ok")},
		20, 3)
	for i, line := range styledPanel {
		if cw := ansi.StringWidth(line); cw != 20 {
			t.Errorf("styled viewPanel row %d width = %d, want 20", i, cw)
		}
	}

	columns := viewColumns([]string{"a", "bb"}, []string{"x"}, 4, 3, 3, plain)
	if len(columns) != 3 {
		t.Fatalf("viewColumns height = %d, want 3", len(columns))
	}
	for i, line := range columns {
		if cw := ansi.StringWidth(line); cw != 8 {
			t.Errorf("viewColumns row %d width = %d, want 8: %q", i, cw, line)
		}
		if !strings.Contains(line, "│") {
			t.Errorf("viewColumns row %d missing rule: %q", i, line)
		}
	}
	if columns[0] != "a   │x  " {
		t.Errorf("viewColumns row 0 = %q", columns[0])
	}
}

func TestCompositeModalDimensions(t *testing.T) {
	scrimBG := hexToColor("#020617")
	scrimFG := hexToColor("#64748b")
	baseBG := hexToColor("#0f172a")
	baseFG := hexToColor("#e2e8f0")
	panel := strings.Join([]string{
		"Command Palette",
		"> filter",
		"  Theme settings",
		"  Router details",
	}, "\n")

	for _, sz := range surfaceTestSizes() {
		base := renderSurface(strings.Repeat("background content row\n", sz.h), sz.w, sz.h, baseBG, baseFG)

		t.Run(sz.name+"/TrueColor", func(t *testing.T) {
			out := compositeModal(base, panel, sz.w, sz.h, scrimBG, scrimFG, false)
			assertSurfaceFrame(t, "compositeModal", out, sz.w, sz.h, false)
			if !strings.Contains(out, "\x1b[") {
				t.Error("expected ANSI colors in TrueColor compositeModal")
			}
			stripped := ansi.Strip(out)
			if !strings.Contains(stripped, "Command Palette") {
				t.Error("modal panel text missing from composited frame")
			}
		})

		t.Run(sz.name+"/NoColor", func(t *testing.T) {
			styledBase := lipgloss.NewStyle().Foreground(lipgloss.Color("#f59e0b")).Render("base line") + "\n" + strings.Repeat("row\n", sz.h)
			out := compositeModal(styledBase, panel, sz.w, sz.h, scrimBG, scrimFG, true)
			assertSurfaceFrame(t, "compositeModal", out, sz.w, sz.h, true)
			if !strings.Contains(out, "Command Palette") {
				t.Error("modal panel text missing from NoColor frame")
			}
			for _, border := range []string{"╭", "╮", "╰", "╯", "│"} {
				if !strings.Contains(out, border) {
					t.Errorf("NoColor modal missing rounded border %q", border)
				}
			}
		})

		t.Run(sz.name+"/NoScrimFallback", func(t *testing.T) {
			out := compositeModal(base, panel, sz.w, sz.h, nil, nil, false)
			assertSurfaceFrame(t, "compositeModal", out, sz.w, sz.h, false)
			if !strings.Contains(ansi.Strip(out), "Command Palette") {
				t.Error("modal panel text missing from no-scrim fallback")
			}
		})
	}

	// Oversized panels are clamped cleanly in both modes.
	bigPanel := strings.Repeat("oversized modal line ", 20) + "\n" + strings.Repeat("row\n", 100)
	for _, noColor := range []bool{false, true} {
		out := compositeModal("base", bigPanel, 40, 12, scrimBG, scrimFG, noColor)
		assertSurfaceFrame(t, "compositeModal oversized", out, 40, 12, noColor)
	}
}

func TestProgressBarDimensions(t *testing.T) {
	fill := lipgloss.NewStyle().Foreground(lipgloss.Color("#22c55e"))
	empty := lipgloss.NewStyle().Foreground(lipgloss.Color("#334155"))
	pct := lipgloss.NewStyle().Foreground(lipgloss.Color("#e2e8f0")).Bold(true)
	plain := lipgloss.NewStyle()

	for _, sz := range surfaceTestSizes() {
		t.Run(sz.name+"/TrueColor", func(t *testing.T) {
			bar := viewProgressBar(42, sz.w, fill, empty, pct)
			assertSurfaceFrame(t, "viewProgressBar", bar, sz.w, 1, false)
			if !strings.Contains(bar, " 42%") || !strings.Contains(bar, "━") || !strings.Contains(bar, "┄") {
				t.Errorf("viewProgressBar content = %q", bar)
			}
			if !strings.Contains(bar, "\x1b[") {
				t.Error("expected ANSI colors in TrueColor viewProgressBar")
			}
		})
		t.Run(sz.name+"/NoColor", func(t *testing.T) {
			bar := viewProgressBar(42, sz.w, plain, plain, plain)
			assertSurfaceFrame(t, "viewProgressBar", bar, sz.w, 1, true)
			if !strings.Contains(bar, " 42%") {
				t.Errorf("viewProgressBar content = %q", bar)
			}
		})
	}

	clampCases := []struct {
		name string
		pct  float64
		want string
	}{
		{"negative", -12, "  0%"},
		{"over", 150, "100%"},
		{"nan", math.NaN(), "  0%"},
		{"posInf", math.Inf(1), "100%"},
		{"negInf", math.Inf(-1), "  0%"},
	}
	for _, tc := range clampCases {
		t.Run("clamp/"+tc.name, func(t *testing.T) {
			bar := viewProgressBar(tc.pct, 40, plain, plain, plain)
			if cw := ansi.StringWidth(bar); cw != 40 {
				t.Errorf("width = %d, want 40: %q", cw, bar)
			}
			if !strings.HasSuffix(bar, tc.want) {
				t.Errorf("viewProgressBar(%v) = %q, want suffix %q", tc.pct, bar, tc.want)
			}
			if strings.Contains(bar, "\x1b[") {
				t.Errorf("plain progress bar contained ANSI: %q", bar)
			}
		})
	}

	for _, width := range []int{0, 1, 2, 3, 4, 5, 6, 10} {
		bar := viewProgressBar(50, width, plain, plain, plain)
		if cw := ansi.StringWidth(bar); cw != width {
			t.Errorf("viewProgressBar width %d: got cell width %d: %q", width, cw, bar)
		}
		if width > 0 && bar == "" {
			t.Errorf("viewProgressBar width %d returned empty", width)
		}
	}
}
