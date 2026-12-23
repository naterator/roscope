// Package settings manages ROScope's YAML UI preferences (theme, color, tui.default),
// effective configuration rendering, comment-preserving atomic YAML edits, external
// editor drafts, and inline TLS certificate imports for RouterOS inputs.
package settings

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/naterator/roscope/internal/theme"
	"github.com/naterator/roscope/pkg/roscope"
	"go.yaml.in/yaml/v3"
)

const (
	DefaultColor           = "auto"
	DefaultTheme           = theme.Default
	DefaultTUIDefault      = false
	DefaultMetricsInterval = "2s"
)

// ErrChanged is returned when the config file was modified externally during an edit.
var ErrChanged = errors.New("configuration changed outside roscope; reload and try again")

// Setting describes one editable user preference shared by CLI, completions, and TUI Settings.
type Setting struct {
	Key, Label, Group, Help, Kind, Timing string
	Options                               []string
}

// Settings returns the ordered list of editable UI preferences matching Notes' layout.
func Settings() []Setting {
	return []Setting{
		{
			Key:     "theme",
			Label:   "Theme",
			Group:   "Appearance",
			Help:    "Choose a color scheme",
			Kind:    "theme",
			Timing:  "Applies immediately; launch overrides remain active",
			Options: theme.Names(),
		},
		{
			Key:     "color",
			Label:   "Color output",
			Group:   "Appearance",
			Help:    "auto respects NO_COLOR and TERM; always enables color; never disables it",
			Kind:    "enum",
			Timing:  "Applies immediately; --no-color wins",
			Options: []string{"auto", "always", "never"},
		},
		{
			Key:     "tui.default",
			Label:   "TUI by default",
			Group:   "Startup",
			Help:    "Open the TUI when running roscope by itself in a terminal",
			Kind:    "bool",
			Timing:  "Next terminal launch",
			Options: []string{"true", "false"},
		},
		{
			Key:     "metrics_interval",
			Label:   "Metrics poll interval",
			Group:   "Telemetry & Graphs",
			Help:    "How often live RouterOS graphs poll telemetry; off disables polling",
			Kind:    "enum",
			Timing:  "Applies immediately in Graphs tab",
			Options: []string{"1s", "2s", "5s", "10s", "off"},
		},
	}
}

// LookupSetting finds a setting descriptor by canonical key or hyphenated alias (e.g. tui-default).
func LookupSetting(key string) (Setting, bool) {
	normKey := normalizeKey(key)
	for _, s := range Settings() {
		if s.Key == normKey {
			return s, true
		}
	}
	return Setting{}, false
}

func normalizeKey(key string) string {
	k := strings.ToLower(strings.TrimSpace(key))
	switch k {
	case "tui-default":
		return "tui.default"
	case "metrics-interval":
		return "metrics_interval"
	}
	return k
}

// Preferences holds resolved UI preferences.
type Preferences struct {
	Color           string `yaml:"color" json:"color"`
	Theme           string `yaml:"theme" json:"theme"`
	TUIDefault      bool   `yaml:"tui_default" json:"tui_default"`
	MetricsInterval string `yaml:"metrics_interval" json:"metrics_interval"`
}

// Defaults returns the built-in UI defaults (never any network inventory).
func Defaults() Preferences {
	return Preferences{
		Color:           DefaultColor,
		Theme:           DefaultTheme,
		TUIDefault:      DefaultTUIDefault,
		MetricsInterval: DefaultMetricsInterval,
	}
}

// Override records a CLI flag or environment variable masking a saved setting.
type Override struct {
	Key    string
	Value  any
	Source string
}

// StoredValue captures whether a setting is explicitly written in YAML and its value.
type StoredValue struct {
	Present bool
	Value   any
}

// Snapshot is the complete read view of saved, effective, and source-attributed UI preferences.
type Snapshot struct {
	Path       string
	FileExists bool
	File       Preferences
	Effective  Preferences
	Stored     map[string]StoredValue
	Sources    map[string]string
	Overrides  []Override
}

// SelectedPath resolves --config, then ROSCOPE_CONFIG, then XDG_CONFIG_HOME/roscope/config.yaml.
func SelectedPath(flagPath string, getenv func(string) string) (path string, explicit bool, err error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if strings.TrimSpace(flagPath) != "" {
		return expandPath(flagPath, getenv), true, nil
	}
	if envPath := strings.TrimSpace(getenv("ROSCOPE_CONFIG")); envPath != "" {
		return expandPath(envPath, getenv), true, nil
	}
	dir := strings.TrimSpace(getenv("XDG_CONFIG_HOME"))
	if dir == "" || !filepath.IsAbs(dir) {
		home := strings.TrimSpace(getenv("HOME"))
		if home == "" {
			if h, herr := os.UserHomeDir(); herr == nil {
				home = h
			}
		}
		if home == "" {
			return "", false, fmt.Errorf("%w: specify --config FILE or set HOME", roscope.ErrInvalidOption)
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "roscope", "config.yaml"), false, nil
}

func expandPath(p string, getenv func(string) string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home := ""
		if getenv != nil {
			home = getenv("HOME")
		}
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		if home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, strings.TrimPrefix(p, "~/"))
		}
	}
	return p
}

// EnvironmentOverrides reads ROSCOPE_COLOR, ROSCOPE_THEME, and ROSCOPE_METRICS_INTERVAL from getenv.
func EnvironmentOverrides(getenv func(string) string) []Override {
	if getenv == nil {
		getenv = os.Getenv
	}
	var out []Override
	if v := strings.TrimSpace(getenv("ROSCOPE_THEME")); v != "" {
		out = append(out, Override{Key: "theme", Value: v, Source: "env ROSCOPE_THEME"})
	}
	if v := strings.TrimSpace(getenv("ROSCOPE_COLOR")); v != "" {
		out = append(out, Override{Key: "color", Value: v, Source: "env ROSCOPE_COLOR"})
	}
	if v := strings.TrimSpace(getenv("ROSCOPE_METRICS_INTERVAL")); v != "" {
		out = append(out, Override{Key: "metrics_interval", Value: v, Source: "env ROSCOPE_METRICS_INTERVAL"})
	}
	return out
}

// ParseValue parses and validates a string value for a supported setting key.
func ParseValue(key, text string) (any, error) {
	k := normalizeKey(key)
	val := strings.TrimSpace(text)
	switch k {
	case "color":
		switch val {
		case "auto", "always", "never":
			return val, nil
		default:
			return nil, fmt.Errorf("%w: invalid color %q (expected auto, always, or never)", roscope.ErrInvalidOption, text)
		}
	case "theme":
		s, ok := theme.Lookup(val)
		if !ok {
			return nil, fmt.Errorf("%w: unknown theme %q (run 'roscope config theme list' to see available themes)", roscope.ErrInvalidOption, text)
		}
		return s.ID, nil
	case "tui.default":
		b, err := strconv.ParseBool(strings.ToLower(val))
		if err != nil {
			return nil, fmt.Errorf("%w: invalid boolean %q for tui.default (expected true or false)", roscope.ErrInvalidOption, text)
		}
		return b, nil
	case "metrics_interval":
		switch strings.ToLower(val) {
		case "1s", "2s", "5s", "10s", "off":
			return strings.ToLower(val), nil
		default:
			return nil, fmt.Errorf("%w: invalid metrics_interval %q (expected 1s, 2s, 5s, 10s, or off)", roscope.ErrInvalidOption, text)
		}
	default:
		return nil, fmt.Errorf("%w: unknown setting %q", roscope.ErrInvalidOption, key)
	}
}

// ValueText formats a typed preference value as a string.
func ValueText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

// Get extracts one preference value by key.
func (p Preferences) Get(key string) (any, error) {
	switch normalizeKey(key) {
	case "color":
		return p.Color, nil
	case "theme":
		return p.Theme, nil
	case "tui.default":
		return p.TUIDefault, nil
	case "metrics_interval":
		return p.MetricsInterval, nil
	default:
		return nil, fmt.Errorf("%w: unknown setting %q", roscope.ErrInvalidOption, key)
	}
}

func (p *Preferences) apply(key string, val any) error {
	switch normalizeKey(key) {
	case "color":
		s, ok := val.(string)
		if !ok {
			return fmt.Errorf("%w: color must be a string", roscope.ErrInvalidOption)
		}
		parsed, err := ParseValue("color", s)
		if err != nil {
			return err
		}
		p.Color = parsed.(string)
		return nil
	case "theme":
		s, ok := val.(string)
		if !ok {
			return fmt.Errorf("%w: theme must be a string", roscope.ErrInvalidOption)
		}
		parsed, err := ParseValue("theme", s)
		if err != nil {
			return err
		}
		p.Theme = parsed.(string)
		return nil
	case "tui.default":
		switch x := val.(type) {
		case bool:
			p.TUIDefault = x
			return nil
		case string:
			parsed, err := ParseValue("tui.default", x)
			if err != nil {
				return err
			}
			p.TUIDefault = parsed.(bool)
			return nil
		default:
			return fmt.Errorf("%w: tui.default must be a boolean", roscope.ErrInvalidOption)
		}
	case "metrics_interval":
		s, ok := val.(string)
		if !ok {
			return fmt.Errorf("%w: metrics_interval must be a string", roscope.ErrInvalidOption)
		}
		parsed, err := ParseValue("metrics_interval", s)
		if err != nil {
			return err
		}
		p.MetricsInterval = parsed.(string)
		return nil
	default:
		return fmt.Errorf("%w: unknown setting %q", roscope.ErrInvalidOption, key)
	}
}

// Inspect reads UI preferences from path (falling back to defaults if path does not exist)
// and applies overrides in precedence order.
func Inspect(path string, overrides []Override) (Snapshot, error) {
	snap := Snapshot{
		Path:      path,
		File:      Defaults(),
		Effective: Defaults(),
		Stored:    map[string]StoredValue{},
		Sources:   map[string]string{},
		Overrides: append([]Override(nil), overrides...),
	}
	for _, s := range Settings() {
		snap.Stored[s.Key] = StoredValue{}
		snap.Sources[s.Key] = "default"
	}

	if path != "" {
		data, err := os.ReadFile(path)
		if err == nil {
			snap.FileExists = true
			if err := extractPreferencesFromYAML(data, &snap); err != nil {
				return snap, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return snap, err
		}
	}

	snap.Effective = snap.File
	for _, ov := range overrides {
		if err := snap.Effective.apply(ov.Key, ov.Value); err != nil {
			return snap, fmt.Errorf("%s: %w", ov.Source, err)
		}
		snap.Sources[normalizeKey(ov.Key)] = ov.Source
	}
	return snap, nil
}

// InspectBestEffort resolves UI preferences without failing on a malformed YAML file,
// so --help, parse errors, and `config edit` repair always remain usable.
func InspectBestEffort(path string, overrides []Override) Snapshot {
	snap, err := Inspect(path, overrides)
	if err == nil {
		return snap
	}
	fallback := Snapshot{
		Path:      path,
		File:      Defaults(),
		Effective: Defaults(),
		Stored:    map[string]StoredValue{},
		Sources:   map[string]string{},
		Overrides: append([]Override(nil), overrides...),
	}
	for _, s := range Settings() {
		fallback.Stored[s.Key] = StoredValue{}
		fallback.Sources[s.Key] = "default"
	}
	for _, ov := range overrides {
		if aerr := fallback.Effective.apply(ov.Key, ov.Value); aerr == nil {
			fallback.Sources[normalizeKey(ov.Key)] = ov.Source
		}
	}
	return fallback
}

func extractPreferencesFromYAML(data []byte, snap *Snapshot) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("%w: config %s: YAML: %v", roscope.ErrInvalidOption, snap.Path, err)
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	root := doc.Content[0]
	if n := findMapValue(root, "color"); n != nil {
		var v string
		if err := n.Decode(&v); err != nil {
			return fmt.Errorf("%w: config %s: color: %v", roscope.ErrInvalidOption, snap.Path, err)
		}
		if err := snap.File.apply("color", v); err != nil {
			return fmt.Errorf("config %s: %w", snap.Path, err)
		}
		snap.Stored["color"] = StoredValue{Present: true, Value: snap.File.Color}
		snap.Sources["color"] = "file"
	}
	if n := findMapValue(root, "theme"); n != nil {
		var v string
		if err := n.Decode(&v); err != nil {
			return fmt.Errorf("%w: config %s: theme: %v", roscope.ErrInvalidOption, snap.Path, err)
		}
		if err := snap.File.apply("theme", v); err != nil {
			return fmt.Errorf("config %s: %w", snap.Path, err)
		}
		snap.Stored["theme"] = StoredValue{Present: true, Value: snap.File.Theme}
		snap.Sources["theme"] = "file"
	}
	if tuiNode := findMapValue(root, "tui"); tuiNode != nil && tuiNode.Kind == yaml.MappingNode {
		if n := findMapValue(tuiNode, "default"); n != nil {
			var v bool
			if err := n.Decode(&v); err != nil {
				return fmt.Errorf("%w: config %s: tui.default: %v", roscope.ErrInvalidOption, snap.Path, err)
			}
			snap.File.TUIDefault = v
			snap.Stored["tui.default"] = StoredValue{Present: true, Value: v}
			snap.Sources["tui.default"] = "file"
		}
	}
	if n := findMapValue(root, "metrics_interval"); n != nil {
		var v string
		if err := n.Decode(&v); err != nil {
			return fmt.Errorf("%w: config %s: metrics_interval: %v", roscope.ErrInvalidOption, snap.Path, err)
		}
		if err := snap.File.apply("metrics_interval", v); err != nil {
			return fmt.Errorf("config %s: %w", snap.Path, err)
		}
		snap.Stored["metrics_interval"] = StoredValue{Present: true, Value: snap.File.MetricsInterval}
		snap.Sources["metrics_interval"] = "file"
	}
	return nil
}

// Change updates or unsets one UI preference in an existing YAML policy file using
// comment-preserving node edits, full-document validation, file locking, and atomic replacement.
func Change(ctx context.Context, path, key, text string, unset bool, expected *StoredValue, overrides []Override) (Snapshot, error) {
	normKey := normalizeKey(key)
	if _, ok := LookupSetting(normKey); !ok {
		return Snapshot{}, fmt.Errorf("%w: unknown setting %q", roscope.ErrInvalidOption, key)
	}
	var parsed any
	if !unset {
		var err error
		parsed, err = ParseValue(normKey, text)
		if err != nil {
			return Snapshot{}, err
		}
	}

	target, err := resolveSymlinkTarget(path)
	if err != nil {
		return Snapshot{}, err
	}
	if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
		return Snapshot{}, fmt.Errorf("%w: no configuration at %s. Run 'roscope setup' first before saving preferences", roscope.ErrInvalidOption, path)
	} else if err != nil {
		return Snapshot{}, err
	}

	var result Snapshot
	err = withFileLock(ctx, target, func() error {
		origBytes, err := os.ReadFile(target)
		if err != nil {
			return err
		}
		origHash := sha256.Sum256(origBytes)
		if _, err := roscope.ParseConfig(origBytes); err != nil {
			return fmt.Errorf("cannot update invalid config %s (use 'roscope config edit' to repair): %w", path, err)
		}

		curSnap, err := Inspect(target, overrides)
		if err != nil {
			return err
		}
		old := curSnap.Stored[normKey]
		if expected != nil && (expected.Present != old.Present || !reflect.DeepEqual(expected.Value, old.Value)) {
			return ErrChanged
		}
		if unset && !old.Present {
			result = curSnap
			result.Path = path
			return nil
		}
		if !unset && old.Present && reflect.DeepEqual(old.Value, parsed) {
			result = curSnap
			result.Path = path
			return nil
		}

		updatedBytes, err := editYAMLPreference(origBytes, normKey, parsed, unset)
		if err != nil {
			return err
		}
		if _, err := roscope.ParseConfig(updatedBytes); err != nil {
			return fmt.Errorf("updated configuration failed validation: %w", err)
		}

		// Re-check original bytes haven't changed while computing candidate.
		checkBytes, err := os.ReadFile(target)
		if err != nil {
			return err
		}
		if sha256.Sum256(checkBytes) != origHash {
			return ErrChanged
		}

		if err := atomicWritePrivate(target, updatedBytes); err != nil {
			return err
		}
		result, err = Inspect(target, overrides)
		result.Path = path
		return err
	})
	return result, err
}

// ImportCert reads raw PEM/DER certificate bytes, validates X.509 certificate(s) while rejecting
// any private key material, and stores the normalized base64 PEM inline in the named RouterOS
// input's tls_cert_b64 field using comment-preserving atomic YAML writes.
func ImportCert(ctx context.Context, path, inputName string, certData []byte) ([]*x509.Certificate, error) {
	b64, certs, err := roscope.ImportCertBytes(certData)
	if err != nil {
		return nil, err
	}
	target, err := resolveSymlinkTarget(path)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: no configuration at %s. Run 'roscope setup' first", roscope.ErrInvalidOption, path)
	} else if err != nil {
		return nil, err
	}

	err = withFileLock(ctx, target, func() error {
		origBytes, err := os.ReadFile(target)
		if err != nil {
			return err
		}
		origHash := sha256.Sum256(origBytes)
		cfg, err := roscope.ParseConfig(origBytes)
		if err != nil {
			return fmt.Errorf("cannot import cert into invalid config %s (use 'roscope config edit' to repair): %w", path, err)
		}
		var found bool
		for _, in := range cfg.Inputs() {
			if in.Name == inputName {
				if in.Type != roscope.InputRouterOSAPI && in.Type != roscope.InputRouterOSREST {
					return fmt.Errorf("%w: input %q is type %q (certificate import applies to routeros-api or routeros-rest inputs)", roscope.ErrInvalidOption, inputName, in.Type)
				}
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: input %q not found in %s", roscope.ErrInvalidOption, inputName, path)
		}

		updatedBytes, err := editYAMLInputCert(origBytes, inputName, b64)
		if err != nil {
			return err
		}
		if _, err := roscope.ParseConfig(updatedBytes); err != nil {
			return fmt.Errorf("updated configuration failed validation: %w", err)
		}
		checkBytes, err := os.ReadFile(target)
		if err != nil {
			return err
		}
		if sha256.Sum256(checkBytes) != origHash {
			return ErrChanged
		}
		return atomicWritePrivate(target, updatedBytes)
	})
	if err != nil {
		return nil, err
	}
	return certs, nil
}

// RenderEffective returns the effective configuration (policy + resolved UI preferences)
// in parseable YAML or JSON without expanding credential references.
func RenderEffective(path string, overrides []Override, asJSON bool, terminalDark bool) ([]byte, error) {
	snap, err := Inspect(path, overrides)
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	var rawMap map[string]any
	if snap.FileExists {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if _, err := roscope.ParseConfig(data); err != nil {
			return nil, err
		}
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return nil, err
		}
		if err := yaml.Unmarshal(data, &rawMap); err != nil {
			return nil, err
		}
	} else {
		rawMap = map[string]any{}
		doc = yaml.Node{
			Kind:    yaml.DocumentNode,
			Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}},
		}
	}

	if asJSON {
		rawMap["color"] = snap.Effective.Color
		rawMap["theme"] = snap.Effective.Theme
		rawMap["metrics_interval"] = snap.Effective.MetricsInterval
		tuiMap, _ := rawMap["tui"].(map[string]any)
		if tuiMap == nil {
			tuiMap = map[string]any{}
		}
		tuiMap["default"] = snap.Effective.TUIDefault
		rawMap["tui"] = tuiMap
		b, err := json.MarshalIndent(rawMap, "", "  ")
		if err != nil {
			return nil, err
		}
		return append(b, '\n'), nil
	}

	root := doc.Content[0]
	setMapScalar(root, "color", "!!str", snap.Effective.Color)
	setMapScalar(root, "theme", "!!str", snap.Effective.Theme)
	setMapScalar(root, "metrics_interval", "!!str", snap.Effective.MetricsInterval)
	tuiNode := findMapValue(root, "tui")
	if tuiNode == nil {
		tuiNode = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "tui"},
			tuiNode,
		)
	}
	setMapScalar(tuiNode, "default", "!!bool", strconv.FormatBool(snap.Effective.TUIDefault))

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if snap.Effective.Theme == theme.Default {
		variant := theme.ResolveDefaultID(snap.Effective.Theme, terminalDark)
		out = append([]byte("# Resolved theme: "+variant+"\n"), out...)
	}
	return out, nil
}

// EditFile opens a private draft copy of path in an external editor, validates the full draft
// via roscope.ParseConfig before replacing the original, and retains a recovery draft on error.
func EditFile(ctx context.Context, path string, launchEditor func(draftPath string) error) error {
	target, err := resolveSymlinkTarget(path)
	if err != nil {
		return err
	}
	var origBytes []byte
	var origHash [32]byte
	var existed bool
	if data, err := os.ReadFile(target); err == nil {
		origBytes = data
		origHash = sha256.Sum256(data)
		existed = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	draft, err := os.CreateTemp(dir, ".roscope-edit-*.yaml")
	if err != nil {
		return err
	}
	draftPath := draft.Name()
	if err := draft.Chmod(0o600); err != nil {
		_ = draft.Close()
		_ = os.Remove(draftPath)
		return err
	}
	if len(origBytes) > 0 {
		if _, err := draft.Write(origBytes); err != nil {
			_ = draft.Close()
			_ = os.Remove(draftPath)
			return err
		}
	}
	if err := draft.Close(); err != nil {
		_ = os.Remove(draftPath)
		return err
	}

	if err := launchEditor(draftPath); err != nil {
		return fmt.Errorf("editor failed (recovery draft retained at %s): %w", draftPath, err)
	}
	editedBytes, err := os.ReadFile(draftPath)
	if err != nil {
		return fmt.Errorf("read edited draft %s: %w", draftPath, err)
	}
	if existed && bytes.Equal(origBytes, editedBytes) {
		_ = os.Remove(draftPath)
		return nil
	}
	if _, err := roscope.ParseConfig(editedBytes); err != nil {
		return fmt.Errorf("validation failed (recovery draft retained at %s): %w", draftPath, err)
	}

	err = withFileLock(ctx, target, func() error {
		if existed {
			cur, rerr := os.ReadFile(target)
			if rerr != nil {
				return fmt.Errorf("original config changed or removed (recovery draft retained at %s): %w", draftPath, rerr)
			}
			if sha256.Sum256(cur) != origHash {
				return fmt.Errorf("%w (recovery draft retained at %s)", ErrChanged, draftPath)
			}
		}
		return atomicWritePrivate(target, editedBytes)
	})
	if err != nil {
		return err
	}
	_ = os.Remove(draftPath)
	return nil
}

func editYAMLPreference(orig []byte, key string, val any, unset bool) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(orig, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%w: configuration root must be a YAML mapping", roscope.ErrInvalidOption)
	}
	root := doc.Content[0]
	if key == "tui.default" {
		tuiNode := findMapValue(root, "tui")
		if tuiNode != nil && (tuiNode.Kind == yaml.AliasNode || tuiNode.Anchor != "") {
			return nil, fmt.Errorf("%w: 'tui' uses YAML anchors/aliases; edit safely with 'roscope config edit'", roscope.ErrInvalidOption)
		}
		if unset {
			if tuiNode != nil && tuiNode.Kind == yaml.MappingNode {
				defNode := findMapValue(tuiNode, "default")
				if defNode != nil && (defNode.Kind == yaml.AliasNode || defNode.Anchor != "") {
					return nil, fmt.Errorf("%w: 'tui.default' uses YAML anchors/aliases; edit safely with 'roscope config edit'", roscope.ErrInvalidOption)
				}
				deleteMapKey(tuiNode, "default")
				if len(tuiNode.Content) == 0 {
					deleteMapKey(root, "tui")
				}
			}
		} else {
			if tuiNode == nil {
				tuiNode = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
				insertTopPreference(root, "tui", tuiNode)
			} else if tuiNode.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("%w: 'tui' is not a mapping; edit with 'roscope config edit'", roscope.ErrInvalidOption)
			}
			defNode := findMapValue(tuiNode, "default")
			if defNode != nil && (defNode.Kind == yaml.AliasNode || defNode.Anchor != "") {
				return nil, fmt.Errorf("%w: 'tui.default' uses YAML anchors/aliases; edit safely with 'roscope config edit'", roscope.ErrInvalidOption)
			}
			setMapScalar(tuiNode, "default", "!!bool", strconv.FormatBool(val.(bool)))
		}
	} else {
		existing := findMapValue(root, key)
		if existing != nil && (existing.Kind == yaml.AliasNode || existing.Anchor != "") {
			return nil, fmt.Errorf("%w: %q uses YAML anchors/aliases; edit safely with 'roscope config edit'", roscope.ErrInvalidOption, key)
		}
		if unset {
			deleteMapKey(root, key)
		} else {
			if existing != nil {
				existing.Kind = yaml.ScalarNode
				existing.Tag = "!!str"
				existing.Value = val.(string)
			} else {
				insertTopPreference(root, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: val.(string)})
			}
		}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func editYAMLInputCert(orig []byte, inputName, certB64 string) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(orig, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%w: configuration root must be a YAML mapping", roscope.ErrInvalidOption)
	}
	inputsNode := findMapValue(doc.Content[0], "inputs")
	if inputsNode == nil || inputsNode.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%w: inputs sequence not found", roscope.ErrInvalidOption)
	}
	updated := false
	for _, item := range inputsNode.Content {
		if item.Kind == yaml.AliasNode {
			return nil, fmt.Errorf("%w: input entry uses a YAML alias; edit with 'roscope config edit'", roscope.ErrInvalidOption)
		}
		if item.Kind != yaml.MappingNode {
			continue
		}
		nameNode := findMapValue(item, "name")
		if nameNode != nil && nameNode.Value == inputName {
			if existing := findMapValue(item, "tls_cert_b64"); existing != nil && (existing.Kind == yaml.AliasNode || existing.Anchor != "") {
				return nil, fmt.Errorf("%w: tls_cert_b64 uses YAML anchors/aliases; edit with 'roscope config edit'", roscope.ErrInvalidOption)
			}
			setMapScalar(item, "tls_cert_b64", "!!str", certB64)
			updated = true
			break
		}
	}
	if !updated {
		return nil, fmt.Errorf("%w: input %q not found in YAML", roscope.ErrInvalidOption, inputName)
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func findMapValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func setMapScalar(m *yaml.Node, key, tag, val string) {
	if existing := findMapValue(m, key); existing != nil {
		existing.Kind = yaml.ScalarNode
		existing.Tag = tag
		existing.Value = val
		return
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: val},
	)
}

func deleteMapKey(m *yaml.Node, key string) {
	if m == nil || m.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

// insertTopPreference places UI keys right after "version" when present so config stays neat.
func insertTopPreference(root *yaml.Node, key string, val *yaml.Node) {
	kNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "version" {
			pos := i + 2
			tail := append([]*yaml.Node{kNode, val}, root.Content[pos:]...)
			root.Content = append(root.Content[:pos], tail...)
			return
		}
	}
	root.Content = append(root.Content, kNode, val)
}

func resolveSymlinkTarget(path string) (string, error) {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved, nil
	}
	dir := filepath.Dir(path)
	if resolvedDir, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Join(resolvedDir, filepath.Base(path)), nil
	}
	return path, nil
}

func withFileLock(ctx context.Context, target string, fn func() error) error {
	lockPath := filepath.Join(filepath.Dir(target), "."+filepath.Base(target)+".lock")
	deadline := time.Now().Add(5 * time.Second)
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			defer os.Remove(lockPath)
			return fn()
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for config lock %s", lockPath)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func atomicWritePrivate(target string, data []byte) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".roscope-cfg-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	n, err := tmp.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmpName, target)
}
