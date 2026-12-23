//go:build !plan9

package tui

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/naterator/roscope/internal/settings"
	"github.com/naterator/roscope/internal/theme"
	"github.com/naterator/roscope/pkg/roscope"
)

// Options configures the Bubble Tea v2 interactive viewer.
// The caller owns Session and is responsible for calling Session.Close.
type Options struct {
	Session         *roscope.Session
	InitialFilter   roscope.Filter
	WindowLabel     string
	Live            bool
	NoColor         bool
	ConfigPath      string
	ThemeID         string
	ColorMode       string
	Overrides       []settings.Override
	DarkBackground  *bool
	Profile         colorprofile.Profile
	MaxBuffer       int
	MetricsInterval time.Duration
	In              io.Reader
	Out             io.Writer
}

type viewMode int

const (
	modeList viewMode = iota
	modeGraphs
	modeDetails
	modeHelp
	modeFilter
	modeSources
	modeSettings
	modePalette
)

type filterField int

const (
	fieldSite filterField = iota
	fieldRouter
	fieldStream
	fieldSeverity
	fieldTopic
	fieldPeer
	fieldToggle
)

type historyLoadedMsg struct {
	gen     uint64
	entries []roscope.Entry
	diags   []roscope.SourceDiagnostic
	err     error
}

type watchBatchMsg struct {
	gen   uint64
	event roscope.WatchEvent
	open  bool
}

type bgProbeTimeoutMsg struct{}

// Model is the Bubble Tea v2 model for roscope. Exported for deterministic model testing.
type Model struct {
	ctx        context.Context
	cancel     context.CancelFunc
	session    *roscope.Session
	live       bool
	maxBuffer  int
	theme      Theme
	windowText string

	configPath string
	themeID    string
	colorMode  string
	overrides  []settings.Override
	darkBG     bool
	probeBG    bool
	profile    colorprofile.Profile

	width  int
	height int

	mode          viewMode
	returnMode    viewMode
	leaderPending bool
	searchActive  bool
	searchInput   string

	palette       *paletteState
	settings      *settingsState
	wizard        *configWizardState
	actionRecency map[string]int
	recencySeq    int

	filter      roscope.Filter
	draftFilter roscope.Filter
	filterFocus filterField

	gen        uint64
	loading    bool
	quitting   bool
	paused     bool
	errText    string
	noticeText string

	duringLoad    []roscope.Entry
	rawEntries    []roscope.Entry
	backlog       []roscope.Entry
	overflowCount int
	rows          []roscope.DisplayRow
	hiddenCount   int
	groupedCount  int
	diagnostics   []roscope.SourceDiagnostic

	selectedID    string
	cursor        int
	scroll        int
	detailScroll  int
	helpScroll    int
	sourcesScroll int
	detailRaw     bool
	wrapLines     bool
	hidePreview   bool
	hScroll       int

	watchCh     <-chan roscope.WatchEvent
	watchCancel context.CancelFunc

	activeTab tabID
	returnTab tabID
	graphs    *graphsState

	telemetryCh     <-chan roscope.TelemetryEvent
	telemetryGen    uint64
	telemetryCancel context.CancelFunc

	lastMouseIndex      int
	lastMouseAt         time.Time
	lastModalMouseIndex int
	lastModalMouseAt    time.Time
}

// NewModel builds an initialized Model ready for Bubble Tea or direct unit tests.
func NewModel(ctx context.Context, opts Options) *Model {
	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithCancel(ctx)
	maxBuf := opts.MaxBuffer
	if maxBuf <= 0 {
		maxBuf = 50000
	}
	winLabel := opts.WindowLabel
	if winLabel == "" {
		winLabel = "30m"
	}
	themeID := strings.TrimSpace(opts.ThemeID)
	if themeID == "" {
		themeID = theme.Default
	}
	colorMode := strings.TrimSpace(opts.ColorMode)
	if opts.NoColor {
		colorMode = "never"
	}
	if colorMode == "" {
		colorMode = "auto"
	}
	darkBG := true
	probeBG := false
	if opts.DarkBackground != nil {
		darkBG = *opts.DarkBackground
	} else {
		probeBG = true
	}
	prof := opts.Profile
	if prof == 0 {
		if colorMode == "never" {
			prof = colorprofile.NoTTY
		} else {
			prof = colorprofile.TrueColor
		}
	}

	metricsInterval := opts.MetricsInterval
	if metricsInterval < 0 {
		metricsInterval = 0
	} else if metricsInterval == 0 {
		if opts.Session != nil && opts.Session.Config() != nil {
			metricsInterval = opts.Session.Config().MetricsInterval()
		} else {
			metricsInterval = roscope.DefaultMetricsInterval
		}
	}
	m := &Model{
		ctx:           cctx,
		cancel:        cancel,
		session:       opts.Session,
		live:          opts.Live,
		maxBuffer:     maxBuf,
		windowText:    winLabel,
		configPath:    opts.ConfigPath,
		themeID:       themeID,
		colorMode:     colorMode,
		overrides:     append([]settings.Override(nil), opts.Overrides...),
		darkBG:        darkBG,
		probeBG:       probeBG,
		profile:       prof,
		width:         80,
		height:        24,
		filter:        opts.InitialFilter,
		loading:       true,
		actionRecency: make(map[string]int),
		graphs: &graphsState{
			store:        roscope.NewMetricsStore(0),
			logFlow:      roscope.NewLogFlowAggregator(0, 0),
			window:       5 * time.Minute,
			pollInterval: metricsInterval,
		},
	}
	if opts.Session != nil {
		m.graphs.store = opts.Session.MetricsStore()
		m.graphs.liveInputsPresent = opts.Session.HasLiveTelemetryInputs()
	}
	m.applyAppearance(themeID, colorMode)
	if m.theme.NoColor || m.themeID != theme.Default {
		m.probeBG = false
	}
	baseCancel := cancel
	m.cancel = func() {
		if m.watchCancel != nil {
			m.watchCancel()
			m.watchCancel = nil
		}
		if m.telemetryCancel != nil {
			m.telemetryCancel()
			m.telemetryCancel = nil
		}
		baseCancel()
	}
	return m
}

func (m *Model) applyAppearance(themeID, colorMode string) {
	if strings.TrimSpace(themeID) == "" {
		themeID = theme.Default
	}
	if strings.TrimSpace(colorMode) == "" {
		colorMode = "auto"
	}
	m.themeID = themeID
	m.colorMode = colorMode

	prof := m.profile
	noColor := false
	switch strings.ToLower(colorMode) {
	case "never":
		noColor = true
	case "always":
		if prof < colorprofile.ANSI {
			prof = colorprofile.TrueColor
		}
	default:
		if prof < colorprofile.ANSI {
			noColor = true
		}
	}
	scheme := theme.Resolve(themeID, m.darkBG)
	m.theme = BuildTheme(scheme, noColor, prof)
}

// Run launches the interactive Bubble Tea v2 program.
func Run(ctx context.Context, opts Options) error {
	if opts.Session == nil {
		return &roscope.Error{Op: "tui", Code: "missing_session", Message: "session is required"}
	}
	m := NewModel(ctx, opts)
	defer m.cancel()

	var teaOpts []tea.ProgramOption
	teaOpts = append(teaOpts, tea.WithContext(ctx))
	if opts.In != nil {
		teaOpts = append(teaOpts, tea.WithInput(opts.In))
	} else {
		teaOpts = append(teaOpts, tea.WithInput(os.Stdin))
	}
	if opts.Out != nil {
		teaOpts = append(teaOpts, tea.WithOutput(opts.Out))
	} else {
		teaOpts = append(teaOpts, tea.WithOutput(os.Stdout))
	}

	p := tea.NewProgram(m, teaOpts...)
	_, err := p.Run()
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Init kicks off initial history loading, optional live tailing, and background color probing.
func (m *Model) Init() tea.Cmd {
	m.gen++
	cmds := []tea.Cmd{m.loadHistoryCmd(m.gen)}
	if m.probeBG {
		cmds = append(cmds,
			tea.RequestBackgroundColor,
			tea.Tick(150*time.Millisecond, func(time.Time) tea.Msg { return bgProbeTimeoutMsg{} }),
		)
	}
	if m.live && m.session != nil {
		wctx, wcancel := context.WithCancel(m.ctx)
		ch, err := m.session.Watch(wctx, roscope.Filter{
			Stream:     "all",
			Source:     m.filter.Source,
			Input:      m.filter.Input,
			IncludeAll: true,
		}, true)
		if err == nil {
			m.watchCancel = wcancel
			m.watchCh = ch
			cmds = append(cmds, waitWatchCmd(m.gen, ch))
		} else {
			wcancel()
			m.errText = err.Error()
		}
		if m.graphs != nil && m.graphs.pollInterval > 0 && m.session.HasLiveTelemetryInputs() {
			if tcmd := m.startTelemetryCmd(); tcmd != nil {
				cmds = append(cmds, tcmd)
			}
		}
	}
	return tea.Batch(cmds...)
}

func (m *Model) loadHistoryCmd(gen uint64) tea.Cmd {
	session := m.session
	ctx := m.ctx
	since := m.filter.Since
	until := m.filter.Until
	source := m.filter.Source
	input := m.filter.Input
	return func() tea.Msg {
		if session == nil {
			return historyLoadedMsg{gen: gen}
		}
		allF := roscope.Filter{
			Stream:     "all",
			Source:     source,
			Input:      input,
			IncludeAll: true,
			Since:      since,
			Until:      until,
		}
		entries, _, diags, err := session.LoadRawEntries(ctx, allF)
		if err != nil {
			return historyLoadedMsg{gen: gen, err: err}
		}
		return historyLoadedMsg{gen: gen, entries: entries, diags: diags}
	}
}

func waitWatchCmd(gen uint64, ch <-chan roscope.WatchEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		return watchBatchMsg{gen: gen, event: ev, open: ok}
	}
}

func waitTelemetryCmd(gen uint64, ch <-chan roscope.TelemetryEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		return telemetryEventMsg{gen: gen, event: ev, open: ok}
	}
}

// stopTelemetry cancels any active telemetry subscription without starting a new one.
func (m *Model) stopTelemetry() {
	if m.telemetryCancel != nil {
		m.telemetryCancel()
		m.telemetryCancel = nil
	}
	m.telemetryGen++
	m.telemetryCh = nil
}

// startTelemetryCmd cancels any prior telemetry stream, bumps the generation,
// and starts a fresh WatchTelemetry subscription at the current Graphs poll
// cadence. It returns the command that waits for the next telemetry event, or
// nil when telemetry is unavailable, paused, or disabled (pollInterval <= 0).
func (m *Model) startTelemetryCmd() tea.Cmd {
	m.stopTelemetry()
	if m.session == nil || m.graphs == nil || m.graphs.paused || m.graphs.pollInterval <= 0 {
		return nil
	}
	baseCtx := m.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	tctx, tcancel := context.WithCancel(baseCtx)
	ch, err := m.session.WatchTelemetry(tctx, m.graphs.pollInterval)
	if err != nil {
		tcancel()
		m.noticeText = err.Error()
		return nil
	}
	m.telemetryCancel = tcancel
	m.telemetryCh = ch
	return waitTelemetryCmd(m.telemetryGen, ch)
}

// normalizeSettingsTab keeps a Settings home state opened outside the Settings
// tab (for example the direct :settings palette command) aligned with the
// Settings tab so it renders and routes keys consistently.
func (m *Model) normalizeSettingsTab() {
	if m.settings == nil || m.settingsHasModal() || m.palette != nil {
		return
	}
	if m.mode == modeList && m.activeTab != tabSettings {
		m.returnTab = m.activeTab
		m.activeTab = tabSettings
	}
}

// SeedEntries populates buffered entries directly (useful for deterministic golden frame tests).
func (m *Model) SeedEntries(entries []roscope.Entry) {
	m.loading = false
	m.rawEntries = append([]roscope.Entry(nil), entries...)
	if m.graphs != nil && m.graphs.logFlow != nil {
		m.graphs.logFlow.Seed(m.rawEntries)
	}
	m.recomputeRows(true)
}

// Update handles terminal events, live updates, and keyboard routing.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.normalizeSettingsTab()
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Width > 0 {
			m.width = msg.Width
		}
		if msg.Height > 0 {
			m.height = msg.Height
		}
		m.clampCursor()
		return m, nil

	case tea.BackgroundColorMsg:
		m.darkBG = msg.IsDark()
		m.probeBG = false
		if m.settings != nil {
			// Refresh priorTheme if user opened Settings while on default theme.
			if m.settings.priorThemeID == theme.Default {
				priorNoColor := m.settings.priorColor == "never" || m.profile < colorprofile.ANSI
				if m.settings.priorColor == "always" {
					priorNoColor = false
				}
				m.settings.priorTheme = BuildTheme(theme.Resolve(theme.Default, m.darkBG), priorNoColor, m.profile)
			}
		}
		if m.themeID == theme.Default {
			m.applyAppearance(m.themeID, m.colorMode)
		}
		return m, nil

	case bgProbeTimeoutMsg:
		// If terminal never replied within 150ms, keep the dark default quietly.
		m.probeBG = false
		return m, nil

	case historyLoadedMsg:
		if msg.gen != m.gen {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.errText = msg.err.Error()
			return m, nil
		}
		m.errText = ""
		// A tail read can complete while the snapshot is loading. Merge
		// overlapping lines by source and multiplicity, preserving repeats.
		snapshot := msg.entries
		if len(m.duringLoad) > 0 {
			seen := make(map[string]int)
			key := func(e roscope.Entry) string { return e.Location.File + "\x00" + e.RawLine }
			for _, e := range snapshot {
				seen[key(e)]++
			}
			for _, e := range m.duringLoad {
				if seen[key(e)] > 0 {
					seen[key(e)]--
					continue
				}
				snapshot = append(snapshot, e)
			}
			m.duringLoad = nil
			snapshot, _ = roscope.DeduplicateEntries(snapshot, roscope.DefaultCrossSourceDedupWindow)
		}
		m.rawEntries = snapshot[max(0, len(snapshot)-m.maxBuffer):]
		m.diagnostics = msg.diags
		if m.graphs != nil && m.graphs.logFlow != nil {
			m.graphs.logFlow.Seed(m.rawEntries)
		}
		m.recomputeRows(true)
		return m, nil

	case watchBatchMsg:
		// Reloading history does not replace the live channel. Always rearm
		// its one outstanding read, even if it started before a refresh.
		if !msg.open {
			return m, nil
		}
		if msg.event.Diagnostic != nil {
			m.diagnostics = append(m.diagnostics, *msg.event.Diagnostic)
			if len(m.diagnostics) > 50 {
				m.diagnostics = m.diagnostics[len(m.diagnostics)-50:]
			}
		}
		if msg.event.Entry != nil {
			e := *msg.event.Entry
			if m.graphs != nil && m.graphs.logFlow != nil {
				m.graphs.logFlow.Add(e)
			}
			if m.loading && !m.paused {
				m.duringLoad = append(m.duringLoad, e)
				if len(m.duringLoad) > m.maxBuffer {
					m.duringLoad = m.duringLoad[1:]
					m.overflowCount++
				}
			}
			if m.paused {
				m.appendBacklog(e)
			} else {
				follow := m.topView() == modeList && !m.searchActive && (len(m.rows) == 0 || m.cursor == len(m.rows)-1)
				m.appendRaw(e)
				m.recomputeRows(follow)
			}
		}
		return m, waitWatchCmd(m.gen, m.watchCh)

	case telemetryEventMsg:
		if msg.gen != m.telemetryGen || !msg.open || (m.graphs != nil && m.graphs.paused) {
			return m, nil
		}
		return m, waitTelemetryCmd(m.telemetryGen, m.telemetryCh)

	case telemetryPollResultMsg:
		// PollTelemetryOnce already ingests samples into m.graphs.store.
		return m, nil

	case tea.MouseClickMsg:
		return m, m.handleMouseClick(msg)

	case tea.MouseWheelMsg:
		return m, m.handleMouseWheel(msg)

	case wizardConnTestMsg:
		m.handleWizardConnTestMsg(msg)
		return m, nil

	case configReloadedMsg:
		if msg.err != nil {
			m.errText = msg.err.Error()
			return m, nil
		}
		return m, m.applyReloadedConfig(msg.snap, msg.cfg, msg.notice)

	case tea.PasteMsg:
		clean := roscope.SanitizeDisplay(msg.Content)
		if m.wizard != nil {
			switch m.wizard.step {
			case wizStepLogDir:
				m.wizard.logDirDraft += clean
			case wizStepRouterForm:
				m.wizard.routerFormEditField(clean, false)
			case wizStepFileForm:
				m.wizard.fileFormEditField(clean, false)
			}
			return m, nil
		}
		if m.palette != nil {
			m.palette.query += clean
			m.refreshPaletteResults()
			return m, nil
		}
		if m.settings != nil && m.settings.view != "render" {
			m.settings.filter += clean
			m.settings.selected = 0
			m.applySettingsPreview()
			return m, nil
		}
		if m.searchActive {
			m.searchInput += clean
			m.filter.Search = m.searchInput
			m.recomputeRows(false)
			return m, nil
		}
		if m.mode == modeFilter {
			switch m.filterFocus {
			case fieldTopic:
				m.draftFilter.Topic += clean
			case fieldPeer:
				m.draftFilter.Peer += clean
			}
		}
		return m, nil

	case tea.KeyPressMsg:
		prevPoll := time.Duration(-1)
		if m.graphs != nil {
			prevPoll = m.graphs.pollInterval
		}
		model, cmd := m.handleKey(msg)
		if m.graphs != nil && m.graphs.pollInterval != prevPoll && m.live && m.session != nil {
			if tcmd := m.startTelemetryCmd(); tcmd != nil {
				if cmd == nil {
					cmd = tcmd
				} else {
					cmd = tea.Batch(cmd, tcmd)
				}
			}
		}
		return model, cmd
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	ks := msg.String()
	m.noticeText = ""

	// Model-level Ctrl+C always cancels active overlay/input before quitting.
	if ks == "ctrl+c" {
		m.leaderPending = false
		if m.palette != nil {
			m.palette = nil
			return m, nil
		}
		if m.wizard != nil {
			m.closeConfigWizard()
			return m, nil
		}
		if m.settings != nil {
			m.settingsCancel()
			return m, nil
		}
		if m.searchActive {
			m.searchActive = false
			return m, nil
		}
		m.quitting = true
		m.cancel()
		return m, tea.Quit
	}

	// Ctrl+G leader chord (Ctrl+G p -> palette, Ctrl+G c -> settings, Ctrl+G h -> help).
	if m.leaderPending {
		m.leaderPending = false
		switch ks {
		case "p":
			m.openPalette()
			return m, nil
		case "c":
			m.palette = nil
			return m, m.goToTab(tabSettings)
		case "h":
			m.palette = nil
			if m.settings != nil {
				m.settingsCancel()
				m.settings = nil
			}
			m.returnMode = m.mode
			m.mode = modeHelp
			m.helpScroll = 0
			return m, nil
		default:
			return m, nil
		}
	}

	if ks == "ctrl+g" && m.palette == nil {
		m.leaderPending = true
		return m, nil
	}

	// Ctrl+P opens the contextual command palette from any view, including text inputs.
	if ks == "ctrl+p" && m.palette == nil {
		m.openPalette()
		return m, nil
	}

	if m.palette != nil {
		return m.handlePaletteKey(msg)
	}
	if m.wizard != nil {
		return m.handleWizardKey(msg)
	}
	if m.settingsHasModal() {
		return m.handleSettingsKey(msg)
	}
	if m.searchActive {
		return m.handleSearchKey(msg)
	}
	if m.mode == modeFilter {
		return m.handleFilterKey(msg)
	}

	if m.mode == modeList && (m.activeTab == tabSettings || (m.settings != nil && !m.settingsHasModal())) {
		return m.handleSettingsHomeKey(msg)
	}

	if cmd, ok := m.dispatchAction(ks); ok {
		return m, cmd
	}
	return m, nil
}

// handleSettingsHomeKey routes keys on the Settings tab home view. Typed text
// filters the settings list; when no filter is active, bound actions (tab
// switching, navigation, open/reset, help, quit) dispatch before typing.
func (m *Model) handleSettingsHomeKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.ensureSettingsHome()
	s := m.settings
	if s == nil {
		return m, nil
	}
	ks := msg.String()
	if s.filter != "" {
		switch ks {
		case "esc":
			s.filter = ""
			s.selected = 0
			return m, nil
		case "backspace":
			r := []rune(s.filter)
			if len(r) > 0 {
				s.filter = string(r[:len(r)-1])
				s.selected = 0
			}
			return m, nil
		default:
			if txt := msg.Key().Text; txt != "" {
				s.filter += roscope.SanitizeDisplay(txt)
				s.selected = 0
				return m, nil
			}
		}
	}
	if cmd, ok := m.dispatchAction(ks); ok {
		return m, cmd
	}
	if txt := msg.Key().Text; txt != "" {
		s.filter += roscope.SanitizeDisplay(txt)
		s.selected = 0
	}
	return m, nil
}

func (m *Model) handleSearchKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if cmd, ok := m.dispatchAction(msg.String()); ok {
		return m, cmd
	}
	if txt := msg.Key().Text; txt != "" {
		m.searchInput += roscope.SanitizeDisplay(txt)
		m.filter.Search = m.searchInput
		m.recomputeRows(false)
	}
	return m, nil
}

func (m *Model) handleFilterKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if cmd, ok := m.dispatchAction(msg.String()); ok {
		return m, cmd
	}
	if txt := msg.Key().Text; txt != "" {
		switch m.filterFocus {
		case fieldTopic:
			m.draftFilter.Topic += roscope.SanitizeDisplay(txt)
		case fieldPeer:
			m.draftFilter.Peer += roscope.SanitizeDisplay(txt)
		}
	}
	return m, nil
}

func (m *Model) cycleFilterField(dir int) {
	switch m.filterFocus {
	case fieldSite:
		m.draftFilter.Site = cycleChoice(m.draftFilter.Site, m.session.Config().Choices("site"), dir)
	case fieldRouter:
		m.draftFilter.Router = cycleChoice(m.draftFilter.Router, m.session.Config().Choices("router"), dir)
	case fieldStream:
		m.draftFilter.Stream = cycleChoice(m.draftFilter.Stream, m.session.Config().Choices("stream"), dir)
	case fieldSeverity:
		m.draftFilter.Severity = cycleChoice(m.draftFilter.Severity, m.session.Config().Choices("severity"), dir)
	default:
		cfg := m.session.Config()
		idx := int(m.filterFocus - fieldToggle)
		toggles := cfg.Toggles()
		if idx == len(toggles) {
			m.draftFilter.ShowRawKeys = !m.draftFilter.ShowRawKeys
		} else if idx >= 0 && idx < len(toggles) {
			name := toggles[idx].Name
			m.draftFilter.Toggles[name] = !cfg.Enabled(m.draftFilter, name)
		}
	}
}

func cycleChoice(cur string, choices []string, dir int) string {
	idx := 0
	for i, c := range choices {
		if strings.EqualFold(c, cur) {
			idx = i
			break
		}
	}
	next := (idx + dir + len(choices)) % len(choices)
	return choices[next]
}

func (m *Model) isFollowing() bool {
	return !m.paused && (len(m.rows) == 0 || m.cursor >= len(m.rows)-1)
}

func (m *Model) rowsBelowCursor() int {
	if len(m.rows) == 0 || m.cursor >= len(m.rows)-1 {
		return 0
	}
	return len(m.rows) - 1 - m.cursor
}

func (m *Model) jumpToLatest() {
	if len(m.rows) == 0 {
		return
	}
	m.cursor = len(m.rows) - 1
	m.selectedID = m.rows[m.cursor].ID
	m.clampCursor()
}

func (m *Model) togglePause() {
	if !m.paused {
		m.paused = true
		return
	}
	m.paused = false
	if len(m.backlog) > 0 {
		for _, e := range m.backlog {
			m.appendRaw(e)
		}
		m.backlog = nil
		m.overflowCount = 0
		m.recomputeRows(true)
		return
	}
	m.jumpToLatest()
}

func (m *Model) appendRaw(e roscope.Entry) {
	m.rawEntries = append(m.rawEntries, e)
	if len(m.rawEntries) > m.maxBuffer {
		drop := len(m.rawEntries) - m.maxBuffer
		m.rawEntries = m.rawEntries[drop:]
	}
}

func (m *Model) appendBacklog(e roscope.Entry) {
	if len(m.backlog) >= m.maxBuffer {
		m.backlog = m.backlog[1:]
		m.overflowCount++
	}
	m.backlog = append(m.backlog, e)
}

func (m *Model) recomputeRows(jumpToEnd bool) {
	cfg := m.session.Config()
	clf := cfg.NewClassifier(m.filter)
	entriesCopy := make([]roscope.Entry, len(m.rawEntries))
	copy(entriesCopy, m.rawEntries)
	for i := range entriesCopy {
		if entriesCopy[i].ID == "" {
			entriesCopy[i].ID = fmt.Sprintf("r-%06d", i+1)
		}
	}
	clf.ClassifyBatch(entriesCopy)
	m.rawEntries = entriesCopy

	rows, _, hidden, _, groupedDisplay, _ := cfg.BuildDisplayRows(entriesCopy, m.filter)
	m.rows = rows
	m.hiddenCount = hidden
	m.groupedCount = groupedDisplay

	if len(m.rows) == 0 {
		m.cursor = 0
		m.scroll = 0
		m.selectedID = ""
		return
	}

	if !jumpToEnd && m.selectedID != "" {
		for i, r := range m.rows {
			if r.ID == m.selectedID {
				m.cursor = i
				m.clampCursor()
				return
			}
		}
	}
	if jumpToEnd {
		m.cursor = len(m.rows) - 1
	} else if m.cursor >= len(m.rows) {
		m.cursor = len(m.rows) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	m.selectedID = m.rows[m.cursor].ID
	m.clampCursor()
}

func (m *Model) moveCursor(delta int) {
	if len(m.rows) == 0 {
		return
	}
	m.cursor += delta
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(m.rows) {
		m.cursor = len(m.rows) - 1
	}
	m.selectedID = m.rows[m.cursor].ID
	m.clampCursor()
}

func (m *Model) listShowsPreview(listAreaW int) bool {
	return listAreaW >= 102 && !m.hidePreview
}

func (m *Model) tableWidth() int {
	w := m.width
	if w < 20 {
		w = 20
	}
	contentW := viewContentWidth(w)
	if m.listShowsPreview(contentW) {
		previewW := max(34, contentW/3)
		return max(16, contentW-previewW-3)
	}
	return contentW
}

func (m *Model) tableEventWidth() int {
	tw := m.tableWidth()
	if tw < 52 {
		return max(4, tw-14)
	}
	return max(8, tw-36)
}

func (m *Model) rowDisplayHeight(idx, eventW int) int {
	if !m.wrapLines || idx < 0 || idx >= len(m.rows) {
		return 1
	}
	return len(wrapLogCells(m.rows[idx].Summary, eventW))
}

func (m *Model) maxHScroll() int {
	if m.wrapLines || len(m.rows) == 0 {
		return 0
	}
	eventW := m.tableEventWidth()
	maxW := 0
	for i := range m.rows {
		s := m.rows[i].Summary
		if len(s) <= maxW {
			continue
		}
		if w := ansi.StringWidth(roscope.SanitizeDisplay(s)); w > maxW {
			maxW = w
		}
	}
	return max(0, maxW-eventW)
}

func (m *Model) scrollHorizontal(delta int) {
	if m.wrapLines {
		m.hScroll = 0
		return
	}
	next := m.hScroll + delta
	if next < 0 {
		next = 0
	}
	if maxOff := m.maxHScroll(); next > maxOff {
		next = maxOff
	}
	m.hScroll = next
}

func (m *Model) clampCursor() {
	if len(m.rows) == 0 {
		m.cursor = 0
		m.scroll = 0
		m.hScroll = 0
		return
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(m.rows) {
		m.cursor = len(m.rows) - 1
	}
	bodyH := m.listBodyHeight()
	if bodyH <= 0 {
		bodyH = 1
	}
	if m.wrapLines {
		m.hScroll = 0
		eventW := m.tableEventWidth()
		if m.scroll >= len(m.rows) {
			m.scroll = len(m.rows) - 1
		}
		if m.scroll < 0 {
			m.scroll = 0
		}
		if m.cursor < m.scroll {
			m.scroll = m.cursor
		} else {
			used := 0
			for r := m.scroll; r <= m.cursor; r++ {
				used += m.rowDisplayHeight(r, eventW)
			}
			for used > bodyH && m.scroll < m.cursor {
				used -= m.rowDisplayHeight(m.scroll, eventW)
				m.scroll++
			}
		}
		// Backfill scroll upward whenever the viewport has spare room below the
		// last row (e.g. after toggling All -> Interesting, applying filters, or
		// resizing taller) while keeping the selected cursor visible.
		used := 0
		for r := m.scroll; r < len(m.rows) && used < bodyH; r++ {
			used += m.rowDisplayHeight(r, eventW)
		}
		for m.scroll > 0 && used < bodyH {
			prevH := m.rowDisplayHeight(m.scroll-1, eventW)
			if used+prevH > bodyH {
				break
			}
			m.scroll--
			used += prevH
		}
		return
	}
	if m.cursor < m.scroll {
		m.scroll = m.cursor
	}
	if m.cursor >= m.scroll+bodyH {
		m.scroll = m.cursor - bodyH + 1
	}
	maxScroll := max(0, len(m.rows)-bodyH)
	if m.scroll > maxScroll {
		m.scroll = maxScroll
	}
	if maxOff := m.maxHScroll(); m.hScroll > maxOff {
		m.hScroll = maxOff
	}
	if m.hScroll < 0 {
		m.hScroll = 0
	}
}

func (m *Model) listBodyHeight() int {
	// 3 header rows + 1 table header + 2 footer rows = 6 chrome rows
	chrome := 6
	if m.searchActive {
		chrome++
	}
	h := m.height - chrome
	if h < 1 {
		return 1
	}
	return h
}

func (m *Model) selectedRow() *roscope.DisplayRow {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return nil
	}
	return &m.rows[m.cursor]
}

func (m *Model) nearbyContext(target roscope.DisplayRow, before, after int) ([]roscope.Entry, []roscope.Entry) {
	idx := -1
	for i := range m.rawEntries {
		if m.rawEntries[i].ID == target.Entry.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, nil
	}
	var prev []roscope.Entry
	for i := idx - 1; i >= 0 && len(prev) < before; i-- {
		if m.rawEntries[i].Router == target.Entry.Router {
			prev = append(prev, m.rawEntries[i])
		}
	}
	for i, j := 0, len(prev)-1; i < j; i, j = i+1, j-1 {
		prev[i], prev[j] = prev[j], prev[i]
	}
	var next []roscope.Entry
	for i := idx + 1; i < len(m.rawEntries) && len(next) < after; i++ {
		if m.rawEntries[i].Router == target.Entry.Router {
			next = append(next, m.rawEntries[i])
		}
	}
	return prev, next
}

func (m *Model) reloadConfigSessionCmd(snap settings.Snapshot, cfg *roscope.Config) tea.Cmd {
	return func() tea.Msg {
		return configReloadedMsg{
			snap:   snap,
			cfg:    cfg,
			notice: "Configuration saved and reloaded",
		}
	}
}

func (m *Model) applyReloadedConfig(snap settings.Snapshot, cfg *roscope.Config, notice string) tea.Cmd {
	if cfg == nil {
		return nil
	}
	if m.watchCancel != nil {
		m.watchCancel()
		m.watchCancel = nil
	}
	m.watchCh = nil
	m.stopTelemetry()

	oldSession := m.session
	newSess, err := roscope.Open(m.ctx, roscope.Options{
		Config:    cfg,
		LogDir:    cfg.LogDir(),
		MaxBuffer: m.maxBuffer,
	})
	if err != nil {
		m.errText = "reload session: " + err.Error()
		return nil
	}
	if oldSession != nil {
		_ = oldSession.Close()
	}
	m.session = newSess
	if m.settings != nil {
		m.settings.snap = snap
		m.settings.errText = ""
	}
	if m.graphs != nil {
		m.graphs.store = newSess.MetricsStore()
		m.graphs.liveInputsPresent = newSess.HasLiveTelemetryInputs()
		m.graphs.logFlow = roscope.NewLogFlowAggregator(0, 0)
		m.graphs.selectedRouter = 0
		m.graphs.selectedIface = 0
	}
	// Reset stale input/site/router filter if the old choice no longer exists.
	if err := cfg.Validate(m.filter); err != nil {
		m.filter.Site = ""
		m.filter.Router = ""
		m.filter.Input = ""
		m.filter.Source = ""
	}
	m.errText = ""
	m.noticeText = notice
	m.gen++
	m.loading = true
	m.duringLoad = nil

	cmds := []tea.Cmd{m.loadHistoryCmd(m.gen)}
	if m.live {
		wctx, wcancel := context.WithCancel(m.ctx)
		ch, werr := m.session.Watch(wctx, roscope.Filter{
			Stream:     "all",
			Source:     m.filter.Source,
			Input:      m.filter.Input,
			IncludeAll: true,
		}, true)
		if werr == nil {
			m.watchCancel = wcancel
			m.watchCh = ch
			cmds = append(cmds, waitWatchCmd(m.gen, ch))
		} else {
			wcancel()
			m.errText = werr.Error()
		}
		if m.graphs != nil && m.graphs.pollInterval > 0 && m.session.HasLiveTelemetryInputs() {
			if tcmd := m.startTelemetryCmd(); tcmd != nil {
				cmds = append(cmds, tcmd)
			}
		}
	}
	return tea.Batch(cmds...)
}

// SelectedID exposes the currently selected row ID for tests.
func (m *Model) SelectedID() string { return m.selectedID }

// Paused exposes pause state for tests.
func (m *Model) Paused() bool { return m.paused }

// BacklogCount exposes pending live entries while paused for tests.
func (m *Model) BacklogCount() int { return len(m.backlog) }

// Rows exposes current visible DisplayRows for tests.
func (m *Model) Rows() []roscope.DisplayRow { return m.rows }

// ThemeID exposes the configured theme ID (e.g. "default" or "dracula").
func (m *Model) ThemeID() string { return m.themeID }

// ResolvedThemeID exposes the currently rendered scheme ID (e.g. "solarized-dark").
func (m *Model) ResolvedThemeID() string { return m.theme.SchemeID }

// ColorMode exposes the active color mode ("auto", "always", "never").
func (m *Model) ColorMode() string { return m.colorMode }

// PaletteOpen reports whether the command palette overlay is open.
func (m *Model) PaletteOpen() bool { return m.palette != nil }

// SettingsOpen reports whether the Settings overlay is open.
func (m *Model) SettingsOpen() bool { return m.settings != nil }

// NoticeText exposes transient user notices for tests.
func (m *Model) NoticeText() string { return m.noticeText }

// ActiveTheme exposes the currently rendered Theme for tests.
func (m *Model) ActiveTheme() Theme { return m.theme }

// ModeName exposes the active top-most UI mode for tests.
func (m *Model) ModeName() string {
	switch m.topView() {
	case modePalette:
		return "palette"
	case modeSettings:
		return "settings"
	case modeGraphs:
		return "graphs"
	case modeSources:
		return "sources"
	case modeDetails:
		return "details"
	case modeHelp:
		return "help"
	case modeFilter:
		return "filter"
	default:
		return "list"
	}
}

// FormatTimeUTC formats an entry timestamp concisely in UTC.
func formatTimeUTC(t time.Time) string {
	if t.IsZero() {
		return "--:--:--"
	}
	return t.UTC().Format("15:04:05")
}
