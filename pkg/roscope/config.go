package roscope

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/naterator/roscope/internal/theme"
	"go.yaml.in/yaml/v3"
)

// TUIConfig stores optional interactive viewer preferences in YAML.
type TUIConfig struct {
	Default bool `yaml:"default,omitempty" json:"default"`
}

// Config is a validated, read-only policy shared by all views of a session.
type Config struct {
	spec                 policy
	header               *regexp.Regexp
	streams              map[Stream]streamSpec
	files                map[string]FileSpec
	inputs               []InputSpec
	inputByName          map[string]InputSpec
	byIP, byHost, byName map[string]RouterSpec
	strictRouters        bool
	severity             map[string][]Level
	toggles              map[string]bool
	fields               map[string]bool
	sites                []string
}

type policy struct {
	Version         int           `yaml:"version"`
	Color           string        `yaml:"color,omitempty"`
	Theme           string        `yaml:"theme,omitempty"`
	MetricsInterval string        `yaml:"metrics_interval,omitempty"`
	TUI             TUIConfig     `yaml:"tui,omitempty"`
	Header          string        `yaml:"header,omitempty"`
	Redact          []rewrite     `yaml:"redact,omitempty"`
	LogDir          string        `yaml:"log_dir,omitempty"`
	ClockSkew       time.Duration `yaml:"clock_skew,omitempty"`
	DefaultStream   Stream        `yaml:"default_stream"`
	Streams         []streamSpec  `yaml:"streams"`
	Files           []FileSpec    `yaml:"files,omitempty"`
	Inputs          []InputSpec   `yaml:"inputs,omitempty"`
	Routers         []RouterSpec  `yaml:"routers,omitempty"`
	Toggles         []Toggle
	Sets            map[string][]string
	SkipTopics      []string `yaml:"skip_topics"`
	Extractors      []extractor
	Levels          []struct {
		Level Level
		When  condition
	}
	SeverityFilters []struct {
		Name    string
		Aliases []string
		Levels  []Level
	} `yaml:"severity_filters"`
	FlaggedLabel  string `yaml:"flagged_label"`
	CriticalLabel string `yaml:"critical_label"`
	Critical      *condition
	Normalize     []rewrite
	Pairs         []pairSpec
	Trackers      []trackerSpec
	Rules         []struct {
		When     condition
		Decision decision `yaml:",inline"`
	}
}

type rewrite struct {
	Pattern, Replacement string
	re                   *regexp.Regexp
}

type streamSpec struct {
	Name         Stream
	MergeVisible bool   `yaml:"merge_visible"`
	IncludeIf    string `yaml:"include_if"`
	ReportField  string `yaml:"report_field"`
}

type FileSpec struct {
	Name     string
	Site     Site
	Stream   Stream
	Optional bool `yaml:",omitempty"`
}
type Toggle struct {
	Name, Label, Chip string
	Default           bool
}
type trackerSpec struct {
	Name, Label string
	ReplayLabel string `yaml:"replay_label"`
	Legacy      bool   `yaml:"legacy_printer_stats"`
}
type extractor struct {
	When            condition
	Pattern, Action string
	re              *regexp.Regexp
}
type condition struct {
	Is, Match     map[string]string
	InSet         map[string]string `yaml:"in_set"`
	Topics        []string
	AnyTopic      []string `yaml:"any_topic"`
	ExcludeTopics []string `yaml:"exclude_topics"`
	Enabled       string
	Any           []condition
	regex         map[string]*regexp.Regexp
}
type decision struct {
	ID, Reason  string
	Level       Level
	Disposition Disposition
	Group       *groupSpec
	Reveal      bool `yaml:"reveal_on_stream"`
	Start, End  string
}
type groupSpec struct {
	Prefix, Summary string
	By              []string
	Window          time.Duration
}
type pairSpec struct {
	By                []string
	Window            time.Duration
	When, Left, Right condition
	Paired, Ambiguous decision
	UnmatchedLeft     decision `yaml:"unmatched_left"`
	UnmatchedRight    decision `yaml:"unmatched_right"`
}

// LoadConfig never merges in another network's settings.
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: config %s: %w", ErrInvalidOption, path, err)
	}
	cfg, err := ParseConfig(data)
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

func ParseConfig(data []byte) (*Config, error) {
	c := &Config{}
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	if err := d.Decode(&c.spec); err != nil {
		return nil, fmt.Errorf("%w: YAML: %v", ErrInvalidOption, err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("%w: expected one YAML document", ErrInvalidOption)
	}
	if err := c.compile(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidOption, err)
	}
	return c, nil
}

var identifier = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

func validName(s string) bool { return s != "all" && identifier.MatchString(s) }
func norm(s string) string    { return strings.ToLower(strings.TrimSpace(s)) }

func (c *Config) compile() error {
	p := &c.spec
	if p.Version != 1 {
		return fmt.Errorf("require version 1")
	}
	if p.ClockSkew == 0 && len(p.Inputs) > 0 {
		p.ClockSkew = 5 * time.Second
	}
	if p.ClockSkew <= 0 {
		return fmt.Errorf("require positive clock_skew")
	}
	if len(p.Files) == 0 && len(p.Inputs) == 0 {
		return fmt.Errorf("require files or inputs")
	}
	if len(p.Files) > 0 && strings.TrimSpace(p.LogDir) == "" {
		return fmt.Errorf("require log_dir when files are configured")
	}
	if len(p.Files) > 0 && len(p.Routers) == 0 && len(p.Inputs) == 0 {
		return fmt.Errorf("require routers")
	}

	// Validate optional UI preferences.
	if p.Color != "" {
		switch p.Color {
		case "auto", "always", "never":
		default:
			return fmt.Errorf("invalid color %q (expected auto, always, or never)", p.Color)
		}
	}
	if p.Theme != "" {
		if _, ok := theme.Lookup(p.Theme); !ok {
			return fmt.Errorf("unknown theme %q", p.Theme)
		}
	}
	if v := norm(p.MetricsInterval); v != "" {
		switch v {
		case "1s", "2s", "5s", "10s", "off":
			p.MetricsInterval = v
		default:
			return fmt.Errorf("invalid metrics_interval %q (expected 1s, 2s, 5s, 10s, or off)", p.MetricsInterval)
		}
	} else {
		p.MetricsInterval = ""
	}

	needsHeader := len(p.Files) > 0
	for _, in := range p.Inputs {
		if in.effectiveType() == InputFile && (in.Format == "" || in.Format == FormatSyslog || in.Format == FormatAuto) {
			needsHeader = true
			break
		}
	}
	if strings.TrimSpace(p.Header) != "" {
		header, err := regexp.Compile(p.Header)
		if err != nil {
			return fmt.Errorf("header: %w", err)
		}
		for _, field := range []string{"timestamp", "source_ip", "reported_host", "topics", "message"} {
			if header.SubexpIndex(field) < 0 {
				return fmt.Errorf("header missing named capture %q", field)
			}
		}
		c.header = header
	} else if needsHeader {
		return fmt.Errorf("header is required for syslog file inputs")
	}

	c.toggles = map[string]bool{}
	for _, t := range p.Toggles {
		if _, ok := c.toggles[t.Name]; ok || !validName(t.Name) || t.Label == "" {
			return fmt.Errorf("invalid or duplicate toggle %q", t.Name)
		}
		c.toggles[t.Name] = t.Default
	}
	c.streams = map[Stream]streamSpec{}
	reports := map[string]bool{}
	for _, s := range p.Streams {
		if !validName(string(s.Name)) || c.streams[s.Name].Name != "" {
			return fmt.Errorf("invalid or duplicate stream %q", s.Name)
		}
		if _, ok := c.toggles[s.IncludeIf]; s.IncludeIf != "" && !ok {
			return fmt.Errorf("unknown stream toggle %q", s.IncludeIf)
		}
		if s.ReportField != "" {
			if reports[s.ReportField] || !slices.Contains([]string{"general_lines", "roaming_lines", "debug_lines"}, s.ReportField) {
				return fmt.Errorf("invalid or duplicate report_field %q", s.ReportField)
			}
			reports[s.ReportField] = true
		}
		c.streams[s.Name] = s
	}
	if c.streams[p.DefaultStream].Name == "" {
		return fmt.Errorf("unknown default_stream %q", p.DefaultStream)
	}
	c.files = map[string]FileSpec{}
	for _, f := range p.Files {
		if SanitizeDisplay(f.Name) != f.Name || filepath.Base(f.Name) != f.Name || !filepath.IsLocal(f.Name) || f.Name == "." || f.Name == "" || rotation.MatchString(f.Name) || c.files[f.Name].Name != "" || !validName(string(f.Site)) || c.streams[f.Stream].Name == "" {
			return fmt.Errorf("invalid or duplicate file %q, site %q or stream %q", f.Name, f.Site, f.Stream)
		}
		c.files[f.Name] = f
		if !slices.Contains(c.sites, string(f.Site)) {
			c.sites = append(c.sites, string(f.Site))
		}
	}
	// Pre-collect any sites declared on inputs before validating routers.
	for _, in := range p.Inputs {
		if in.Site != "" {
			if !validName(string(in.Site)) {
				return fmt.Errorf("invalid site %q on input %q", in.Site, in.Name)
			}
			if !slices.Contains(c.sites, string(in.Site)) {
				c.sites = append(c.sites, string(in.Site))
			}
		}
	}
	c.byIP = map[string]RouterSpec{}
	c.byHost = map[string]RouterSpec{}
	c.byName = map[string]RouterSpec{}
	c.strictRouters = len(p.Routers) > 0
	for _, r := range p.Routers {
		host := norm(r.Hostname)
		if r.Site != "" && len(p.Files) == 0 && !slices.Contains(c.sites, string(r.Site)) && validName(string(r.Site)) {
			c.sites = append(c.sites, string(r.Site))
		}
		if _, err := netip.ParseAddr(r.SourceIP); err != nil || !validName(r.Name) || host == "" || strings.ContainsAny(r.Hostname, " \t\r\n") || host == "all" || !slices.Contains(c.sites, string(r.Site)) {
			return fmt.Errorf("invalid router %q, hostname, source_ip or site", r.Name)
		}
		if c.byIP[r.SourceIP].Name != "" || c.byHost[host].Name != "" || c.byName[r.Name].Name != "" || c.byName[host].Name != "" || c.byHost[r.Name].Name != "" {
			return fmt.Errorf("duplicate identity for router %q", r.Name)
		}
		c.byIP[r.SourceIP] = r
		c.byHost[host] = r
		c.byName[r.Name] = r
	}

	// Compile modular inputs.
	c.inputByName = map[string]InputSpec{}
	routerStreamOwner := map[string]string{}
	for i := range p.Inputs {
		in := p.Inputs[i]
		if !validName(in.Name) || c.inputByName[in.Name].Name != "" {
			return fmt.Errorf("invalid or duplicate input %q", in.Name)
		}
		if in.Stream == "" {
			in.Stream = p.DefaultStream
		}
		if c.streams[in.Stream].Name == "" {
			return fmt.Errorf("input %q: unknown stream %q", in.Name, in.Stream)
		}
		if in.Timezone != "" && !strings.EqualFold(in.Timezone, "utc") && !strings.EqualFold(in.Timezone, "local") {
			if _, err := time.LoadLocation(in.Timezone); err != nil {
				return fmt.Errorf("input %q: invalid timezone %q: %v", in.Name, in.Timezone, err)
			}
		}
		switch in.Type {
		case InputFile:
			if strings.TrimSpace(in.Path) == "" {
				return fmt.Errorf("input %q: file input requires path", in.Name)
			}
			if !filepath.IsAbs(in.Path) && !strings.HasPrefix(in.Path, "~/") && strings.TrimSpace(p.LogDir) == "" {
				return fmt.Errorf("input %q: relative file path requires log_dir", in.Name)
			}
			if in.Format == "" {
				in.Format = FormatSyslog
			}
			switch in.Format {
			case FormatSyslog, FormatRaw, FormatAuto:
			default:
				return fmt.Errorf("input %q: invalid format %q (expected syslog, raw, or auto)", in.Name, in.Format)
			}
			if in.Router != "" {
				if !validName(in.Router) {
					return fmt.Errorf("input %q: invalid router %q", in.Name, in.Router)
				}
				if r, ok := c.byName[in.Router]; ok && in.Site == "" {
					in.Site = r.Site
				} else if !ok {
					site := in.Site
					if site == "" {
						site = SiteUnknown
					}
					spec := RouterSpec{Name: in.Router, Site: site}
					c.byName[in.Router] = spec
					c.registerInputHostAlias(norm(in.Router), spec)
				}
			}
		case InputRouterOSAPI, InputRouterOSREST:
			if strings.TrimSpace(in.Address) == "" {
				return fmt.Errorf("input %q: %s requires address", in.Name, in.Type)
			}
			if err := ValidateCredentialRef(in.CredentialsRef); err != nil {
				return fmt.Errorf("input %q: %w", in.Name, err)
			}
			if strings.TrimSpace(in.TLSCertB64) != "" {
				if _, err := DecodeImportedCerts(in.TLSCertB64); err != nil {
					return fmt.Errorf("input %q: %w", in.Name, err)
				}
			}
			if in.RecentEntries < 0 {
				return fmt.Errorf("input %q: recent_entries must be >= 0", in.Name)
			}
			if in.PollInterval < 0 {
				return fmt.Errorf("input %q: poll_interval must be >= 0", in.Name)
			}
			if in.Router == "" {
				return fmt.Errorf("input %q: %s requires router", in.Name, in.Type)
			}
			if !validName(in.Router) {
				return fmt.Errorf("input %q: invalid router %q", in.Name, in.Router)
			}
			addrHost := extractEndpointHost(in.Address)
			sniHost := norm(strings.TrimSuffix(strings.TrimSpace(in.ServerName), "."))
			var spec RouterSpec
			if r, ok := c.byName[in.Router]; ok {
				spec = r
				if in.Site == "" {
					in.Site = r.Site
				}
			} else {
				site := in.Site
				if site == "" {
					site = SiteUnknown
				}
				spec = RouterSpec{Name: in.Router, Site: site}
				if ip, err := netip.ParseAddr(addrHost); err == nil {
					spec.SourceIP = ip.String()
					if sniHost != "" {
						spec.Hostname = sniHost
					}
				} else if sniHost != "" {
					spec.Hostname = sniHost
				} else if addrHost != "" {
					spec.Hostname = addrHost
				}
				c.byName[in.Router] = spec
			}
			c.registerInputIdentityAliases(spec, addrHost, sniHost, spec.SourceIP == "" || spec.Hostname == "")
		default:
			return fmt.Errorf("input %q: invalid type %q (expected file, routeros-api, or routeros-rest)", in.Name, in.Type)
		}
		if in.Router != "" && !in.AllowDuplicateStream {
			key := in.Router + "\x00" + string(in.Stream)
			if prev, exists := routerStreamOwner[key]; exists {
				return fmt.Errorf("input %q duplicates router %q stream %q already claimed by %q (set allow_duplicate_stream: true to override)", in.Name, in.Router, in.Stream, prev)
			}
			routerStreamOwner[key] = in.Name
		}
		c.inputs = append(c.inputs, in)
		c.inputByName[in.Name] = in
	}

	c.fields = map[string]bool{}
	for _, f := range strings.Fields("site stream router source_ip reported_host primary_topic topics message malformed mismatch clock_skew parse_error identity_flags level action account client_ip transport interface mac wg_interface wg_peer script_name file input source_kind") {
		c.fields[f] = true
	}
	for i := range p.Extractors {
		x := &p.Extractors[i]
		re, err := regexp.Compile(x.Pattern)
		if err != nil || x.Pattern == "" {
			return fmt.Errorf("extractor %d: invalid pattern %q: %v", i+1, x.Pattern, err)
		}
		x.re = re
		for index, name := range re.SubexpNames() {
			if name == "" {
				continue
			}
			if re.SubexpIndex(name) != index || !identifier.MatchString(name) || slices.Contains(strings.Fields("site stream router source_ip reported_host primary_topic topics message malformed mismatch clock_skew parse_error identity_flags level action file window count repeats"), name) {
				return fmt.Errorf("extractor %d: duplicate, invalid or reserved capture %q", i+1, name)
			}
			c.fields[name] = true
		}
		for _, v := range placeholder.FindAllStringSubmatch(x.Action, -1) {
			if re.SubexpIndex(v[1]) < 0 {
				return fmt.Errorf("extractor %d: unknown action capture %q", i+1, v[1])
			}
		}
		if err := c.checkCondition(&x.When, false); err != nil {
			return fmt.Errorf("extractor %d: %w", i+1, err)
		}
	}
	if len(p.Levels) == 0 || !p.Levels[len(p.Levels)-1].When.empty() {
		return fmt.Errorf("levels must end with an unconditional level")
	}
	for i := range p.Levels {
		l := &p.Levels[i]
		if !validName(strings.ToLower(string(l.Level))) {
			return fmt.Errorf("invalid level %q", l.Level)
		}
		if l.When.empty() && i < len(p.Levels)-1 {
			return fmt.Errorf("level %q would shadow later levels", l.Level)
		}
		if err := c.checkCondition(&l.When, false); err != nil {
			return fmt.Errorf("level %s: %w", l.Level, err)
		}
	}
	c.severity = map[string][]Level{}
	for _, s := range p.SeverityFilters {
		for _, k := range append([]string{s.Name}, s.Aliases...) {
			if !validName(k) || len(s.Levels) == 0 || c.severity[k] != nil {
				return fmt.Errorf("invalid or duplicate severity filter %q", k)
			}
			c.severity[k] = s.Levels
		}
	}
	if p.FlaggedLabel == "" {
		p.FlaggedLabel = "Flagged"
	}
	if p.CriticalLabel == "" {
		p.CriticalLabel = "Critical"
	}
	if p.Critical != nil {
		if err := c.checkCondition(p.Critical, true); err != nil {
			return fmt.Errorf("critical: %w", err)
		}
	}
	for _, list := range [][]rewrite{p.Normalize, p.Redact} {
		for i := range list {
			n := &list[i]
			re, err := regexp.Compile(n.Pattern)
			if err != nil || n.Pattern == "" {
				return fmt.Errorf("invalid rewrite pattern %q", n.Pattern)
			}
			n.re = re
		}
	}
	trackers := map[string]bool{}
	legacy := false
	for _, t := range p.Trackers {
		if !validName(t.Name) || trackers[t.Name] || t.Label == "" || t.Legacy && legacy {
			return fmt.Errorf("invalid or duplicate tracker %q", t.Name)
		}
		trackers[t.Name] = true
		legacy = legacy || t.Legacy
	}
	for i := range p.Pairs {
		q := &p.Pairs[i]
		if q.Window <= 0 || !c.validKey(q.By) || q.Left.empty() || q.Right.empty() {
			return fmt.Errorf("pair %d needs positive window, valid by fields and two conditions", i+1)
		}
		for _, v := range []*condition{&q.When, &q.Left, &q.Right} {
			if err := c.checkCondition(v, true); err != nil {
				return fmt.Errorf("pair %d: %w", i+1, err)
			}
		}
		for _, v := range []*decision{&q.Paired, &q.Ambiguous, &q.UnmatchedLeft, &q.UnmatchedRight} {
			if err := c.checkDecision(v, trackers); err != nil {
				return fmt.Errorf("pair %d: %w", i+1, err)
			}
		}
	}
	if len(p.Rules) == 0 || !p.Rules[len(p.Rules)-1].When.empty() {
		return fmt.Errorf("rules must end with an unconditional decision")
	}
	for i := range p.Rules {
		r := &p.Rules[i]
		if r.When.empty() && i < len(p.Rules)-1 {
			return fmt.Errorf("rule %q would shadow later rules", r.Decision.ID)
		}
		if err := c.checkCondition(&r.When, true); err != nil {
			return fmt.Errorf("rule %q: %w", r.Decision.ID, err)
		}
		if err := c.checkDecision(&r.Decision, trackers); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) validKey(fields []string) bool {
	for _, name := range fields {
		if !c.fields[name] {
			return false
		}
	}
	return len(fields) > 0
}

func (c *Config) checkDecision(d *decision, trackers map[string]bool) error {
	if SanitizeDisplay(d.Reason) != d.Reason {
		return fmt.Errorf("unsafe control characters in reason on %q", d.ID)
	}
	if !validName(d.ID) || d.Start != "" && (!trackers[d.Start] || d.End != "") || d.End != "" && !trackers[d.End] {
		return fmt.Errorf("invalid decision ID or tracker on %q", d.ID)
	}
	if d.Level != "" && !validName(strings.ToLower(string(d.Level))) {
		return fmt.Errorf("invalid level on %q", d.ID)
	}
	templates := []string{d.Reason}
	if d.Group != nil {
		templates = append(templates, d.Group.Summary)
	}
	for _, tpl := range templates {
		for _, parts := range placeholder.FindAllStringSubmatch(tpl, -1) {
			if !c.fields[parts[1]] && !slices.Contains([]string{"repeats", "count", "window"}, parts[1]) {
				return fmt.Errorf("unknown placeholder %q on %q", parts[1], d.ID)
			}
		}
	}
	switch d.Disposition {
	case DispositionGroup:
		if d.Group == nil || d.Group.Window <= 0 || !c.validKey(d.Group.By) {
			return fmt.Errorf("rule %q requires group with positive window and valid by fields", d.ID)
		}
	case DispositionShow, DispositionFlag, DispositionHide:
		if d.Group != nil {
			return fmt.Errorf("unexpected group on rule %q", d.ID)
		}
	default:
		return fmt.Errorf("invalid disposition %q on %q", d.Disposition, d.ID)
	}
	return nil
}

func (m *condition) empty() bool {
	return len(m.Is)+len(m.Match)+len(m.InSet)+len(m.Topics)+len(m.AnyTopic)+len(m.ExcludeTopics)+len(m.Any) == 0 && m.Enabled == ""
}

func (c *Config) checkCondition(m *condition, allowToggle bool) error {
	if _, ok := c.toggles[m.Enabled]; m.Enabled != "" && (!ok || !allowToggle) {
		return fmt.Errorf("unknown or unsupported toggle %q", m.Enabled)
	}
	for _, fields := range []map[string]string{m.Is, m.Match, m.InSet} {
		for name := range fields {
			if !c.fields[name] {
				return fmt.Errorf("unknown field %q", name)
			}
		}
	}
	for field, value := range m.Is {
		if field == "router" && c.byName[value].Name == "" || field == "site" && !slices.Contains(c.sites, value) || field == "stream" && c.streams[Stream(value)].Name == "" {
			return fmt.Errorf("unknown %s %q", field, value)
		}
	}
	for _, name := range m.InSet {
		if len(c.spec.Sets[name]) == 0 {
			return fmt.Errorf("unknown or empty set %q", name)
		}
	}
	if len(m.Match) > 0 {
		m.regex = map[string]*regexp.Regexp{}
	}
	for k, v := range m.Match {
		re, err := regexp.Compile(v)
		if err != nil {
			return fmt.Errorf("match.%s: %w", k, err)
		}
		m.regex[k] = re
	}
	for i := range m.Any {
		if m.Any[i].empty() {
			return fmt.Errorf("empty any condition")
		}
		if err := c.checkCondition(&m.Any[i], allowToggle); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) NormalizeRouter(name string) string {
	name = norm(strings.TrimSuffix(strings.TrimSpace(name), "."))
	if r, ok := c.byHost[name]; ok {
		return r.Name
	}
	if r, ok := c.byIP[name]; ok {
		return r.Name
	}
	return name
}

// extractEndpointHost strips scheme (http/https), port, brackets, and trailing
// DNS dot from a RouterOS endpoint address, returning a lowercased host or IP.
func extractEndpointHost(address string) string {
	s := strings.TrimSpace(address)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			s = u.Hostname()
		}
	} else if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	s = strings.TrimSuffix(s, ".")
	return norm(s)
}

func (c *Config) registerInputHostAlias(host string, spec RouterSpec) {
	host = norm(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" || host == "all" {
		return
	}
	if existing, ok := c.byHost[host]; !ok || existing.Name == spec.Name {
		c.byHost[host] = spec
	}
}

func (c *Config) registerInputIdentityAliases(spec RouterSpec, addrHost, sniHost string, includeShortName bool) {
	for _, cand := range []string{addrHost, sniHost} {
		cand = norm(strings.TrimSuffix(strings.TrimSpace(cand), "."))
		if cand == "" || cand == "all" {
			continue
		}
		if ip, err := netip.ParseAddr(cand); err == nil {
			ipStr := ip.String()
			if existing, ok := c.byIP[ipStr]; !ok || existing.Name == spec.Name {
				c.byIP[ipStr] = spec
			}
			continue
		}
		c.registerInputHostAlias(cand, spec)
	}
	if includeShortName {
		c.registerInputHostAlias(norm(spec.Name), spec)
	}
}

func (c *Config) lookupHost(reportedHost string) (RouterSpec, bool) {
	h := norm(strings.TrimSuffix(strings.TrimSpace(reportedHost), "."))
	if h == "" {
		return RouterSpec{}, false
	}
	if r, ok := c.byHost[h]; ok {
		return r, true
	}
	return RouterSpec{}, false
}

func (c *Config) Validate(f Filter) error {
	for key, value := range map[string]string{"site": f.Site, "router": c.NormalizeRouter(f.Router), "stream": f.Stream, "severity": f.Severity} {
		if v := norm(value); v != "" && v != "all" && !slices.Contains(c.Choices(key), v) && !(key == "severity" && c.severity[v] != nil) {
			return &Error{Op: "validate_filter", Code: "invalid_" + key, Message: fmt.Sprintf("unknown %s %q", key, value), Cause: ErrInvalidOption}
		}
	}
	if src := norm(f.Source); src != "" && src != "all" && src != "file" && src != "api" {
		return &Error{Op: "validate_filter", Code: "invalid_source", Message: fmt.Sprintf("unknown source %q (expected all, file, or api)", f.Source), Cause: ErrInvalidOption}
	}
	if inp := norm(f.Input); inp != "" && inp != "all" {
		found := false
		for _, in := range c.EffectiveInputs() {
			if in.Name == inp {
				found = true
				break
			}
		}
		if !found {
			return &Error{Op: "validate_filter", Code: "invalid_input", Message: fmt.Sprintf("unknown input %q", f.Input), Cause: ErrInvalidOption}
		}
	}
	for name := range f.Toggles {
		if _, ok := c.toggles[name]; !ok {
			return fmt.Errorf("%w: unknown toggle %q", ErrInvalidOption, name)
		}
	}
	if f.Since != nil && f.Until != nil && f.Until.Before(*f.Since) {
		return fmt.Errorf("%w: until time precedes since time", ErrInvalidOption)
	}
	return nil
}
func (c *Config) Choices(key string) []string {
	out := []string{""}
	switch key {
	case "site":
		out = append(out, c.sites...)
	case "router":
		seen := map[string]bool{}
		for _, r := range c.spec.Routers {
			out = append(out, r.Name)
			seen[r.Name] = true
		}
		for _, in := range c.inputs {
			if in.Router != "" && !seen[in.Router] {
				out = append(out, in.Router)
				seen[in.Router] = true
			}
		}
	case "stream":
		for _, s := range c.spec.Streams {
			out = append(out, string(s.Name))
		}
		out = append(out, "all")
	case "severity":
		for _, s := range c.spec.SeverityFilters {
			out = append(out, s.Name)
		}
	case "source":
		out = append(out, "file", "api")
	case "input":
		for _, in := range c.EffectiveInputs() {
			out = append(out, in.Name)
		}
	}
	return out
}
func (c *Config) DefaultStream() string      { return string(c.spec.DefaultStream) }
func (c *Config) Toggles() []Toggle          { return slices.Clone(c.spec.Toggles) }
func (c *Config) Color() string              { return c.spec.Color }
func (c *Config) Theme() string              { return c.spec.Theme }
func (c *Config) TUIDefault() bool           { return c.spec.TUI.Default }
func (c *Config) LogDir() string             { return c.spec.LogDir }
func (c *Config) Files() []FileSpec          { return slices.Clone(c.spec.Files) }
func (c *Config) Routers() []RouterSpec      { return slices.Clone(c.spec.Routers) }
func (c *Config) RawMetricsInterval() string { return c.spec.MetricsInterval }
func (c *Config) HasRule(id string) bool {
	for _, r := range c.spec.Rules {
		if r.Decision.ID == id {
			return true
		}
	}
	return false
}

// MetricsInterval returns the configured live telemetry polling cadence.
// Empty defaults to DefaultMetricsInterval; "off" disables polling and returns 0.
func (c *Config) MetricsInterval() time.Duration {
	switch v := norm(c.spec.MetricsInterval); v {
	case "":
		return DefaultMetricsInterval
	case "off":
		return 0
	default:
		d, err := time.ParseDuration(v)
		if err != nil {
			return DefaultMetricsInterval
		}
		return d
	}
}
func (c *Config) HasModularInputs() bool {
	return len(c.inputs) > 0
}
func (c *Config) Inputs() []InputSpec {
	return slices.Clone(c.inputs)
}

// EffectiveInputs returns explicitly configured inputs plus file inputs synthesized from legacy files:.
func (c *Config) EffectiveInputs() []InputSpec {
	out := make([]InputSpec, 0, len(c.inputs)+len(c.spec.Files))
	out = append(out, c.inputs...)
	for _, f := range c.spec.Files {
		out = append(out, InputSpec{
			Name:     strings.TrimSuffix(f.Name, filepath.Ext(f.Name)),
			Type:     InputFile,
			Site:     f.Site,
			Stream:   f.Stream,
			Path:     f.Name,
			Format:   FormatSyslog,
			Optional: f.Optional,
		})
	}
	return out
}

// SelectInputs filters EffectiveInputs according to Filter.Source, Filter.Input, Filter.Site, Filter.Router, and Filter.Stream.
func (c *Config) SelectInputs(f Filter) []InputSpec {
	src := norm(f.Source)
	inp := norm(f.Input)
	site := norm(f.Site)
	router := c.NormalizeRouter(f.Router)

	var out []InputSpec
	for _, in := range c.EffectiveInputs() {
		if inp != "" && inp != "all" && in.Name != inp {
			continue
		}
		switch src {
		case "file":
			if in.effectiveType() != InputFile {
				continue
			}
		case "api":
			if in.effectiveType() != InputRouterOSAPI && in.effectiveType() != InputRouterOSREST {
				continue
			}
		}
		if site != "" && site != "all" && in.Site != "" && in.Site != SiteUnknown && string(in.Site) != site {
			continue
		}
		if router != "" && router != "all" {
			if in.Router != "" && in.Router != router {
				continue
			}
			if in.Router == "" && in.Site != "" && in.Site != SiteUnknown {
				if rSpec, ok := c.byName[router]; ok && rSpec.Site != "" && rSpec.Site != in.Site {
					continue
				}
			}
		}
		if !c.includesStream(in.Stream, f) {
			continue
		}
		out = append(out, in)
	}
	return out
}
func (c *Config) Enabled(f Filter, name string) bool {
	if b, ok := f.Toggles[name]; ok {
		return b
	}
	return c.toggles[name]
}
