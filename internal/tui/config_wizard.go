//go:build !plan9

package tui

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/naterator/roscope/internal/settings"
	"github.com/naterator/roscope/internal/theme"
	"github.com/naterator/roscope/pkg/roscope"
)

type wizardStep int

const (
	wizStepOverview wizardStep = iota
	wizStepLogDir
	wizStepRouterForm
	wizStepFileForm
	wizStepReview
)

type wizardConnTestMsg struct {
	seq     int
	summary string
	err     error
}

type configReloadedMsg struct {
	snap   settings.Snapshot
	cfg    *roscope.Config
	notice string
	err    error
}

type wizardRouterForm struct {
	editIndex    int // -1 for new input, >= 0 for editing existing inputs[editIndex]
	name         string
	nameCustom   bool
	kind         roscope.InputKind // InputRouterOSAPI or InputRouterOSREST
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
	serverName   string
	recent       string
	fallbackREST bool
}

type wizardFileForm struct {
	editIndex int // -1 for new input, >= 0 for existing inputs[editIndex]
	isLegacy  bool
	legacyIdx int
	name      string
	path      string
	format    roscope.InputFormat
	site      string
	router    string
	optional  bool
}

type configWizardState struct {
	configPath string
	homeDir    string
	origBytes  []byte

	step         wizardStep
	cursor       int
	focus        int
	confirmDel   bool
	confirmLabel string

	logDir       string
	logDirDraft  string
	inputs       []roscope.InputSpec
	files        []roscope.FileSpec
	routers      []roscope.RouterSpec
	pendingCreds map[string]roscope.Credential // credRef -> credential to save on confirm

	routerForm wizardRouterForm
	fileForm   wizardFileForm

	testing     bool
	testSeq     int
	testStatus  string
	testIsError bool

	errText       string
	previewLines  []string
	previewScroll int
	dirty         bool
	returnToHome  bool

	// Injectable hooks for tests / standalone CLI execution.
	saveCred roscope.CredentialSaver
	testConn func(context.Context, roscope.InputSpec, *roscope.Credential, roscope.SessionInputOptions) (string, error)
}

type wizardOverviewItem struct {
	kind      string // "logdir", "input", "legacy-file", "add-router", "add-file", "review"
	index     int
	label     string
	detail    string
	badge     string
	badgeKind string // "api", "rest", "file", "action"
}

func newConfigWizardState(configPath string, cfg *roscope.Config) (*configWizardState, error) {
	if strings.TrimSpace(configPath) == "" {
		return nil, fmt.Errorf("%w: no configuration file path is active", roscope.ErrInvalidOption)
	}
	origBytes, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", configPath, err)
	}
	if cfg == nil {
		cfg, err = roscope.ParseConfig(origBytes)
		if err != nil {
			return nil, err
		}
	}
	homeDir, _ := os.UserHomeDir()
	return &configWizardState{
		configPath:   configPath,
		homeDir:      homeDir,
		origBytes:    origBytes,
		step:         wizStepOverview,
		logDir:       cfg.LogDir(),
		logDirDraft:  cfg.LogDir(),
		inputs:       cfg.Inputs(),
		files:        cfg.Files(),
		routers:      cfg.Routers(),
		pendingCreds: make(map[string]roscope.Credential),
	}, nil
}

func (w *configWizardState) overviewItems() []wizardOverviewItem {
	var items []wizardOverviewItem
	ld := strings.TrimSpace(w.logDir)
	if ld == "" {
		ld = "None (API-only)"
	}
	items = append(items, wizardOverviewItem{
		kind:      "logdir",
		index:     -1,
		label:     "Log directory",
		detail:    ld,
		badge:     "dir",
		badgeKind: "file",
	})
	for i, in := range w.inputs {
		kind := in.Type
		if kind == "" {
			kind = roscope.InputFile
		}
		var detail, badge, bk string
		switch kind {
		case roscope.InputRouterOSAPI:
			badge, bk = "api-ssl", "api"
			detail = fmt.Sprintf("%s · %s", in.Address, in.CredentialsRef)
			if strings.TrimSpace(in.TLSCertB64) != "" {
				detail += " · TLS cert"
			}
			if in.FallbackREST {
				detail += " · REST fallback"
			}
		case roscope.InputRouterOSREST:
			badge, bk = "rest", "rest"
			detail = fmt.Sprintf("%s · %s", in.Address, in.CredentialsRef)
			if strings.TrimSpace(in.TLSCertB64) != "" {
				detail += " · TLS cert"
			}
		default:
			badge, bk = "file", "file"
			fmtLabel := string(in.Format)
			if fmtLabel == "" {
				fmtLabel = "auto"
			}
			detail = fmt.Sprintf("%s (%s)", in.Path, fmtLabel)
			if in.Router != "" {
				detail += " · router:" + in.Router
			}
		}
		items = append(items, wizardOverviewItem{
			kind:      "input",
			index:     i,
			label:     in.Name,
			detail:    detail,
			badge:     badge,
			badgeKind: bk,
		})
	}
	for i, f := range w.files {
		detail := fmt.Sprintf("site:%s · stream:%s", f.Site, f.Stream)
		if f.Optional {
			detail += " · optional"
		}
		items = append(items, wizardOverviewItem{
			kind:      "legacy-file",
			index:     i,
			label:     f.Name,
			detail:    detail,
			badge:     "syslog",
			badgeKind: "file",
		})
	}
	items = append(items,
		wizardOverviewItem{
			kind:      "add-router",
			index:     -1,
			label:     "+ Add RouterOS API-SSL / REST router",
			detail:    "Direct router logs & live telemetry with optional cert import",
			badge:     "new",
			badgeKind: "action",
		},
		wizardOverviewItem{
			kind:      "add-file",
			index:     -1,
			label:     "+ Add log file input",
			detail:    "Tail a local raw RouterOS or syslog-prefixed log file",
			badge:     "new",
			badgeKind: "action",
		},
		wizardOverviewItem{
			kind:      "review",
			index:     -1,
			label:     "Review & save changes",
			detail:    "Preview comment-preserving YAML, save credentials, and reload",
			badge:     "save",
			badgeKind: "action",
		},
	)
	return items
}

func (w *configWizardState) inventoryUpdate() settings.InventoryUpdate {
	return settings.InventoryUpdate{
		LogDir:  strings.TrimSpace(w.logDir),
		Inputs:  w.inputs,
		Files:   w.files,
		Routers: w.routers,
	}
}

func (w *configWizardState) beginLogDirEdit() {
	w.logDirDraft = w.logDir
	w.step = wizStepLogDir
	w.errText = ""
}

func (w *configWizardState) defaultCredRef(router string) string {
	cfgDir := ""
	if strings.TrimSpace(w.configPath) != "" {
		cfgDir = filepath.Dir(w.configPath)
	}
	return roscope.DefaultCredentialsRef(router, cfgDir)
}

// prunePendingCreds removes any queued credential writes whose credentials_ref
// is no longer referenced by an active RouterOS input (or uses env:), preventing
// orphaned entries from accumulating when a user changes storage type or deletes
// an input before saving.
func (w *configWizardState) prunePendingCreds() {
	if len(w.pendingCreds) == 0 {
		return
	}
	active := make(map[string]struct{}, len(w.inputs))
	for _, in := range w.inputs {
		if in.Type == roscope.InputRouterOSAPI || in.Type == roscope.InputRouterOSREST {
			ref := strings.TrimSpace(in.CredentialsRef)
			if ref != "" && !strings.HasPrefix(ref, "env:") {
				active[ref] = struct{}{}
			}
		}
	}
	for ref := range w.pendingCreds {
		if _, ok := active[ref]; !ok {
			delete(w.pendingCreds, ref)
		}
	}
}

func (w *configWizardState) beginNewRouter() {
	site := "home"
	for _, in := range w.inputs {
		if in.Site != "" && in.Site != roscope.SiteUnknown {
			site = string(in.Site)
			break
		}
	}
	w.routerForm = wizardRouterForm{
		editIndex: -1,
		kind:      roscope.InputRouterOSAPI,
		site:      site,
		credRef:   w.defaultCredRef("router"),
		recent:    "1000",
	}
	w.step = wizStepRouterForm
	w.focus = 3 // Router ID
	w.errText = ""
	w.testStatus = ""
	w.testIsError = false
	w.testing = false
}

func (w *configWizardState) beginEditRouter(idx int) {
	in := w.inputs[idx]
	kind := in.Type
	if kind == "" {
		kind = roscope.InputRouterOSAPI
	}
	recent := "1000"
	if in.RecentEntries > 0 {
		recent = strconv.Itoa(in.RecentEntries)
	}
	var pendingUser, pendingPass string
	if c, ok := w.pendingCreds[in.CredentialsRef]; ok {
		pendingUser = c.Username
		pendingPass = c.Password
	}
	w.routerForm = wizardRouterForm{
		editIndex:    idx,
		name:         in.Name,
		nameCustom:   true,
		kind:         kind,
		site:         string(in.Site),
		router:       in.Router,
		address:      in.Address,
		credRef:      in.CredentialsRef,
		credCustom:   true,
		username:     pendingUser,
		password:     pendingPass,
		certB64:      in.TLSCertB64,
		certSummary:  summarizeImportedCert(in.TLSCertB64),
		serverName:   in.ServerName,
		recent:       recent,
		fallbackREST: in.FallbackREST,
	}
	w.step = wizStepRouterForm
	w.focus = 4 // Address
	w.errText = ""
	w.testStatus = ""
	w.testIsError = false
	w.testing = false
}

func (w *configWizardState) beginNewFile() {
	site := "home"
	for _, in := range w.inputs {
		if in.Site != "" && in.Site != roscope.SiteUnknown {
			site = string(in.Site)
			break
		}
	}
	w.fileForm = wizardFileForm{
		editIndex: -1,
		format:    roscope.FormatAuto,
		site:      site,
	}
	w.step = wizStepFileForm
	w.focus = 0
	w.errText = ""
}

func (w *configWizardState) beginEditFile(idx int) {
	in := w.inputs[idx]
	fmtKind := in.Format
	if fmtKind == "" {
		fmtKind = roscope.FormatAuto
	}
	w.fileForm = wizardFileForm{
		editIndex: idx,
		name:      in.Name,
		path:      in.Path,
		format:    fmtKind,
		site:      string(in.Site),
		router:    in.Router,
		optional:  in.Optional,
	}
	w.step = wizStepFileForm
	w.focus = 1
	w.errText = ""
}

func (w *configWizardState) beginEditLegacyFile(idx int) {
	f := w.files[idx]
	w.fileForm = wizardFileForm{
		editIndex: -1,
		isLegacy:  true,
		legacyIdx: idx,
		name:      strings.TrimSuffix(f.Name, filepath.Ext(f.Name)),
		path:      f.Name,
		format:    roscope.FormatSyslog,
		site:      string(f.Site),
		optional:  f.Optional,
	}
	w.step = wizStepFileForm
	w.focus = 1
	w.errText = ""
}

func (w *configWizardState) buildRouterSpecFromForm() (roscope.InputSpec, error) {
	f := &w.routerForm
	site := strings.ToLower(strings.TrimSpace(f.site))
	if site == "" {
		site = "home"
	}
	router := strings.ToLower(strings.TrimSpace(f.router))
	if router == "" {
		return roscope.InputSpec{}, fmt.Errorf("router ID is required (e.g. edge-a)")
	}
	name := strings.ToLower(strings.TrimSpace(f.name))
	if name == "" {
		suffix := "-api"
		if f.kind == roscope.InputRouterOSREST {
			suffix = "-rest"
		}
		name = router + suffix
	}
	addr := strings.TrimSpace(f.address)
	if addr == "" {
		return roscope.InputSpec{}, fmt.Errorf("endpoint address is required (e.g. %s.example.net:8729)", router)
	}
	if f.kind == roscope.InputRouterOSAPI {
		if _, _, err := net.SplitHostPort(addr); err != nil && !strings.Contains(addr, ":") {
			addr += ":8729"
		}
	} else if f.kind == roscope.InputRouterOSREST {
		if !strings.HasPrefix(addr, "https://") && !strings.HasPrefix(addr, "http://") {
			addr = "https://" + addr
		}
	}
	credRef := strings.TrimSpace(f.credRef)
	if credRef == "" {
		credRef = w.defaultCredRef(router)
	}
	if err := roscope.ValidateCredentialRef(credRef); err != nil {
		return roscope.InputSpec{}, err
	}
	recent := 1000
	if s := strings.TrimSpace(f.recent); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			return roscope.InputSpec{}, fmt.Errorf("recent entries must be a non-negative integer")
		}
		recent = n
	}
	if p := strings.TrimSpace(f.certPath); p != "" {
		if err := w.importCertFromFormPath(); err != nil {
			return roscope.InputSpec{}, err
		}
	}
	// Check duplicate name against other inputs.
	for i, existing := range w.inputs {
		if i != f.editIndex && existing.Name == name {
			return roscope.InputSpec{}, fmt.Errorf("input name %q is already used", name)
		}
	}
	stream := roscope.Stream("general")
	allowDup := false
	if f.editIndex >= 0 && f.editIndex < len(w.inputs) {
		if w.inputs[f.editIndex].Stream != "" {
			stream = w.inputs[f.editIndex].Stream
		}
		allowDup = w.inputs[f.editIndex].AllowDuplicateStream
	}
	return roscope.InputSpec{
		Name:                 name,
		Type:                 f.kind,
		Router:               router,
		Site:                 roscope.Site(site),
		Stream:               stream,
		Address:              addr,
		TLSCertB64:           f.certB64,
		ServerName:           strings.TrimSpace(f.serverName),
		CredentialsRef:       credRef,
		RecentEntries:        recent,
		FallbackREST:         f.kind == roscope.InputRouterOSAPI && f.fallbackREST,
		AllowDuplicateStream: allowDup,
	}, nil
}

func (w *configWizardState) commitRouterForm() error {
	spec, err := w.buildRouterSpecFromForm()
	if err != nil {
		return err
	}
	var oldRef string
	if w.routerForm.editIndex >= 0 && w.routerForm.editIndex < len(w.inputs) {
		oldRef = strings.TrimSpace(w.inputs[w.routerForm.editIndex].CredentialsRef)
	}
	if u := strings.TrimSpace(w.routerForm.username); u != "" {
		if !strings.HasPrefix(spec.CredentialsRef, "env:") {
			w.pendingCreds[spec.CredentialsRef] = roscope.Credential{
				Username: u,
				Password: w.routerForm.password,
			}
		}
	} else if oldRef != "" && oldRef != spec.CredentialsRef && !strings.HasPrefix(spec.CredentialsRef, "env:") {
		// If the user switched storage (e.g. keychain: -> file:) without retyping
		// already-queued credentials, carry them over to the new reference.
		if prev, ok := w.pendingCreds[oldRef]; ok {
			w.pendingCreds[spec.CredentialsRef] = prev
		}
	}
	if w.routerForm.editIndex >= 0 && w.routerForm.editIndex < len(w.inputs) {
		w.inputs[w.routerForm.editIndex] = spec
	} else {
		w.inputs = append(w.inputs, spec)
	}
	w.prunePendingCreds()
	w.dirty = true
	w.errText = ""
	w.step = wizStepOverview
	return nil
}

func (w *configWizardState) commitFileForm() error {
	f := &w.fileForm
	p := roscope.NormalizeUserPath(f.path, w.homeDir)
	if p == "" {
		return fmt.Errorf("file path is required")
	}
	site := strings.ToLower(strings.TrimSpace(f.site))
	if site == "" {
		site = "home"
	}
	if f.isLegacy && f.legacyIdx >= 0 && f.legacyIdx < len(w.files) {
		w.files[f.legacyIdx].Name = p
		w.files[f.legacyIdx].Site = roscope.Site(site)
		w.files[f.legacyIdx].Optional = f.optional
		w.dirty = true
		w.errText = ""
		w.step = wizStepOverview
		return nil
	}
	name := strings.ToLower(strings.TrimSpace(f.name))
	if name == "" {
		base := filepath.Base(p)
		name = strings.ToLower(strings.TrimSuffix(base, filepath.Ext(base)))
	}
	if name == "" {
		return fmt.Errorf("input name is required")
	}
	for i, existing := range w.inputs {
		if i != f.editIndex && existing.Name == name {
			return fmt.Errorf("input name %q is already used", name)
		}
	}
	stream := roscope.Stream("general")
	if f.editIndex >= 0 && f.editIndex < len(w.inputs) && w.inputs[f.editIndex].Stream != "" {
		stream = w.inputs[f.editIndex].Stream
	}
	spec := roscope.InputSpec{
		Name:     name,
		Type:     roscope.InputFile,
		Router:   strings.ToLower(strings.TrimSpace(f.router)),
		Site:     roscope.Site(site),
		Stream:   stream,
		Path:     p,
		Format:   f.format,
		Optional: f.optional,
	}
	if f.editIndex >= 0 && f.editIndex < len(w.inputs) {
		w.inputs[f.editIndex] = spec
	} else {
		w.inputs = append(w.inputs, spec)
	}
	w.dirty = true
	w.errText = ""
	w.step = wizStepOverview
	return nil
}

func (w *configWizardState) openReview() error {
	w.prunePendingCreds()
	preview, err := settings.PreviewInventoryYAML(w.origBytes, w.inventoryUpdate())
	if err != nil {
		w.errText = err.Error()
		return err
	}
	w.previewLines = strings.Split(strings.TrimRight(string(preview), "\n"), "\n")
	w.previewScroll = 0
	w.errText = ""
	w.step = wizStepReview
	return nil
}

func (w *configWizardState) importCertFromFormPath() error {
	p := roscope.NormalizeUserPath(w.routerForm.certPath, w.homeDir)
	if p == "" {
		return fmt.Errorf("enter a certificate path before importing")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return fmt.Errorf("read certificate %s: %v", p, err)
	}
	b64, certs, err := roscope.ImportCertBytes(data)
	if err != nil {
		return err
	}
	w.routerForm.certB64 = b64
	w.routerForm.certSummary = formatX509Summary(certs[0], len(certs))
	w.routerForm.certPath = ""
	return nil
}

func summarizeImportedCert(b64 string) string {
	if strings.TrimSpace(b64) == "" {
		return ""
	}
	certs, err := roscope.DecodeImportedCerts(b64)
	if err != nil || len(certs) == 0 {
		return "Imported certificate (base64)"
	}
	return formatX509Summary(certs[0], len(certs))
}

func formatX509Summary(cert *x509.Certificate, count int) string {
	fp := sha256.Sum256(cert.Raw)
	subj := strings.TrimSpace(cert.Subject.CommonName)
	if subj == "" {
		subj = strings.TrimSpace(cert.Subject.String())
	}
	return fmt.Sprintf("%d cert(s): %s (sha256:%s)", count, subj, hex.EncodeToString(fp[:6]))
}

func (w *configWizardState) testConnectionCmd(ctx context.Context, spec roscope.InputSpec, explicitCred *roscope.Credential) tea.Cmd {
	w.testing = true
	w.testSeq++
	w.testStatus = fmt.Sprintf("Testing %s (%s)...", spec.Name, spec.Address)
	w.testIsError = false
	seq := w.testSeq
	fn := w.testConn
	if fn == nil {
		fn = roscope.TestRouterOSConnection
	}
	var credCopy *roscope.Credential
	if explicitCred != nil {
		cp := *explicitCred
		credCopy = &cp
	} else if pending, ok := w.pendingCreds[spec.CredentialsRef]; ok {
		cp := pending
		credCopy = &cp
	}
	return func() tea.Msg {
		summary, err := fn(ctx, spec, credCopy, roscope.SessionInputOptions{})
		return wizardConnTestMsg{seq: seq, summary: summary, err: err}
	}
}

func (w *configWizardState) saveAll(ctx context.Context, overrides []settings.Override) (settings.Snapshot, *roscope.Config, error) {
	w.prunePendingCreds()
	saver := w.saveCred
	if saver == nil {
		saver = roscope.SaveCredential
	}
	refs := make([]string, 0, len(w.pendingCreds))
	for ref := range w.pendingCreds {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	for _, ref := range refs {
		if strings.HasPrefix(ref, "env:") {
			continue
		}
		if err := saver(ctx, ref, w.pendingCreds[ref]); err != nil {
			return settings.Snapshot{}, nil, fmt.Errorf("save credentials for %s: %w", ref, err)
		}
	}
	snap, err := settings.ApplyInventory(ctx, w.configPath, w.inventoryUpdate(), overrides)
	if err != nil {
		return settings.Snapshot{}, nil, err
	}
	cfg, err := roscope.LoadConfig(w.configPath)
	if err != nil {
		return settings.Snapshot{}, nil, err
	}
	return snap, cfg, nil
}

// --- Model integration for embedded Configuration Wizard modal ---

func (m *Model) openConfigWizard(initialStep wizardStep) tea.Cmd {
	var cfg *roscope.Config
	if m.session != nil {
		cfg = m.session.Config()
	}
	w, err := newConfigWizardState(m.configPath, cfg)
	if err != nil {
		if m.settings != nil {
			m.settings.errText = err.Error()
		} else {
			m.errText = err.Error()
		}
		return nil
	}
	m.ensureSettingsHome()
	if m.settings != nil {
		m.settings.view = "wizard"
		m.settings.errText = ""
	}
	if initialStep == wizStepLogDir {
		w.beginLogDirEdit()
	}
	m.wizard = w
	return nil
}

func (m *Model) closeConfigWizard() {
	m.wizard = nil
	if m.settings != nil && m.settings.view == "wizard" {
		m.settings.view = "home"
		m.settings.errText = ""
	}
}

func (m *Model) handleWizardConnTestMsg(msg wizardConnTestMsg) {
	w := m.wizard
	if w == nil || msg.seq != w.testSeq {
		return
	}
	w.testing = false
	if msg.err != nil {
		w.testIsError = true
		w.testStatus = "Connection failed: " + msg.err.Error()
		return
	}
	w.testIsError = false
	w.testStatus = msg.summary
}

func (m *Model) handleWizardKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	w := m.wizard
	if w == nil {
		return m, nil
	}
	switch w.step {
	case wizStepOverview:
		return m.handleWizardOverviewKey(msg)
	case wizStepLogDir:
		return m.handleWizardLogDirKey(msg)
	case wizStepRouterForm:
		return m.handleWizardRouterFormKey(msg)
	case wizStepFileForm:
		return m.handleWizardFileFormKey(msg)
	case wizStepReview:
		return m.handleWizardReviewKey(msg)
	}
	return m, nil
}

func (m *Model) handleWizardOverviewKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	w := m.wizard
	ks := msg.String()
	items := w.overviewItems()

	if w.confirmDel {
		switch strings.ToLower(ks) {
		case "y", "enter":
			if w.cursor >= 0 && w.cursor < len(items) {
				it := items[w.cursor]
				switch it.kind {
				case "input":
					w.inputs = append(w.inputs[:it.index], w.inputs[it.index+1:]...)
					w.prunePendingCreds()
					w.dirty = true
				case "legacy-file":
					w.files = append(w.files[:it.index], w.files[it.index+1:]...)
					w.dirty = true
				}
			}
			w.confirmDel = false
			w.confirmLabel = ""
			w.errText = ""
			items = w.overviewItems()
			if w.cursor >= len(items) {
				w.cursor = max(0, len(items)-1)
			}
		default:
			w.confirmDel = false
			w.confirmLabel = ""
		}
		return m, nil
	}

	switch ks {
	case "esc":
		m.closeConfigWizard()
		return m, nil
	case "up", "k":
		if len(items) > 0 {
			w.cursor = (w.cursor - 1 + len(items)) % len(items)
		}
		return m, nil
	case "down", "j":
		if len(items) > 0 {
			w.cursor = (w.cursor + 1) % len(items)
		}
		return m, nil
	case "a":
		w.beginNewRouter()
		return m, nil
	case "f":
		w.beginNewFile()
		return m, nil
	case "l":
		w.beginLogDirEdit()
		return m, nil
	case "s", "ctrl+s":
		_ = w.openReview()
		return m, nil
	case "t":
		if w.cursor >= 0 && w.cursor < len(items) && items[w.cursor].kind == "input" {
			in := w.inputs[items[w.cursor].index]
			if in.Type == roscope.InputRouterOSAPI || in.Type == roscope.InputRouterOSREST {
				return m, w.testConnectionCmd(m.ctx, in, nil)
			}
			w.testIsError = true
			w.testStatus = "Connection test applies to RouterOS API-SSL or REST inputs."
		}
		return m, nil
	case "d", "backspace", "delete":
		if w.cursor >= 0 && w.cursor < len(items) {
			it := items[w.cursor]
			if it.kind == "input" || it.kind == "legacy-file" {
				w.confirmDel = true
				w.confirmLabel = it.label
				w.errText = ""
			}
		}
		return m, nil
	case "enter":
		if w.cursor < 0 || w.cursor >= len(items) {
			return m, nil
		}
		it := items[w.cursor]
		switch it.kind {
		case "logdir":
			w.beginLogDirEdit()
		case "input":
			in := w.inputs[it.index]
			if in.Type == roscope.InputRouterOSAPI || in.Type == roscope.InputRouterOSREST {
				w.beginEditRouter(it.index)
			} else {
				w.beginEditFile(it.index)
			}
		case "legacy-file":
			w.beginEditLegacyFile(it.index)
		case "add-router":
			w.beginNewRouter()
		case "add-file":
			w.beginNewFile()
		case "review":
			_ = w.openReview()
		}
		return m, nil
	}
	return m, nil
}

func (m *Model) handleWizardLogDirKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	w := m.wizard
	switch msg.String() {
	case "esc":
		w.step = wizStepOverview
		w.errText = ""
		return m, nil
	case "ctrl+u":
		w.logDirDraft = ""
		return m, nil
	case "backspace":
		r := []rune(w.logDirDraft)
		if len(r) > 0 {
			w.logDirDraft = string(r[:len(r)-1])
		}
		return m, nil
	case "enter":
		val := strings.TrimSpace(w.logDirDraft)
		if strings.EqualFold(val, "none") {
			val = ""
		} else if val != "" {
			val = roscope.NormalizeUserPath(val, w.homeDir)
		}
		if val != w.logDir {
			w.logDir = val
			w.dirty = true
		}
		w.step = wizStepOverview
		w.errText = ""
		return m, nil
	default:
		if txt := msg.Key().Text; txt != "" {
			w.logDirDraft += roscope.SanitizeDisplay(txt)
		}
		return m, nil
	}
}

const (
	wizRFName = iota
	wizRFKind
	wizRFSite
	wizRFRouter
	wizRFAddress
	wizRFCredRef
	wizRFUser
	wizRFPass
	wizRFCertPath
	wizRFServerName
	wizRFRecent
	wizRFFallback
	wizRFTestBtn
	wizRFSaveBtn
	wizRFCount
)

func (m *Model) handleWizardRouterFormKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	w := m.wizard
	f := &w.routerForm
	ks := msg.String()

	switch ks {
	case "esc":
		w.step = wizStepOverview
		w.errText = ""
		return m, nil
	case "tab", "down":
		w.focus = (w.focus + 1) % wizRFCount
		return m, nil
	case "shift+tab", "up":
		w.focus = (w.focus - 1 + wizRFCount) % wizRFCount
		return m, nil
	case "ctrl+t":
		return m.triggerRouterFormTest()
	case "ctrl+i":
		if err := w.importCertFromFormPath(); err != nil {
			w.errText = err.Error()
		} else {
			w.errText = ""
		}
		return m, nil
	case "ctrl+x":
		f.certB64 = ""
		f.certSummary = ""
		f.certPath = ""
		w.errText = ""
		return m, nil
	case "ctrl+s":
		if err := w.commitRouterForm(); err != nil {
			w.errText = err.Error()
		}
		return m, nil
	case "enter":
		switch w.focus {
		case wizRFCertPath:
			if strings.TrimSpace(f.certPath) != "" {
				if err := w.importCertFromFormPath(); err != nil {
					w.errText = err.Error()
				} else {
					w.errText = ""
				}
				return m, nil
			}
			w.focus = (w.focus + 1) % wizRFCount
		case wizRFTestBtn:
			return m.triggerRouterFormTest()
		case wizRFSaveBtn:
			if err := w.commitRouterForm(); err != nil {
				w.errText = err.Error()
			}
		default:
			w.focus = (w.focus + 1) % wizRFCount
		}
		return m, nil
	case "space", " ":
		if w.focus == wizRFKind {
			if f.kind == roscope.InputRouterOSAPI {
				f.kind = roscope.InputRouterOSREST
			} else {
				f.kind = roscope.InputRouterOSAPI
			}
			if !f.nameCustom && f.router != "" {
				suffix := "-api"
				if f.kind == roscope.InputRouterOSREST {
					suffix = "-rest"
				}
				f.name = f.router + suffix
			}
			return m, nil
		}
		if w.focus == wizRFFallback {
			f.fallbackREST = !f.fallbackREST
			return m, nil
		}
		if w.focus == wizRFTestBtn {
			return m.triggerRouterFormTest()
		}
		if w.focus == wizRFSaveBtn {
			if err := w.commitRouterForm(); err != nil {
				w.errText = err.Error()
			}
			return m, nil
		}
	case "backspace":
		w.routerFormEditField("", true)
		return m, nil
	}

	if txt := msg.Key().Text; txt != "" {
		w.routerFormEditField(roscope.SanitizeDisplay(txt), false)
	}
	return m, nil
}

func (m *Model) triggerRouterFormTest() (tea.Model, tea.Cmd) {
	w := m.wizard
	spec, err := w.buildRouterSpecFromForm()
	if err != nil {
		w.errText = err.Error()
		return m, nil
	}
	w.errText = ""
	var cred *roscope.Credential
	if u := strings.TrimSpace(w.routerForm.username); u != "" {
		cred = &roscope.Credential{Username: u, Password: w.routerForm.password}
	}
	return m, w.testConnectionCmd(m.ctx, spec, cred)
}

func (w *configWizardState) routerFormEditField(txt string, backspace bool) {
	f := &w.routerForm
	edit := func(dst *string) {
		if backspace {
			r := []rune(*dst)
			if len(r) > 0 {
				*dst = string(r[:len(r)-1])
			}
		} else {
			*dst += txt
		}
	}
	switch w.focus {
	case wizRFName:
		edit(&f.name)
		f.nameCustom = f.name != ""
	case wizRFSite:
		edit(&f.site)
	case wizRFRouter:
		edit(&f.router)
		r := strings.ToLower(strings.TrimSpace(f.router))
		if !f.nameCustom && r != "" {
			suffix := "-api"
			if f.kind == roscope.InputRouterOSREST {
				suffix = "-rest"
			}
			f.name = r + suffix
		}
		if !f.credCustom && r != "" {
			f.credRef = w.defaultCredRef(r)
		}
	case wizRFAddress:
		edit(&f.address)
	case wizRFCredRef:
		edit(&f.credRef)
		f.credCustom = f.credRef != ""
	case wizRFUser:
		edit(&f.username)
	case wizRFPass:
		edit(&f.password)
	case wizRFCertPath:
		edit(&f.certPath)
	case wizRFServerName:
		edit(&f.serverName)
	case wizRFRecent:
		edit(&f.recent)
	}
}

const (
	wizFFName = iota
	wizFFPath
	wizFFFormat
	wizFFSite
	wizFFRouter
	wizFFOptional
	wizFFSaveBtn
	wizFFCount
)

func (m *Model) handleWizardFileFormKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	w := m.wizard
	f := &w.fileForm
	switch msg.String() {
	case "esc":
		w.step = wizStepOverview
		w.errText = ""
		return m, nil
	case "tab", "down":
		w.focus = (w.focus + 1) % wizFFCount
		return m, nil
	case "shift+tab", "up":
		w.focus = (w.focus - 1 + wizFFCount) % wizFFCount
		return m, nil
	case "ctrl+s":
		if err := w.commitFileForm(); err != nil {
			w.errText = err.Error()
		}
		return m, nil
	case "enter":
		if w.focus == wizFFSaveBtn {
			if err := w.commitFileForm(); err != nil {
				w.errText = err.Error()
			}
		} else {
			w.focus = (w.focus + 1) % wizFFCount
		}
		return m, nil
	case "space", " ":
		if w.focus == wizFFFormat && !f.isLegacy {
			switch f.format {
			case roscope.FormatAuto:
				f.format = roscope.FormatRaw
			case roscope.FormatRaw:
				f.format = roscope.FormatSyslog
			default:
				f.format = roscope.FormatAuto
			}
			return m, nil
		}
		if w.focus == wizFFOptional {
			f.optional = !f.optional
			return m, nil
		}
		if w.focus == wizFFSaveBtn {
			if err := w.commitFileForm(); err != nil {
				w.errText = err.Error()
			}
			return m, nil
		}
	case "backspace":
		w.fileFormEditField("", true)
		return m, nil
	}
	if txt := msg.Key().Text; txt != "" {
		w.fileFormEditField(roscope.SanitizeDisplay(txt), false)
	}
	return m, nil
}

func (w *configWizardState) fileFormEditField(txt string, backspace bool) {
	f := &w.fileForm
	edit := func(dst *string) {
		if backspace {
			r := []rune(*dst)
			if len(r) > 0 {
				*dst = string(r[:len(r)-1])
			}
		} else {
			*dst += txt
		}
	}
	switch w.focus {
	case wizFFName:
		if !f.isLegacy {
			edit(&f.name)
		}
	case wizFFPath:
		edit(&f.path)
	case wizFFSite:
		edit(&f.site)
	case wizFFRouter:
		if !f.isLegacy {
			edit(&f.router)
		}
	}
}

func (m *Model) handleWizardReviewKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	w := m.wizard
	switch msg.String() {
	case "esc":
		w.step = wizStepOverview
		w.errText = ""
		return m, nil
	case "up", "k":
		if w.previewScroll > 0 {
			w.previewScroll--
		}
		return m, nil
	case "down", "j":
		if w.previewScroll < max(0, len(w.previewLines)-1) {
			w.previewScroll++
		}
		return m, nil
	case "pgup", "ctrl+u":
		w.previewScroll = max(0, w.previewScroll-max(1, m.height/3))
		return m, nil
	case "pgdown", "ctrl+d", "space", " ":
		w.previewScroll = min(max(0, len(w.previewLines)-1), w.previewScroll+max(1, m.height/3))
		return m, nil
	case "home", "g":
		w.previewScroll = 0
		return m, nil
	case "end", "G":
		w.previewScroll = max(0, len(w.previewLines)-1)
		return m, nil
	case "enter", "s", "ctrl+s":
		snap, cfg, err := w.saveAll(m.ctx, m.overrides)
		if err != nil {
			w.errText = err.Error()
			return m, nil
		}
		m.closeConfigWizard()
		return m, m.reloadConfigSessionCmd(snap, cfg)
	}
	return m, nil
}

// --- Rendering the floating Configuration Wizard modal ---

func (m *Model) renderConfigWizardModal(w, h int) string {
	wiz := m.wizard
	if wiz == nil || w <= 0 || h <= 0 {
		return ""
	}
	panelW, innerW, padX := settingsRenderModalWidth(w)
	maxH := max(10, min(h-2, (h*4)/5))
	if maxH > h {
		maxH = h
	}

	var titleText string
	var body []string
	var footerPairs []string

	switch wiz.step {
	case wizStepOverview:
		titleText = "Configuration Wizard"
		body = m.renderWizardOverviewBody(innerW, max(4, maxH-6))
		footerPairs = []string{"↑/↓", "move", "Enter", "edit", "a", "add router", "f", "add file", "t", "test", "d", "delete", "s", "review & save"}
	case wizStepLogDir:
		titleText = "Configuration Wizard · Log Directory"
		body = m.renderWizardLogDirBody(innerW)
		footerPairs = []string{"Enter", "apply", "Ctrl+U", "clear (API-only)"}
	case wizStepRouterForm:
		if wiz.routerForm.editIndex >= 0 {
			titleText = "Edit RouterOS Input · " + wiz.routerForm.name
		} else {
			titleText = "Add RouterOS API-SSL / REST Router"
		}
		body = m.renderWizardRouterFormBody(innerW, max(6, maxH-6))
		footerPairs = []string{"Tab/↑/↓", "field", "Space", "toggle", "Ctrl+I", "import cert", "Ctrl+T", "test", "Ctrl+S", "save"}
	case wizStepFileForm:
		if wiz.fileForm.editIndex >= 0 || wiz.fileForm.isLegacy {
			titleText = "Edit Log File Input · " + wiz.fileForm.name
		} else {
			titleText = "Add Log File Input"
		}
		body = m.renderWizardFileFormBody(innerW)
		footerPairs = []string{"Tab/↑/↓", "field", "Space", "cycle/toggle", "Ctrl+S", "save"}
	case wizStepReview:
		titleText = "Review & Save Configuration"
		body = m.renderWizardReviewBody(innerW, max(5, maxH-6))
		footerPairs = []string{"↑/↓", "scroll", "Enter/s", "save & reload"}
	}

	escLabel := "back"
	if wiz.step == wizStepOverview {
		escLabel = "close"
	}
	title, titleHasEsc := m.settingsModalTitle(titleText, innerW, "esc", escLabel)
	if !titleHasEsc {
		footerPairs = append(footerPairs, "esc", escLabel)
	}

	panelH := min(maxH, max(10, len(body)+6))
	lines := make([]string, 0, panelH)
	lines = append(lines, "")
	lines = append(lines, title)
	lines = append(lines, "")
	avail := max(1, panelH-6)
	for i := 0; i < avail; i++ {
		if i < len(body) {
			lines = append(lines, body[i])
		} else {
			lines = append(lines, "")
		}
	}
	lines = append(lines, "")
	lines = append(lines, m.settingsModalFooter(innerW, footerPairs...))
	lines = append(lines, "")

	return settingsPaintModalPanel(lines, panelW, panelH, innerW, padX, m.theme.PanelBG, m.theme.TextFG, m.theme.NoColor)
}

func (m *Model) renderWizardOverviewBody(innerW, maxRows int) []string {
	w := m.wizard
	var lines []string
	sub := fmt.Sprintf("Editing %s · comments & custom rules preserved", roscope.SanitizeDisplay(w.configPath))
	if w.dirty {
		sub += " · unsaved changes"
	}
	lines = append(lines, m.theme.Muted.Render(viewFit(sub, innerW)))
	lines = append(lines, "")

	if w.confirmDel {
		lines = append(lines, m.theme.WarnText.Render(viewFit(fmt.Sprintf("Delete %q? Press y/Enter to confirm, any other key to cancel.", w.confirmLabel), innerW)))
	}
	if w.errText != "" {
		lines = append(lines, m.theme.ErrorText.Render(viewFit("ERR: "+roscope.SanitizeDisplay(w.errText), innerW)))
	}
	if w.testStatus != "" {
		st := m.theme.OKText
		if w.testIsError {
			st = m.theme.ErrorText
		} else if w.testing {
			st = m.theme.WarnText
		}
		lines = append(lines, st.Render(viewFit(roscope.SanitizeDisplay(w.testStatus), innerW)))
	}

	items := w.overviewItems()
	if w.cursor >= len(items) {
		w.cursor = max(0, len(items)-1)
	}
	listSlots := max(1, maxRows-len(lines))
	start := 0
	if w.cursor >= listSlots {
		start = w.cursor - listSlots + 1
	}
	end := min(len(items), start+listSlots)
	for i := start; i < end; i++ {
		it := items[i]
		sel := i == w.cursor
		prefix := "  "
		if sel {
			prefix = "› "
		}
		badge := fmt.Sprintf("[%s]", it.badge)
		if sel {
			plain := fmt.Sprintf("%s%-24s %-9s %s", prefix, viewFit(it.label, 24), badge, it.detail)
			lines = append(lines, m.theme.Selected.Width(innerW).Render(viewColumn(viewFit(plain, innerW), innerW)))
			continue
		}
		badgeStyle := m.theme.Muted
		switch it.badgeKind {
		case "api":
			badgeStyle = m.theme.Charts.RX
		case "rest":
			badgeStyle = m.theme.Charts.WG
		case "action":
			badgeStyle = m.theme.KeyHint
		}
		row := prefix + m.theme.NormalText.Render(viewColumn(viewFit(it.label, 24), 24)) +
			" " + badgeStyle.Render(viewColumn(badge, 9)) +
			" " + m.theme.Muted.Render(viewFit(it.detail, max(8, innerW-38)))
		lines = append(lines, viewFit(row, innerW))
	}
	return lines
}

func (m *Model) renderWizardLogDirBody(innerW int) []string {
	w := m.wizard
	lines := []string{
		m.theme.Muted.Render(viewFit("Base directory for file-based router logs. Leave empty or type 'none' for API-only mode.", innerW)),
		"",
		m.renderWizardTextField("Log directory", w.logDirDraft, "none (API-only)", true, innerW),
	}
	if w.errText != "" {
		lines = append(lines, "", m.theme.ErrorText.Render(viewFit("ERR: "+roscope.SanitizeDisplay(w.errText), innerW)))
	}
	return lines
}

func (m *Model) renderWizardRouterFormBody(innerW, maxRows int) []string {
	w := m.wizard
	f := &w.routerForm

	kindText := "routeros-api (native API-SSL, port 8729)"
	if f.kind == roscope.InputRouterOSREST {
		kindText = "routeros-rest (HTTPS REST polling)"
	}
	passMask := ""
	if f.password != "" {
		passMask = strings.Repeat("•", len([]rune(f.password)))
	}
	certDisplay := f.certPath
	certPlaceholder := "path to CA/chain/router PEM or DER (Ctrl+I import, Ctrl+X clear)"
	if certDisplay == "" && f.certSummary != "" {
		certPlaceholder = f.certSummary + " (type new path to replace, Ctrl+X to clear)"
	}
	fbVal := "[ ] Off"
	if f.fallbackREST {
		fbVal = "[x] On — fall back to HTTPS REST if API-SSL is blocked"
	}

	var rows []string
	rows = append(rows,
		m.renderWizardTextField("Input name", f.name, "auto (<router>-api)", w.focus == wizRFName, innerW),
		m.renderWizardChoiceField("Transport", kindText, w.focus == wizRFKind, innerW),
		m.renderWizardTextField("Site", f.site, "home", w.focus == wizRFSite, innerW),
		m.renderWizardTextField("Router ID", f.router, "e.g. edge-a", w.focus == wizRFRouter, innerW),
		m.renderWizardTextField("Address", f.address, "host:8729 (auto-appends :8729)", w.focus == wizRFAddress, innerW),
		m.renderWizardTextField("Credentials ref", f.credRef, "file:~/.config/roscope/<router>.cred | keychain:roscope/<router> | env:<VAR>", w.focus == wizRFCredRef, innerW),
		m.renderWizardTextField("Update username", f.username, "leave blank to keep existing stored credentials", w.focus == wizRFUser, innerW),
		m.renderWizardTextField("Update password", passMask, "leave blank to keep existing stored password", w.focus == wizRFPass, innerW),
		m.renderWizardTextField("TLS cert file", certDisplay, certPlaceholder, w.focus == wizRFCertPath, innerW),
		m.renderWizardTextField("TLS server name", f.serverName, "optional SNI/hostname override", w.focus == wizRFServerName, innerW),
		m.renderWizardTextField("Recent entries", f.recent, "1000", w.focus == wizRFRecent, innerW),
		m.renderWizardChoiceField("REST fallback", fbVal, w.focus == wizRFFallback, innerW),
		"",
		m.renderWizardButtons(w.focus == wizRFTestBtn, w.focus == wizRFSaveBtn, innerW),
	)

	var statusLines []string
	if w.errText != "" {
		statusLines = append(statusLines, m.theme.ErrorText.Render(viewFit("ERR: "+roscope.SanitizeDisplay(w.errText), innerW)))
	}
	if w.testStatus != "" {
		st := m.theme.OKText
		if w.testIsError {
			st = m.theme.ErrorText
		} else if w.testing {
			st = m.theme.WarnText
		}
		statusLines = append(statusLines, st.Render(viewFit(roscope.SanitizeDisplay(w.testStatus), innerW)))
	}

	avail := max(4, maxRows-len(statusLines))
	start := 0
	focusLine := w.focus
	if focusLine >= wizRFTestBtn {
		focusLine = len(rows) - 1
	}
	if focusLine >= avail {
		start = focusLine - avail + 1
	}
	end := min(len(rows), start+avail)
	out := append([]string{}, statusLines...)
	out = append(out, rows[start:end]...)
	return out
}

func (m *Model) renderWizardFileFormBody(innerW int) []string {
	w := m.wizard
	f := &w.fileForm
	optVal := "[ ] Required"
	if f.optional {
		optVal = "[x] Optional (do not warn if missing)"
	}
	fmtVal := string(f.format)
	if fmtVal == "" {
		fmtVal = "auto"
	}
	if f.isLegacy {
		fmtVal = "syslog (legacy files: entry)"
	}
	saveBtn := "  [ Save File Input ]"
	if w.focus == wizFFSaveBtn {
		saveBtn = m.theme.Selected.Render(" › [ Save File Input ] ")
	} else {
		saveBtn = m.theme.KeyHint.Render(saveBtn)
	}
	lines := []string{
		m.renderWizardTextField("Input name", f.name, "e.g. lab-syslog", w.focus == wizFFName, innerW),
		m.renderWizardTextField("File path", f.path, "relative to log_dir or absolute path", w.focus == wizFFPath, innerW),
		m.renderWizardChoiceField("Log format", fmtVal, w.focus == wizFFFormat, innerW),
		m.renderWizardTextField("Site", f.site, "home", w.focus == wizFFSite, innerW),
		m.renderWizardTextField("Router ID", f.router, "optional for syslog, set for raw RouterOS files", w.focus == wizFFRouter, innerW),
		m.renderWizardChoiceField("Optional file", optVal, w.focus == wizFFOptional, innerW),
		"",
		viewFit(saveBtn, innerW),
	}
	if w.errText != "" {
		lines = append([]string{m.theme.ErrorText.Render(viewFit("ERR: "+roscope.SanitizeDisplay(w.errText), innerW)), ""}, lines...)
	}
	return lines
}

func (m *Model) renderWizardReviewBody(innerW, maxRows int) []string {
	w := m.wizard
	var lines []string
	summary := fmt.Sprintf("Inputs: %d · Legacy files: %d · Pending credential updates: %d", len(w.inputs), len(w.files), len(w.pendingCreds))
	lines = append(lines, m.theme.Muted.Render(viewFit(summary, innerW)))
	if w.errText != "" {
		lines = append(lines, m.theme.ErrorText.Render(viewFit("ERR: "+roscope.SanitizeDisplay(w.errText), innerW)))
	}
	lines = append(lines, "")

	listH := max(1, maxRows-len(lines))
	maxScroll := max(0, len(w.previewLines)-listH)
	if w.previewScroll > maxScroll {
		w.previewScroll = maxScroll
	}
	end := min(len(w.previewLines), w.previewScroll+listH)
	for i := w.previewScroll; i < end; i++ {
		lines = append(lines, viewFit(highlightYAMLLine(roscope.SanitizeDisplay(w.previewLines[i]), m.theme), innerW))
	}
	return lines
}

func (m *Model) renderWizardTextField(label, value, placeholder string, focused bool, innerW int) string {
	labelW := min(18, max(12, innerW/4))
	valW := max(8, innerW-labelW-5)
	prefix := "  "
	if focused {
		prefix = "› "
	}
	lbl := m.theme.FieldLabel.Render(" " + viewColumn(label, labelW) + " ")
	var valStr string
	if value != "" {
		text := roscope.SanitizeDisplay(value)
		if focused {
			text += "_"
		}
		valStr = m.theme.NormalText.Render(" " + viewFit(text, valW))
	} else if focused {
		valStr = m.theme.DialogHead.Render(" _") + m.theme.Muted.Render(" "+viewFit(placeholder, max(1, valW-2)))
	} else {
		valStr = m.theme.Muted.Render(" " + viewFit(placeholder, valW))
	}
	bg := m.theme.PanelBG
	if focused && m.theme.FieldBG != nil {
		bg = m.theme.FieldBG
	}
	row := prefix + lbl + m.theme.Rule.Render("│") + valStr
	return renderSurfaceMode(viewFit(row, innerW), innerW, 1, bg, m.theme.TextFG, m.theme.NoColor)
}

func (m *Model) renderWizardChoiceField(label, value string, focused bool, innerW int) string {
	labelW := min(18, max(12, innerW/4))
	valW := max(8, innerW-labelW-5)
	prefix := "  "
	if focused {
		prefix = "› "
	}
	lbl := m.theme.FieldLabel.Render(" " + viewColumn(label, labelW) + " ")
	style := m.theme.KeyHint
	if focused {
		style = m.theme.DialogHead
	}
	row := prefix + lbl + m.theme.Rule.Render("│") + style.Render(" "+viewFit(value, valW))
	bg := m.theme.PanelBG
	if focused && m.theme.FieldBG != nil {
		bg = m.theme.FieldBG
	}
	return renderSurfaceMode(viewFit(row, innerW), innerW, 1, bg, m.theme.TextFG, m.theme.NoColor)
}

func (m *Model) renderWizardButtons(focusTest, focusSave bool, innerW int) string {
	testBtn := " [ Test Connection ] "
	saveBtn := " [ Save Input ] "
	if focusTest {
		testBtn = m.theme.Selected.Render(" › [ Test Connection ] ")
	} else {
		testBtn = m.theme.KeyHint.Render(testBtn)
	}
	if focusSave {
		saveBtn = m.theme.Selected.Render(" › [ Save Input ] ")
	} else {
		saveBtn = m.theme.OKText.Render(saveBtn)
	}
	return viewFit("  "+testBtn+"   "+saveBtn, innerW)
}

// --- Standalone runner for `roscope setup --edit` ---

// RunConfigWizard launches the re-entrant Configuration Wizard in standalone
// Bubble Tea v2 mode against an existing config file (`roscope setup --edit`).
func RunConfigWizard(opts SetupOptions) (bool, error) {
	cfg, err := roscope.LoadConfig(opts.ConfigPath)
	if err != nil {
		return false, err
	}
	snap, _ := settings.Inspect(opts.ConfigPath, nil)
	m := NewModel(context.Background(), Options{
		ConfigPath: opts.ConfigPath,
		ThemeID:    snap.Effective.Theme,
		ColorMode:  snap.Effective.Color,
		Profile:    opts.Profile,
		NoColor:    opts.ColorMode == "never",
	})
	defer m.cancel()
	w, err := newConfigWizardState(opts.ConfigPath, cfg)
	if err != nil {
		return false, err
	}
	sm := &standaloneWizardModel{
		model: m,
		wiz:   w,
	}
	m.wizard = w
	var progOpts []tea.ProgramOption
	if opts.In != nil {
		progOpts = append(progOpts, tea.WithInput(opts.In))
	}
	if opts.Out != nil {
		progOpts = append(progOpts, tea.WithOutput(opts.Out))
	}
	p := tea.NewProgram(sm, progOpts...)
	finalModel, err := p.Run()
	if err != nil {
		return false, err
	}
	if out, ok := finalModel.(*standaloneWizardModel); ok {
		return out.saved, nil
	}
	return false, nil
}

type standaloneWizardModel struct {
	model *Model
	wiz   *configWizardState
	saved bool
}

func (s *standaloneWizardModel) Init() tea.Cmd { return nil }

func (s *standaloneWizardModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.model.width = msg.Width
		s.model.height = msg.Height
		return s, nil
	case wizardConnTestMsg:
		s.model.handleWizardConnTestMsg(msg)
		return s, nil
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return s, tea.Quit
		}
		if s.wiz.step == wizStepOverview && msg.String() == "esc" {
			return s, tea.Quit
		}
		if s.wiz.step == wizStepReview && (msg.String() == "enter" || msg.String() == "s" || msg.String() == "ctrl+s") {
			if _, _, err := s.wiz.saveAll(context.Background(), nil); err != nil {
				s.wiz.errText = err.Error()
				return s, nil
			}
			s.saved = true
			return s, tea.Quit
		}
		_, cmd := s.model.handleWizardKey(msg)
		return s, cmd
	}
	return s, nil
}

func (s *standaloneWizardModel) View() tea.View {
	w, h := s.model.width, s.model.height
	if w < 40 {
		w = 84
	}
	if h < 14 {
		h = 26
	}
	panel := s.model.renderConfigWizardModal(w, h)
	base := renderSurfaceMode("", w, h, s.model.theme.CanvasBG, s.model.theme.TextFG, s.model.theme.NoColor)
	out := compositeModal(base, panel, w, h, s.model.theme.ScrimBG, s.model.theme.ScrimFG, s.model.theme.NoColor)
	v := tea.NewView(out)
	v.AltScreen = true
	return v
}

// Ensure theme and colorprofile imports remain referenced cleanly.
var _ = theme.Default
var _ = colorprofile.TrueColor
