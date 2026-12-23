//go:build !plan9

package tui

import (
	"fmt"
	"image/color"
	"math"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// hexToColor parses a #RRGGBB hex string into an opaque color.RGBA. Empty or
// malformed values return nil so callers can fall back to terminal defaults.
func hexToColor(hex string) color.Color {
	if len(hex) != 7 || hex[0] != '#' {
		return nil
	}
	value, err := strconv.ParseUint(hex[1:], 16, 32)
	if err != nil {
		return nil
	}
	return color.RGBA{
		R: uint8(value >> 16),
		G: uint8(value >> 8),
		B: uint8(value),
		A: 255,
	}
}

// viewContentWidth returns the inner content width for a terminal width. Wide
// terminals get a small horizontal gutter; compact terminals keep every cell.
func viewContentWidth(w int) int {
	if w >= 40 {
		return w - 4
	}
	return w
}

// renderSurface paints a full-screen cell surface with a default background
// and foreground, leaving any cell that already carries its own style intact.
// When both colors are nil, it behaves as no-color and strips ANSI escapes.
// Call renderSurfaceMode directly when terminal-native ANSI styling should be
// preserved without painting background hex colors.
func renderSurface(content string, w, h int, bg, fg color.Color) string {
	return renderSurfaceMode(content, w, h, bg, fg, bg == nil && fg == nil)
}

// renderSurfaceMode paints a cell surface while honoring an explicit noColor
// flag so terminal-native themes (which have nil hex surfaces but active ANSI
// styles) retain their escape sequences.
func renderSurfaceMode(content string, w, h int, bg, fg color.Color, noColor bool) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	if noColor {
		lines := viewFitLines(strings.Split(ansi.Strip(content), "\n"), w, h)
		return strings.Join(lines, "\n")
	}
	if bg == nil && fg == nil {
		lines := viewFitLines(strings.Split(content, "\n"), w, h)
		return strings.Join(lines, "\n")
	}

	canvas := lipgloss.NewCanvas(w, h).Compose(lipgloss.NewLayer(content))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			cell := canvas.CellAt(x, y)
			if cell == nil || cell.Width == 0 {
				continue // continuation cell of a wide glyph
			}
			if cell.Style.Bg == nil {
				cell.Style.Bg = bg
			}
			if cell.Style.Fg == nil {
				cell.Style.Fg = fg
			}
		}
	}
	return canvas.Render()
}

// clampModalPanel bounds a modal panel to the terminal without padding it, so
// the compositor only overlays the panel's real footprint.
func clampModalPanel(panel string, w, h int) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	lines := strings.Split(panel, "\n")
	if len(lines) > h {
		lines = lines[:h]
	}
	for i := range lines {
		lines[i] = viewFit(lines[i], w)
	}
	return strings.Join(lines, "\n")
}

// compositeModal overlays a modal panel centered on a base frame. In color
// mode with a scrim background it uses a lipgloss compositor so the backdrop
// is dimmed behind the panel. In monochrome mode (or without a scrim) it draws
// a crisp rounded Unicode box and composites it over plain text, emitting no
// ANSI escapes when noColor is set.
func compositeModal(baseContent, modalPanel string, w, h int, scrimBG, scrimFG color.Color, noColor bool) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	if !noColor && scrimBG != nil {
		panel := clampModalPanel(modalPanel, w, h)
		backdrop := lipgloss.NewLayer(renderSurface(ansi.Strip(baseContent), w, h, scrimBG, scrimFG)).Z(0)
		overlay := lipgloss.NewLayer(panel).
			X(max(0, (w-lipgloss.Width(panel))/2)).
			Y(max(0, (h-lipgloss.Height(panel))/2)).
			Z(1)
		rendered := lipgloss.NewCompositor(backdrop, overlay).Render()
		// Keep the composited frame at an exact w × h even when the overlay
		// rectangle contains ragged or unstyled lines.
		return strings.Join(viewFitLines(strings.Split(rendered, "\n"), w, h), "\n")
	}

	baseText := baseContent
	panelText := modalPanel
	if noColor {
		baseText = ansi.Strip(baseText)
		panelText = ansi.Strip(panelText)
	}
	baseLines := viewFitLines(strings.Split(baseText, "\n"), w, h)
	panelLines := strings.Split(panelText, "\n")
	for len(panelLines) > 0 && panelLines[len(panelLines)-1] == "" {
		panelLines = panelLines[:len(panelLines)-1]
	}
	if len(panelLines) == 0 {
		panelLines = []string{""}
	}
	maxContentW := 0
	for _, line := range panelLines {
		if lw := lipgloss.Width(line); lw > maxContentW {
			maxContentW = lw
		}
	}

	boxW := min(w, maxContentW+4)
	boxH := min(h, len(panelLines)+2)
	var box []string
	if boxW >= 4 && boxH >= 3 {
		innerW := boxW - 4
		innerH := boxH - 2
		box = make([]string, 0, boxH)
		box = append(box, "╭"+strings.Repeat("─", boxW-2)+"╮")
		for i := 0; i < innerH; i++ {
			line := ""
			if i < len(panelLines) {
				line = panelLines[i]
			}
			box = append(box, "│ "+viewColumn(line, innerW)+" │")
		}
		box = append(box, "╰"+strings.Repeat("─", boxW-2)+"╯")
	} else {
		// Tiny terminal: draw the panel content without borders, still clamped.
		boxW = min(w, max(1, maxContentW))
		boxH = min(h, max(1, len(panelLines)))
		box = make([]string, 0, boxH)
		for i := 0; i < boxH; i++ {
			line := ""
			if i < len(panelLines) {
				line = panelLines[i]
			}
			box = append(box, viewColumn(line, boxW))
		}
	}

	x0 := max(0, (w-boxW)/2)
	y0 := max(0, (h-boxH)/2)
	for i, boxLine := range box {
		row := y0 + i
		if row < 0 || row >= h {
			continue
		}
		base := baseLines[row]
		prefix := ansi.Cut(base, 0, x0)
		suffix := ansi.Cut(base, x0+boxW, w)
		baseLines[row] = prefix + boxLine + suffix
	}
	return strings.Join(baseLines, "\n")
}

// viewFit truncates a value to fit within width display cells, marking clipped
// text with an ellipsis.
func viewFit(value string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(value) > width {
		return ansi.TruncateWc(value, width, "…")
	}
	return value
}

// viewFitLines normalizes lines to an exact width × height block.
func viewFitLines(lines []string, width, height int) []string {
	if height < 1 {
		return nil
	}
	result := make([]string, 0, height)
	for i := 0; i < height; i++ {
		line := ""
		if i < len(lines) {
			line = lines[i]
		}
		line = viewFit(line, width)
		if padding := width - lipgloss.Width(line); padding > 0 {
			line += strings.Repeat(" ", padding)
		}
		result = append(result, line)
	}
	return result
}

// viewColumn fits a value and pads it to an exact column width.
func viewColumn(value string, width int) string {
	width = max(0, width)
	value = viewFit(value, width)
	padding := width - lipgloss.Width(value)
	if padding <= 0 {
		return value
	}
	return value + strings.Repeat(" ", padding)
}

// viewRightAligned places right against the right edge of width, fitting left.
func viewRightAligned(width int, left, right string) string {
	left = viewFit(left, width)
	right = viewFit(right, width)
	if right == "" {
		return left
	}
	space := width - lipgloss.Width(left) - lipgloss.Width(right)
	if space < 1 {
		return viewFit(left+" "+right, width)
	}
	return left + strings.Repeat(" ", space) + right
}

// viewKeys renders key hint pairs, dropping any pair that does not fit in width.
func viewKeys(width int, keyStyle, mutedStyle lipgloss.Style, pairs ...string) string {
	var hints []string
	remaining := width
	for i := 0; i+1 < len(pairs); i += 2 {
		key, label := pairs[i], pairs[i+1]
		span := lipgloss.Width(key + " " + label)
		if span > remaining {
			break
		}
		hints = append(hints, keyStyle.Render(key)+" "+mutedStyle.Render(label))
		remaining -= span + 3
	}
	return strings.Join(hints, "   ")
}

// viewPanel renders a titled panel body padded to an exact width × height.
func viewPanel(title string, titleStyle lipgloss.Style, body []string, width, height int) []string {
	if height < 1 {
		return nil
	}
	innerWidth := max(0, width-2)
	lines := make([]string, 0, len(body)+1)
	lines = append(lines, titleStyle.Render(viewFit(title, innerWidth)))
	lines = append(lines, body...)
	for i := range lines {
		lines[i] = " " + viewColumn(lines[i], innerWidth) + " "
	}
	return viewFitLines(lines, width, height)
}

// viewColumns lays out a left and right column separated by a vertical rule.
func viewColumns(left, right []string, leftW, rightW, height int, ruleStyle lipgloss.Style) []string {
	if height < 1 {
		return nil
	}
	leftW = max(0, leftW)
	rightW = max(0, rightW)
	rule := ruleStyle.Render("│")
	lines := make([]string, 0, height)
	for i := 0; i < height; i++ {
		l, r := "", ""
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		lines = append(lines, viewColumn(l, leftW)+rule+viewColumn(r, rightW))
	}
	return lines
}

// viewProgressBar renders a filled/empty bar followed by a right-sized
// percentage. pct is accepted in 0..100 and clamped cleanly (NaN becomes 0).
func viewProgressBar(pct float64, width int, fillStyle, emptyStyle, pctStyle lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	if math.IsNaN(pct) || pct < 0 {
		pct = 0
	} else if math.IsInf(pct, 1) || pct > 100 {
		pct = 100
	}
	percent := fmt.Sprintf("%3.0f%%", pct)
	if width < 5 {
		return viewColumn(pctStyle.Render(viewFit(percent, width)), width)
	}
	barWidth := width - 5
	filled := min(barWidth, max(0, int(pct/100*float64(barWidth))))
	var bar strings.Builder
	if filled > 0 {
		bar.WriteString(fillStyle.Render(strings.Repeat("━", filled)))
	}
	if barWidth-filled > 0 {
		bar.WriteString(emptyStyle.Render(strings.Repeat("┄", barWidth-filled)))
	}
	return bar.String() + " " + pctStyle.Render(percent)
}
