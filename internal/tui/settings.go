//go:build !plan9

package tui

import (
	"fmt"
	"image/color"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/naterator/roscope/internal/settings"
	"github.com/naterator/roscope/internal/theme"
	"github.com/naterator/roscope/pkg/roscope"
)

type settingsState struct {
	view          string // "home", "picker", "render"
	key           string
	filter        string
	selected      int
	scroll        int
	homeSelected  int
	homeFilter    string
	snap          settings.Snapshot
	errText       string
	renderedLines []string
	priorThemeID  string
	priorColor    string
	priorTheme    Theme
	directThemes  bool
}

type settingsRow struct {
	key    string
	label  string
	group  string
	value  string
	detail string
}

func (m *Model) openSettings(directThemes bool) tea.Cmd {
	snap, err := settings.Inspect(m.configPath, m.overrides)
	errText := ""
	if err != nil {
		errText = err.Error()
		snap = settings.InspectBestEffort(m.configPath, m.overrides)
	}
	s := &settingsState{
		view:         "home",
		snap:         snap,
		errText:      errText,
		priorThemeID: m.themeID,
		priorColor:   m.colorMode,
		priorTheme:   m.theme,
		directThemes: directThemes,
	}
	m.settings = s
	if directThemes {
		m.settingsBegin("theme")
	}
	return nil
}

// settingsHasModal reports whether a floating Settings picker, effective
// configuration, or configuration wizard modal is currently open.
func (m *Model) settingsHasModal() bool {
	return m.wizard != nil || (m.settings != nil && (m.settings.view == "picker" || m.settings.view == "render"))
}

func settingsRowMatches(r settingsRow, filter string) bool {
	q := strings.ToLower(strings.TrimSpace(filter))
	if q == "" {
		return true
	}
	hay := strings.ToLower(r.key + " " + r.label + " " + r.group + " " + r.detail + " " + r.value)
	for _, w := range strings.Fields(q) {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

func (m *Model) settingsRows() []settingsRow {
	s := m.settings
	if s == nil {
		return nil
	}
	if s.view == "picker" {
		return m.settingsPickerRows(s.filter)
	}
	return m.settingsHomeRows(s.filter)
}

// settingsHomeRows builds the grouped Settings tab rows: Appearance, Startup,
// Telemetry & Graphs, Advanced, and read-only Files & Inputs metadata.
func (m *Model) settingsHomeRows(filter string) []settingsRow {
	s := m.settings
	if s == nil {
		return nil
	}
	var rows []settingsRow
	for _, desc := range settings.Settings() {
		effVal, _ := s.snap.Effective.Get(desc.Key)
		value := settings.ValueText(effVal)
		detail := strings.TrimSpace(desc.Help + " " + desc.Timing)
		switch desc.Key {
		case "theme":
			if s.view == "picker" && s.key == "theme" {
				value = m.settingsThemeValueText(m.themeID)
			} else {
				value = m.settingsThemeValueText(value)
			}
		case "color":
			if s.view == "picker" && s.key == "color" {
				value = m.colorMode
			}
		case "tui.default":
			if b, ok := effVal.(bool); ok && b {
				value = "Enabled"
			} else {
				value = "Disabled"
			}
		}
		r := settingsRow{
			key:    desc.Key,
			label:  desc.Label,
			group:  desc.Group,
			value:  value,
			detail: detail,
		}
		if settingsRowMatches(r, filter) {
			rows = append(rows, r)
		}
	}
	wiz := settingsRow{
		key:    "@wizard",
		label:  "Configuration wizard",
		group:  "Advanced",
		value:  "Add / Edit / Delete",
		detail: "Edit routers, TLS certs, credentials, files, and log directory",
	}
	if settingsRowMatches(wiz, filter) {
		rows = append(rows, wiz)
	}
	adv := settingsRow{
		key:    "@render",
		label:  "View effective configuration",
		group:  "Advanced",
		value:  "YAML",
		detail: "Inspect resolved policy and preferences (secrets never expanded)",
	}
	if settingsRowMatches(adv, filter) {
		rows = append(rows, adv)
	}

	configPath := strings.TrimSpace(m.configPath)
	if configPath == "" {
		configPath = "Not configured"
	}
	logDir := "None (API-only)"
	if m.session != nil {
		if dir := strings.TrimSpace(m.session.LogDir()); dir != "" {
			logDir = dir
		}
	}
	meta := []settingsRow{
		{
			key:    "@meta.config",
			label:  "Config file",
			group:  "Files & Inputs",
			value:  configPath,
			detail: "Active YAML configuration path",
		},
		{
			key:    "@meta.logdir",
			label:  "Log directory",
			group:  "Files & Inputs",
			value:  logDir,
			detail: "Base directory for file inputs",
		},
		{
			key:    "@meta.inputs",
			label:  "Inputs",
			group:  "Files & Inputs",
			value:  m.settingsInputsSummary(),
			detail: "Configured file and RouterOS inputs",
		},
	}
	for _, r := range meta {
		if settingsRowMatches(r, filter) {
			rows = append(rows, r)
		}
	}
	return rows
}

// settingsThemeValueText formats the effective theme value with its display
// name while retaining the canonical ID when the two differ.
func (m *Model) settingsThemeValueText(effective string) string {
	val := strings.TrimSpace(effective)
	if val == "" {
		val = theme.Default
	}
	sc := theme.Resolve(val, m.darkBG)
	name := strings.TrimSpace(sc.Name)
	if name == "" {
		return val
	}
	if strings.EqualFold(name, val) {
		return name
	}
	return fmt.Sprintf("%s (%s)", name, val)
}

// settingsInputsSummary returns a concise breakdown of configured inputs.
func (m *Model) settingsInputsSummary() string {
	if m.session == nil || m.session.Config() == nil {
		return "None"
	}
	counts := map[roscope.InputKind]int{}
	for _, in := range m.session.Config().EffectiveInputs() {
		kind := in.Type
		if kind == "" {
			kind = roscope.InputFile
		}
		counts[kind]++
	}
	api := counts[roscope.InputRouterOSAPI]
	rest := counts[roscope.InputRouterOSREST]
	file := counts[roscope.InputFile]
	if api == 0 && rest == 0 && file > 0 {
		return "file-based"
	}
	var parts []string
	if api > 0 {
		parts = append(parts, fmt.Sprintf("%d routeros-api", api))
	}
	if rest > 0 {
		parts = append(parts, fmt.Sprintf("%d routeros-rest", rest))
	}
	if file > 0 {
		parts = append(parts, fmt.Sprintf("%d file", file))
	}
	if len(parts) == 0 {
		return "None"
	}
	return strings.Join(parts, ", ")
}

func (m *Model) settingsPickerRows(filter string) []settingsRow {
	s := m.settings
	if s == nil {
		return nil
	}
	desc, ok := settings.LookupSetting(s.key)
	if !ok {
		return nil
	}
	var rows []settingsRow
	for _, opt := range desc.Options {
		r := settingsRow{key: opt, label: opt}
		if desc.Kind == "theme" {
			if sc, ok := theme.Lookup(opt); ok {
				r.label = sc.Name
				kind := sc.Kind
				if kind == "" {
					kind = "dark"
				}
				r.group = strings.ToUpper(kind[:1]) + kind[1:]
				r.detail = sc.Description
				var aliases []string
				for alias, target := range theme.Aliases() {
					if target == sc.ID {
						aliases = append(aliases, alias)
					}
				}
				sort.Strings(aliases)
				for _, alias := range aliases {
					r.detail += " (" + alias + ")"
				}
			}
		} else if desc.Kind == "bool" {
			if opt == "true" {
				r.label = "On (true)"
			} else {
				r.label = "Off (false)"
			}
		}
		if settingsRowMatches(r, filter) {
			rows = append(rows, r)
		}
	}
	return rows
}

func (m *Model) settingsBegin(key string) {
	s := m.settings
	if s == nil {
		return
	}
	if strings.HasPrefix(key, "@meta.") {
		return
	}
	s.homeSelected = s.selected
	s.homeFilter = s.filter
	s.key = key
	s.filter = ""
	s.errText = ""
	s.scroll = 0

	if key == "@render" {
		s.view = "render"
		b, err := settings.RenderEffective(m.configPath, m.overrides, false, m.darkBG)
		if err != nil {
			s.renderedLines = []string{"Error rendering configuration: " + err.Error()}
		} else {
			s.renderedLines = strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		}
		return
	}

	s.view = "picker"
	s.selected = 0
	cur, _ := s.snap.Effective.Get(key)
	curText := settings.ValueText(cur)
	for i, r := range m.settingsRows() {
		if r.key == curText {
			s.selected = i
			break
		}
	}
	m.applySettingsPreview()
}

func (m *Model) applySettingsPreview() {
	s := m.settings
	if s == nil || s.view != "picker" {
		return
	}
	rows := m.settingsRows()
	if len(rows) == 0 || s.selected < 0 || s.selected >= len(rows) {
		return
	}
	choice := rows[s.selected].key
	switch s.key {
	case "theme":
		m.applyAppearance(choice, m.colorMode)
	case "color":
		m.applyAppearance(m.themeID, choice)
	}
}

func (m *Model) settingsRenderVisibleLines() int {
	s := m.settings
	if s == nil || m.height <= 0 {
		return 1
	}
	panelH := settingsRenderPanelHeight(settingsModalMaxHeight(m.height), max(1, len(s.renderedLines)))
	return max(1, settingsRenderLayoutFor(panelH).listH)
}

func (m *Model) settingsRenderMaxScroll() int {
	s := m.settings
	if s == nil || len(s.renderedLines) == 0 {
		return 0
	}
	if m.height <= 0 {
		return max(0, len(s.renderedLines)-1)
	}
	return max(0, len(s.renderedLines)-m.settingsRenderVisibleLines())
}

func (m *Model) settingsMove(delta int) {
	s := m.settings
	if s == nil {
		return
	}
	if s.view == "render" {
		s.scroll = min(max(0, s.scroll+delta), m.settingsRenderMaxScroll())
		return
	}
	rows := m.settingsRows()
	if len(rows) == 0 {
		return
	}
	if s.view == "picker" {
		s.selected = (s.selected + delta + len(rows)) % len(rows)
	} else {
		s.selected = min(max(0, s.selected+delta), len(rows)-1)
	}
	m.applySettingsPreview()
}

func (m *Model) settingsConfirm() tea.Cmd {
	s := m.settings
	if s == nil {
		return nil
	}
	rows := m.settingsRows()
	if len(rows) == 0 || s.selected < 0 || s.selected >= len(rows) {
		return nil
	}
	chosen := rows[s.selected]
	if s.view == "home" {
		switch chosen.key {
		case "@wizard":
			return m.openConfigWizard(wizStepOverview)
		case "@meta.logdir":
			if strings.TrimSpace(m.configPath) == "" {
				return nil
			}
			return m.openConfigWizard(wizStepLogDir)
		case "@meta.inputs":
			if strings.TrimSpace(m.configPath) == "" {
				return nil
			}
			return m.openConfigWizard(wizStepOverview)
		}
		if strings.HasPrefix(chosen.key, "@meta.") {
			return nil
		}
		m.settingsBegin(chosen.key)
		return nil
	}
	if s.view == "render" {
		m.settingsCancel()
		return nil
	}
	return m.settingsSelectAndSave(s.key, chosen.key)
}

// applyMetricsIntervalSetting updates the live Graphs poll cadence to match a
// saved metrics_interval value (or resets it to the default).
func (m *Model) applyMetricsIntervalSetting(text string) {
	if m.graphs == nil {
		return
	}
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "1s":
		m.graphs.pollInterval = time.Second
	case "2s":
		m.graphs.pollInterval = 2 * time.Second
	case "5s":
		m.graphs.pollInterval = 5 * time.Second
	case "10s":
		m.graphs.pollInterval = 10 * time.Second
	case "off":
		m.graphs.pollInterval = 0
	default:
		m.graphs.pollInterval = roscope.DefaultMetricsInterval
	}
}

func (m *Model) settingsSelectAndSave(key, value string) tea.Cmd {
	s := m.settings
	if s == nil {
		return nil
	}
	expected := s.snap.Stored[key]
	updated, err := settings.Change(m.ctx, m.configPath, key, value, false, &expected, m.overrides)
	if err != nil {
		s.errText = err.Error()
		return nil
	}
	s.snap = updated
	s.errText = ""
	s.priorThemeID = updated.Effective.Theme
	s.priorColor = updated.Effective.Color
	m.applyAppearance(updated.Effective.Theme, updated.Effective.Color)
	s.priorTheme = m.theme
	if key == "metrics_interval" {
		m.applyMetricsIntervalSetting(updated.Effective.MetricsInterval)
	}
	if s.directThemes {
		m.settings = nil
		return nil
	}
	s.view = "home"
	s.filter = s.homeFilter
	s.selected = s.homeSelected
	s.scroll = 0
	return nil
}

func (m *Model) settingsResetSelected() tea.Cmd {
	s := m.settings
	if s == nil || s.view != "home" {
		return nil
	}
	rows := m.settingsRows()
	if len(rows) == 0 || s.selected < 0 || s.selected >= len(rows) {
		return nil
	}
	key := rows[s.selected].key
	if key == "@render" || key == "@wizard" || strings.HasPrefix(key, "@meta.") {
		return nil
	}
	expected := s.snap.Stored[key]
	updated, err := settings.Change(m.ctx, m.configPath, key, "", true, &expected, m.overrides)
	if err != nil {
		s.errText = err.Error()
		return nil
	}
	s.snap = updated
	s.errText = ""
	s.priorThemeID = updated.Effective.Theme
	s.priorColor = updated.Effective.Color
	m.applyAppearance(updated.Effective.Theme, updated.Effective.Color)
	s.priorTheme = m.theme
	if key == "metrics_interval" {
		m.applyMetricsIntervalSetting(updated.Effective.MetricsInterval)
	}
	return nil
}

func (m *Model) settingsCancel() {
	if m.wizard != nil {
		m.closeConfigWizard()
		return
	}
	s := m.settings
	if s == nil {
		return
	}
	// Restore exact prior appearance with zero disk writes.
	m.themeID = s.priorThemeID
	m.colorMode = s.priorColor
	m.theme = s.priorTheme
	if s.view != "home" && !s.directThemes {
		s.view = "home"
		s.filter = s.homeFilter
		s.selected = s.homeSelected
		s.scroll = 0
		s.errText = ""
		return
	}
	m.settings = nil
}

func (m *Model) handleSettingsKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	s := m.settings
	if s == nil {
		return m, nil
	}
	switch msg.String() {
	case "esc":
		m.settingsCancel()
		return m, nil
	case "enter":
		if s.view != "render" {
			return m, m.settingsConfirm()
		}
		m.settingsCancel()
		return m, nil
	case "ctrl+r":
		if s.view == "home" {
			return m, m.settingsResetSelected()
		}
		return m, nil
	case "up":
		m.settingsMove(-1)
		return m, nil
	case "down":
		m.settingsMove(1)
		return m, nil
	case "pgup":
		if s.view == "render" {
			m.settingsMove(-max(1, m.settingsRenderVisibleLines()-1))
		} else {
			m.settingsMove(-max(1, m.height-10))
		}
		return m, nil
	case "pgdown":
		if s.view == "render" {
			m.settingsMove(max(1, m.settingsRenderVisibleLines()-1))
		} else {
			m.settingsMove(max(1, m.height-10))
		}
		return m, nil
	case "home":
		if s.view == "render" {
			s.scroll = 0
		}
		return m, nil
	case "end":
		if s.view == "render" {
			s.scroll = m.settingsRenderMaxScroll()
		}
		return m, nil
	case "ctrl+u":
		if s.view == "render" {
			m.settingsMove(-max(1, m.settingsRenderVisibleLines()/2))
		}
		return m, nil
	case "ctrl+d":
		if s.view == "render" {
			m.settingsMove(max(1, m.settingsRenderVisibleLines()/2))
		}
		return m, nil
	case "backspace":
		if s.view != "render" {
			r := []rune(s.filter)
			if len(r) > 0 {
				s.filter = string(r[:len(r)-1])
				s.selected = 0
				m.applySettingsPreview()
			}
		}
		return m, nil
	default:
		if s.view == "render" {
			switch msg.String() {
			case "k":
				m.settingsMove(-1)
			case "j":
				m.settingsMove(1)
			case "g":
				s.scroll = 0
			case "G":
				s.scroll = m.settingsRenderMaxScroll()
			case "space", " ":
				m.settingsMove(max(1, m.settingsRenderVisibleLines()-1))
			}
			return m, nil
		}
		if txt := msg.Key().Text; txt != "" {
			s.filter += roscope.SanitizeDisplay(txt)
			s.selected = 0
			m.applySettingsPreview()
		}
		return m, nil
	}
}

// renderSettingsTab renders the full-page Settings tab. width and height are
// the outer panel dimensions; the returned slice always fits exactly w × h.
func (m *Model) renderSettingsTab(w, h int) []string {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	s := m.settings
	if s == nil {
		return viewFitLines([]string{m.theme.Muted.Render("Settings unavailable.")}, w, h)
	}
	filter := s.filter
	if s.view != "home" {
		filter = s.homeFilter
	}
	rows := m.settingsHomeRows(filter)
	innerW := max(1, w-2)
	sel := s.selected
	if s.view != "home" {
		sel = s.homeSelected
	}
	selected := 0
	if len(rows) > 0 {
		selected = min(max(0, sel), len(rows)-1)
	}

	var fixed []string
	if filter != "" {
		fixed = append(fixed, m.settingsFilterLine(filter, innerW))
	}
	if strings.TrimSpace(s.errText) != "" {
		fixed = append(fixed, m.settingsErrorLine(s.errText, innerW))
	}
	if maxFixed := max(0, h-1); len(fixed) > maxFixed {
		fixed = fixed[:maxFixed]
	}

	listLines := make([]string, 0, len(rows)+8)
	rowLine := make([]int, len(rows))
	lastGroup := ""
	for i, r := range rows {
		if r.group != "" && r.group != lastGroup {
			if len(listLines) > 0 {
				listLines = append(listLines, "")
			}
			listLines = append(listLines, m.theme.PanelTitle.Render(viewFit(roscope.SanitizeDisplay(r.group), innerW)))
			lastGroup = r.group
		}
		rowLine[i] = len(listLines)
		listLines = append(listLines, m.renderSettingsHomeRow(r, i == selected, innerW))
	}
	if len(rows) == 0 {
		listLines = append(listLines, m.theme.Muted.Render(viewFit("No matching items.", innerW)))
	}

	visible := max(1, h-1-len(fixed))
	start := 0
	if len(rows) > 0 {
		selectedLine := rowLine[selected]
		start = max(0, selectedLine-visible+1)
		// When the final metadata row is selected, bottom-align the viewport so
		// the trailing file paths stay visible.
		if selected == len(rows)-1 {
			bottom := max(0, len(listLines)-visible)
			if bottom <= selectedLine {
				start = bottom
			}
		}
		start = min(start, max(0, len(listLines)-visible))
	}
	if s.view == "home" {
		s.scroll = start
	}
	end := min(len(listLines), start+visible)
	body := make([]string, 0, len(fixed)+max(0, end-start))
	body = append(body, fixed...)
	if start < end {
		body = append(body, listLines[start:end]...)
	}
	return viewPanel("Settings", m.theme.PanelTitle, body, w, h)
}

func (m *Model) settingsFilterLine(filter string, width int) string {
	line := m.theme.DialogHead.Render("› ") + roscope.SanitizeDisplay(filter) + "_"
	return renderSurfaceMode(viewFit(line, width), width, 1, m.theme.FieldBG, m.theme.TextFG, m.theme.NoColor)
}

func (m *Model) settingsErrorLine(errText string, width int) string {
	return m.theme.ErrorText.Render(viewFit("ERR: "+roscope.SanitizeDisplay(errText), width))
}

func (m *Model) renderSettingsHomeRow(r settingsRow, selected bool, width int) string {
	width = max(1, width)
	rowWidth := max(1, width-2)
	value := roscope.SanitizeDisplay(r.value)
	var row string
	if strings.HasPrefix(r.key, "@meta.") {
		row = m.settingsMetadataRow(r.label, value, rowWidth)
	} else {
		swatch := ""
		if r.key == "theme" && !selected && m.settings != nil {
			eff, _ := m.settings.snap.Effective.Get("theme")
			themeID := settings.ValueText(eff)
			if m.settings.view == "picker" && m.settings.key == "theme" && strings.TrimSpace(m.themeID) != "" {
				themeID = m.themeID
			}
			scheme := theme.Resolve(themeID, m.darkBG)
			swatch = m.settingsThemeSwatch(scheme, 4)
		}
		row = m.settingsFieldRow(r.label, value, swatch, rowWidth)
	}
	if selected {
		raw := viewFit("› "+ansi.Strip(row), width)
		return m.theme.Selected.Width(width).Render(viewColumn(raw, width))
	}
	return viewFit("  "+row, width)
}

// settingsFieldRow mirrors qbitctl's viewConfigRow: a Field-tinted label cell,
// a rule, and a Panel-tinted value cell painted with renderSurface.
func (m *Model) settingsFieldRow(label, value, swatch string, width int) string {
	width = max(1, width)
	labelWidth := min(28, max(16, width-24))
	if maxLabel := max(4, width-6); labelWidth > maxLabel {
		labelWidth = maxLabel
	}
	label = roscope.SanitizeDisplay(strings.TrimSpace(label))
	if value == "" {
		value = "Not configured"
	}
	labelCell := m.theme.FieldLabel.Render(" " + viewColumn(label, labelWidth) + " ")
	valueW := max(1, width-labelWidth-4)
	var valueCell string
	swW := ansi.StringWidth(swatch)
	if swatch != "" && swW > 0 && valueW >= swW+2 {
		plainW := max(1, valueW-swW-1)
		plain := viewFit(value, plainW)
		valueCell = m.theme.FieldValue.Render(" "+viewColumn(plain, plainW)) + m.theme.FieldValue.Render(" ") + swatch
	} else {
		valueCell = m.theme.FieldValue.Render(" " + viewFit(value, valueW))
	}
	line := labelCell + m.theme.Rule.Render("│") + valueCell
	return renderSurfaceMode(viewFit(line, width), width, 1, m.theme.PanelBG, m.theme.TextFG, m.theme.NoColor)
}

// settingsMetadataRow renders read-only File & Inputs metadata with a compact
// muted treatment matching qbitctl's viewConfigMetadataRow.
func (m *Model) settingsMetadataRow(label, value string, width int) string {
	width = max(1, width)
	labelWidth := min(16, max(14, width/4))
	label = roscope.SanitizeDisplay(strings.TrimSpace(label))
	value = roscope.SanitizeDisplay(strings.TrimSpace(value))
	if value == "" {
		value = "Not configured"
	}
	labelStyle := m.theme.Muted
	if m.theme.FieldBG != nil {
		labelStyle = labelStyle.Background(m.theme.FieldBG)
	}
	labelCell := labelStyle.Render(" " + viewColumn(label, labelWidth) + " ")
	valueCell := m.theme.Muted.Render(" " + viewFit(value, max(1, width-labelWidth-4)))
	line := labelCell + m.theme.Rule.Render("│") + valueCell
	return renderSurfaceMode(viewFit(line, width), width, 1, m.theme.PanelBG, m.theme.TextFG, m.theme.NoColor)
}

// settingsThemeSwatch renders compact colored swatch blocks for a scheme when
// color output is active; it emits nothing in NoColor mode.
func (m *Model) settingsThemeSwatch(sc theme.Scheme, blocks int) string {
	if m.theme.NoColor || m.theme.Profile < colorprofile.ANSI || blocks <= 0 {
		return ""
	}
	p := sc.Palette
	var colors []string
	for _, hex := range []string{p.Base, p.Accent, p.Success, p.Warning, p.Error, p.Key} {
		if hex == "" || len(colors) >= blocks {
			continue
		}
		colors = append(colors, hex)
	}
	if len(colors) == 0 {
		if sc.ID == "terminal-native" || sc.Kind == "terminal" {
			fallback := []string{
				m.theme.OKText.Render("■"),
				m.theme.WarnText.Render("■"),
				m.theme.ErrorText.Render("■"),
				m.theme.Charts.RX.Render("■"),
			}
			return strings.Join(fallback[:min(len(fallback), blocks)], "")
		}
		return ""
	}
	var b strings.Builder
	for _, hex := range colors {
		b.WriteString(lipgloss.NewStyle().Background(lipgloss.Color(hex)).Render("  "))
	}
	return b.String()
}

type settingsModalLayout struct {
	topPad            bool
	blankAfterTitle   bool
	filter            bool
	spacerAfterFilter bool
	blankBeforeFooter bool
	footer            bool
	bottomPad         bool
	listH             int
}

func settingsModalMaxHeight(h int) int {
	if h <= 0 {
		return 0
	}
	maxH := (h * 3) / 4
	if maxH < 1 {
		maxH = 1
	}
	if maxH > h {
		maxH = h
	}
	return maxH
}

// settingsModalWidth centers floating Settings modals around 50–62% of the
// terminal width, clamping cleanly on compact terminals.
func settingsModalWidth(w int) (panelW, innerW, padX int) {
	if w < 1 {
		w = 1
	}
	switch {
	case w < 30:
		padX = 0
	case w < 48:
		padX = 1
	default:
		padX = 2
	}
	ideal := w / 2
	target := max(ideal, (w*58)/100)
	if w >= 48 {
		minW := min(w-2, 44)
		maxW := min(w-2, max(ideal, (w*62)/100))
		panelW = max(ideal, min(target, maxW))
		if panelW < minW {
			panelW = min(w-2, minW)
		}
	} else {
		minW := min(w, 38)
		panelW = max(minW, min(w, target))
	}
	if panelW > w {
		panelW = w
	}
	if panelW < 1 {
		panelW = 1
	}
	innerW = max(1, panelW-2*padX)
	return panelW, innerW, padX
}

// settingsRenderModalWidth sizes the floating Effective Configuration YAML
// modal wider (~86% of terminal width) so long YAML expressions and rules stay
// readable without premature truncation.
func settingsRenderModalWidth(w int) (panelW, innerW, padX int) {
	if w < 1 {
		w = 1
	}
	switch {
	case w < 30:
		padX = 0
	case w < 48:
		padX = 1
	default:
		padX = 2
	}
	if w >= 48 {
		target := (w * 86) / 100
		minW := min(w-2, 64)
		maxW := max(minW, w-4)
		panelW = min(maxW, max(minW, target))
	} else {
		panelW = max(min(w, 38), min(w-2, (w*90)/100))
	}
	if panelW > w {
		panelW = w
	}
	if panelW < 1 {
		panelW = 1
	}
	innerW = max(1, panelW-2*padX)
	return panelW, innerW, padX
}

func settingsPickerLayoutFor(panelH int) settingsModalLayout {
	switch {
	case panelH <= 0:
		return settingsModalLayout{}
	case panelH >= 11:
		return settingsModalLayout{
			topPad:            true,
			blankAfterTitle:   true,
			filter:            true,
			spacerAfterFilter: true,
			blankBeforeFooter: true,
			footer:            true,
			bottomPad:         true,
			listH:             panelH - 8,
		}
	case panelH >= 10:
		return settingsModalLayout{
			filter:            true,
			spacerAfterFilter: true,
			blankBeforeFooter: true,
			footer:            true,
			listH:             panelH - 5,
		}
	case panelH >= 7:
		return settingsModalLayout{
			filter:            true,
			blankBeforeFooter: true,
			footer:            true,
			listH:             panelH - 4,
		}
	case panelH >= 4:
		return settingsModalLayout{
			filter: true,
			footer: true,
			listH:  panelH - 3,
		}
	case panelH == 3:
		return settingsModalLayout{filter: true, footer: true}
	case panelH == 2:
		return settingsModalLayout{filter: true}
	default:
		return settingsModalLayout{}
	}
}

func settingsRenderLayoutFor(panelH int) settingsModalLayout {
	switch {
	case panelH <= 0:
		return settingsModalLayout{}
	case panelH >= 11:
		return settingsModalLayout{
			topPad:            true,
			blankAfterTitle:   true,
			blankBeforeFooter: true,
			footer:            true,
			bottomPad:         true,
			listH:             panelH - 6,
		}
	case panelH >= 8:
		return settingsModalLayout{
			blankAfterTitle:   true,
			blankBeforeFooter: true,
			footer:            true,
			listH:             panelH - 4,
		}
	case panelH >= 5:
		return settingsModalLayout{
			blankBeforeFooter: true,
			footer:            true,
			listH:             panelH - 3,
		}
	case panelH >= 3:
		return settingsModalLayout{
			footer: true,
			listH:  panelH - 2,
		}
	case panelH == 2:
		return settingsModalLayout{listH: 1}
	default:
		return settingsModalLayout{}
	}
}

func settingsModalContentCount(rows []settingsRow, withSeparators bool) int {
	if len(rows) == 0 {
		return 1
	}
	count := 0
	lastGroup := ""
	hasGroup := false
	for _, r := range rows {
		if r.group != "" && (!hasGroup || r.group != lastGroup) {
			if withSeparators && hasGroup {
				count++
			}
			count++
			lastGroup = r.group
			hasGroup = true
		}
		count++
	}
	return count
}

func settingsPickerPanelHeight(maxH int, rows []settingsRow, hasError bool) int {
	if maxH <= 0 {
		return 0
	}
	minH := min(maxH, 4)
	needed := settingsModalContentCount(rows, false)
	if hasError {
		needed++
	}
	fit := func(n int) int {
		for ph := minH; ph <= maxH; ph++ {
			if settingsPickerLayoutFor(ph).listH >= n {
				return ph
			}
		}
		return maxH
	}
	panelH := fit(needed)
	if settingsPickerLayoutFor(panelH).listH >= 13 {
		neededSep := settingsModalContentCount(rows, true)
		if hasError {
			neededSep++
		}
		panelH = fit(neededSep)
	}
	return panelH
}

func settingsRenderPanelHeight(maxH, needed int) int {
	if maxH <= 0 {
		return 0
	}
	if needed < 1 {
		needed = 1
	}
	minH := min(maxH, 4)
	for ph := minH; ph <= maxH; ph++ {
		if settingsRenderLayoutFor(ph).listH >= needed {
			return ph
		}
	}
	return maxH
}

func (m *Model) settingsModalTitle(title string, innerW int, hintPairs ...string) (string, bool) {
	left := m.theme.DialogHead.Render(viewFit(roscope.SanitizeDisplay(title), innerW))
	right := viewKeys(innerW, m.theme.KeyHint, m.theme.Muted, hintPairs...)
	if right != "" && ansi.StringWidth(left)+1+ansi.StringWidth(right) <= innerW {
		return viewRightAligned(innerW, left, right), true
	}
	return left, false
}

func (m *Model) settingsModalFooter(innerW int, pairs ...string) string {
	build := func(sep string) string {
		parts := make([]string, 0, len(pairs)/2)
		for i := 0; i+1 < len(pairs); i += 2 {
			parts = append(parts, m.theme.KeyHint.Render(pairs[i])+" "+m.theme.Muted.Render(pairs[i+1]))
		}
		return strings.Join(parts, sep)
	}
	for _, sep := range []string{"   ", "  ", " "} {
		out := build(sep)
		if ansi.StringWidth(out) <= innerW {
			return out
		}
	}
	return viewKeys(innerW, m.theme.KeyHint, m.theme.Muted, pairs...)
}

func (m *Model) settingsModalFilterLine(filter string, innerW int) string {
	var line string
	if filter == "" {
		line = m.theme.DialogHead.Render("› ") + m.theme.Muted.Render("Type to filter…")
	} else {
		line = m.theme.DialogHead.Render("› ") + roscope.SanitizeDisplay(filter) + "_"
	}
	return renderSurfaceMode(viewFit(line, innerW), innerW, 1, m.theme.FieldBG, m.theme.TextFG, m.theme.NoColor)
}

func (m *Model) settingsModalGroupHeader(group string, innerW int) string {
	text := viewFit("  "+roscope.SanitizeDisplay(group), innerW)
	if m.theme.NoColor {
		return m.theme.Muted.Render(text)
	}
	switch strings.ToLower(group) {
	case "dark":
		return m.theme.DialogHead.Render(text)
	case "light":
		return m.theme.WarnText.Render(text)
	case "terminal":
		return m.theme.Charts.Mem.Bold(true).Render(text)
	default:
		return m.theme.DialogHead.Render(text)
	}
}

func (m *Model) settingsModalOptionRow(r settingsRow, selected bool, width int) string {
	width = max(1, width)
	prefix := "  "
	if selected {
		prefix = "› "
	}
	name := roscope.SanitizeDisplay(r.label)
	detail := strings.TrimSpace(roscope.SanitizeDisplay(r.detail))
	sw := ""
	if m.settings != nil && m.settings.key == "theme" {
		if sc, ok := theme.Lookup(r.key); ok {
			sw = m.settingsThemeSwatch(sc, 4)
		}
	}
	nameW := min(18, max(10, width/3))
	if selected {
		swW := ansi.StringWidth(sw)
		if sw != "" && 2+nameW+1+swW+4 <= width {
			left := m.theme.Selected.Render(prefix + viewColumn(name, nameW))
			gap := m.theme.Selected.Render(" ")
			leftW := 2 + nameW
			rightW := width - leftW - 1 - swW
			rightText := "  " + detail
			right := m.theme.Selected.Render(viewColumn(rightText, rightW))
			return left + gap + sw + right
		}
		plain := prefix + name
		if detail != "" && width >= 28 {
			plain += " · " + detail
		}
		return m.theme.Selected.Width(width).Render(viewColumn(viewFit(plain, width), width))
	}
	row := prefix + m.theme.NormalText.Render(viewColumn(name, nameW))
	used := 2 + nameW
	if sw != "" {
		swW := ansi.StringWidth(sw)
		if used+1+swW <= width {
			row += " " + sw
			used += 1 + swW
		}
	}
	if detail != "" {
		detailW := width - used - 2
		if detailW >= 4 {
			row += m.theme.Muted.Render("  " + viewFit(detail, detailW))
		}
	}
	return viewFit(row, width)
}

func (m *Model) settingsPickerListLines(rows []settingsRow, innerW int, withSeparators bool) ([]string, int) {
	if len(rows) == 0 {
		return []string{m.theme.Muted.Render(viewFit("  No matching options.", innerW))}, 0
	}
	selected := 0
	if m.settings != nil {
		selected = m.settings.selected
	}
	lines := make([]string, 0, len(rows)+8)
	selectedRow := 0
	lastGroup := ""
	hasGroup := false
	for i, r := range rows {
		if r.group != "" && (!hasGroup || r.group != lastGroup) {
			if withSeparators && hasGroup {
				lines = append(lines, "")
			}
			lines = append(lines, m.settingsModalGroupHeader(r.group, innerW))
			lastGroup = r.group
			hasGroup = true
		}
		if i == selected {
			selectedRow = len(lines)
		}
		lines = append(lines, m.settingsModalOptionRow(r, i == selected, innerW))
	}
	return lines, selectedRow
}

// renderSettingsModal returns the floating Picker / Effective Configuration
// panel for compositeModal. It is painted with PanelBG + TextFG and sized to
// at most 75% of terminal height; compositeModal centers it over the dimmed
// active TUI (so live theme previews repaint the scrim and tab behind it).
func (m *Model) renderSettingsModal(w, h int) string {
	if m.wizard != nil {
		return m.renderConfigWizardModal(w, h)
	}
	s := m.settings
	if s == nil || w <= 0 || h <= 0 || !m.settingsHasModal() {
		return ""
	}
	maxH := settingsModalMaxHeight(h)
	if maxH <= 0 {
		return ""
	}
	if s.view == "render" {
		panelW, innerW, padX := settingsRenderModalWidth(w)
		if panelW <= 0 {
			return ""
		}
		return m.renderSettingsRenderPanel(panelW, maxH, innerW, padX)
	}
	panelW, innerW, padX := settingsModalWidth(w)
	if panelW <= 0 {
		return ""
	}
	return m.renderSettingsPickerPanel(panelW, maxH, innerW, padX)
}

func (m *Model) renderSettingsPickerPanel(panelW, maxH, innerW, padX int) string {
	s := m.settings
	if s == nil {
		return ""
	}
	rows := m.settingsRows()
	panelH := settingsPickerPanelHeight(maxH, rows, strings.TrimSpace(s.errText) != "")
	layout := settingsPickerLayoutFor(panelH)
	withSeparators := layout.listH >= 13
	listLines, selectedRow := m.settingsPickerListLines(rows, innerW, withSeparators)

	desc, _ := settings.LookupSetting(s.key)
	titleText := strings.TrimSpace(desc.Label)
	if titleText == "" {
		titleText = s.key
	}
	title, titleHasEsc := m.settingsModalTitle(titleText, innerW, "esc", "cancel")

	footerPairs := []string{"↑/↓", "preview", "Enter", "save"}
	if s.key != "theme" && s.key != "color" {
		footerPairs[1] = "move"
	}
	if !titleHasEsc {
		footerPairs = append(footerPairs, "Esc", "cancel")
	}

	lines := make([]string, 0, panelH)
	if layout.topPad {
		lines = append(lines, "")
	}
	lines = append(lines, title)
	if layout.blankAfterTitle {
		lines = append(lines, "")
	}
	if layout.filter {
		lines = append(lines, m.settingsModalFilterLine(s.filter, innerW))
	}
	if layout.spacerAfterFilter {
		lines = append(lines, "")
	}
	listSlots := layout.listH
	if strings.TrimSpace(s.errText) != "" && listSlots > 0 {
		lines = append(lines, m.theme.ErrorText.Render(viewFit("ERR: "+roscope.SanitizeDisplay(s.errText), innerW)))
		listSlots--
	}
	if listSlots > 0 {
		start := 0
		if selectedRow >= 0 && len(listLines) > 0 {
			start = min(max(0, selectedRow-listSlots/2), max(0, len(listLines)-listSlots))
		}
		for i := 0; i < listSlots; i++ {
			idx := start + i
			if idx >= 0 && idx < len(listLines) {
				lines = append(lines, listLines[idx])
			} else {
				lines = append(lines, "")
			}
		}
	}
	if layout.blankBeforeFooter {
		lines = append(lines, "")
	}
	if layout.footer {
		lines = append(lines, m.settingsModalFooter(innerW, footerPairs...))
	}
	if layout.bottomPad {
		lines = append(lines, "")
	}
	return settingsPaintModalPanel(lines, panelW, panelH, innerW, padX, m.theme.PanelBG, m.theme.TextFG, m.theme.NoColor)
}

func (m *Model) renderSettingsRenderPanel(panelW, maxH, innerW, padX int) string {
	s := m.settings
	if s == nil {
		return ""
	}
	content := make([]string, 0, len(s.renderedLines))
	for _, line := range s.renderedLines {
		content = append(content, roscope.SanitizeDisplay(line))
	}
	if len(content) == 0 {
		content = append(content, "No effective configuration available.")
	}
	panelH := settingsRenderPanelHeight(maxH, len(content))
	layout := settingsRenderLayoutFor(panelH)
	title, titleHasEsc := m.settingsModalTitle("Effective Configuration", innerW, "esc", "back")

	lines := make([]string, 0, panelH)
	if layout.topPad {
		lines = append(lines, "")
	}
	lines = append(lines, title)
	if layout.blankAfterTitle {
		lines = append(lines, "")
	}
	start := 0
	if layout.listH > 0 {
		start = min(max(0, s.scroll), max(0, len(content)-layout.listH))
		s.scroll = start
		for i := 0; i < layout.listH; i++ {
			idx := start + i
			if idx >= 0 && idx < len(content) {
				styled := highlightYAMLLine(content[idx], m.theme)
				lines = append(lines, viewFit(styled, innerW))
			} else {
				lines = append(lines, "")
			}
		}
	}
	if layout.blankBeforeFooter {
		lines = append(lines, "")
	}
	if layout.footer {
		footerPairs := []string{"↑/↓", "scroll", "PgUp/PgDn", "page", "g/G", "top/end"}
		if !titleHasEsc {
			footerPairs = append(footerPairs, "esc", "back")
		}
		left := m.settingsModalFooter(innerW, footerPairs...)
		if layout.listH > 0 && len(content) > layout.listH {
			end := min(len(content), start+layout.listH)
			pos := m.theme.Muted.Render(fmt.Sprintf("%d–%d / %d", start+1, end, len(content)))
			if ansi.StringWidth(left)+2+ansi.StringWidth(pos) <= innerW {
				left = viewRightAligned(innerW, left, pos)
			}
		}
		lines = append(lines, left)
	}
	if layout.bottomPad {
		lines = append(lines, "")
	}
	return settingsPaintModalPanel(lines, panelW, panelH, innerW, padX, m.theme.PanelBG, m.theme.TextFG, m.theme.NoColor)
}

func settingsPaintModalPanel(lines []string, panelW, panelH, innerW, padX int, bg, fg color.Color, noColor bool) string {
	padding := strings.Repeat(" ", padX)
	padded := make([]string, panelH)
	for i := 0; i < panelH; i++ {
		line := ""
		if i < len(lines) {
			line = lines[i]
		}
		padded[i] = padding + viewColumn(line, innerW) + padding
	}
	return renderSurfaceMode(strings.Join(padded, "\n"), panelW, panelH, bg, fg, noColor)
}

// renderSettingsBody keeps the legacy Settings body working until the tabbed
// render.go wiring uses renderSettingsTab and renderSettingsModal directly.
func (m *Model) renderSettingsBody(w, h int) []string {
	s := m.settings
	if s == nil {
		return nil
	}
	if s.view == "home" {
		return m.renderSettingsTab(w, h)
	}
	var lines []string
	switch s.view {
	case "render":
		lines = append(lines, m.theme.DialogHead.Render("Effective Configuration  (↑/↓ scroll, Esc back)"))
		lines = append(lines, m.theme.Rule.Render(strings.Repeat("─", w)))
		visH := max(1, h-len(lines))
		end := min(len(s.renderedLines), s.scroll+visH)
		for i := s.scroll; i < end; i++ {
			lines = append(lines, roscope.SanitizeDisplay(s.renderedLines[i]))
		}
	default:
		title := "Settings  (Enter select, Ctrl+R reset, Esc close)"
		if s.view == "picker" {
			desc, _ := settings.LookupSetting(s.key)
			title = fmt.Sprintf("Settings · %s  (↑/↓ preview, Enter save, Esc cancel)", desc.Label)
		}
		lines = append(lines, m.theme.DialogHead.Render(title))
		if s.filter != "" {
			lines = append(lines, m.theme.KeyHint.Render("Filter: "+roscope.SanitizeDisplay(s.filter)+"_"))
		} else {
			lines = append(lines, m.theme.Muted.Render("Type to filter…  "+roscope.SanitizeDisplay(m.configPath)))
		}
		if s.errText != "" {
			lines = append(lines, m.theme.ErrorText.Render("ERR: "+roscope.SanitizeDisplay(s.errText)))
		}
		lines = append(lines, m.theme.Rule.Render(strings.Repeat("─", w)))

		rows := m.settingsRows()
		if len(rows) == 0 {
			lines = append(lines, m.theme.Muted.Render("No matching items."))
		} else {
			// Reserve 2 rows at bottom for live log preview strip when space permits.
			previewStrip := 0
			if h >= 14 {
				previewStrip = 3
			}
			listH := max(1, h-len(lines)-previewStrip)
			if s.selected < s.scroll {
				s.scroll = s.selected
			}
			if s.selected >= s.scroll+listH {
				s.scroll = s.selected - listH + 1
			}
			lastGroup := ""
			for i := s.scroll; i < len(rows) && len(lines) < h-previewStrip; i++ {
				r := rows[i]
				if r.group != "" && r.group != lastGroup {
					lastGroup = r.group
					if len(lines) < h-previewStrip-1 {
						lines = append(lines, m.theme.Muted.Render("  "+r.group))
					}
				}
				selected := i == s.selected
				prefix := "  "
				if selected {
					prefix = "› "
				}
				right := r.value
				if right == "" {
					right = r.detail
				}
				text := fmt.Sprintf("%s%-24s  %s", prefix, padOrTrunc(r.label, 24), right)
				if selected {
					lines = append(lines, m.theme.Selected.Render(fitCells(text, w)))
				} else {
					lines = append(lines, fmt.Sprintf("%s%-24s  %s", prefix, padOrTrunc(r.label, 24), m.theme.Muted.Render(right)))
				}
			}
			// Show live log preview lines behind the settings dialog so theme changes preview immediately!
			if previewStrip > 0 {
				for len(lines) < h-previewStrip {
					lines = append(lines, "")
				}
				lines = append(lines, m.theme.Rule.Render(strings.Repeat("─", w)))
				sample := m.renderTable(w, previewStrip-1)
				lines = append(lines, sample...)
			}
		}
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines[:h]
}
