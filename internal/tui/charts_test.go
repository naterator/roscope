//go:build !plan9

package tui

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func chartTestModes() []struct {
	name    string
	noColor bool
} {
	return []struct {
		name    string
		noColor bool
	}{
		{"TrueColor", false},
		{"NoColor", true},
	}
}

func chartTestStyles(noColor bool) ChartStyleSet {
	if noColor {
		plain := lipgloss.NewStyle()
		return ChartStyleSet{
			RX: plain, TX: plain,
			CPUOk: plain, CPUWarn: plain, CPUCrit: plain,
			Mem: plain, Flows: plain, WiFi: plain, WG: plain,
			Err: plain, Axis: plain, Muted: plain, Title: plain,
			NoColor: true,
		}
	}
	return ChartStyleSet{
		RX:      lipgloss.NewStyle().Foreground(lipgloss.Color("#38bdf8")),
		TX:      lipgloss.NewStyle().Foreground(lipgloss.Color("#a78bfa")),
		CPUOk:   lipgloss.NewStyle().Foreground(lipgloss.Color("#22c55e")),
		CPUWarn: lipgloss.NewStyle().Foreground(lipgloss.Color("#f59e0b")),
		CPUCrit: lipgloss.NewStyle().Foreground(lipgloss.Color("#ef4444")),
		Mem:     lipgloss.NewStyle().Foreground(lipgloss.Color("#06b6d4")),
		Flows:   lipgloss.NewStyle().Foreground(lipgloss.Color("#eab308")),
		WiFi:    lipgloss.NewStyle().Foreground(lipgloss.Color("#38bdf8")),
		WG:      lipgloss.NewStyle().Foreground(lipgloss.Color("#a78bfa")),
		Err:     lipgloss.NewStyle().Foreground(lipgloss.Color("#ef4444")),
		Axis:    lipgloss.NewStyle().Foreground(lipgloss.Color("#94a3b8")),
		Muted:   lipgloss.NewStyle().Foreground(lipgloss.Color("#64748b")),
		Title:   lipgloss.NewStyle().Foreground(lipgloss.Color("#e2e8f0")).Bold(true),
	}
}

func waveValues(n int, base, amp float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		v := base + amp*math.Sin(float64(i)*0.35) + amp*0.4*math.Sin(float64(i)*0.11)
		if v < 0 {
			v = 0
		}
		out[i] = v
	}
	return out
}

func assertChartRows(t *testing.T, name string, rows []string, w, h int, noColor bool) {
	t.Helper()
	if len(rows) != h {
		t.Fatalf("%s: height=%d, want %d", name, len(rows), h)
	}
	for i, row := range rows {
		if cw := ansi.StringWidth(row); cw != w {
			t.Errorf("%s: row %d width=%d, want %d: %q", name, i, cw, w, row)
		}
		if noColor && strings.Contains(row, "\x1b[") {
			t.Errorf("%s: row %d contains ANSI escapes in NoColor mode: %q", name, i, row)
		}
	}
}

func chartHasFilledBraille(rows []string) bool {
	for _, row := range rows {
		for _, r := range row {
			if r >= 0x2801 && r <= 0x28FF {
				return true
			}
		}
	}
	return false
}

func chartCheckSparkRunes(t *testing.T, line string) {
	t.Helper()
	for _, r := range line {
		if !strings.ContainsRune("▁▂▃▄▅▆▇█", r) {
			t.Errorf("unexpected sparkline rune %q in %q", r, line)
		}
	}
}

func TestBrailleDimensions(t *testing.T) {
	values := waveValues(180, 25, 18)
	for _, sz := range surfaceTestSizes() {
		for _, mode := range chartTestModes() {
			t.Run(sz.name+"/"+mode.name, func(t *testing.T) {
				styles := chartTestStyles(mode.noColor)
				colorFn := func(v float64) lipgloss.Style {
					switch {
					case v >= 35:
						return styles.CPUCrit
					case v >= 20:
						return styles.CPUWarn
					default:
						return styles.CPUOk
					}
				}
				rows := RenderBrailleChart(values, sz.w, sz.h, 45, colorFn, styles.Axis, FormatBitsPerSec)
				assertChartRows(t, "RenderBrailleChart", rows, sz.w, sz.h, mode.noColor)
				joined := strings.Join(rows, "\n")
				if mode.noColor {
					if strings.Contains(joined, "\x1b[") {
						t.Error("NoColor RenderBrailleChart emitted ANSI escapes")
					}
				} else if !strings.Contains(joined, "\x1b[") {
					t.Error("expected ANSI colors in TrueColor RenderBrailleChart")
				}
				if !chartHasFilledBraille(rows) {
					t.Error("expected filled Braille glyphs")
				}
				stripped := ansi.Strip(joined)
				if !strings.Contains(stripped, "45 bps") {
					t.Errorf("top axis label missing '45 bps':\n%s", stripped)
				}
				if !strings.Contains(stripped, "0") {
					t.Errorf("bottom axis 0 label missing:\n%s", stripped)
				}
			})
		}
	}
}

func TestBrailleEdgeCases(t *testing.T) {
	plain := chartTestStyles(true)
	cases := []struct {
		name   string
		values []float64
		maxVal float64
	}{
		{"empty", nil, 0},
		{"zeros", []float64{0, 0, 0, 0}, 0},
		{"single", []float64{42}, 0},
		{"single-with-max", []float64{5}, 100},
		{"nan-inf", []float64{math.NaN(), math.Inf(1), math.Inf(-1), -5, 10, 20}, 0},
		{"negative-max", []float64{5, 10, 15}, -10},
		{"nan-max", []float64{5, 10, 15}, math.NaN()},
		{"inf-max", []float64{5, 10, 15}, math.Inf(1)},
	}
	dims := []surfaceTestSize{
		{"40x12", 40, 12},
		{"20x2", 20, 2},
		{"19x2", 19, 2},
		{"5x3", 5, 3},
		{"2x2", 2, 2},
		{"1x1", 1, 1},
	}
	for _, tc := range cases {
		for _, sz := range dims {
			t.Run(tc.name+"/"+sz.name, func(t *testing.T) {
				rows := RenderBrailleChart(tc.values, sz.w, sz.h, tc.maxVal, nil, plain.Axis, FormatBitsPerSec)
				assertChartRows(t, "RenderBrailleChart "+tc.name, rows, sz.w, sz.h, true)
				joined := strings.Join(rows, "\n")
				if strings.Contains(joined, "NaN") || strings.Contains(joined, "Inf") {
					t.Errorf("chart leaked invalid number text: %q", joined)
				}
			})
		}
	}

	if rows := RenderBrailleChart(nil, 0, 3, 0, nil, plain.Axis, nil); len(rows) != 3 {
		t.Errorf("width 0 height = %d, want 3", len(rows))
	}
	if rows := RenderBrailleChart(nil, 10, 0, 0, nil, plain.Axis, nil); rows != nil {
		t.Errorf("height 0 rows = %#v, want nil", rows)
	}

	emptyRows := RenderBrailleChart(nil, 40, 12, 0, nil, plain.Axis, FormatBitsPerSec)
	assertChartRows(t, "empty", emptyRows, 40, 12, true)
	if chartHasFilledBraille(emptyRows) {
		t.Error("empty values should not produce filled Braille cells")
	}
	zeroRows := RenderBrailleChart([]float64{0, 0, 0}, 40, 12, 0, nil, plain.Axis, FormatBitsPerSec)
	if chartHasFilledBraille(zeroRows) {
		t.Error("all-zero values should not produce filled Braille cells")
	}

	singleRows := RenderBrailleChart([]float64{42}, 40, 12, 0, nil, plain.Axis, FormatBitsPerSec)
	assertChartRows(t, "single", singleRows, 40, 12, true)
	if !chartHasFilledBraille(singleRows) {
		t.Error("single value should render filled Braille cells")
	}
	if !strings.Contains(ansi.Strip(strings.Join(singleRows, "\n")), "42 bps") {
		t.Error("single value auto-scale label missing '42 bps'")
	}
}

func TestDualBrailleDimensions(t *testing.T) {
	rx := waveValues(180, 20, 14)
	tx := waveValues(180, 8, 6)
	for _, sz := range surfaceTestSizes() {
		for _, mode := range chartTestModes() {
			t.Run(sz.name+"/"+mode.name, func(t *testing.T) {
				styles := chartTestStyles(mode.noColor)
				rows := RenderDualBrailleFlow(rx, tx, sz.w, sz.h, styles.RX, styles.TX, styles.Axis, FormatBitsPerSec)
				assertChartRows(t, "RenderDualBrailleFlow", rows, sz.w, sz.h, mode.noColor)
				joined := strings.Join(rows, "\n")
				if mode.noColor {
					if strings.Contains(joined, "\x1b[") {
						t.Error("NoColor RenderDualBrailleFlow emitted ANSI escapes")
					}
				} else if !strings.Contains(joined, "\x1b[") {
					t.Error("expected ANSI colors in TrueColor RenderDualBrailleFlow")
				}
				strippedRows := make([]string, len(rows))
				for i, row := range rows {
					strippedRows[i] = ansi.Strip(row)
				}
				baselineRow := (sz.h - 1) / 2
				if !strings.Contains(strippedRows[baselineRow], "─") {
					t.Errorf("baseline row %d missing thin rule: %q", baselineRow, strippedRows[baselineRow])
				}
				if !strings.Contains(strings.Join(strippedRows, "\n"), "bps") {
					t.Error("dual flow chart missing Y-axis max label")
				}
				if !strings.Contains(strippedRows[baselineRow], "0") {
					t.Errorf("baseline row missing 0 label: %q", strippedRows[baselineRow])
				}
				if !chartHasFilledBraille(rows) {
					t.Error("expected filled Braille glyphs in dual flow chart")
				}
			})
		}
	}
}

func TestDualBrailleEdgeCases(t *testing.T) {
	plain := chartTestStyles(true)
	seriesCases := []struct {
		name   string
		rx, tx []float64
	}{
		{"empty", nil, nil},
		{"zeros", []float64{0, 0, 0}, []float64{0, 0, 0}},
		{"single", []float64{7}, []float64{3}},
		{"invalid", []float64{math.NaN(), math.Inf(1), -2}, []float64{math.Inf(-1), math.NaN(), 5}},
	}
	for _, tc := range seriesCases {
		for _, h := range []int{4, 12, 24} {
			t.Run(fmt.Sprintf("%s/h%d", tc.name, h), func(t *testing.T) {
				rows := RenderDualBrailleFlow(tc.rx, tc.tx, 40, h, plain.RX, plain.TX, plain.Axis, FormatBitsPerSec)
				assertChartRows(t, "RenderDualBrailleFlow "+tc.name, rows, 40, h, true)
				joined := strings.Join(rows, "\n")
				if strings.Contains(joined, "NaN") || strings.Contains(joined, "Inf") {
					t.Errorf("dual flow leaked invalid number text: %q", joined)
				}
			})
		}
	}

	if rows := RenderDualBrailleFlow(nil, nil, 40, 0, plain.RX, plain.TX, plain.Axis, nil); rows != nil {
		t.Errorf("height 0 rows = %#v, want nil", rows)
	}
	if rows := RenderDualBrailleFlow(nil, nil, 0, 3, plain.RX, plain.TX, plain.Axis, nil); len(rows) != 3 {
		t.Errorf("width 0 height = %d, want 3", len(rows))
	}
}

func TestDualBrailleFallback(t *testing.T) {
	plain := chartTestStyles(true)
	rx := []float64{1, 5, 2, 8}
	tx := []float64{3, 1, 6, 2}
	for _, w := range []int{40, 12, 4, 3, 2, 1} {
		for _, h := range []int{1, 2, 3} {
			t.Run(fmt.Sprintf("%dx%d", w, h), func(t *testing.T) {
				rows := RenderDualBrailleFlow(rx, tx, w, h, plain.RX, plain.TX, plain.Axis, FormatBitsPerSec)
				assertChartRows(t, "fallback", rows, w, h, true)
				joined := strings.Join(rows, "\n")
				if w >= 2 && h >= 2 {
					if !strings.Contains(joined, "RX") || !strings.Contains(joined, "TX") {
						t.Errorf("fallback rows missing RX/TX labels: %q", joined)
					}
				}
				if h == 3 {
					last := rows[len(rows)-1]
					if strings.TrimSpace(last) != "" {
						t.Errorf("expected blank padding row, got %q", last)
					}
				}
			})
		}
	}
}

func TestSparklineDimensions(t *testing.T) {
	values := waveValues(180, 10, 8)
	for _, sz := range surfaceTestSizes() {
		for _, mode := range chartTestModes() {
			t.Run(sz.name+"/"+mode.name, func(t *testing.T) {
				styles := chartTestStyles(mode.noColor)
				line := RenderSparkline(values, sz.w, 0, func(v float64) lipgloss.Style {
					if v > 14 {
						return styles.CPUCrit
					}
					return styles.CPUOk
				})
				assertChartRows(t, "RenderSparkline", []string{line}, sz.w, 1, mode.noColor)
				if !mode.noColor && !strings.Contains(line, "\x1b[") {
					t.Error("expected ANSI colors in TrueColor RenderSparkline")
				}
				stripped := ansi.Strip(line)
				if got := len([]rune(stripped)); got != sz.w {
					t.Errorf("sparkline rune count=%d, want %d", got, sz.w)
				}
				chartCheckSparkRunes(t, stripped)
			})
		}
		t.Run(sz.name+"/no-color-fn", func(t *testing.T) {
			line := RenderSparkline(values, sz.w, 0, nil)
			if cw := ansi.StringWidth(line); cw != sz.w {
				t.Errorf("sparkline width=%d, want %d", cw, sz.w)
			}
			if strings.Contains(line, "\x1b[") {
				t.Errorf("unstyled sparkline contained ANSI: %q", line)
			}
			chartCheckSparkRunes(t, line)
		})
	}
}

func TestSparklineEdgeCases(t *testing.T) {
	plain := chartTestStyles(true)
	if got := RenderSparkline(nil, 0, 0, nil); got != "" {
		t.Errorf("width 0 = %q, want empty", got)
	}
	if got := RenderSparkline(nil, 10, 0, nil); got != strings.Repeat(" ", 10) {
		t.Errorf("empty values = %q, want 10 spaces", got)
	}
	if got := RenderSparkline([]float64{0, 0, 0}, 8, 0, nil); got != strings.Repeat("▁", 8) {
		t.Errorf("all zeros = %q, want lowest blocks", got)
	}
	if got := RenderSparkline([]float64{5}, 6, 0, nil); got != strings.Repeat("█", 6) {
		t.Errorf("single point auto-scale = %q, want full blocks", got)
	}
	if got := RenderSparkline([]float64{0, 100}, 3, 100, nil); got != "▁▅█" {
		t.Errorf("interpolated [0,100] over 3 cells = %q, want %q", got, "▁▅█")
	}

	invalid := []float64{math.NaN(), math.Inf(1), math.Inf(-1), -4, 0, 6}
	line := RenderSparkline(invalid, 20, math.NaN(), nil)
	if cw := ansi.StringWidth(line); cw != 20 {
		t.Errorf("invalid values width=%d, want 20", cw)
	}
	if len([]rune(line)) != 20 {
		t.Errorf("invalid values rune count=%d, want 20", len([]rune(line)))
	}
	chartCheckSparkRunes(t, line)
	if strings.Contains(line, "NaN") || strings.Contains(line, "Inf") {
		t.Errorf("sparkline leaked invalid text: %q", line)
	}

	for _, n := range []int{1, 2, 3, 50, 500} {
		vals := make([]float64, n)
		for i := range vals {
			vals[i] = float64(i % 17)
		}
		line := RenderSparkline(vals, 30, -1, nil)
		if cw := ansi.StringWidth(line); cw != 30 {
			t.Errorf("n=%d width=%d, want 30", n, cw)
		}
		if len([]rune(line)) != 30 {
			t.Errorf("n=%d rune count=%d, want 30", n, len([]rune(line)))
		}
		chartCheckSparkRunes(t, line)
	}

	styled := RenderSparkline([]float64{1, 2, 3}, 5, 0, func(float64) lipgloss.Style {
		return plain.CPUOk
	})
	if cw := ansi.StringWidth(styled); cw != 5 {
		t.Errorf("styled NoColor sparkline width=%d, want 5", cw)
	}
	if strings.Contains(styled, "\x1b[") {
		t.Errorf("NoColor sparkline contained ANSI: %q", styled)
	}
}

func TestFormatBitsPerSec(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{0, "0 bps"},
		{-1, "0 bps"},
		{math.NaN(), "0 bps"},
		{math.Inf(-1), "0 bps"},
		{math.Inf(1), "∞ bps"},
		{840, "840 bps"},
		{999, "999 bps"},
		{12_400, "12.4 Kbps"},
		{48_200_000, "48.2 Mbps"},
		{1_240_000_000, "1.24 Gbps"},
		{2_500_000_000_000, "2.5 Tbps"},
	}
	for _, tc := range cases {
		if got := FormatBitsPerSec(tc.in); got != tc.want {
			t.Errorf("FormatBitsPerSec(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFormatPacketsPerSec(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{0, "0 pps"},
		{-10, "0 pps"},
		{math.NaN(), "0 pps"},
		{math.Inf(-1), "0 pps"},
		{math.Inf(1), "∞ pps"},
		{420, "420 pps"},
		{12_400, "12.4 kpps"},
		{1_200_000, "1.2 Mpps"},
		{2_400_000_000, "2.4 Gpps"},
	}
	for _, tc := range cases {
		if got := FormatPacketsPerSec(tc.in); got != tc.want {
			t.Errorf("FormatPacketsPerSec(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFormatBytesHuman(t *testing.T) {
	cases := []struct {
		in   uint64
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{1024, "1 KiB"},
		{512 * 1024, "512 KiB"},
		{412 * 1024 * 1024, "412 MiB"},
		{2040109466, "1.9 GiB"},
		{3 * 1024 * 1024 * 1024 * 1024, "3 TiB"},
		{1 << 60, "1 EiB"},
	}
	for _, tc := range cases {
		if got := FormatBytesHuman(tc.in); got != tc.want {
			t.Errorf("FormatBytesHuman(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := FormatBytesHuman(^uint64(0)); got != "16 EiB" {
		t.Errorf("FormatBytesHuman(MaxUint64) = %q, want %q", got, "16 EiB")
	}
}
