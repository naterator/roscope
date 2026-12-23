//go:build !plan9

package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/naterator/roscope/pkg/roscope"
)

type paletteState struct {
	query         string
	selected      int
	scroll        int
	originView    viewMode
	originActions []Action
	ownActions    []Action
	results       []paletteMatchResult
}

func (m *Model) openPalette() {
	if m.palette != nil {
		return
	}
	originView := m.topView()
	originActions := m.ApplicableActions()
	p := &paletteState{
		originView:    originView,
		originActions: originActions,
		ownActions:    m.paletteOwnActions(),
	}
	m.palette = p
	m.refreshPaletteResults()
}

func (m *Model) refreshPaletteResults() {
	p := m.palette
	if p == nil {
		return
	}
	q := strings.TrimSpace(p.query)
	// Accept Notes-style '>' command prefix.
	searchQ := strings.TrimSpace(strings.TrimPrefix(q, ">"))

	all := make([]Action, 0, len(p.originActions)+len(p.ownActions))
	all = append(all, p.originActions...)
	all = append(all, p.ownActions...)

	items := make([]paletteMatchItem, 0, len(all))
	for i, a := range all {
		recent := 1 << 20
		if r, ok := m.actionRecency[a.ID]; ok {
			recent = r
		}
		items = append(items, paletteMatchItem{
			Key:        a.ID,
			Text:       a.Label,
			SearchText: buildPaletteSearchText(a),
			Group:      a.GroupOrder,
			Recent:     recent,
			Order:      i,
		})
	}
	p.results = rankPaletteMatches(searchQ, items)
	if len(p.results) == 0 {
		p.selected = 0
		p.scroll = 0
		return
	}
	if p.selected >= len(p.results) {
		p.selected = len(p.results) - 1
	}
	if p.selected < 0 {
		p.selected = 0
	}
}

func (m *Model) paletteMove(delta int) {
	p := m.palette
	if p == nil || len(p.results) == 0 {
		return
	}
	p.selected = (p.selected + delta + len(p.results)) % len(p.results)
}

func (m *Model) paletteComplete() {
	p := m.palette
	if p == nil || len(p.results) == 0 {
		return
	}
	p.query = p.results[p.selected].Item.Text
	m.refreshPaletteResults()
}

func (m *Model) paletteExecute() tea.Cmd {
	p := m.palette
	if p == nil {
		return nil
	}
	q := strings.TrimSpace(p.query)
	// Direct Notes-style :settings / :themes command mode.
	switch strings.ToLower(q) {
	case ":settings":
		m.palette = nil
		return m.goToTab(tabSettings)
	case ":themes":
		m.palette = nil
		return m.openSettings(true)
	case ":setup", ":wizard":
		m.palette = nil
		_ = m.goToTab(tabSettings)
		return m.openConfigWizard(wizStepOverview)
	}
	if len(p.results) == 0 {
		return nil
	}
	chosenKey := p.results[p.selected].Item.Key

	// Palette's own controls run directly.
	for _, own := range p.ownActions {
		if own.ID == chosenKey {
			if own.ID == "palette.execute" {
				return nil
			}
			return own.Run(m)
		}
	}

	// Find action in originActions and close palette before revalidating against live state.
	var target *Action
	for i := range p.originActions {
		if p.originActions[i].ID == chosenKey {
			target = &p.originActions[i]
			break
		}
	}
	m.palette = nil
	if target == nil {
		return nil
	}
	// Revalidate originating row identity if action targets a specific event.
	if target.RequiresRowID != "" {
		found := false
		for i, r := range m.rows {
			if r.ID == target.RequiresRowID {
				m.cursor = i
				m.selectedID = r.ID
				found = true
				break
			}
		}
		if !found {
			m.noticeText = fmt.Sprintf("Event %s rotated out before action executed", target.RequiresRowID)
			return nil
		}
	}
	if target.When != nil && !target.When(m) {
		m.noticeText = fmt.Sprintf("Action %q is no longer available", target.Label)
		return nil
	}
	m.recordActionUse(target.ID)
	return target.Run(m)
}

func (m *Model) recordActionUse(id string) {
	if m.actionRecency == nil {
		m.actionRecency = map[string]int{}
	}
	// Lower values sort first; decrement counter for newest action.
	m.recencySeq++
	m.actionRecency[id] = -m.recencySeq
}

func (m *Model) handlePaletteKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	p := m.palette
	if p == nil {
		return m, nil
	}
	switch msg.String() {
	case "esc":
		m.palette = nil
		return m, nil
	case "up", "ctrl+p":
		m.paletteMove(-1)
		return m, nil
	case "down", "ctrl+n":
		m.paletteMove(1)
		return m, nil
	case "home":
		if len(p.results) > 0 {
			p.selected = 0
		}
		return m, nil
	case "end":
		if len(p.results) > 0 {
			p.selected = len(p.results) - 1
		}
		return m, nil
	case "pgup":
		if len(p.results) > 0 {
			p.selected = max(0, p.selected-m.palettePageSize())
		}
		return m, nil
	case "pgdown":
		if len(p.results) > 0 {
			p.selected = min(len(p.results)-1, p.selected+m.palettePageSize())
		}
		return m, nil
	case "tab":
		m.paletteComplete()
		return m, nil
	case "enter":
		return m, m.paletteExecute()
	case "backspace":
		r := []rune(p.query)
		if len(r) > 0 {
			p.query = string(r[:len(r)-1])
			m.refreshPaletteResults()
		}
		return m, nil
	default:
		if txt := msg.Key().Text; txt != "" {
			p.query += roscope.SanitizeDisplay(txt)
			m.refreshPaletteResults()
		}
		return m, nil
	}
}

func (m *Model) renderPaletteBody(w, h int) []string {
	p := m.palette
	if p == nil {
		return nil
	}
	var lines []string
	lines = append(lines, m.theme.DialogHead.Render("Command Palette  (↑/↓ move, Tab complete, Enter run, Esc close)"))
	lines = append(lines, m.theme.KeyHint.Render("> "+roscope.SanitizeDisplay(p.query)+"_"))
	lines = append(lines, m.theme.Rule.Render(strings.Repeat("─", w)))

	if len(p.results) == 0 {
		lines = append(lines, m.theme.Muted.Render("No matching commands for this view."))
		for len(lines) < h {
			lines = append(lines, "")
		}
		return lines[:h]
	}

	actionMap := make(map[string]Action, len(p.originActions)+len(p.ownActions))
	for _, a := range p.originActions {
		actionMap[a.ID] = a
	}
	for _, a := range p.ownActions {
		actionMap[a.ID] = a
	}

	listH := max(1, h-len(lines))
	if p.selected < p.scroll {
		p.scroll = p.selected
	}
	if p.selected >= p.scroll+listH {
		p.scroll = p.selected - listH + 1
	}

	lastGroup := ""
	showGroups := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(p.query), ">")) == ""
	for i := p.scroll; i < len(p.results) && len(lines) < h; i++ {
		res := p.results[i]
		act := actionMap[res.Item.Key]
		if showGroups && act.Group != lastGroup {
			lastGroup = act.Group
			if len(lines) < h-1 {
				lines = append(lines, m.theme.Muted.Render("  "+act.Group))
			}
		}
		selected := i == p.selected
		prefix := "  "
		if selected {
			prefix = "› "
		}
		keyBadge := act.DisplayKeys
		if keyBadge == "" {
			keyBadge = "palette"
		}
		labelW := max(12, w-len(keyBadge)-6)
		labelText := highlightRunes(padOrTrunc(act.Label, labelW), res.Positions, m.theme, selected)
		row := fmt.Sprintf("%s%s  %s", prefix, labelText, keyBadge)
		if selected {
			row = m.theme.Selected.Render(fitCells(fmt.Sprintf("%s%s  %s", prefix, padOrTrunc(act.Label, labelW), keyBadge), w))
		} else {
			row = fmt.Sprintf("%s%s  %s", prefix, labelText, m.theme.KeyHint.Render(keyBadge))
		}
		lines = append(lines, row)
	}

	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines[:h]
}

const (
	paletteTitleText     = "Command Palette"
	paletteHeaderNeed    = len("Command Palette  esc close")
	paletteQueryWidthCap = 32
	paletteSeparatorMinH = 13
	paletteEmptyMessage  = "No matching commands for this view."
	paletteSearchHint    = "Find a command"
)

type paletteLayoutSpec struct {
	topPad            bool
	blankAfterTitle   bool
	search            bool
	spacerAfterSearch bool
	blankBeforeFooter bool
	footer            bool
	bottomPad         bool
	listH             int
}

// paletteLayoutFor maps a panel height to its chrome rows and list viewport.
// Taller panels gain blank padding rows for breathing room; compact panels drop
// that padding first so short filtered lists stay compact.
func paletteLayoutFor(panelH int) paletteLayoutSpec {
	switch {
	case panelH <= 0:
		return paletteLayoutSpec{}
	case panelH >= 11:
		return paletteLayoutSpec{
			topPad:            true,
			blankAfterTitle:   true,
			search:            true,
			spacerAfterSearch: true,
			blankBeforeFooter: true,
			footer:            true,
			bottomPad:         true,
			listH:             panelH - 8,
		}
	case panelH >= 10:
		return paletteLayoutSpec{
			search:            true,
			spacerAfterSearch: true,
			blankBeforeFooter: true,
			footer:            true,
			listH:             panelH - 5,
		}
	case panelH >= 7:
		return paletteLayoutSpec{
			search:            true,
			blankBeforeFooter: true,
			footer:            true,
			listH:             panelH - 4,
		}
	case panelH >= 4:
		return paletteLayoutSpec{
			search: true,
			footer: true,
			listH:  panelH - 3,
		}
	case panelH == 3:
		return paletteLayoutSpec{search: true, footer: true}
	case panelH == 2:
		return paletteLayoutSpec{search: true}
	default:
		return paletteLayoutSpec{}
	}
}

// paletteMaxHeight caps the floating palette at 75% of terminal height while
// keeping a usable minimum on short terminals and never exceeding h.
func paletteMaxHeight(h int) int {
	if h < 1 {
		return 0
	}
	maxH := max(8, (h*3)/4)
	if maxH > h {
		maxH = h
	}
	return maxH
}

// paletteFitHeight returns the compact panel height that fits contentLines,
// never taller than maxH and never shorter than min(maxH, 7).
func paletteFitHeight(maxH, contentLines int) int {
	if maxH < 1 {
		return 0
	}
	if contentLines < 0 {
		contentLines = 0
	}
	minH := min(maxH, 7)
	for panelH := minH; panelH <= maxH; panelH++ {
		if paletteLayoutFor(panelH).listH >= contentLines {
			return panelH
		}
	}
	return maxH
}

func paletteActionForResult(res paletteMatchResult, actionMap map[string]Action) Action {
	if act, ok := actionMap[res.Item.Key]; ok {
		if strings.TrimSpace(act.Label) == "" {
			act.Label = res.Item.Text
		}
		return act
	}
	return Action{Label: res.Item.Text}
}

func paletteKeyBadge(act Action) string {
	badge := strings.TrimSpace(roscope.SanitizeDisplay(act.DisplayKeys))
	if badge == "" {
		return "palette"
	}
	return badge
}

// paletteNeededInner measures the widest row the floating palette must show:
// the title hint, the search input, and every matched command row. Long filter
// text is capped so typing never blows the modal out to its maximum width.
func paletteNeededInner(p *paletteState, actionMap map[string]Action) int {
	needed := paletteHeaderNeed
	if msgW := ansi.StringWidth(paletteEmptyMessage); msgW > needed {
		needed = msgW
	}
	if p == nil {
		return needed
	}
	searchW := 2 + ansi.StringWidth(paletteSearchHint)
	if p.query != "" {
		queryW := min(ansi.StringWidth(roscope.SanitizeDisplay(p.query)), paletteQueryWidthCap)
		searchW = 2 + queryW + 1
	}
	if searchW > needed {
		needed = searchW
	}
	for _, res := range p.results {
		act := paletteActionForResult(res, actionMap)
		rowW := 2 + ansi.StringWidth(roscope.SanitizeDisplay(act.Label)) + 2 + ansi.StringWidth(paletteKeyBadge(act))
		if rowW > needed {
			needed = rowW
		}
	}
	return needed
}

// palettePanelWidth sizes the floating palette around half the terminal width,
// growing only a little when command rows need more room, and clamps safely on
// narrow terminals.
func palettePanelWidth(w, neededInner int) (panelW, padX int) {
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
	idealW := w / 2
	var minW, maxW int
	if w >= 48 {
		minW = min(w-2, 46)
		maxW = min(w-4, max(idealW+14, (w*65)/100))
	} else {
		minW = min(w, 38)
		maxW = min(w, max(idealW+14, (w*65)/100))
	}
	panelW = max(idealW, min(neededInner+2*padX, maxW))
	if panelW < minW {
		panelW = minW
	}
	upper := max(minW, w-2)
	if upper > w {
		upper = w
	}
	if panelW > upper {
		panelW = upper
	}
	if panelW < 1 {
		panelW = 1
	}
	if panelW > w {
		panelW = w
	}
	return panelW, padX
}

func paletteContentLineCount(p *paletteState, actionMap map[string]Action, withSeparators bool) int {
	if p == nil || len(p.results) == 0 {
		return 1 // empty-state message
	}
	lines := 0
	lastGroup := ""
	hasGroup := false
	for _, res := range p.results {
		act := paletteActionForResult(res, actionMap)
		if !hasGroup || act.Group != lastGroup {
			if withSeparators && hasGroup {
				lines++ // blank separator between groups
			}
			lines++ // group header
			lastGroup = act.Group
			hasGroup = true
		}
		lines++ // command row
	}
	return lines
}

// paletteDimensions computes the floating Command Palette geometry for a
// terminal of w x h. The width tracks half the screen and only expands a little
// for contents; the height shrinks to fit matched commands and never exceeds
// 75% of the terminal.
func paletteDimensions(w, h int, p *paletteState, actionMap map[string]Action) (panelW, panelH, innerW, padX int) {
	if w <= 0 || h <= 0 {
		return 0, 0, 0, 0
	}
	neededInner := paletteNeededInner(p, actionMap)
	panelW, padX = palettePanelWidth(w, neededInner)
	innerW = max(1, panelW-2*padX)
	maxH := paletteMaxHeight(h)
	contentLines := paletteContentLineCount(p, actionMap, false)
	panelH = paletteFitHeight(maxH, contentLines)
	if paletteLayoutFor(panelH).listH >= paletteSeparatorMinH {
		panelH = paletteFitHeight(maxH, paletteContentLineCount(p, actionMap, true))
	}
	return panelW, panelH, innerW, padX
}

func paletteActionMap(p *paletteState) map[string]Action {
	if p == nil {
		return nil
	}
	actionMap := make(map[string]Action, len(p.originActions)+len(p.ownActions))
	for _, a := range p.originActions {
		actionMap[a.ID] = a
	}
	for _, a := range p.ownActions {
		actionMap[a.ID] = a
	}
	return actionMap
}

func (m *Model) palettePageSize() int {
	if m.palette == nil {
		return 1
	}
	_, panelH, _, _ := paletteDimensions(m.width, m.height, m.palette, paletteActionMap(m.palette))
	listH := paletteLayoutFor(panelH).listH
	if listH < 1 {
		listH = 1
	}
	return listH
}

func (m *Model) buildPaletteListLines(p *paletteState, actionMap map[string]Action, innerW int, withSeparators bool) ([]string, int) {
	if p == nil || len(p.results) == 0 {
		msg := m.theme.Muted.Render(viewFit(paletteEmptyMessage, innerW))
		return []string{msg}, -1
	}
	lines := make([]string, 0, len(p.results)+8)
	selectedRow := -1
	lastGroup := ""
	hasGroup := false
	for i, res := range p.results {
		act := paletteActionForResult(res, actionMap)
		if !hasGroup || act.Group != lastGroup {
			if withSeparators && hasGroup {
				lines = append(lines, "")
			}
			lines = append(lines, m.theme.DialogHead.Render(viewFit("  "+roscope.SanitizeDisplay(act.Group), innerW)))
			lastGroup = act.Group
			hasGroup = true
		}
		selected := i == p.selected
		if selected {
			selectedRow = len(lines)
		}
		lines = append(lines, m.paletteCommandRow(act, res.Positions, selected, innerW))
	}
	return lines, selectedRow
}

func (m *Model) paletteCommandRow(act Action, positions []int, selected bool, innerW int) string {
	th := m.theme
	if innerW <= 0 {
		return ""
	}
	label := roscope.SanitizeDisplay(act.Label)
	badge := paletteKeyBadge(act)
	prefix := "  "
	if selected {
		prefix = "› "
	}
	badgeW := ansi.StringWidth(badge)
	labelW := innerW - 2 - 2 - badgeW
	if labelW < 1 {
		padded := padOrTrunc(label, max(0, innerW-2))
		raw := viewFit(prefix+padded, innerW)
		if selected {
			return th.Selected.Width(innerW).Render(raw)
		}
		return viewFit(prefix+highlightRunes(padded, positions, th, false), innerW)
	}
	padded := padOrTrunc(label, labelW)
	if selected {
		raw := viewFit(prefix+padded+"  "+badge, innerW)
		return th.Selected.Width(innerW).Render(raw)
	}
	highlighted := highlightRunes(padded, positions, th, false)
	row := prefix + highlighted + "  " + th.KeyHint.Render(badge)
	return viewFit(row, innerW)
}

// renderPaletteModal renders the floating Command Palette panel for
// compositeModal. It returns a panelW x panelH panel painted with PanelBG and
// TextFG; in monochrome mode it emits plain text with no ANSI escapes.
func (m *Model) renderPaletteModal(w, h int) string {
	p := m.palette
	if p == nil || w <= 0 || h <= 0 {
		return ""
	}
	actionMap := paletteActionMap(p)
	panelW, panelH, innerW, padX := paletteDimensions(w, h, p, actionMap)
	if panelW <= 0 || panelH <= 0 {
		return ""
	}
	layout := paletteLayoutFor(panelH)

	viewState := p
	if len(p.results) > 0 {
		sel := min(max(0, p.selected), len(p.results)-1)
		if sel != p.selected {
			cp := *p
			cp.selected = sel
			viewState = &cp
		}
	}

	withSeparators := layout.listH >= paletteSeparatorMinH
	listLines, selectedRow := m.buildPaletteListLines(viewState, actionMap, innerW, withSeparators)

	title := m.theme.DialogHead.Render(paletteTitleText)
	if innerW >= 31 {
		title = viewRightAligned(innerW, title, viewKeys(innerW, m.theme.KeyHint, m.theme.Muted, "esc", "close"))
	}

	var searchLine string
	if p.query == "" {
		searchLine = m.theme.DialogHead.Render("› ") + m.theme.Muted.Render(paletteSearchHint)
	} else {
		searchLine = m.theme.DialogHead.Render("› ") + roscope.SanitizeDisplay(p.query) + "_"
	}
	searchLine = renderSurfaceMode(viewFit(searchLine, innerW), innerW, 1, m.theme.FieldBG, m.theme.TextFG, m.theme.NoColor)

	footerPairs := []string{"↑/↓", "move", "tab", "complete", "enter", "run"}
	if innerW < 31 {
		footerPairs = append([]string{"esc", "close"}, footerPairs...)
	}
	footer := viewKeys(innerW, m.theme.KeyHint, m.theme.Muted, footerPairs...)

	listH := layout.listH
	visible := make([]string, 0, max(0, listH))
	if listH > 0 {
		start := min(max(0, selectedRow-listH/2), max(0, len(listLines)-listH))
		end := min(len(listLines), start+listH)
		if start < end {
			visible = listLines[start:end]
		}
	}

	lines := make([]string, 0, panelH)
	if layout.topPad {
		lines = append(lines, "")
	}
	lines = append(lines, title)
	if layout.blankAfterTitle {
		lines = append(lines, "")
	}
	if layout.search {
		lines = append(lines, searchLine)
	}
	if layout.spacerAfterSearch {
		lines = append(lines, "")
	}
	for i := 0; i < listH; i++ {
		if i < len(visible) {
			lines = append(lines, visible[i])
		} else {
			lines = append(lines, "")
		}
	}
	if layout.blankBeforeFooter {
		lines = append(lines, "")
	}
	if layout.footer {
		lines = append(lines, footer)
	}
	if layout.bottomPad {
		lines = append(lines, "")
	}

	padding := strings.Repeat(" ", padX)
	padded := make([]string, 0, panelH)
	for i := 0; i < panelH; i++ {
		line := ""
		if i < len(lines) {
			line = lines[i]
		}
		padded = append(padded, padding+viewColumn(line, innerW)+padding)
	}
	return renderSurfaceMode(strings.Join(padded, "\n"), panelW, panelH, m.theme.PanelBG, m.theme.TextFG, m.theme.NoColor)
}

func highlightRunes(text string, positions []int, th Theme, selected bool) string {
	if selected || th.NoColor || len(positions) == 0 {
		return text
	}
	posSet := make(map[int]bool, len(positions))
	for _, pos := range positions {
		posSet[pos] = true
	}
	var b strings.Builder
	for i, r := range []rune(text) {
		if posSet[i] {
			b.WriteString(th.Highlight.Render(string(r)))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
