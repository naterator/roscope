//go:build !plan9

package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// handleMouseClick routes left clicks in the tabbed TUI: header tab pills and
// log rows (with double-click to open details). Modal overlays ignore clicks
// safely while wheel events continue to scroll them.
func (m *Model) handleMouseClick(msg tea.MouseClickMsg) tea.Cmd {
	if msg.Button != tea.MouseLeft {
		return nil
	}
	if m.palette != nil ||
		m.wizard != nil ||
		m.mode == modeFilter ||
		m.mode == modeDetails ||
		m.mode == modeHelp ||
		(m.settings != nil && m.settings.view != "home") {
		return nil
	}
	if msg.Y == 1 {
		return m.handleTabMouseClick(msg.X)
	}
	if m.activeTab != tabLogs || m.mode != modeList || m.searchActive || m.settings != nil {
		return nil
	}
	index, ok := m.mouseLogRowIndex(msg.X, msg.Y)
	if !ok {
		return nil
	}
	if m.cursor == index && m.mouseClickWithin(index) {
		m.cursor = index
		m.selectedID = m.rows[index].ID
		m.mode = modeDetails
		m.detailScroll = 0
		m.detailRaw = false
		return nil
	}
	m.lastMouseIndex, m.lastMouseAt = index, time.Now()
	m.cursor = index
	m.clampCursor()
	m.selectedID = m.rows[m.cursor].ID
	return nil
}

// handleTabMouseClick maps an X coordinate on the tab-bar row to a tab pill.
func (m *Model) handleTabMouseClick(x int) tea.Cmd {
	width := max(1, m.width)
	contentW := viewContentWidth(width)
	gutter := 0
	if width >= 40 {
		gutter = 2
	}
	compact := contentW < 58
	sep := 2
	if compact {
		sep = 1
	}
	cursor := gutter
	limit := gutter + contentW
	for _, spec := range topTabs {
		pill := m.renderTabPill(spec, compact)
		pillW := lipgloss.Width(ansi.Strip(pill))
		end := cursor + pillW
		if end > limit {
			break
		}
		if x >= cursor && x < end {
			return m.goToTab(spec.ID)
		}
		cursor = end + sep
	}
	return nil
}

// handleMouseWheel routes wheel events to the topmost active view or list.
func (m *Model) handleMouseWheel(msg tea.MouseWheelMsg) tea.Cmd {
	delta := 1
	switch msg.Button {
	case tea.MouseWheelUp:
		delta = -1
	case tea.MouseWheelDown:
		delta = 1
	default:
		return nil
	}
	switch {
	case m.palette != nil:
		m.paletteMove(delta)
	case m.wizard != nil:
		switch m.wizard.step {
		case wizStepOverview:
			items := m.wizard.overviewItems()
			if len(items) > 0 {
				m.wizard.cursor = (m.wizard.cursor + delta + len(items)) % len(items)
			}
		case wizStepReview:
			m.wizard.previewScroll = min(max(0, m.wizard.previewScroll+delta), max(0, len(m.wizard.previewLines)-1))
		}
	case m.settings != nil:
		m.settingsMove(delta)
	case m.mode == modeDetails:
		m.detailScroll = max(0, m.detailScroll+delta)
	case m.mode == modeHelp:
		m.helpScroll = max(0, m.helpScroll+delta)
	case m.activeTab == tabSources || m.mode == modeSources:
		m.sourcesScroll = max(0, m.sourcesScroll+delta)
	case m.activeTab == tabGraphs && m.graphs != nil:
		m.graphs.scroll = max(0, m.graphs.scroll+delta)
	case m.activeTab == tabLogs && m.mode == modeList:
		m.moveCursor(delta)
	}
	return nil
}

// mouseLogRowIndex maps terminal coordinates to a visible log row index. Row 0
// begins at Y == 4 (3 header rows plus the table header). Footer and wide
// right-preview-pane clicks are ignored.
func (m *Model) mouseLogRowIndex(x, y int) (int, bool) {
	if len(m.rows) == 0 {
		return 0, false
	}
	height := max(6, m.height)
	if y < tuiHeaderLines+1 || y >= height-tuiFooterLines {
		return 0, false
	}
	width := max(1, m.width)
	contentW := viewContentWidth(width)
	gutter := 0
	if width >= 40 {
		gutter = 2
	}
	if x < gutter || x >= gutter+contentW {
		return 0, false
	}
	if m.listShowsPreview(contentW) {
		previewW := max(34, contentW/3)
		listW := contentW - previewW - 3
		if x >= gutter+listW {
			return 0, false
		}
	}
	offset := y - (tuiHeaderLines + 1)
	visible := m.listBodyHeight()
	if offset < 0 || offset >= visible {
		return 0, false
	}
	if m.wrapLines {
		eventW := m.tableEventWidth()
		rowY := 0
		for i := m.scroll; i < len(m.rows) && rowY < visible; i++ {
			rowH := m.rowDisplayHeight(i, eventW)
			if offset < rowY+rowH {
				return i, true
			}
			rowY += rowH
		}
		return 0, false
	}
	index := m.scroll + offset
	if index < 0 || index >= len(m.rows) {
		return 0, false
	}
	return index, true
}

// mouseClickWithin reports whether index was clicked within the double-click
// window, resetting the tracker when it matches.
func (m *Model) mouseClickWithin(index int) bool {
	if m.lastMouseIndex == index && !m.lastMouseAt.IsZero() &&
		time.Since(m.lastMouseAt) < 500*time.Millisecond {
		m.lastMouseAt = time.Time{}
		return true
	}
	m.lastMouseIndex, m.lastMouseAt = index, time.Now()
	return false
}
