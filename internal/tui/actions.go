//go:build !plan9

package tui

import (
	"fmt"
	"maps"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/naterator/roscope/internal/theme"
	"github.com/naterator/roscope/pkg/roscope"
)

// Action defines one user operation in the unified action registry.
// Key dispatch, contextual help, footer hints, and the Ctrl+P command palette
// are all generated from this single source of truth.
type Action struct {
	ID            string
	Group         string
	GroupOrder    int
	Label         string
	Aliases       []string
	Shortcuts     []string // canonical key names (e.g. "space", "ctrl+p", "k", "enter")
	DisplayKeys   string   // human shortcut hint (or "palette" when palette-only)
	PaletteOnly   bool
	RequiresRowID string // if set, palette revalidates this row still exists before running
	When          func(*Model) bool
	Run           func(*Model) tea.Cmd
}

// ApplicableActions returns every action valid for the topmost active view and current state.
func (m *Model) ApplicableActions() []Action {
	all := m.allActionsForContext(m.topView())
	out := make([]Action, 0, len(all))
	for _, a := range all {
		if a.When == nil || a.When(m) {
			out = append(out, a)
		}
	}
	return out
}

func (m *Model) topView() viewMode {
	if m.palette != nil {
		return modePalette
	}
	if m.settingsHasModal() {
		return modeSettings
	}
	if m.mode == modeDetails || m.mode == modeFilter || m.mode == modeHelp || m.mode == modeSources {
		return m.mode
	}
	switch m.activeTab {
	case tabGraphs:
		return modeGraphs
	case tabSources:
		return modeSources
	case tabSettings:
		return modeSettings
	default:
		return modeList
	}
}

// dispatchAction looks up a key press in the unified registry for the active view.
func (m *Model) dispatchAction(key string) (tea.Cmd, bool) {
	for _, a := range m.ApplicableActions() {
		for _, sc := range a.Shortcuts {
			if sc == key {
				return a.Run(m), true
			}
		}
	}
	return nil, false
}

func (m *Model) allActionsForContext(view viewMode) []Action {
	switch view {
	case modePalette:
		return m.paletteOwnActions()
	case modeSettings:
		return m.settingsActions()
	case modeGraphs:
		return append(m.tabNavActions(), m.graphsActions()...)
	case modeSources:
		return append(m.tabNavActions(), m.sourcesActions()...)
	case modeDetails:
		return m.detailsActions()
	case modeFilter:
		return m.filterActions()
	case modeHelp:
		return m.helpActions()
	default:
		if m.searchActive {
			return m.searchActions()
		}
		return append(m.tabNavActions(), m.listActions()...)
	}
}

// tabNavActions returns the top-level tab switching and Command Palette actions
// shared by the normal tabbed views. They are deliberately omitted from text
// input contexts (search, filter, palette, Settings picker modals) so typed
// characters and Tab/q keys are not hijacked.
func (m *Model) tabNavActions() []Action {
	return []Action{
		{
			ID: "nav.tab.logs", Group: "Navigate", GroupOrder: 0,
			Label: "Logs — live router logs", Aliases: []string{"logs", "log", "tab 1"},
			Shortcuts: []string{"1"}, DisplayKeys: "1",
			Run: func(m *Model) tea.Cmd { return m.goToTab(tabLogs) },
		},
		{
			ID: "nav.tab.graphs", Group: "Navigate", GroupOrder: 0,
			Label: "Graphs — live RouterOS telemetry & flow", Aliases: []string{"graphs", "graph", "telemetry", "metrics", "tab 2"},
			Shortcuts: []string{"2"}, DisplayKeys: "2",
			Run: func(m *Model) tea.Cmd { return m.goToTab(tabGraphs) },
		},
		{
			ID: "nav.tab.sources", Group: "Navigate", GroupOrder: 0,
			Label: "Sources — inputs & router health", Aliases: []string{"sources", "inputs", "routers", "health", "tab 3"},
			Shortcuts: []string{"3"}, DisplayKeys: "3",
			Run: func(m *Model) tea.Cmd { return m.goToTab(tabSources) },
		},
		{
			ID: "nav.tab.settings", Group: "Navigate", GroupOrder: 0,
			Label: "Settings — appearance, startup & telemetry", Aliases: []string{"settings", "preferences", "config", "tab 4"},
			Shortcuts: []string{"4"}, DisplayKeys: "4",
			Run: func(m *Model) tea.Cmd { return m.goToTab(tabSettings) },
		},
		{
			ID: "nav.tab.next", Group: "Navigate", GroupOrder: 0,
			Label: "Next tab", Aliases: []string{"next tab", "cycle tabs"},
			Shortcuts: []string{"tab"}, DisplayKeys: "Tab",
			Run: func(m *Model) tea.Cmd { return m.goToTab((m.activeTab + 1) % tabCount) },
		},
		{
			ID: "nav.tab.prev", Group: "Navigate", GroupOrder: 0,
			Label: "Previous tab", Aliases: []string{"previous tab", "prev tab"},
			Shortcuts: []string{"shift+tab"}, DisplayKeys: "Shift+Tab",
			Run: func(m *Model) tea.Cmd { return m.goToTab((m.activeTab + tabCount - 1) % tabCount) },
		},
		{
			ID: "global.palette", Group: "Navigate", GroupOrder: 0,
			Label: "Open Command Palette", Aliases: []string{"palette", "commands", ":"},
			Shortcuts: []string{":"}, DisplayKeys: ":",
			Run: func(m *Model) tea.Cmd { m.openPalette(); return nil },
		},
	}
}

func (m *Model) listActions() []Action {
	var actions []Action
	selID := ""
	if sel := m.selectedRow(); sel != nil {
		selID = sel.ID
	}

	// 1. Primary view actions.
	actions = append(actions,
		Action{
			ID: "list.search", Group: "Log View", GroupOrder: 1,
			Label: "Search logs", Aliases: []string{"find", "grep", "/"},
			Shortcuts: []string{"/"}, DisplayKeys: "/",
			Run: func(m *Model) tea.Cmd {
				m.searchActive = true
				m.searchInput = m.filter.Search
				return nil
			},
		},
		Action{
			ID: "list.clear-search", Group: "Log View", GroupOrder: 1,
			Label: "Clear search", Aliases: []string{"reset search", "esc"},
			Shortcuts: []string{"esc"}, DisplayKeys: "Esc",
			When: func(m *Model) bool { return m.filter.Search != "" },
			Run: func(m *Model) tea.Cmd {
				m.filter.Search = ""
				m.searchInput = ""
				m.recomputeRows(false)
				return nil
			},
		},
		Action{
			ID: "list.filters", Group: "Log View", GroupOrder: 1,
			Label: "Edit filters", Aliases: []string{"filter", "f"},
			Shortcuts: []string{"f"}, DisplayKeys: "f",
			Run: func(m *Model) tea.Cmd {
				m.openFilterEditor()
				return nil
			},
		},
		Action{
			ID: "list.toggle-all", Group: "Log View", GroupOrder: 1,
			Label: func() string {
				if m.filter.IncludeAll {
					return "Show interesting rows only"
				}
				return "Show all rows (expand hidden & grouped)"
			}(),
			Aliases:   []string{"all", "interesting", "expand", "collapse", "a"},
			Shortcuts: []string{"a"}, DisplayKeys: "a",
			Run: func(m *Model) tea.Cmd {
				wasFollowing := m.isFollowing()
				m.filter.IncludeAll = !m.filter.IncludeAll
				m.recomputeRows(wasFollowing)
				return nil
			},
		},
		Action{
			ID: "list.pause", Group: "Log View", GroupOrder: 1,
			Label: func() string {
				if m.paused {
					return "Resume live tail"
				}
				return "Pause live tail"
			}(),
			Aliases: []string{"pause", "resume", "freeze", "space"},
			Shortcuts: func() []string {
				if m.paused && m.filter.Search == "" {
					return []string{"space", " ", "esc"}
				}
				return []string{"space", " "}
			}(),
			DisplayKeys: func() string {
				if m.paused && m.filter.Search == "" {
					return "Space / Esc"
				}
				return "Space"
			}(),
			Run: func(m *Model) tea.Cmd {
				m.togglePause()
				return nil
			},
		},
		Action{
			ID: "list.refresh", Group: "Log View", GroupOrder: 1,
			Label: "Refresh logs from source", Aliases: []string{"reload", "r"},
			Shortcuts: []string{"r"}, DisplayKeys: "r",
			When: func(m *Model) bool { return m.session != nil && !m.paused && !m.loading },
			Run: func(m *Model) tea.Cmd {
				m.gen++
				m.loading = true
				return m.loadHistoryCmd(m.gen)
			},
		},
		Action{
			ID: "list.details", Group: "Log View", GroupOrder: 1,
			Label: "Inspect event details", Aliases: []string{"show", "context", "enter"},
			Shortcuts: []string{"enter"}, DisplayKeys: "Enter",
			RequiresRowID: selID,
			When:          func(m *Model) bool { return len(m.rows) > 0 },
			Run: func(m *Model) tea.Cmd {
				if len(m.rows) > 0 {
					m.mode = modeDetails
					m.detailScroll = 0
					m.detailRaw = false
				}
				return nil
			},
		},
		Action{
			ID: "list.toggle-wrap", Group: "Log View", GroupOrder: 1,
			Label: func() string {
				if m.wrapLines {
					return "Disable log line wrapping"
				}
				return "Wrap log lines"
			}(),
			Aliases:   []string{"wrap", "unwrap", "line wrap", "truncate", "w"},
			Shortcuts: []string{"w"}, DisplayKeys: "w",
			Run: func(m *Model) tea.Cmd {
				m.wrapLines = !m.wrapLines
				if m.wrapLines {
					m.hScroll = 0
				}
				m.clampCursor()
				return nil
			},
		},
		Action{
			ID: "list.toggle-preview", Group: "Log View", GroupOrder: 1,
			Label: func() string {
				if m.hidePreview {
					return "Show detail preview panel"
				}
				return "Hide detail preview panel"
			}(),
			Aliases:   []string{"detail", "details", "preview", "panel", "pane", "sidebar", "d"},
			Shortcuts: []string{"d"}, DisplayKeys: "d",
			Run: func(m *Model) tea.Cmd {
				m.hidePreview = !m.hidePreview
				m.clampCursor()
				return nil
			},
		},
		Action{
			ID: "list.sources", Group: "Log View", GroupOrder: 1,
			Label: "Show input & router health (3 Sources tab)", Aliases: []string{"sources", "inputs", "routers", "health", "status", "s"},
			Shortcuts: []string{"s"}, DisplayKeys: "s",
			Run: func(m *Model) tea.Cmd { return m.goToTab(tabSources) },
		},
	)

	// 2. List navigation (included whenever movement can affect selection).
	canMove := func(m *Model) bool { return len(m.rows) > 1 }
	actions = append(actions,
		Action{
			ID: "nav.up", Group: "Navigation", GroupOrder: 2,
			Label: "Previous event", Aliases: []string{"up", "k"},
			Shortcuts: []string{"up", "k"}, DisplayKeys: "↑ / k",
			When: canMove,
			Run:  func(m *Model) tea.Cmd { m.moveCursor(-1); return nil },
		},
		Action{
			ID: "nav.down", Group: "Navigation", GroupOrder: 2,
			Label: "Next event", Aliases: []string{"down", "j"},
			Shortcuts: []string{"down", "j"}, DisplayKeys: "↓ / j",
			When: canMove,
			Run:  func(m *Model) tea.Cmd { m.moveCursor(1); return nil },
		},
		Action{
			ID: "nav.pgup", Group: "Navigation", GroupOrder: 2,
			Label: "Page up", Aliases: []string{"pgup"},
			Shortcuts: []string{"pgup"}, DisplayKeys: "PgUp",
			When: canMove,
			Run:  func(m *Model) tea.Cmd { m.moveCursor(-max(1, m.listBodyHeight()-1)); return nil },
		},
		Action{
			ID: "nav.pgdown", Group: "Navigation", GroupOrder: 2,
			Label: "Page down", Aliases: []string{"pgdown"},
			Shortcuts: []string{"pgdown"}, DisplayKeys: "PgDn",
			When: canMove,
			Run:  func(m *Model) tea.Cmd { m.moveCursor(max(1, m.listBodyHeight()-1)); return nil },
		},
		Action{
			ID: "nav.first", Group: "Navigation", GroupOrder: 2,
			Label: "Jump to first event", Aliases: []string{"home", "top", "g"},
			Shortcuts: []string{"home", "g"}, DisplayKeys: "Home / g",
			When: canMove,
			Run: func(m *Model) tea.Cmd {
				if len(m.rows) > 0 {
					m.cursor = 0
					m.selectedID = m.rows[0].ID
					m.clampCursor()
				}
				return nil
			},
		},
		Action{
			ID: "nav.pan-left", Group: "Navigation", GroupOrder: 2,
			Label: "Scroll log events left", Aliases: []string{"left", "pan left", "scroll left", "h"},
			Shortcuts: []string{"left", "h"}, DisplayKeys: "← / h",
			When: func(m *Model) bool { return !m.wrapLines && len(m.rows) > 0 },
			Run:  func(m *Model) tea.Cmd { m.scrollHorizontal(-8); return nil },
		},
		Action{
			ID: "nav.pan-right", Group: "Navigation", GroupOrder: 2,
			Label: "Scroll log events right", Aliases: []string{"right", "pan right", "scroll right", "l"},
			Shortcuts: []string{"right", "l"}, DisplayKeys: "→ / l",
			When: func(m *Model) bool { return !m.wrapLines && len(m.rows) > 0 },
			Run:  func(m *Model) tea.Cmd { m.scrollHorizontal(8); return nil },
		},
		Action{
			ID: "nav.pan-reset", Group: "Navigation", GroupOrder: 2,
			Label: "Reset horizontal log scroll", Aliases: []string{"reset scroll", "left edge", "0"},
			Shortcuts: []string{"0"}, DisplayKeys: "0",
			When: func(m *Model) bool { return !m.wrapLines && m.hScroll > 0 },
			Run:  func(m *Model) tea.Cmd { m.hScroll = 0; return nil },
		},
		Action{
			ID: "nav.last", Group: "Navigation", GroupOrder: 2,
			Label: func() string {
				if m.paused {
					return "Jump to bottom of paused view"
				}
				return "Jump to latest & follow live"
			}(),
			Aliases: []string{"end", "bottom", "follow", "tail", "latest", "G"},
			Shortcuts: func() []string {
				if !m.paused && m.filter.Search == "" && !m.isFollowing() {
					return []string{"end", "G", "esc"}
				}
				return []string{"end", "G"}
			}(),
			DisplayKeys: func() string {
				if !m.paused && m.filter.Search == "" && !m.isFollowing() {
					return "G / End / Esc"
				}
				return "End / G"
			}(),
			When: canMove,
			Run: func(m *Model) tea.Cmd {
				m.jumpToLatest()
				return nil
			},
		},
	)

	// 3. Dynamically configured YAML filters & toggles (zero hardcoded network names).
	actions = append(actions, m.dynamicFilterActions(false)...)

	// 4. Global & application actions.
	actions = append(actions, m.globalModalActions(true)...)
	return actions
}

func (m *Model) searchActions() []Action {
	return []Action{
		{
			ID: "search.keep", Group: "Search", GroupOrder: 1,
			Label: "Keep search filter", Aliases: []string{"apply", "enter"},
			Shortcuts: []string{"enter"}, DisplayKeys: "Enter",
			Run: func(m *Model) tea.Cmd {
				m.searchActive = false
				m.filter.Search = m.searchInput
				m.recomputeRows(false)
				return nil
			},
		},
		{
			ID: "search.clear", Group: "Search", GroupOrder: 1,
			Label: "Clear search and exit", Aliases: []string{"cancel", "esc"},
			Shortcuts: []string{"esc"}, DisplayKeys: "Esc",
			Run: func(m *Model) tea.Cmd {
				m.searchActive = false
				m.searchInput = ""
				m.filter.Search = ""
				m.recomputeRows(false)
				return nil
			},
		},
		{
			ID: "search.delete-char", Group: "Search", GroupOrder: 1,
			Label: "Delete character", Aliases: []string{"backspace"},
			Shortcuts: []string{"backspace"}, DisplayKeys: "Backspace",
			When: func(m *Model) bool { return len(m.searchInput) > 0 },
			Run: func(m *Model) tea.Cmd {
				r := []rune(m.searchInput)
				if len(r) > 0 {
					m.searchInput = string(r[:len(r)-1])
					m.filter.Search = m.searchInput
					m.recomputeRows(false)
				}
				return nil
			},
		},
		{
			ID: "search.leave", Group: "Search", GroupOrder: 1,
			Label: "Leave search retaining query", Aliases: []string{"ctrl+c"},
			Shortcuts: []string{"ctrl+c"}, DisplayKeys: "Ctrl+C",
			Run: func(m *Model) tea.Cmd {
				m.searchActive = false
				return nil
			},
		},
		{
			ID: "global.settings", Group: "Application", GroupOrder: 9,
			Label: "Open Settings (:settings)", Aliases: []string{":settings", "preferences", "config"},
			Shortcuts: []string{}, DisplayKeys: "Ctrl+G c", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd { return m.goToTab(tabSettings) },
		},
		{
			ID: "global.themes", Group: "Application", GroupOrder: 9,
			Label: "Choose Theme (:themes)", Aliases: []string{":themes", "color scheme"},
			Shortcuts: []string{}, DisplayKeys: "palette", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd { return m.openSettings(true) },
		},
	}
}

func (m *Model) filterActions() []Action {
	fieldCount := m.filterFieldCount()
	actions := []Action{
		{
			ID: "filter.apply", Group: "Filters", GroupOrder: 1,
			Label: "Validate and apply filters", Aliases: []string{"confirm", "save", "enter"},
			Shortcuts: []string{"enter"}, DisplayKeys: "Enter",
			Run: func(m *Model) tea.Cmd {
				if err := m.session.Config().Validate(m.draftFilter); err != nil {
					m.errText = err.Error()
					return nil
				}
				m.errText = ""
				m.filter = m.draftFilter
				m.mode = modeList
				m.recomputeRows(false)
				return nil
			},
		},
		{
			ID: "filter.discard", Group: "Filters", GroupOrder: 1,
			Label: "Discard filter changes", Aliases: []string{"cancel", "close", "esc"},
			Shortcuts: []string{"esc"}, DisplayKeys: "Esc",
			Run: func(m *Model) tea.Cmd {
				m.mode = modeList
				return nil
			},
		},
		{
			ID: "filter.next", Group: "Filters", GroupOrder: 2,
			Label: "Next filter field", Aliases: []string{"tab", "down"},
			Shortcuts: []string{"tab", "down"}, DisplayKeys: "Tab / ↓",
			Run: func(m *Model) tea.Cmd {
				m.filterFocus = (m.filterFocus + 1) % fieldCount
				return nil
			},
		},
		{
			ID: "filter.prev", Group: "Filters", GroupOrder: 2,
			Label: "Previous filter field", Aliases: []string{"shift+tab", "up"},
			Shortcuts: []string{"shift+tab", "up"}, DisplayKeys: "Shift+Tab / ↑",
			Run: func(m *Model) tea.Cmd {
				m.filterFocus = (m.filterFocus + fieldCount - 1) % fieldCount
				return nil
			},
		},
		{
			ID: "filter.cycle-next", Group: "Filters", GroupOrder: 2,
			Label: "Cycle / toggle focused filter", Aliases: []string{"right", "space"},
			Shortcuts: []string{"right", "space", " "}, DisplayKeys: "→ / Space",
			When: func(m *Model) bool { return m.filterFocus != fieldTopic && m.filterFocus != fieldPeer },
			Run:  func(m *Model) tea.Cmd { m.cycleFilterField(1); return nil },
		},
		{
			ID: "filter.cycle-prev", Group: "Filters", GroupOrder: 2,
			Label: "Cycle focused filter backward", Aliases: []string{"left"},
			Shortcuts: []string{"left"}, DisplayKeys: "←",
			When: func(m *Model) bool { return m.filterFocus != fieldTopic && m.filterFocus != fieldPeer },
			Run:  func(m *Model) tea.Cmd { m.cycleFilterField(-1); return nil },
		},
		{
			ID: "filter.backspace", Group: "Filters", GroupOrder: 2,
			Label: "Delete character in topic/peer", Aliases: []string{"backspace"},
			Shortcuts: []string{"backspace"}, DisplayKeys: "Backspace",
			When: func(m *Model) bool { return m.filterFocus == fieldTopic || m.filterFocus == fieldPeer },
			Run: func(m *Model) tea.Cmd {
				if m.filterFocus == fieldTopic {
					r := []rune(m.draftFilter.Topic)
					if len(r) > 0 {
						m.draftFilter.Topic = string(r[:len(r)-1])
					}
				} else if m.filterFocus == fieldPeer {
					r := []rune(m.draftFilter.Peer)
					if len(r) > 0 {
						m.draftFilter.Peer = string(r[:len(r)-1])
					}
				}
				return nil
			},
		},
		{
			ID: "filter.focus-topic", Group: "Filters", GroupOrder: 3,
			Label: "Focus Topic filter field", Aliases: []string{"topic"},
			DisplayKeys: "palette", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd { m.filterFocus = fieldTopic; return nil },
		},
		{
			ID: "filter.focus-peer", Group: "Filters", GroupOrder: 3,
			Label: "Focus WireGuard Peer filter field", Aliases: []string{"peer", "wg"},
			DisplayKeys: "palette", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd { m.filterFocus = fieldPeer; return nil },
		},
		{
			ID: "filter.toggle-raw-keys", Group: "Filters", GroupOrder: 3,
			Label: "Toggle WireGuard public-key visibility", Aliases: []string{"raw keys", "unmask", "mask"},
			DisplayKeys: "palette", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd {
				m.draftFilter.ShowRawKeys = !m.draftFilter.ShowRawKeys
				return nil
			},
		},
	}
	actions = append(actions, m.dynamicFilterActions(true)...)
	actions = append(actions, m.globalModalActions(false)...)
	return actions
}

func (m *Model) detailsActions() []Action {
	return []Action{
		{
			ID: "details.close", Group: "Event Details", GroupOrder: 1,
			Label: "Return to log list", Aliases: []string{"back", "close", "esc"},
			Shortcuts: []string{"esc", "enter", "backspace"}, DisplayKeys: "Esc / Enter",
			Run: func(m *Model) tea.Cmd { m.mode = modeList; return nil },
		},
		{
			ID: "details.toggle-keys", Group: "Event Details", GroupOrder: 1,
			Label: func() string {
				if m.detailRaw {
					return "Hide WireGuard public keys (mask)"
				}
				return "Show WireGuard public keys (unmask)"
			}(),
			Aliases:   []string{"k", "raw", "mask", "unmask", "public key", "wireguard"},
			Shortcuts: []string{"k"}, DisplayKeys: "k",
			Run: func(m *Model) tea.Cmd { m.detailRaw = !m.detailRaw; return nil },
		},
		{
			ID: "details.up", Group: "Navigation", GroupOrder: 2,
			Label: "Scroll details up", Aliases: []string{"up"},
			Shortcuts: []string{"up"}, DisplayKeys: "↑",
			Run: func(m *Model) tea.Cmd {
				if m.detailScroll > 0 {
					m.detailScroll--
				}
				return nil
			},
		},
		{
			ID: "details.down", Group: "Navigation", GroupOrder: 2,
			Label: "Scroll details down", Aliases: []string{"down", "j"},
			Shortcuts: []string{"down", "j"}, DisplayKeys: "↓ / j",
			Run: func(m *Model) tea.Cmd { m.detailScroll++; return nil },
		},
		{
			ID: "details.pgup", Group: "Navigation", GroupOrder: 2,
			Label: "Page details up", Aliases: []string{"pgup"},
			Shortcuts: []string{"pgup"}, DisplayKeys: "PgUp",
			Run: func(m *Model) tea.Cmd {
				m.detailScroll = max(0, m.detailScroll-max(1, m.height-6))
				return nil
			},
		},
		{
			ID: "details.pgdown", Group: "Navigation", GroupOrder: 2,
			Label: "Page details down", Aliases: []string{"pgdown"},
			Shortcuts: []string{"pgdown"}, DisplayKeys: "PgDn",
			Run: func(m *Model) tea.Cmd { m.detailScroll += max(1, m.height-6); return nil },
		},
		{
			ID: "details.help", Group: "Application", GroupOrder: 9,
			Label: "Show keyboard help", Aliases: []string{"help", "?"},
			Shortcuts: []string{"?"}, DisplayKeys: "?",
			Run: func(m *Model) tea.Cmd {
				m.returnMode = modeDetails
				m.mode = modeHelp
				m.helpScroll = 0
				return nil
			},
		},
		{
			ID: "global.settings", Group: "Application", GroupOrder: 9,
			Label: "Open Settings (:settings)", Aliases: []string{":settings", "preferences", "config"},
			DisplayKeys: "Ctrl+G c", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd { return m.goToTab(tabSettings) },
		},
		{
			ID: "global.wizard", Group: "Application", GroupOrder: 9,
			Label: "Run Configuration Wizard (:setup)", Aliases: []string{":setup", ":wizard", "wizard", "add router", "edit router", "inputs"},
			DisplayKeys: "palette", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd {
				_ = m.goToTab(tabSettings)
				return m.openConfigWizard(wizStepOverview)
			},
		},
		{
			ID: "global.themes", Group: "Application", GroupOrder: 9,
			Label: "Choose Theme (:themes)", Aliases: []string{":themes", "color scheme"},
			DisplayKeys: "palette", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd { return m.openSettings(true) },
		},
		{
			ID: "global.quit", Group: "Application", GroupOrder: 9,
			Label: "Quit roscope", Aliases: []string{"exit", "q"},
			Shortcuts: []string{"q", "ctrl+q"}, DisplayKeys: "q / Ctrl+Q",
			Run: func(m *Model) tea.Cmd {
				m.quitting = true
				m.cancel()
				return tea.Quit
			},
		},
	}
}

func (m *Model) helpActions() []Action {
	return []Action{
		{
			ID: "help.close", Group: "Help", GroupOrder: 1,
			Label: "Close help", Aliases: []string{"back", "esc", "?"},
			Shortcuts: []string{"?", "esc"}, DisplayKeys: "? / Esc",
			Run: func(m *Model) tea.Cmd {
				m.mode = m.returnMode
				return nil
			},
		},
		{
			ID: "help.up", Group: "Navigation", GroupOrder: 2,
			Label: "Scroll help up", Aliases: []string{"up", "k"},
			Shortcuts: []string{"up", "k"}, DisplayKeys: "↑ / k",
			Run: func(m *Model) tea.Cmd {
				if m.helpScroll > 0 {
					m.helpScroll--
				}
				return nil
			},
		},
		{
			ID: "help.down", Group: "Navigation", GroupOrder: 2,
			Label: "Scroll help down", Aliases: []string{"down", "j"},
			Shortcuts: []string{"down", "j"}, DisplayKeys: "↓ / j",
			Run: func(m *Model) tea.Cmd { m.helpScroll++; return nil },
		},
		{
			ID: "global.settings", Group: "Application", GroupOrder: 9,
			Label: "Open Settings (:settings)", Aliases: []string{":settings", "preferences", "config"},
			DisplayKeys: "Ctrl+G c", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd { return m.goToTab(tabSettings) },
		},
		{
			ID: "global.wizard", Group: "Application", GroupOrder: 9,
			Label: "Run Configuration Wizard (:setup)", Aliases: []string{":setup", ":wizard", "wizard", "add router", "edit router", "inputs"},
			DisplayKeys: "palette", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd {
				_ = m.goToTab(tabSettings)
				return m.openConfigWizard(wizStepOverview)
			},
		},
		{
			ID: "global.quit", Group: "Application", GroupOrder: 9,
			Label: "Quit roscope", Aliases: []string{"exit", "q"},
			Shortcuts: []string{"q", "ctrl+q"}, DisplayKeys: "q / Ctrl+Q",
			Run: func(m *Model) tea.Cmd {
				m.quitting = true
				m.cancel()
				return tea.Quit
			},
		},
	}
}

func (m *Model) sourcesActions() []Action {
	actions := []Action{
		{
			ID: "sources.close", Group: "Inputs & Routers", GroupOrder: 1,
			Label: "Return to log list", Aliases: []string{"back", "close", "esc", "s"},
			Shortcuts: []string{"esc", "s", "enter"}, DisplayKeys: "Esc / s",
			Run: func(m *Model) tea.Cmd { return m.goToTab(tabLogs) },
		},
		{
			ID: "sources.up", Group: "Navigation", GroupOrder: 2,
			Label: "Scroll sources up", Aliases: []string{"up", "k"},
			Shortcuts: []string{"up", "k"}, DisplayKeys: "↑ / k",
			Run: func(m *Model) tea.Cmd {
				if m.sourcesScroll > 0 {
					m.sourcesScroll--
				}
				return nil
			},
		},
		{
			ID: "sources.down", Group: "Navigation", GroupOrder: 2,
			Label: "Scroll sources down", Aliases: []string{"down", "j"},
			Shortcuts: []string{"down", "j"}, DisplayKeys: "↓ / j",
			Run: func(m *Model) tea.Cmd { m.sourcesScroll++; return nil },
		},
	}
	actions = append(actions, m.globalModalActions(true)...)
	return actions
}

func (m *Model) settingsActions() []Action {
	s := m.settings
	if s == nil {
		return nil
	}
	if !m.settingsHasModal() {
		// Settings tab home view: tab navigation, row navigation, edit/reset,
		// Esc back to the prior tab, help, and quit.
		actions := make([]Action, 0, 16)
		actions = append(actions, m.tabNavActions()...)
		actions = append(actions,
			Action{
				ID: "settings.confirm", Group: "Settings", GroupOrder: 1,
				Label: "Select / edit setting", Aliases: []string{"confirm", "save", "enter"},
				Shortcuts: []string{"enter"}, DisplayKeys: "Enter",
				Run: func(m *Model) tea.Cmd { return m.settingsConfirm() },
			},
			Action{
				ID: "settings.reset", Group: "Settings", GroupOrder: 1,
				Label: "Reset saved preference to default", Aliases: []string{"unset", "reset", "ctrl+r"},
				Shortcuts: []string{"ctrl+r"}, DisplayKeys: "Ctrl+R",
				Run: func(m *Model) tea.Cmd { return m.settingsResetSelected() },
			},
			Action{
				ID: "settings.home.close", Group: "Settings", GroupOrder: 1,
				Label: "Return to previous tab", Aliases: []string{"back", "close", "esc"},
				Shortcuts: []string{"esc"}, DisplayKeys: "Esc",
				Run: func(m *Model) tea.Cmd {
					target := m.returnTab
					if target == tabSettings || target < 0 || target >= tabCount {
						target = tabLogs
					}
					return m.goToTab(target)
				},
			},
			Action{
				ID: "settings.up", Group: "Navigation", GroupOrder: 2,
				Label: "Previous item", Aliases: []string{"up", "k"},
				Shortcuts: []string{"up", "k"}, DisplayKeys: "↑ / k",
				Run: func(m *Model) tea.Cmd { m.settingsMove(-1); return nil },
			},
			Action{
				ID: "settings.down", Group: "Navigation", GroupOrder: 2,
				Label: "Next item", Aliases: []string{"down", "j"},
				Shortcuts: []string{"down", "j"}, DisplayKeys: "↓ / j",
				Run: func(m *Model) tea.Cmd { m.settingsMove(1); return nil },
			},
		)
		actions = append(actions, m.globalModalActions(true)...)
		return actions
	}

	// Floating picker/render modal: keep only modal actions so digits, Tab,
	// and q stay available for picker filtering instead of switching tabs/quitting.
	actions := []Action{
		{
			ID: "settings.confirm", Group: "Settings", GroupOrder: 1,
			Label: "Select / save setting", Aliases: []string{"confirm", "save", "enter"},
			Shortcuts: []string{"enter"}, DisplayKeys: "Enter",
			When: func(m *Model) bool { return m.settings != nil && m.settings.view != "render" },
			Run:  func(m *Model) tea.Cmd { return m.settingsConfirm() },
		},
		{
			ID: "settings.cancel", Group: "Settings", GroupOrder: 1,
			Label: "Cancel / go back", Aliases: []string{"back", "close", "esc"},
			Shortcuts: []string{"esc"}, DisplayKeys: "Esc",
			Run: func(m *Model) tea.Cmd { m.settingsCancel(); return nil },
		},
		{
			ID: "settings.up", Group: "Navigation", GroupOrder: 2,
			Label: "Previous item", Aliases: []string{"up", "k"},
			Shortcuts: []string{"up"}, DisplayKeys: "↑",
			Run: func(m *Model) tea.Cmd { m.settingsMove(-1); return nil },
		},
		{
			ID: "settings.down", Group: "Navigation", GroupOrder: 2,
			Label: "Next item", Aliases: []string{"down", "j"},
			Shortcuts: []string{"down"}, DisplayKeys: "↓",
			Run: func(m *Model) tea.Cmd { m.settingsMove(1); return nil },
		},
	}
	// Expose every theme + alias directly when in the theme picker!
	if s.view == "picker" && s.key == "theme" {
		for _, sc := range theme.List() {
			scheme := sc
			var aliases []string
			for alias, target := range theme.Aliases() {
				if target == scheme.ID {
					aliases = append(aliases, alias)
				}
			}
			actions = append(actions, Action{
				ID:          "settings.theme." + scheme.ID,
				Group:       "Themes",
				GroupOrder:  3,
				Label:       fmt.Sprintf("Theme: %s (%s)", scheme.Name, scheme.ID),
				Aliases:     append(aliases, scheme.ID, scheme.Kind, scheme.Description),
				DisplayKeys: "palette",
				PaletteOnly: true,
				Run: func(m *Model) tea.Cmd {
					return m.settingsSelectAndSave("theme", scheme.ID)
				},
			})
		}
	}
	return actions
}

func (m *Model) paletteOwnActions() []Action {
	return []Action{
		{
			ID: "palette.prev", Group: "Command Palette", GroupOrder: 1,
			Label: "Palette: Previous command", Aliases: []string{"up", "ctrl+p"},
			Shortcuts: []string{"up", "ctrl+p"}, DisplayKeys: "↑ / Ctrl+P",
			Run: func(m *Model) tea.Cmd { m.paletteMove(-1); return nil },
		},
		{
			ID: "palette.next", Group: "Command Palette", GroupOrder: 1,
			Label: "Palette: Next command", Aliases: []string{"down", "ctrl+n"},
			Shortcuts: []string{"down", "ctrl+n"}, DisplayKeys: "↓ / Ctrl+N",
			Run: func(m *Model) tea.Cmd { m.paletteMove(1); return nil },
		},
		{
			ID: "palette.complete", Group: "Command Palette", GroupOrder: 1,
			Label: "Palette: Complete selected label", Aliases: []string{"tab"},
			Shortcuts: []string{"tab"}, DisplayKeys: "Tab",
			Run: func(m *Model) tea.Cmd { m.paletteComplete(); return nil },
		},
		{
			ID: "palette.execute", Group: "Command Palette", GroupOrder: 1,
			Label: "Palette: Execute selected command", Aliases: []string{"enter"},
			Shortcuts: []string{"enter"}, DisplayKeys: "Enter",
			Run: func(m *Model) tea.Cmd { return m.paletteExecute() },
		},
		{
			ID: "palette.close", Group: "Command Palette", GroupOrder: 1,
			Label: "Palette: Close without executing", Aliases: []string{"esc", "cancel"},
			Shortcuts: []string{"esc"}, DisplayKeys: "Esc",
			Run: func(m *Model) tea.Cmd { m.palette = nil; return nil },
		},
	}
}

func (m *Model) dynamicFilterActions(editDraft bool) []Action {
	if m.session == nil || m.session.Config() == nil {
		return nil
	}
	cfg := m.session.Config()
	var actions []Action

	applyOrDraft := func(fn func(*roscope.Filter)) {
		if editDraft {
			fn(&m.draftFilter)
			return
		}
		fn(&m.filter)
		m.recomputeRows(false)
	}

	// Sites
	for _, site := range cfg.Choices("site") {
		v := site
		label := "Filter site: All"
		if v != "" {
			label = "Filter site: " + v
		}
		actions = append(actions, Action{
			ID: "filter.site." + v, Group: "Filters", GroupOrder: 4,
			Label: label, Aliases: []string{"site", v},
			DisplayKeys: "palette", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd {
				applyOrDraft(func(f *roscope.Filter) { f.Site = v })
				return nil
			},
		})
	}
	// Routers
	for _, rtr := range cfg.Choices("router") {
		v := rtr
		label := "Filter router: All"
		if v != "" {
			label = "Filter router: " + v
		}
		actions = append(actions, Action{
			ID: "filter.router." + v, Group: "Filters", GroupOrder: 4,
			Label: label, Aliases: []string{"router", v},
			DisplayKeys: "palette", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd {
				applyOrDraft(func(f *roscope.Filter) { f.Router = v })
				return nil
			},
		})
	}
	// Streams
	for _, st := range cfg.Choices("stream") {
		v := st
		if v == "" {
			continue
		}
		actions = append(actions, Action{
			ID: "filter.stream." + v, Group: "Filters", GroupOrder: 4,
			Label: "Filter stream: " + v, Aliases: []string{"stream", v},
			DisplayKeys: "palette", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd {
				applyOrDraft(func(f *roscope.Filter) { f.Stream = v })
				return nil
			},
		})
	}
	// Severities
	for _, sev := range cfg.Choices("severity") {
		v := sev
		label := "Filter severity: All"
		if v != "" {
			label = "Filter severity: " + v
		}
		actions = append(actions, Action{
			ID: "filter.severity." + v, Group: "Filters", GroupOrder: 4,
			Label: label, Aliases: []string{"severity", "level", v},
			DisplayKeys: "palette", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd {
				applyOrDraft(func(f *roscope.Filter) { f.Severity = v })
				return nil
			},
		})
	}
	// Sources & Inputs (when modular inputs are present)
	if cfg.HasModularInputs() {
		for _, src := range []string{"", "file", "api"} {
			v := src
			label := "Filter source: All"
			if v != "" {
				label = "Filter source: " + v
			}
			actions = append(actions, Action{
				ID: "filter.source." + v, Group: "Filters", GroupOrder: 4,
				Label: label, Aliases: []string{"source", v},
				DisplayKeys: "palette", PaletteOnly: true,
				Run: func(m *Model) tea.Cmd {
					applyOrDraft(func(f *roscope.Filter) { f.Source = v })
					return nil
				},
			})
		}
		for _, in := range cfg.EffectiveInputs() {
			name := in.Name
			actions = append(actions, Action{
				ID: "filter.input." + name, Group: "Filters", GroupOrder: 4,
				Label: "Filter input: " + name, Aliases: []string{"input", name, string(in.Type)},
				DisplayKeys: "palette", PaletteOnly: true,
				Run: func(m *Model) tea.Cmd {
					applyOrDraft(func(f *roscope.Filter) { f.Input = name })
					return nil
				},
			})
		}
	}
	// Dynamic YAML toggles by configured Label and Name.
	for _, t := range cfg.Toggles() {
		toggle := t
		actions = append(actions, Action{
			ID: "toggle." + toggle.Name, Group: "Toggles", GroupOrder: 5,
			Label:       roscope.SanitizeDisplay(toggle.Label),
			Aliases:     []string{"toggle", toggle.Name, toggle.Chip},
			DisplayKeys: "palette", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd {
				applyOrDraft(func(f *roscope.Filter) {
					if f.Toggles == nil {
						f.Toggles = map[string]bool{}
					}
					f.Toggles[toggle.Name] = !cfg.Enabled(*f, toggle.Name)
				})
				return nil
			},
		})
	}
	return actions
}

func (m *Model) globalModalActions(allowQuit bool) []Action {
	actions := []Action{
		{
			ID: "global.settings", Group: "Application", GroupOrder: 9,
			Label: "Open Settings (:settings)", Aliases: []string{":settings", "preferences", "config"},
			DisplayKeys: "Ctrl+G c", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd { return m.goToTab(tabSettings) },
		},
		{
			ID: "global.wizard", Group: "Application", GroupOrder: 9,
			Label: "Run Configuration Wizard (:setup)", Aliases: []string{":setup", ":wizard", "wizard", "add router", "edit router", "inputs"},
			DisplayKeys: "palette", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd {
				_ = m.goToTab(tabSettings)
				return m.openConfigWizard(wizStepOverview)
			},
		},
		{
			ID: "global.themes", Group: "Application", GroupOrder: 9,
			Label: "Choose Theme (:themes)", Aliases: []string{":themes", "color scheme", "theme"},
			DisplayKeys: "palette", PaletteOnly: true,
			Run: func(m *Model) tea.Cmd { return m.openSettings(true) },
		},
		{
			ID: "global.help", Group: "Application", GroupOrder: 9,
			Label: "Show keyboard help", Aliases: []string{"help", "shortcuts", "?"},
			Shortcuts: []string{"?"}, DisplayKeys: "?",
			When: func(m *Model) bool { return m.mode != modeFilter && !m.searchActive },
			Run: func(m *Model) tea.Cmd {
				m.returnMode = m.mode
				m.mode = modeHelp
				m.helpScroll = 0
				return nil
			},
		},
	}
	if allowQuit {
		actions = append(actions, Action{
			ID: "global.quit", Group: "Application", GroupOrder: 9,
			Label: "Quit roscope", Aliases: []string{"exit", "q"},
			Shortcuts: []string{"q", "ctrl+q"}, DisplayKeys: "q / Ctrl+Q",
			Run: func(m *Model) tea.Cmd {
				m.quitting = true
				m.cancel()
				return tea.Quit
			},
		})
	}
	return actions
}

func (m *Model) openFilterEditor() {
	m.draftFilter = m.filter
	m.draftFilter.Toggles = maps.Clone(m.filter.Toggles)
	if m.draftFilter.Toggles == nil {
		m.draftFilter.Toggles = map[string]bool{}
	}
	m.filterFocus = fieldSite
	m.mode = modeFilter
}

func (m *Model) filterFieldCount() filterField {
	return fieldToggle + filterField(len(m.session.Config().Toggles())) + 1
}

// buildPaletteItems converts the originating view's actions plus the palette's own controls
// into searchable match items.
func buildPaletteSearchText(a Action) string {
	parts := []string{a.Label, a.Group, a.DisplayKeys}
	parts = append(parts, a.Aliases...)
	parts = append(parts, a.Shortcuts...)
	return strings.Join(parts, " ")
}
