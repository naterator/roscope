//go:build !plan9

package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/naterator/roscope/pkg/roscope"
)

// renderSourcesTab renders the qbitctl-style Inputs & Router Health panel for
// Tab 3 Sources, scrolling through m.sourcesScroll and returning an exact w × h
// block of display cells.
func (m *Model) renderSourcesTab(w, h int) []string {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	innerW := max(1, w-2)
	all := m.sourcesTabLines(innerW)
	visible := max(0, h-1)
	if m.sourcesScroll < 0 {
		m.sourcesScroll = 0
	}
	maxScroll := max(0, len(all)-visible)
	if m.sourcesScroll > maxScroll {
		m.sourcesScroll = maxScroll
	}
	end := min(len(all), m.sourcesScroll+visible)
	var body []string
	if end > m.sourcesScroll {
		body = all[m.sourcesScroll:end]
	}
	return viewPanel("Inputs & Router Health", m.theme.PanelTitle, body, w, h)
}

func (m *Model) sourcesTabLines(innerW int) []string {
	var lines []string
	if m.session == nil {
		lines = append(lines, m.theme.Muted.Render("No active session."))
	} else {
		health := m.session.InputHealth()
		if len(health) == 0 {
			lines = append(lines, m.theme.Muted.Render("No configured inputs."))
		} else {
			for i, ih := range health {
				if i > 0 {
					lines = append(lines, "")
				}
				lines = append(lines, m.sourcesHealthLines(ih, innerW)...)
			}
		}
	}

	diags := m.sourcesVisibleDiagnostics()
	if len(diags) > 0 {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, m.theme.PanelTitle.Render(viewFit("Recent Diagnostics", innerW)))
		for _, d := range diags {
			lines = append(lines, m.sourcesDiagnosticLines(d, innerW)...)
		}
	}
	return lines
}

func (m *Model) sourcesHealthLines(ih roscope.InputHealth, width int) []string {
	var lines []string
	state := strings.TrimSpace(ih.State)
	if state == "" {
		state = "idle"
	}
	dot := "●"
	dotStyle := m.theme.Muted
	stateStyle := m.theme.Muted
	switch state {
	case "connected", "ready":
		dot = "●"
		dotStyle = m.theme.StatusDotOK
		stateStyle = m.theme.OKText
	case "connecting", "reconnecting", "offline":
		dot = "◌"
		dotStyle = m.theme.StatusDotWarn
		stateStyle = m.theme.WarnText
	case "auth-error", "tls-error", "error":
		dot = "✕"
		dotStyle = m.theme.StatusDotErr
		stateStyle = m.theme.ErrorText
	}
	badge := dotStyle.Render(dot) + " " + stateStyle.Render(roscope.SanitizeDisplay(state))

	router := strings.TrimSpace(ih.Router)
	var routerStyled string
	if router != "" {
		clean := roscope.SanitizeDisplay(router)
		routerStyled = m.theme.RouterStyle(router).Render(clean)
	} else {
		routerStyled = m.theme.Muted.Render("local")
	}
	inputMeta := roscope.SanitizeDisplay(strings.TrimSpace(ih.Name))
	if ih.Type != "" {
		if inputMeta != "" {
			inputMeta += " · "
		}
		inputMeta += string(ih.Type)
	}
	header := "  " + badge + "  " + routerStyled
	if inputMeta != "" {
		header += "  " + m.theme.Muted.Render(roscope.SanitizeDisplay(inputMeta))
	}
	lines = append(lines, viewFit(header, width))

	early := formatTimeUTC(ih.EarliestEvent)
	last := formatTimeUTC(ih.LastEvent)
	if ih.EarliestEvent.IsZero() && ih.LastEvent.IsZero() {
		early, last = "—", "—"
	}
	bufferText := fmt.Sprintf("buffer %s..%s", early, last)
	keysText := fmt.Sprintf("gaps=%d  dropped=%d", ih.GapCount, ih.DroppedCount)
	combined := "    " + bufferText + "  " + keysText
	if ansi.StringWidth(combined) <= width {
		lines = append(lines, m.theme.Muted.Render(combined))
	} else {
		lines = append(lines, m.theme.Muted.Render(viewFit("    "+bufferText, width)))
		lines = append(lines, m.theme.Muted.Render(viewFit("    "+keysText, width)))
	}

	if errText := strings.TrimSpace(ih.LastError); errText != "" {
		errW := max(8, width-4)
		for _, wrapped := range sourcesWrapText(errText, errW) {
			lines = append(lines, "    "+m.theme.ErrorText.Render(viewFit(wrapped, errW)))
		}
	}
	return lines
}

func (m *Model) sourcesVisibleDiagnostics() []roscope.SourceDiagnostic {
	out := make([]roscope.SourceDiagnostic, 0, len(m.diagnostics))
	for _, d := range m.diagnostics {
		if strings.EqualFold(strings.TrimSpace(d.Kind), "partial-history") {
			continue
		}
		out = append(out, d)
	}
	return out
}

func (m *Model) sourcesDiagnosticLines(d roscope.SourceDiagnostic, width int) []string {
	var lines []string
	kind := strings.TrimSpace(d.Kind)
	if kind == "" {
		kind = "info"
	}
	cleanKind := roscope.SanitizeDisplay(kind)
	var tag string
	if m.theme.NoColor {
		tag = "[" + cleanKind + "]"
	} else {
		switch strings.ToLower(kind) {
		case "auth", "tls", "permission", "parse", "error":
			tag = m.theme.ErrorText.Render("[" + cleanKind + "]")
		case "missing", "skew", "rotation", "truncation", "overflow", "source":
			tag = m.theme.WarnText.Render("[" + cleanKind + "]")
		default:
			tag = m.theme.Muted.Render("[" + cleanKind + "]")
		}
	}
	head := "  " + tag
	if file := strings.TrimSpace(roscope.SanitizeDisplay(d.File)); file != "" {
		head += " " + m.theme.Muted.Render(file)
	}
	lines = append(lines, viewFit(head, width))
	if msg := strings.TrimSpace(roscope.SanitizeDisplay(d.Message)); msg != "" {
		msgW := max(8, width-4)
		for _, wrapped := range sourcesWrapText(msg, msgW) {
			lines = append(lines, "    "+m.theme.Muted.Render(viewFit(wrapped, msgW)))
		}
	}
	return lines
}

// sourcesWrapText wraps display text to width cells without dropping content,
// splitting overlong unspaced words across lines.
func sourcesWrapText(text string, width int) []string {
	width = max(4, width)
	clean := strings.TrimSpace(roscope.SanitizeDisplay(text))
	if clean == "" {
		return nil
	}
	words := strings.Fields(clean)
	var out []string
	cur := ""
	for _, word := range words {
		for ansi.StringWidth(word) > width {
			if cur != "" {
				out = append(out, cur)
				cur = ""
			}
			runes := []rune(word)
			take := 0
			cellW := 0
			for take < len(runes) {
				rw := ansi.StringWidth(string(runes[take]))
				if take > 0 && cellW+rw > width {
					break
				}
				cellW += rw
				take++
			}
			if take <= 0 {
				take = 1
			}
			out = append(out, string(runes[:take]))
			word = string(runes[take:])
		}
		if word == "" {
			continue
		}
		if cur == "" {
			cur = word
			continue
		}
		if ansi.StringWidth(cur)+1+ansi.StringWidth(word) <= width {
			cur += " " + word
		} else {
			out = append(out, cur)
			cur = word
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	if len(out) == 0 {
		return []string{clean}
	}
	return out
}
