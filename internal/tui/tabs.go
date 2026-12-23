//go:build !plan9

package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/naterator/roscope/pkg/roscope"
)

type tabID int

const (
	tabLogs tabID = iota
	tabGraphs
	tabSources
	tabSettings
	tabCount
)

type tabSpec struct {
	ID         tabID
	Key        string
	Label      string
	ShortLabel string
}

var topTabs = []tabSpec{
	{ID: tabLogs, Key: "1", Label: "1 Logs", ShortLabel: "1 Log"},
	{ID: tabGraphs, Key: "2", Label: "2 Graphs", ShortLabel: "2 Grp"},
	{ID: tabSources, Key: "3", Label: "3 Sources", ShortLabel: "3 Src"},
	{ID: tabSettings, Key: "4", Label: "4 Settings", ShortLabel: "4 Cfg"},
}

type graphsState struct {
	store             *roscope.MetricsStore
	logFlow           *roscope.LogFlowAggregator
	selectedRouter    int           // 0 = All Routers, 1..N = router index
	selectedIface     int           // 0 = Aggregate, 1..N = interface index
	selectedPanel     int           // focused panel index within Overview or Drilldown
	zoomedPanel       bool          // true when focused panel is fullscreened
	drilldown         bool          // true when viewing single-router 2x2 drilldown
	window            time.Duration // 1m, 5m, 15m (default 5m)
	pollInterval      time.Duration // 1s, 2s, 5s, 10s
	paused            bool
	scroll            int
	liveInputsPresent bool
}

type telemetryEventMsg struct {
	gen   uint64
	event roscope.TelemetryEvent
	open  bool
}

type telemetryPollResultMsg struct {
	samples []roscope.RouterTelemetrySample
}

// ActiveTab returns the currently selected top-level tab.
func (m *Model) ActiveTab() tabID {
	return m.activeTab
}

// ensureSettingsHome lazily opens the Settings home view when Settings is active.
func (m *Model) ensureSettingsHome() {
	if m.settings == nil {
		m.openSettings(false)
	}
}

// goToTab switches the active top-level tab, syncing the legacy mode field and
// lazily preparing settings or cleaning up any open settings preview.
func (m *Model) goToTab(t tabID) tea.Cmd {
	if t < 0 || t >= tabCount {
		return nil
	}
	if t != m.activeTab {
		if t != tabLogs {
			m.searchActive = false
		}
		if t != tabSettings && m.settings != nil {
			// Restore any unsaved appearance preview before closing the overlay.
			m.settingsCancel()
			m.settings = nil
		}
		m.returnTab = m.activeTab
		m.activeTab = t
	} else if t == tabSettings && m.settingsHasModal() {
		// Re-selecting the Settings tab closes any open picker/render modal
		// back to the Settings home view.
		m.settingsCancel()
	}
	switch t {
	case tabSources:
		if m.mode != modeSources {
			m.sourcesScroll = 0
		}
		m.mode = modeSources
	case tabSettings:
		m.mode = modeList
		m.ensureSettingsHome()
	case tabLogs, tabGraphs:
		m.mode = modeList
	}
	return nil
}
