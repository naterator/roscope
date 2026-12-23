//go:build !plan9

package tui

import (
	"fmt"
	"math"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// ChartStyleSet is the self-contained palette a chart needs. It deliberately
// avoids depending on Theme so dashboards can supply semantic traffic colors
// from any renderer while charts stay pure.
type ChartStyleSet struct {
	RX, TX                  lipgloss.Style
	CPUOk, CPUWarn, CPUCrit lipgloss.Style
	Mem, Flows, WiFi, WG    lipgloss.Style
	Err, Axis, Muted, Title lipgloss.Style
	NoColor                 bool
}

const chartBrailleBlank = rune(0x2800)

func chartBrailleBit(rx, ry int) uint8 {
	if rx == 0 {
		return [...]uint8{1, 2, 4, 64}[ry]
	}
	return [...]uint8{8, 16, 32, 128}[ry]
}

func chartSanitizeValues(values []float64) []float64 {
	if len(values) == 0 {
		return nil
	}
	clean := make([]float64, len(values))
	for i, v := range values {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			clean[i] = 0
			continue
		}
		clean[i] = v
	}
	return clean
}

func chartPeak(values []float64) float64 {
	peak := 0.0
	for _, v := range values {
		if v > peak {
			peak = v
		}
	}
	return peak
}

func chartResolveMax(values []float64, maxVal float64) float64 {
	if !math.IsNaN(maxVal) && !math.IsInf(maxVal, 0) && maxVal > 0 {
		return maxVal
	}
	if peak := chartPeak(values); peak > 0 {
		return peak
	}
	return 1
}

// chartResample maps values onto cols evenly spaced samples using linear
// interpolation so both downsampling and stretching stay smooth.
func chartResample(values []float64, cols int) []float64 {
	out := make([]float64, max(0, cols))
	if cols <= 0 || len(values) == 0 {
		return out
	}
	n := len(values)
	if n == 1 {
		for i := range out {
			out[i] = values[0]
		}
		return out
	}
	if cols == 1 {
		out[0] = values[n-1]
		return out
	}
	for i := range out {
		pos := float64(i) * float64(n-1) / float64(cols-1)
		lo := int(math.Floor(pos))
		if lo >= n-1 {
			out[i] = values[n-1]
			continue
		}
		frac := pos - float64(lo)
		out[i] = values[lo]*(1-frac) + values[lo+1]*frac
	}
	return out
}

func chartColumnDots(cols []float64, scale float64, pxHeight int) []int {
	dots := make([]int, len(cols))
	if pxHeight <= 0 || scale <= 0 || math.IsNaN(scale) || math.IsInf(scale, 0) {
		return dots
	}
	for i, v := range cols {
		if v <= 0 {
			continue
		}
		norm := v / scale
		if norm > 1 {
			norm = 1
		}
		d := int(math.Round(norm * float64(pxHeight)))
		if d < 1 {
			d = 1
		}
		if d > pxHeight {
			d = pxHeight
		}
		dots[i] = d
	}
	return dots
}

func chartDefaultNumber(v float64) string {
	if v == 0 {
		return "0"
	}
	av := math.Abs(v)
	switch {
	case av >= 1e9:
		return fmt.Sprintf("%.1fG", v/1e9)
	case av >= 1e6:
		return fmt.Sprintf("%.1fM", v/1e6)
	case av >= 1e3:
		return fmt.Sprintf("%.1fK", v/1e3)
	case av >= 100:
		return fmt.Sprintf("%.0f", v)
	case av >= 10:
		return fmt.Sprintf("%.1f", v)
	default:
		return fmt.Sprintf("%.2f", v)
	}
}

func chartFormatAxis(v float64, unitFmt func(float64) string) string {
	if unitFmt != nil {
		return unitFmt(v)
	}
	return chartDefaultNumber(v)
}

func chartFit(value string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(value) <= width {
		return value
	}
	return ansi.TruncateWc(value, width, "…")
}

func chartColumn(value string, width int) string {
	width = max(0, width)
	value = chartFit(value, width)
	if pad := width - lipgloss.Width(value); pad > 0 {
		return value + strings.Repeat(" ", pad)
	}
	return value
}

func chartRightAlign(value string, width int) string {
	width = max(0, width)
	value = chartFit(value, width)
	if pad := width - lipgloss.Width(value); pad > 0 {
		return strings.Repeat(" ", pad) + value
	}
	return value
}

// chartAxisLayout reserves a left gutter for axis labels while keeping at
// least two plot columns available on narrow terminals.
func chartAxisLayout(labels []string, w int) (textW, axisW int) {
	if w <= 0 {
		return 0, 0
	}
	maxW := 1
	for _, label := range labels {
		if lw := lipgloss.Width(label); lw > maxW {
			maxW = lw
		}
	}
	limit := max(1, w/2-1)
	textW = min(maxW, limit)
	if w >= 4 && textW+1 > w-2 {
		textW = max(1, w-3)
	}
	if textW >= w {
		textW = max(0, w-1)
	}
	return textW, textW + 1
}

func chartAxisPrefix(label string, textW int, axisStyle lipgloss.Style) string {
	if textW <= 0 {
		return ""
	}
	if label == "" {
		return strings.Repeat(" ", textW+1)
	}
	fitted := chartFit(label, textW)
	if fitted == "" {
		return strings.Repeat(" ", textW+1)
	}
	return chartRightAlign(axisStyle.Render(fitted), textW) + " "
}

// RenderBrailleChart renders a multi-row Unicode Braille area chart exactly
// w cells wide and h rows tall. Each Braille cell covers 2×4 dots. The left
// Y-axis gutter shows the top peak and a bottom 0 label when space allows.
// maxVal <= 0 auto-scales to the peak of the sanitized values.
func RenderBrailleChart(values []float64, w, h int, maxVal float64, colorFn func(v float64) lipgloss.Style, axisStyle lipgloss.Style, unitFmt func(float64) string) []string {
	if h < 1 {
		return nil
	}
	if w < 1 {
		return make([]string, h)
	}
	clean := chartSanitizeValues(values)
	scale := chartResolveMax(clean, maxVal)

	hasAxis := w >= 20 && h >= 2
	axisTextW := 0
	chartW := w
	topLabel := ""
	if hasAxis {
		topLabel = chartFormatAxis(scale, unitFmt)
		var axisW int
		axisTextW, axisW = chartAxisLayout([]string{topLabel, "0"}, w)
		chartW = w - axisW
	}

	chartCols := chartW * 2
	pxHeight := h * 4
	colVals := chartResample(clean, chartCols)
	colDots := chartColumnDots(colVals, scale, pxHeight)

	rows := make([]string, h)
	for cy := 0; cy < h; cy++ {
		var b strings.Builder
		for cx := 0; cx < chartW; cx++ {
			var mask uint8
			for ry := 0; ry < 4; ry++ {
				y := cy*4 + ry
				for rx := 0; rx < 2; rx++ {
					x := cx*2 + rx
					dots := colDots[x]
					if dots > 0 && y >= pxHeight-dots {
						mask |= chartBrailleBit(rx, ry)
					}
				}
			}
			if mask == 0 {
				b.WriteRune(chartBrailleBlank)
				continue
			}
			cell := string(rune(0x2800 | int(mask)))
			if colorFn != nil {
				cv := colVals[cx*2]
				if other := colVals[cx*2+1]; other > cv {
					cv = other
				}
				cell = colorFn(cv).Render(cell)
			}
			b.WriteString(cell)
		}
		label := ""
		if hasAxis {
			switch cy {
			case 0:
				label = topLabel
			case h - 1:
				label = "0"
			}
		}
		rows[cy] = chartAxisPrefix(label, axisTextW, axisStyle) + b.String()
	}
	return rows
}

// RenderDualBrailleFlow renders a mirrored dual-series Braille chart: RX fills
// upward from a thin baseline and TX fills downward. When h < 4 it degrades to
// two stacked labeled sparkline rows (RX and TX).
func RenderDualBrailleFlow(rx, tx []float64, w, h int, rxStyle, txStyle, axisStyle lipgloss.Style, unitFmt func(float64) string) []string {
	if h < 1 {
		return nil
	}
	if w < 1 {
		return make([]string, h)
	}
	rxClean := chartSanitizeValues(rx)
	txClean := chartSanitizeValues(tx)
	scale := math.Max(chartPeak(rxClean), chartPeak(txClean))
	if scale <= 0 {
		scale = 1
	}

	if h < 4 {
		return chartDualFallback(rxClean, txClean, w, h, scale, rxStyle, txStyle)
	}

	remaining := h - 1
	upperH := remaining / 2
	lowerH := remaining - upperH

	hasAxis := w >= 20
	axisTextW := 0
	chartW := w
	topLabel := ""
	if hasAxis {
		topLabel = chartFormatAxis(scale, unitFmt)
		var axisW int
		axisTextW, axisW = chartAxisLayout([]string{topLabel, "0"}, w)
		chartW = w - axisW
	}

	chartCols := chartW * 2
	rxCols := chartResample(rxClean, chartCols)
	txCols := chartResample(txClean, chartCols)
	upperPX := upperH * 4
	lowerPX := lowerH * 4
	rxDots := chartColumnDots(rxCols, scale, upperPX)
	txDots := chartColumnDots(txCols, scale, lowerPX)

	rows := make([]string, 0, h)
	for cy := 0; cy < upperH; cy++ {
		var b strings.Builder
		for cx := 0; cx < chartW; cx++ {
			var mask uint8
			for ry := 0; ry < 4; ry++ {
				y := cy*4 + ry
				for rxIdx := 0; rxIdx < 2; rxIdx++ {
					x := cx*2 + rxIdx
					dots := rxDots[x]
					if dots > 0 && y >= upperPX-dots {
						mask |= chartBrailleBit(rxIdx, ry)
					}
				}
			}
			if mask == 0 {
				b.WriteRune(chartBrailleBlank)
				continue
			}
			cell := string(rune(0x2800 | int(mask)))
			b.WriteString(rxStyle.Render(cell))
		}
		label := ""
		if hasAxis && cy == 0 {
			label = topLabel
		}
		rows = append(rows, chartAxisPrefix(label, axisTextW, axisStyle)+b.String())
	}

	baseline := strings.Repeat("─", chartW)
	if chartW > 0 {
		baseline = axisStyle.Render(baseline)
	}
	rows = append(rows, chartAxisPrefix("0", axisTextW, axisStyle)+baseline)

	for cy := 0; cy < lowerH; cy++ {
		var b strings.Builder
		for cx := 0; cx < chartW; cx++ {
			var mask uint8
			for ry := 0; ry < 4; ry++ {
				y := cy*4 + ry
				for rxIdx := 0; rxIdx < 2; rxIdx++ {
					x := cx*2 + rxIdx
					dots := txDots[x]
					if dots > 0 && y < dots {
						mask |= chartBrailleBit(rxIdx, ry)
					}
				}
			}
			if mask == 0 {
				b.WriteRune(chartBrailleBlank)
				continue
			}
			cell := string(rune(0x2800 | int(mask)))
			b.WriteString(txStyle.Render(cell))
		}
		label := ""
		if hasAxis && cy == lowerH-1 {
			label = topLabel
		}
		rows = append(rows, chartAxisPrefix(label, axisTextW, axisStyle)+b.String())
	}
	return rows
}

func chartDualFallback(rx, tx []float64, w, h int, scale float64, rxStyle, txStyle lipgloss.Style) []string {
	makeRow := func(tag string, vals []float64, style lipgloss.Style) string {
		var b strings.Builder
		sparkW := w
		if w >= 4 {
			b.WriteString(style.Render(tag))
			b.WriteByte(' ')
			sparkW = w - 3
		} else if w > 0 {
			b.WriteString(style.Render(chartFit(tag, w)))
			sparkW = 0
		}
		if sparkW > 0 {
			b.WriteString(RenderSparkline(vals, sparkW, scale, func(float64) lipgloss.Style {
				return style
			}))
		}
		return chartColumn(b.String(), w)
	}
	rows := []string{
		makeRow("RX", rx, rxStyle),
		makeRow("TX", tx, txStyle),
	}
	switch h {
	case 1:
		return rows[:1]
	case 2:
		return rows
	default: // h == 3
		return append(rows, strings.Repeat(" ", w))
	}
}

// RenderSparkline renders an exact w-cell single-row block sparkline, smoothly
// resampling values to fit. maxVal <= 0 auto-scales to the peak.
func RenderSparkline(values []float64, w int, maxVal float64, colorFn func(v float64) lipgloss.Style) string {
	if w <= 0 {
		return ""
	}
	clean := chartSanitizeValues(values)
	if len(clean) == 0 {
		return strings.Repeat(" ", w)
	}
	scale := chartResolveMax(clean, maxVal)
	samples := chartResample(clean, w)
	levels := [...]rune{'▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}

	var b strings.Builder
	for _, v := range samples {
		norm := v / scale
		if norm < 0 || math.IsNaN(norm) {
			norm = 0
		}
		if norm > 1 {
			norm = 1
		}
		idx := min(7, max(0, int(math.Round(norm*7))))
		cell := string(levels[idx])
		if colorFn != nil {
			cell = colorFn(v).Render(cell)
		}
		b.WriteString(cell)
	}
	return b.String()
}

// formatScaled trims a human-scaled value to roughly three significant digits
// without scientific notation or trailing zeros.
func formatScaled(v float64) string {
	var s string
	switch {
	case v >= 100:
		s = fmt.Sprintf("%.0f", v)
	case v >= 10:
		s = fmt.Sprintf("%.1f", v)
	case v >= 1:
		s = fmt.Sprintf("%.2f", v)
	case v >= 0.01:
		s = fmt.Sprintf("%.3f", v)
	default:
		s = fmt.Sprintf("%.3g", v)
	}
	if strings.ContainsAny(s, "eE") || !strings.Contains(s, ".") {
		return s
	}
	s = strings.TrimRight(s, "0")
	return strings.TrimRight(s, ".")
}

// FormatBitsPerSec formats a bit rate with SI units (bps, Kbps, Mbps, Gbps,
// Tbps).
func FormatBitsPerSec(bps float64) string {
	if math.IsNaN(bps) || bps <= 0 {
		return "0 bps"
	}
	if math.IsInf(bps, 1) {
		return "∞ bps"
	}
	switch {
	case bps < 1e3:
		return fmt.Sprintf("%.0f bps", bps)
	case bps < 1e6:
		return formatScaled(bps/1e3) + " Kbps"
	case bps < 1e9:
		return formatScaled(bps/1e6) + " Mbps"
	case bps < 1e12:
		return formatScaled(bps/1e9) + " Gbps"
	default:
		return formatScaled(bps/1e12) + " Tbps"
	}
}

// FormatPacketsPerSec formats a packet rate with SI units (pps, kpps, Mpps,
// Gpps).
func FormatPacketsPerSec(pps float64) string {
	if math.IsNaN(pps) || pps <= 0 {
		return "0 pps"
	}
	if math.IsInf(pps, 1) {
		return "∞ pps"
	}
	switch {
	case pps < 1e3:
		return fmt.Sprintf("%.0f pps", pps)
	case pps < 1e6:
		return formatScaled(pps/1e3) + " kpps"
	case pps < 1e9:
		return formatScaled(pps/1e6) + " Mpps"
	default:
		return formatScaled(pps/1e9) + " Gpps"
	}
}

// FormatBytesHuman formats a byte count with binary IEC units (B, KiB, MiB,
// GiB, TiB, PiB, EiB).
func FormatBytesHuman(b uint64) string {
	if b < 1024 {
		return fmt.Sprintf("%d B", b)
	}
	units := [...]string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	value := float64(b)
	unit := units[0]
	for i, candidate := range units {
		value /= 1024
		unit = candidate
		if value < 1024 || i == len(units)-1 {
			break
		}
	}
	return formatScaled(value) + " " + unit
}
