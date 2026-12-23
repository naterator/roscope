//go:build !plan9

package tui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/naterator/roscope/internal/theme"
	"github.com/naterator/roscope/pkg/roscope"
)

// SetupOptions configures the interactive Bubble Tea v2 setup wizard.
type SetupOptions struct {
	ConfigPath   string
	PreselectAPI bool
	ThemeID      string
	ColorMode    string
	Profile      colorprofile.Profile
	HomeDir      string
	In           io.Reader
	Out          io.Writer
}

// PendingCredential holds a RouterOS login entered during setup to be saved
// to Keychain or a private file upon final confirmation (never written to YAML).
type PendingCredential struct {
	Ref  string
	Cred roscope.Credential
}

// SetupResult reports what the interactive setup TUI produced.
type SetupResult struct {
	Saved       bool
	SwitchToCLI bool
	Canceled    bool
	YAML        []byte
	Setup       roscope.Setup
	Credentials []PendingCredential
}

type setupStep int

const (
	setupStepMode setupStep = iota
	setupStepAPI
	setupStepFiles
	setupStepPrefs
	setupStepReview
)

type setupMode int

const (
	setupModeAPI setupMode = iota
	setupModeFiles
	setupModeBoth
	setupModeCLI
)

type apiFormState struct {
	site         string
	router       string
	address      string
	credRef      string
	credCustom   bool
	username     string
	password     string
	certPath     string
	certB64      string
	certSummary  string
	certErr      string
	serverName   string
	recent       string
	fallbackREST bool
}

type fileFormState struct {
	logDir     string
	site       string
	filename   string
	format     roscope.InputFormat
	router     string
	hostname   string
	hostCustom bool
	sourceIP   string
}

// SetupModel is the Bubble Tea v2 model for interactive first-run / `roscope setup`.
type SetupModel struct {
	configPath string
	homeDir    string
	colorMode  string
	profile    colorprofile.Profile
	theme      Theme
	width      int
	height     int

	step         setupStep
	mode         setupMode
	modeCursor   int
	focus        int
	errText      string
	reviewLines  []string
	reviewScroll int
	builtYAML    []byte

	apiForm      apiFormState
	apiInputs    []roscope.InputSpec
	pendingCreds []PendingCredential
	fileForm     fileFormState
	fileInputs   []roscope.InputSpec
	files        []roscope.FileSpec
	routers      []roscope.RouterSpec
	logDir       string

	flagIntegrity bool
	groupRepeats  bool
	tuiDefault    bool
	themeIdx      int
	themes        []theme.Scheme

	result SetupResult
}

// NewSetupModel constructs an interactive SetupModel for RunSetup or direct unit tests.
func NewSetupModel(opts SetupOptions) *SetupModel {
	schemes := theme.List()
	themeIdx := 0
	if opts.ThemeID != "" {
		for i, sc := range schemes {
			if sc.ID == opts.ThemeID {
				themeIdx = i
				break
			}
		}
	}
	prof := opts.Profile
	if prof == 0 {
		if opts.ColorMode == "never" {
			prof = colorprofile.NoTTY
		} else {
			prof = colorprofile.TrueColor
		}
	}
	noColor := opts.ColorMode == "never" || prof < colorprofile.ANSI

	m := &SetupModel{
		configPath:    opts.ConfigPath,
		homeDir:       opts.HomeDir,
		colorMode:     opts.ColorMode,
		profile:       prof,
		theme:         BuildTheme(theme.Resolve(schemes[themeIdx].ID, true), noColor, prof),
		width:         84,
		height:        26,
		step:          setupStepMode,
		mode:          setupModeAPI,
		flagIntegrity: true,
		groupRepeats:  true,
		tuiDefault:    false,
		themeIdx:      themeIdx,
		themes:        schemes,
	}
	m.resetAPIForm()
	m.resetFileForm()
	if opts.PreselectAPI {
		m.mode = setupModeAPI
		m.step = setupStepAPI
		m.focus = 2 // jump straight to API-SSL address
	}
	return m
}

func (m *SetupModel) defaultCredRef(router string) string {
	cfgDir := ""
	if strings.TrimSpace(m.configPath) != "" {
		cfgDir = filepath.Dir(m.configPath)
	}
	return roscope.DefaultCredentialsRef(router, cfgDir)
}

func (m *SetupModel) resetAPIForm() {
	idx := len(m.apiInputs) + 1
	rtr := fmt.Sprintf("router%d", idx)
	site := "home"
	if m.apiForm.site != "" {
		site = m.apiForm.site
	}
	m.apiForm = apiFormState{
		site:         site,
		router:       rtr,
		address:      "",
		credRef:      m.defaultCredRef(rtr),
		credCustom:   false,
		certPath:     "",
		certB64:      "",
		certSummary:  "",
		certErr:      "",
		serverName:   "",
		recent:       "200",
		fallbackREST: false,
	}
}

func (m *SetupModel) resetFileForm() {
	idx := len(m.fileInputs) + len(m.files) + 1
	rtr := fmt.Sprintf("router%d", idx)
	dir := "/var/log/router"
	if m.logDir != "" {
		dir = m.logDir
	}
	site := "home"
	if m.fileForm.site != "" {
		site = m.fileForm.site
	}
	m.fileForm = fileFormState{
		logDir:     dir,
		site:       site,
		filename:   fmt.Sprintf("router%d.log", idx),
		format:     roscope.FormatAuto,
		router:     rtr,
		hostname:   rtr + ".local",
		hostCustom: false,
		sourceIP:   fmt.Sprintf("192.168.88.%d", idx),
	}
}

// Result returns the completed SetupResult after the program exits.
func (m *SetupModel) Result() SetupResult { return m.result }

// StepName exposes the active setup step name for tests.
func (m *SetupModel) StepName() string {
	switch m.step {
	case setupStepMode:
		return "mode"
	case setupStepAPI:
		return "api"
	case setupStepFiles:
		return "files"
	case setupStepPrefs:
		return "prefs"
	case setupStepReview:
		return "review"
	default:
		return "unknown"
	}
}

// RunSetup launches the interactive Bubble Tea v2 setup wizard.
func RunSetup(ctx context.Context, opts SetupOptions) (SetupResult, error) {
	m := NewSetupModel(opts)
	var teaOpts []tea.ProgramOption
	if ctx != nil {
		teaOpts = append(teaOpts, tea.WithContext(ctx))
	}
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
	finalModel, err := p.Run()
	if err != nil {
		return SetupResult{Canceled: true}, err
	}
	if sm, ok := finalModel.(*SetupModel); ok {
		return sm.result, nil
	}
	return m.result, nil
}

func (m *SetupModel) Init() tea.Cmd { return nil }

func (m *SetupModel) applyPreviewTheme() {
	noColor := m.colorMode == "never" || m.profile < colorprofile.ANSI
	sc := m.themes[m.themeIdx]
	m.theme = BuildTheme(theme.Resolve(sc.ID, true), noColor, m.profile)
}

func (m *SetupModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Width > 0 {
			m.width = msg.Width
		}
		if msg.Height > 0 {
			m.height = msg.Height
		}
		return m, nil

	case tea.PasteMsg:
		clean := roscope.SanitizeDisplay(msg.Content)
		m.insertText(clean)
		return m, nil

	case tea.KeyPressMsg:
		ks := msg.String()
		if ks == "ctrl+c" {
			m.result = SetupResult{Canceled: true}
			return m, tea.Quit
		}
		switch m.step {
		case setupStepMode:
			return m.updateMode(msg)
		case setupStepAPI:
			return m.updateAPI(msg)
		case setupStepFiles:
			return m.updateFiles(msg)
		case setupStepPrefs:
			return m.updatePrefs(msg)
		case setupStepReview:
			return m.updateReview(msg)
		}
	}
	return m, nil
}

func (m *SetupModel) updateMode(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	const count = 4
	switch msg.String() {
	case "q", "esc":
		m.result = SetupResult{Canceled: true}
		return m, tea.Quit
	case "up", "k":
		m.modeCursor = (m.modeCursor + count - 1) % count
	case "down", "j", "tab":
		m.modeCursor = (m.modeCursor + 1) % count
	case "1":
		m.modeCursor = 0
	case "2":
		m.modeCursor = 1
	case "3":
		m.modeCursor = 2
	case "4", "c":
		m.result = SetupResult{SwitchToCLI: true}
		return m, tea.Quit
	case "enter", "space", " ":
		m.mode = setupMode(m.modeCursor)
		m.errText = ""
		switch m.mode {
		case setupModeCLI:
			m.result = SetupResult{SwitchToCLI: true}
			return m, tea.Quit
		case setupModeAPI, setupModeBoth:
			m.step = setupStepAPI
			m.focus = 2 // API-SSL address
		case setupModeFiles:
			m.step = setupStepFiles
			m.focus = 0
		}
	}
	return m, nil
}

// API form focus indices:
// 0: Site ID, 1: Router ID, 2: Address, 3: Credentials Ref,
// 4: RouterOS User, 5: RouterOS Pass,
// 6: TLS Cert Path, 7: TLS Server Name, 8: Recent Entries, 9: REST Fallback,
// 10: [Add & Continue ->], 11: [Add & Add Another], 12: [<- Back]
const apiFieldCount = 13

func (m *SetupModel) updateAPI(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	ks := msg.String()
	switch ks {
	case "esc":
		m.errText = ""
		m.step = setupStepMode
		return m, nil
	case "tab", "down":
		if m.focus == 6 {
			m.validateAPICert()
		}
		m.focus = (m.focus + 1) % apiFieldCount
		return m, nil
	case "shift+tab", "up":
		if m.focus == 6 {
			m.validateAPICert()
		}
		m.focus = (m.focus + apiFieldCount - 1) % apiFieldCount
		return m, nil
	case "ctrl+d":
		if len(m.apiInputs) > 0 {
			removed := m.apiInputs[len(m.apiInputs)-1]
			m.apiInputs = m.apiInputs[:len(m.apiInputs)-1]
			filtered := m.pendingCreds[:0]
			for _, pc := range m.pendingCreds {
				if pc.Ref != removed.CredentialsRef {
					filtered = append(filtered, pc)
				}
			}
			m.pendingCreds = filtered
			m.errText = ""
		}
		return m, nil
	case "left", "right", "space", " ":
		if m.focus == 9 {
			m.apiForm.fallbackREST = !m.apiForm.fallbackREST
			return m, nil
		}
		if ks == "space" || ks == " " {
			if m.focus == 10 {
				return m.submitAPI(true)
			}
			if m.focus == 11 {
				return m.submitAPI(false)
			}
			if m.focus == 12 {
				m.errText = ""
				m.step = setupStepMode
				return m, nil
			}
			// Allow spaces inside passwords and cert paths!
			if m.focus == 5 || m.focus == 6 {
				m.insertText(" ")
			}
		}
		return m, nil
	case "enter":
		switch m.focus {
		case 6:
			m.validateAPICert()
			if m.apiForm.certErr == "" {
				m.focus++
			}
			return m, nil
		case 10:
			return m.submitAPI(true)
		case 11:
			return m.submitAPI(false)
		case 12:
			m.errText = ""
			m.step = setupStepMode
			return m, nil
		default:
			m.focus = (m.focus + 1) % apiFieldCount
			return m, nil
		}
	case "backspace":
		m.backspaceField()
		return m, nil
	default:
		if txt := msg.Key().Text; txt != "" {
			if m.focus == 5 {
				// Preserve exact password characters (no display sanitization stripping valid chars).
				m.apiForm.password += txt
			} else {
				m.insertText(roscope.SanitizeDisplay(txt))
			}
		}
	}
	return m, nil
}

func (m *SetupModel) validateAPICert() bool {
	rawPath := strings.TrimSpace(m.apiForm.certPath)
	if rawPath == "" {
		m.apiForm.certB64 = ""
		m.apiForm.certSummary = ""
		m.apiForm.certErr = ""
		return true
	}
	normPath := roscope.NormalizeUserPath(rawPath, m.homeDir)
	data, err := os.ReadFile(normPath)
	if err != nil {
		m.apiForm.certB64 = ""
		m.apiForm.certSummary = ""
		m.apiForm.certErr = fmt.Sprintf("Cannot read %s: %v", normPath, err)
		return false
	}
	b64, certs, err := roscope.ImportCertBytes(data)
	if err != nil {
		m.apiForm.certB64 = ""
		m.apiForm.certSummary = ""
		m.apiForm.certErr = err.Error()
		return false
	}
	fp := sha256.Sum256(certs[0].Raw)
	m.apiForm.certPath = normPath
	m.apiForm.certB64 = b64
	m.apiForm.certErr = ""
	m.apiForm.certSummary = fmt.Sprintf("Imported %d cert(s): %s (sha256: %s)", len(certs), certs[0].Subject.String(), hex.EncodeToString(fp[:8]))
	return true
}

func (m *SetupModel) submitAPI(advance bool) (tea.Model, tea.Cmd) {
	m.errText = ""
	// If user already added >=1 endpoint and left address blank while pressing Continue, just advance!
	if advance && len(m.apiInputs) > 0 && strings.TrimSpace(m.apiForm.address) == "" {
		return m.advanceAfterAPI()
	}

	site := strings.ToLower(strings.TrimSpace(m.apiForm.site))
	rtr := strings.ToLower(strings.TrimSpace(m.apiForm.router))
	addr := normalizeAPIAddress(m.apiForm.address)
	cred := strings.TrimSpace(m.apiForm.credRef)
	if site == "" || site == "all" {
		m.errText = "Site ID is required (lowercase, e.g. home or branch)"
		m.focus = 0
		return m, nil
	}
	if rtr == "" || rtr == "all" {
		m.errText = "Router ID is required (lowercase, e.g. edge-a or router1)"
		m.focus = 1
		return m, nil
	}
	if addr == "" {
		m.errText = "API-SSL Address is required (e.g. edge-a.example.net:8729 or 192.168.88.1:8729)"
		m.focus = 2
		return m, nil
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		m.errText = fmt.Sprintf("Invalid address %q: use host:port (e.g. %s:8729)", addr, strings.TrimSpace(m.apiForm.address))
		m.focus = 2
		return m, nil
	}
	if err := roscope.ValidateCredentialRef(cred); err != nil {
		m.errText = err.Error()
		m.focus = 3
		return m, nil
	}
	user := strings.TrimSpace(m.apiForm.username)
	pass := m.apiForm.password
	if (strings.HasPrefix(cred, "keychain:") || strings.HasPrefix(cred, "file:")) && user == "" && pass != "" {
		m.errText = "Enter a RouterOS username alongside the password (or leave both blank if already stored)"
		m.focus = 4
		return m, nil
	}
	if !m.validateAPICert() {
		m.errText = m.apiForm.certErr
		m.focus = 6
		return m, nil
	}
	recent := 200
	if s := strings.TrimSpace(m.apiForm.recent); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			m.errText = "Recent entries must be a positive integer (e.g. 200)"
			m.focus = 8
			return m, nil
		}
		recent = n
	}

	name := rtr + "-api"
	for _, existing := range m.apiInputs {
		if existing.Name == name {
			m.errText = fmt.Sprintf("Endpoint for router %q already added; pick a distinct Router ID", rtr)
			m.focus = 1
			return m, nil
		}
	}

	m.apiInputs = append(m.apiInputs, roscope.InputSpec{
		Name:           name,
		Type:           roscope.InputRouterOSAPI,
		Router:         rtr,
		Site:           roscope.Site(site),
		Stream:         "general",
		Address:        addr,
		TLSCertB64:     m.apiForm.certB64,
		ServerName:     strings.TrimSpace(m.apiForm.serverName),
		CredentialsRef: cred,
		RecentEntries:  recent,
		FallbackREST:   m.apiForm.fallbackREST,
	})
	if (strings.HasPrefix(cred, "keychain:") || strings.HasPrefix(cred, "file:")) && user != "" {
		updated := false
		for i := range m.pendingCreds {
			if m.pendingCreds[i].Ref == cred {
				m.pendingCreds[i].Cred = roscope.Credential{Username: user, Password: pass}
				updated = true
				break
			}
		}
		if !updated {
			m.pendingCreds = append(m.pendingCreds, PendingCredential{
				Ref:  cred,
				Cred: roscope.Credential{Username: user, Password: pass},
			})
		}
	}
	m.resetAPIForm()
	if advance {
		return m.advanceAfterAPI()
	}
	m.focus = 1 // focus Router ID for next router
	return m, nil
}

func (m *SetupModel) advanceAfterAPI() (tea.Model, tea.Cmd) {
	if m.mode == setupModeBoth {
		m.step = setupStepFiles
		m.focus = 0
		return m, nil
	}
	m.step = setupStepPrefs
	m.focus = 0
	return m, nil
}

// File form focus indices:
// 0: Log Dir, 1: Site ID, 2: Filename, 3: Format, 4: Router ID, 5: Reported Host, 6: Sender IP,
// 7: [Add & Continue ->], 8: [Add & Add Another], 9: [<- Back]
const fileFieldCount = 10

func (m *SetupModel) updateFiles(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	ks := msg.String()
	goBack := func() {
		m.errText = ""
		if m.mode == setupModeBoth {
			m.step = setupStepAPI
			m.focus = 10
		} else {
			m.step = setupStepMode
		}
	}
	switch ks {
	case "esc":
		goBack()
		return m, nil
	case "tab", "down":
		m.focus = (m.focus + 1) % fileFieldCount
		return m, nil
	case "shift+tab", "up":
		m.focus = (m.focus + fileFieldCount - 1) % fileFieldCount
		return m, nil
	case "ctrl+d":
		if len(m.fileInputs) > 0 {
			m.fileInputs = m.fileInputs[:len(m.fileInputs)-1]
			m.errText = ""
		}
		return m, nil
	case "left", "right", "space", " ":
		if m.focus == 3 {
			formats := []roscope.InputFormat{roscope.FormatAuto, roscope.FormatSyslog, roscope.FormatRaw}
			idx := 0
			for i, f := range formats {
				if f == m.fileForm.format {
					idx = i
					break
				}
			}
			dir := 1
			if ks == "left" {
				dir = -1
			}
			m.fileForm.format = formats[(idx+dir+len(formats))%len(formats)]
			return m, nil
		}
		if ks == "space" || ks == " " {
			switch m.focus {
			case 7:
				return m.submitFile(true)
			case 8:
				return m.submitFile(false)
			case 9:
				goBack()
				return m, nil
			case 0, 2:
				m.insertText(" ")
			}
		}
		return m, nil
	case "enter":
		switch m.focus {
		case 7:
			return m.submitFile(true)
		case 8:
			return m.submitFile(false)
		case 9:
			goBack()
			return m, nil
		default:
			m.focus = (m.focus + 1) % fileFieldCount
			return m, nil
		}
	case "backspace":
		m.backspaceField()
		return m, nil
	default:
		if txt := msg.Key().Text; txt != "" {
			m.insertText(roscope.SanitizeDisplay(txt))
		}
	}
	return m, nil
}

func (m *SetupModel) submitFile(advance bool) (tea.Model, tea.Cmd) {
	m.errText = ""
	if advance && len(m.fileInputs) > 0 && strings.TrimSpace(m.fileForm.filename) == "" {
		m.step = setupStepPrefs
		m.focus = 0
		return m, nil
	}
	dir := roscope.NormalizeUserPath(m.fileForm.logDir, m.homeDir)
	site := strings.ToLower(strings.TrimSpace(m.fileForm.site))
	fname := strings.TrimSpace(m.fileForm.filename)
	rtr := strings.ToLower(strings.TrimSpace(m.fileForm.router))
	host := strings.TrimSpace(m.fileForm.hostname)
	ip := strings.TrimSpace(m.fileForm.sourceIP)

	if dir == "" {
		m.errText = "Log directory is required (e.g. /var/log/router)"
		m.focus = 0
		return m, nil
	}
	if site == "" || site == "all" {
		m.errText = "Site ID is required (lowercase, e.g. home)"
		m.focus = 1
		return m, nil
	}
	if fname == "" {
		m.errText = "Log filename is required (e.g. router.log)"
		m.focus = 2
		return m, nil
	}
	if rtr == "" || rtr == "all" {
		m.errText = "Router ID is required (lowercase, e.g. router1)"
		m.focus = 4
		return m, nil
	}
	if m.fileForm.format != roscope.FormatRaw {
		if host == "" {
			m.errText = "Reported hostname is required for syslog files (matches host=)"
			m.focus = 5
			return m, nil
		}
		if _, err := netip.ParseAddr(ip); err != nil {
			m.errText = fmt.Sprintf("Sender IP %q must be a valid IPv4/IPv6 address", ip)
			m.focus = 6
			return m, nil
		}
		// Add router metadata if not already present.
		exists := false
		for _, existing := range m.routers {
			if existing.Name == rtr {
				exists = true
				break
			}
		}
		if !exists {
			m.routers = append(m.routers, roscope.RouterSpec{
				Name:     rtr,
				Hostname: host,
				Site:     roscope.Site(site),
				SourceIP: ip,
			})
		}
	}

	m.logDir = dir
	inName := rtr + "-file"
	if m.mode == setupModeBoth {
		inName = rtr + "-log"
	}
	for _, existing := range m.fileInputs {
		if existing.Name == inName {
			inName = fmt.Sprintf("%s-%d", inName, len(m.fileInputs)+1)
		}
	}
	allowDup := false
	for _, api := range m.apiInputs {
		if api.Router == rtr {
			allowDup = true
			break
		}
	}
	m.fileInputs = append(m.fileInputs, roscope.InputSpec{
		Name:                 inName,
		Type:                 roscope.InputFile,
		Router:               rtr,
		Site:                 roscope.Site(site),
		Stream:               "general",
		Path:                 fname,
		Format:               m.fileForm.format,
		AllowDuplicateStream: allowDup,
	})
	m.resetFileForm()
	if advance {
		m.step = setupStepPrefs
		m.focus = 0
		return m, nil
	}
	m.focus = 2
	return m, nil
}

// Prefs focus indices:
// 0: Flag integrity, 1: Group repeats, 2: Launch TUI by default, 3: Color Theme,
// 4: [Review & Save ->], 5: [<- Back]
const prefsFieldCount = 6

func (m *SetupModel) updatePrefs(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	ks := msg.String()
	goBack := func() {
		m.errText = ""
		if m.mode == setupModeFiles || m.mode == setupModeBoth {
			m.step = setupStepFiles
			m.focus = 7
		} else {
			m.step = setupStepAPI
			m.focus = 10
		}
	}
	switch ks {
	case "esc":
		goBack()
		return m, nil
	case "tab", "down", "j":
		m.focus = (m.focus + 1) % prefsFieldCount
	case "shift+tab", "up", "k":
		m.focus = (m.focus + prefsFieldCount - 1) % prefsFieldCount
	case "left", "right", "space", " ":
		dir := 1
		if ks == "left" {
			dir = -1
		}
		switch m.focus {
		case 0:
			m.flagIntegrity = !m.flagIntegrity
		case 1:
			m.groupRepeats = !m.groupRepeats
		case 2:
			m.tuiDefault = !m.tuiDefault
		case 3:
			m.themeIdx = (m.themeIdx + dir + len(m.themes)) % len(m.themes)
			m.applyPreviewTheme()
		case 4:
			if ks == "space" || ks == " " {
				return m.enterReview()
			}
		case 5:
			if ks == "space" || ks == " " {
				goBack()
			}
		}
	case "enter":
		switch m.focus {
		case 0:
			m.flagIntegrity = !m.flagIntegrity
		case 1:
			m.groupRepeats = !m.groupRepeats
		case 2:
			m.tuiDefault = !m.tuiDefault
		case 3:
			m.focus = 4
		case 4:
			return m.enterReview()
		case 5:
			goBack()
		}
	}
	return m, nil
}

func (m *SetupModel) buildSetup() roscope.Setup {
	inputs := make([]roscope.InputSpec, 0, len(m.apiInputs)+len(m.fileInputs))
	inputs = append(inputs, m.apiInputs...)
	inputs = append(inputs, m.fileInputs...)
	return roscope.Setup{
		Theme:         m.themes[m.themeIdx].ID,
		TUIDefault:    m.tuiDefault,
		LogDir:        m.logDir,
		Files:         m.files,
		Inputs:        inputs,
		Routers:       m.routers,
		FlagIntegrity: m.flagIntegrity,
		GroupRepeats:  m.groupRepeats,
	}
}

func (m *SetupModel) enterReview() (tea.Model, tea.Cmd) {
	s := m.buildSetup()
	data, err := s.YAML()
	if err != nil {
		m.errText = err.Error()
		return m, nil
	}
	m.errText = ""
	m.builtYAML = data
	var lines []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if strings.Contains(line, "tls_cert_b64:") && len(line) > 64 {
			prefix, val, _ := strings.Cut(line, "tls_cert_b64:")
			lines = append(lines, fmt.Sprintf("%stls_cert_b64: %s… (%d chars)", prefix, strings.TrimSpace(val)[:28], len(strings.TrimSpace(val))))
		} else {
			lines = append(lines, line)
		}
	}
	m.reviewLines = lines
	m.reviewScroll = 0
	m.step = setupStepReview
	return m, nil
}

func (m *SetupModel) updateReview(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "b":
		m.step = setupStepPrefs
		m.focus = 4
	case "q":
		m.result = SetupResult{Canceled: true}
		return m, tea.Quit
	case "up", "k":
		if m.reviewScroll > 0 {
			m.reviewScroll--
		}
	case "down", "j":
		if m.reviewScroll < max(0, len(m.reviewLines)-1) {
			m.reviewScroll++
		}
	case "pgup":
		m.reviewScroll = max(0, m.reviewScroll-max(1, m.height-10))
	case "pgdown":
		m.reviewScroll = min(max(0, len(m.reviewLines)-1), m.reviewScroll+max(1, m.height-10))
	case "enter", "s", "y":
		m.result = SetupResult{
			Saved:       true,
			YAML:        append([]byte(nil), m.builtYAML...),
			Setup:       m.buildSetup(),
			Credentials: append([]PendingCredential(nil), m.pendingCreds...),
		}
		return m, tea.Quit
	}
	return m, nil
}

func (m *SetupModel) insertText(txt string) {
	switch m.step {
	case setupStepAPI:
		switch m.focus {
		case 0:
			m.apiForm.site += txt
		case 1:
			m.apiForm.router += txt
			if !m.apiForm.credCustom {
				m.apiForm.credRef = m.defaultCredRef(m.apiForm.router)
			}
		case 2:
			m.apiForm.address += txt
		case 3:
			m.apiForm.credCustom = true
			m.apiForm.credRef += txt
		case 4:
			m.apiForm.username += txt
		case 5:
			m.apiForm.password += txt
		case 6:
			m.apiForm.certPath += txt
			m.apiForm.certErr = ""
			m.apiForm.certSummary = ""
		case 7:
			m.apiForm.serverName += txt
		case 8:
			m.apiForm.recent += txt
		}
	case setupStepFiles:
		switch m.focus {
		case 0:
			m.fileForm.logDir += txt
		case 1:
			m.fileForm.site += txt
		case 2:
			m.fileForm.filename += txt
		case 4:
			m.fileForm.router += txt
			if !m.fileForm.hostCustom {
				m.fileForm.hostname = strings.ToLower(strings.TrimSpace(m.fileForm.router)) + ".local"
			}
		case 5:
			m.fileForm.hostCustom = true
			m.fileForm.hostname += txt
		case 6:
			m.fileForm.sourceIP += txt
		}
	}
}

func (m *SetupModel) backspaceField() {
	del := func(s *string) {
		r := []rune(*s)
		if len(r) > 0 {
			*s = string(r[:len(r)-1])
		}
	}
	switch m.step {
	case setupStepAPI:
		switch m.focus {
		case 0:
			del(&m.apiForm.site)
		case 1:
			del(&m.apiForm.router)
			if !m.apiForm.credCustom {
				m.apiForm.credRef = m.defaultCredRef(m.apiForm.router)
			}
		case 2:
			del(&m.apiForm.address)
		case 3:
			m.apiForm.credCustom = true
			del(&m.apiForm.credRef)
		case 4:
			del(&m.apiForm.username)
		case 5:
			del(&m.apiForm.password)
		case 6:
			del(&m.apiForm.certPath)
			m.apiForm.certErr = ""
			m.apiForm.certSummary = ""
		case 7:
			del(&m.apiForm.serverName)
		case 8:
			del(&m.apiForm.recent)
		}
	case setupStepFiles:
		switch m.focus {
		case 0:
			del(&m.fileForm.logDir)
		case 1:
			del(&m.fileForm.site)
		case 2:
			del(&m.fileForm.filename)
		case 4:
			del(&m.fileForm.router)
			if !m.fileForm.hostCustom {
				m.fileForm.hostname = strings.ToLower(strings.TrimSpace(m.fileForm.router)) + ".local"
			}
		case 5:
			m.fileForm.hostCustom = true
			del(&m.fileForm.hostname)
		case 6:
			del(&m.fileForm.sourceIP)
		}
	}
}

func normalizeAPIAddress(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Strip accidental scheme prefixes like https:// or api-ssl://
	for _, pfx := range []string{"https://", "http://", "api-ssl://", "tls://"} {
		if strings.HasPrefix(strings.ToLower(s), pfx) {
			s = s[len(pfx):]
			break
		}
	}
	s = strings.TrimRight(s, "/")
	if _, _, err := net.SplitHostPort(s); err == nil {
		return s
	}
	// Bare IPv6 address without brackets -> bracket and append :8729
	if ip, err := netip.ParseAddr(s); err == nil && ip.Is6() {
		return "[" + s + "]:8729"
	}
	// Bare hostname or IPv4 without port -> default to RouterOS API-SSL port 8729
	if !strings.Contains(s, ":") {
		return s + ":8729"
	}
	return s
}

func (m *SetupModel) View() tea.View {
	v := tea.NewView(m.Render())
	v.AltScreen = true
	return v
}

// Render returns the exact width×height cell-fitted setup frame (used by View and tests).
func (m *SetupModel) Render() string {
	w := max(40, m.width)
	h := max(12, m.height)

	stepTitle := map[setupStep]string{
		setupStepMode:   "Step 1/4 · Choose Log Sources",
		setupStepAPI:    "Step 2/4 · Direct RouterOS API-SSL Endpoints",
		setupStepFiles:  "Step 2/4 · Local RouterOS Log Files",
		setupStepPrefs:  "Step 3/4 · Rules & Appearance",
		setupStepReview: "Step 4/4 · Review & Save",
	}[m.step]

	lines := []string{
		m.theme.DialogHead.Render("ROScope Setup  ·  " + stepTitle),
		m.theme.Muted.Render("Target: " + roscope.SanitizeDisplay(m.configPath)),
		m.theme.Rule.Render(strings.Repeat("─", w)),
	}

	var footer string
	switch m.step {
	case setupStepMode:
		footer = " ↑/↓ select   Enter continue   c CLI prompts   q cancel"
	case setupStepAPI, setupStepFiles:
		footer = " Tab/↑/↓ move   Enter next/select   Space toggle   Ctrl+D undo last   Esc back   Ctrl+C cancel"
	case setupStepPrefs:
		footer = " ↑/↓ move   Space/←/→ toggle or preview theme   Enter continue   Esc back"
	case setupStepReview:
		footer = " Enter/s save config   ↑/↓ scroll   Esc/b edit   q cancel"
	}

	bodyH := max(1, h-len(lines)-2)
	var body []string
	switch m.step {
	case setupStepMode:
		body = m.renderModeStep(w, bodyH)
	case setupStepAPI:
		body = m.renderAPIStep(w, bodyH)
	case setupStepFiles:
		body = m.renderFilesStep(w, bodyH)
	case setupStepPrefs:
		body = m.renderPrefsStep(w, bodyH)
	case setupStepReview:
		body = m.renderReviewStep(w, bodyH)
	}
	lines = append(lines, body...)
	lines = append(lines,
		m.theme.Rule.Render(strings.Repeat("─", w)),
		m.theme.KeyHint.Render(footer),
	)

	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	for i := range lines {
		lines[i] = fitCells(lines[i], w)
	}
	return strings.Join(lines, "\n")
}

func (m *SetupModel) renderModeStep(w, h int) []string {
	choices := []struct {
		title string
		desc  string
	}{
		{"Direct RouterOS API-SSL endpoints (recommended)", "Stream live logs directly from one or more routers over TLS (:8729). No syslog server needed."},
		{"Local RouterOS log files", "Read syslog-prefixed or raw RouterOS log files from a local directory (e.g. /var/log/router)."},
		{"Both: live RouterOS API + local files", "Combine live RouterOS endpoints and local log archives in one merged view."},
		{"Use plain CLI prompts instead", "Exit the TUI wizard and configure via interactive terminal prompts (--cli)."},
	}
	lines := []string{
		"How should ROScope read RouterOS logs?",
		"",
	}
	for i, ch := range choices {
		prefix := "  "
		if i == m.modeCursor {
			prefix = "› "
			lines = append(lines, m.theme.Selected.Render(fitCells(fmt.Sprintf("%s%d. %s", prefix, i+1, ch.title), min(w, 76))))
		} else {
			lines = append(lines, fmt.Sprintf("%s%d. %s", prefix, i+1, ch.title))
		}
		lines = append(lines, "     "+m.theme.Muted.Render(ch.desc))
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines[:h]
}

func (m *SetupModel) renderField(idx int, label, val, hint string, w int) string {
	focused := idx == m.focus
	prefix := "  "
	cursor := ""
	if focused {
		prefix = "› "
		cursor = "_"
	}
	display := roscope.SanitizeDisplay(val) + cursor
	if display == "" {
		display = m.theme.Muted.Render("(empty)")
	}
	line := fmt.Sprintf("%s%-18s %s", prefix, label+":", display)
	if focused {
		line = m.theme.Selected.Render(fitCells(fmt.Sprintf("%s%-18s %s", prefix, label+":", roscope.SanitizeDisplay(val)+cursor), min(w, 78)))
		if hint != "" && w >= 60 {
			return line + "\n     " + m.theme.Muted.Render(hint)
		}
	}
	return line
}

func (m *SetupModel) renderButton(idx int, label string) string {
	if idx == m.focus {
		return m.theme.Selected.Render(" " + label + " ")
	}
	return m.theme.KeyHint.Render("[" + label + "]")
}

func (m *SetupModel) renderAPIStep(w, h int) []string {
	var lines []string
	if len(m.apiInputs) > 0 {
		names := make([]string, 0, len(m.apiInputs))
		for _, in := range m.apiInputs {
			tls := "system-ca"
			if in.TLSCertB64 != "" {
				tls = "imported-cert"
			}
			names = append(names, fmt.Sprintf("%s (%s, %s)", in.Router, in.Address, tls))
		}
		lines = append(lines, m.theme.OKText.Render("Configured: "+strings.Join(names, " · ")))
	}
	if m.errText != "" {
		lines = append(lines, m.theme.ErrorText.Render("Error: "+roscope.SanitizeDisplay(m.errText)))
	}

	addField := func(s string) {
		lines = append(lines, strings.Split(s, "\n")...)
	}
	addField(m.renderField(0, "Site ID", m.apiForm.site, "Lowercase site name (e.g. home, branch, dc1)", w))
	addField(m.renderField(1, "Router ID", m.apiForm.router, "Lowercase router ID (e.g. edge-a, fw1)", w))
	addField(m.renderField(2, "API-SSL Address", m.apiForm.address, "host:8729 or IP (port :8729 added automatically if omitted)", w))
	addField(m.renderField(3, "Credentials Ref", m.apiForm.credRef, "keychain:<svc>/<acct>, env:<VAR> (user:pass), or file:<path>", w))
	isStorable := strings.HasPrefix(strings.TrimSpace(m.apiForm.credRef), "keychain:") || strings.HasPrefix(strings.TrimSpace(m.apiForm.credRef), "file:")
	userHint := "Saved to " + strings.TrimSpace(m.apiForm.credRef) + " on finish (leave blank if already stored)"
	passHint := "Hidden while typing; stored in Keychain/file on save, NEVER written to YAML"
	if !isStorable {
		userHint = "Not saved for env: refs — set the environment variable in your shell instead"
		passHint = userHint
	}
	maskedPass := strings.Repeat("•", len([]rune(m.apiForm.password)))
	addField(m.renderField(4, "RouterOS User", m.apiForm.username, userHint, w))
	addField(m.renderField(5, "RouterOS Pass", maskedPass, passHint, w))
	addField(m.renderField(6, "TLS Certificate", m.apiForm.certPath, "Optional PEM/DER CA, chain, or router cert (~/... ok; Enter validates)", w))
	if m.apiForm.certSummary != "" {
		lines = append(lines, "     "+m.theme.OKText.Render("✓ "+m.apiForm.certSummary))
	} else if m.apiForm.certErr != "" {
		lines = append(lines, "     "+m.theme.ErrorText.Render("✗ "+roscope.SanitizeDisplay(m.apiForm.certErr)))
	}
	addField(m.renderField(7, "TLS Server Name", m.apiForm.serverName, "Optional SNI/hostname override (leave blank for address host)", w))
	addField(m.renderField(8, "Recent Entries", m.apiForm.recent, "Initial entries fetched from router memory log (default 200)", w))

	fb := "[ ] No (API-SSL only)"
	if m.apiForm.fallbackREST {
		fb = "[x] Yes (fall back to HTTPS /rest/log if API stream fails)"
	}
	lines = append(lines, m.renderField(9, "REST Fallback", fb, "", w))
	lines = append(lines, "")

	contLabel := "Add & Continue →"
	if len(m.apiInputs) > 0 && strings.TrimSpace(m.apiForm.address) == "" {
		contLabel = "Continue →"
	}
	lines = append(lines, "  "+m.renderButton(10, contLabel)+"   "+m.renderButton(11, "+ Add Another")+"   "+m.renderButton(12, "← Back"))

	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines[:h]
}

func (m *SetupModel) renderFilesStep(w, h int) []string {
	var lines []string
	if len(m.fileInputs) > 0 {
		names := make([]string, 0, len(m.fileInputs))
		for _, in := range m.fileInputs {
			names = append(names, fmt.Sprintf("%s (%s, %s)", in.Router, in.Path, in.Format))
		}
		lines = append(lines, m.theme.OKText.Render("Configured files: "+strings.Join(names, " · ")))
	}
	if m.errText != "" {
		lines = append(lines, m.theme.ErrorText.Render("Error: "+roscope.SanitizeDisplay(m.errText)))
	}

	addField := func(s string) {
		lines = append(lines, strings.Split(s, "\n")...)
	}
	addField(m.renderField(0, "Log Directory", m.fileForm.logDir, "Directory holding active/rotated RouterOS logs (~/... ok)", w))
	addField(m.renderField(1, "Site ID", m.fileForm.site, "Lowercase site name (e.g. home, branch)", w))
	addField(m.renderField(2, "Log Filename", m.fileForm.filename, "Active filename inside log directory (e.g. router.log)", w))
	addField(m.renderField(3, "Line Format", fmt.Sprintf("< %s >", m.fileForm.format), "Space/←/→ cycles: auto (syslog or raw), syslog, raw", w))
	addField(m.renderField(4, "Router ID", m.fileForm.router, "Lowercase router ID", w))
	addField(m.renderField(5, "Reported Host", m.fileForm.hostname, "Matches host= in syslog (optional for raw format)", w))
	addField(m.renderField(6, "Sender IP", m.fileForm.sourceIP, "Matches source= in syslog (optional for raw format)", w))
	lines = append(lines, "")

	contLabel := "Add & Continue →"
	if len(m.fileInputs) > 0 && strings.TrimSpace(m.fileForm.filename) == "" {
		contLabel = "Continue →"
	}
	lines = append(lines, "  "+m.renderButton(7, contLabel)+"   "+m.renderButton(8, "+ Add Another")+"   "+m.renderButton(9, "← Back"))

	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines[:h]
}

func (m *SetupModel) renderPrefsStep(w, h int) []string {
	check := func(b bool) string {
		if b {
			return "[x]"
		}
		return "[ ]"
	}
	sc := m.themes[m.themeIdx]
	lines := []string{
		"Choose starter rules and default appearance:",
		"",
	}
	if m.errText != "" {
		lines = append(lines, m.theme.ErrorText.Render("Error: "+roscope.SanitizeDisplay(m.errText)), "")
	}
	items := []struct {
		idx   int
		label string
		desc  string
	}{
		{0, check(m.flagIntegrity) + " Flag integrity issues", "Highlight malformed lines, router identity mismatches, and clock drift > 5s."},
		{1, check(m.groupRepeats) + " Group identical info repeats", "Collapse noisy info repeats per router & minute (press 'a' or --all anytime to expand)."},
		{2, check(m.tuiDefault) + " Launch TUI by default (tui.default)", "Running bare `roscope` in an interactive terminal opens the TUI automatically."},
		{3, fmt.Sprintf("Color Theme: < %s >  (%s)", sc.Name, sc.ID), "←/→ previews all 39 themes live right now (" + sc.Description + ")."},
	}
	for _, it := range items {
		prefix := "  "
		if it.idx == m.focus {
			prefix = "› "
			lines = append(lines, m.theme.Selected.Render(fitCells(prefix+it.label, min(w, 78))))
		} else {
			lines = append(lines, prefix+it.label)
		}
		lines = append(lines, "     "+m.theme.Muted.Render(it.desc))
	}
	lines = append(lines, "", "  "+m.renderButton(4, "Review & Save →")+"   "+m.renderButton(5, "← Back"))

	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines[:h]
}

func (m *SetupModel) renderReviewStep(w, h int) []string {
	lines := []string{
		m.theme.OKText.Render("Generated configuration validated successfully (will be written mode 0600):"),
	}
	if len(m.pendingCreds) > 0 {
		var parts []string
		for _, pc := range m.pendingCreds {
			parts = append(parts, fmt.Sprintf("%s (user: %s)", pc.Ref, pc.Cred.Username))
		}
		lines = append(lines, m.theme.KeyHint.Render("Credentials to store: "+strings.Join(parts, " · ")))
	}
	lines = append(lines, "")
	visH := max(1, h-len(lines))
	end := min(len(m.reviewLines), m.reviewScroll+visH)
	for i := m.reviewScroll; i < end; i++ {
		lines = append(lines, roscope.SanitizeDisplay(m.reviewLines[i]))
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines[:h]
}
