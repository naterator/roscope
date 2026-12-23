// Package theme provides the 39 color schemes and 2 aliases from naterator/notes 1.3.6,
// preserving palette names, groupings, priority order, default light/dark resolution,
// hue suppression, and terminal color-depth conversion.
//
// Palette credits: naterator/notes 1.3.6 (5ad8a79) and naterator/qbitctl 1.4.1 (8842804).
package theme

import (
	"os"
	"strconv"
	"strings"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

const (
	Default        = "default"
	DefaultDarkID  = "default-dark"
	DefaultLightID = "default-light"
	ArcticID       = "arctic"
)

type Palette struct {
	Field, Key                                                   string
	Base, Surface, Text, Muted, Border, Selection, SelectionText string
	Accent, Success, Warning, Error                              string
	ScrimBG, ScrimFG                                             string
}

type Scheme struct {
	ID, Name, Description, Kind string
	Hues                        bool
	Palette                     Palette
}

// Canvas is the effective main surface background for this scheme.
// Light schemes and schemes with a Field use Base; older dark schemes without a Field use Surface.
func (s Scheme) Canvas() string {
	if s.Palette.Field != "" || s.Kind == "light" {
		return s.Palette.Base
	}
	return s.Palette.Surface
}

// Panel is the effective secondary panel/card background for this scheme.
func (s Scheme) Panel() string {
	if s.Palette.Field != "" || s.Kind == "light" {
		return s.Palette.Surface
	}
	return s.Palette.Base
}

// Field is the effective input/search field background, falling back to Panel.
func (s Scheme) Field() string {
	if s.Palette.Field != "" {
		return s.Palette.Field
	}
	return s.Panel()
}

// KeyColor returns the effective key-hint color, falling back to Muted when Key is absent.
func (s Scheme) KeyColor() string {
	if s.Palette.Key != "" {
		return s.Palette.Key
	}
	return s.Palette.Muted
}

// ScrimBackground returns the dimmed backdrop color used behind floating overlays.
// Palettes with an explicit calibrated scrim (qbitctl-origin schemes) use it
// verbatim; other schemes derive a shaded canvas (~25% darker for dark themes,
// ~12% darker for light themes). terminal-native returns "" to inherit terminal colors.
func (s Scheme) ScrimBackground() string {
	if s.ID == "terminal-native" || s.Kind == "terminal" {
		return ""
	}
	if s.Palette.ScrimBG != "" {
		return s.Palette.ScrimBG
	}
	r, g, b, ok := parseHexColor(s.Canvas())
	if !ok {
		return ""
	}
	factor := 0.75
	if s.Kind == "light" {
		factor = 0.88
	}
	return formatHexColor(
		scaleHexChannel(r, factor),
		scaleHexChannel(g, factor),
		scaleHexChannel(b, factor),
	)
}

// ScrimForeground returns the dimmed foreground color paired with ScrimBackground.
// Palettes with an explicit calibrated value use it verbatim; other schemes dim
// Muted for readability against the derived scrim backdrop. terminal-native returns "".
func (s Scheme) ScrimForeground() string {
	if s.ID == "terminal-native" || s.Kind == "terminal" {
		return ""
	}
	if s.Palette.ScrimFG != "" {
		return s.Palette.ScrimFG
	}
	muted := s.Palette.Muted
	if muted == "" {
		muted = s.Palette.Text
	}
	mr, mg, mb, ok := parseHexColor(muted)
	if !ok {
		return ""
	}
	if s.Kind == "light" {
		return formatHexColor(
			scaleHexChannel(mr, 0.92),
			scaleHexChannel(mg, 0.92),
			scaleHexChannel(mb, 0.92),
		)
	}
	br, bg, bb, ok := parseHexColor(s.ScrimBackground())
	if !ok {
		return ""
	}
	const mutedWeight = 0.65
	const bgWeight = 1.0 - mutedWeight
	return formatHexColor(
		blendHexChannel(mr, br, mutedWeight, bgWeight),
		blendHexChannel(mg, bg, mutedWeight, bgWeight),
		blendHexChannel(mb, bb, mutedWeight, bgWeight),
	)
}

func parseHexColor(value string) (r, g, b uint8, ok bool) {
	value = strings.TrimSpace(value)
	if len(value) != 7 || value[0] != '#' {
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(value[1:], 16, 24)
	if err != nil {
		return 0, 0, 0, false
	}
	return uint8(v >> 16), uint8(v >> 8), uint8(v), true
}

func formatHexColor(r, g, b uint8) string {
	const digits = "0123456789ABCDEF"
	out := [7]byte{'#', digits[r>>4], digits[r&0x0F], digits[g>>4], digits[g&0x0F], digits[b>>4], digits[b&0x0F]}
	return string(out[:])
}

func scaleHexChannel(v uint8, factor float64) uint8 {
	return uint8(float64(v)*factor + 0.5)
}

func blendHexChannel(a, b uint8, weightA, weightB float64) uint8 {
	return uint8(float64(a)*weightA + float64(b)*weightB + 0.5)
}

var defaultDarkVariant = Scheme{
	ID:          DefaultDarkID,
	Name:        "Default Dark",
	Description: "Glow-inspired: bright headings on charcoal",
	Kind:        "dark",
	Hues:        true,
	Palette: Palette{
		Base:          "#1A1D23",
		Surface:       "#23262D",
		Field:         "#1F2228",
		Text:          "#D0D0D0",
		Muted:         "#8A8F99",
		Border:        "#3A404C",
		Selection:     "#2A3352",
		SelectionText: "#F2F4FA",
		Accent:        "#5F87FF",
		Key:           "#00AFFF",
		Success:       "#5FD787",
		Warning:       "#FFAF5F",
		Error:         "#FF5F87",
	},
}

var defaultLightVariant = Scheme{
	ID:          DefaultLightID,
	Name:        "Default Light",
	Description: "Glow-inspired: deep blue headings on paper",
	Kind:        "light",
	Hues:        true,
	Palette: Palette{
		Base:          "#FAFAFA",
		Surface:       "#EFF0F2",
		Field:         "#F4F5F7",
		Text:          "#262626",
		Muted:         "#5F6670",
		Border:        "#C6CAD1",
		Selection:     "#D0DAF5",
		SelectionText: "#1A1D23",
		Accent:        "#005FD7",
		Key:           "#005F87",
		Success:       "#007A4D",
		Warning:       "#9E5500",
		Error:         "#D7005F",
	},
}

var arcticVariant = qbitctlScheme(
	ArcticID, "Arctic", "Arctic blue-gray, the previous default",
	"#2E3440", "#3B4252", "#343C4C", "#ECEFF4", "#AAB4C3",
	"#8FBCBB", "#88C0D0", "#4C566A", "#1F2D37", "#8FBCBB",
	"#FF8F9C", "#EBCB8B", "#242933", "#6E798D",
)

var schemesHistory = Palette{
	Base: "#1e1e2e", Surface: "#313244", Text: "#cdd6f4", Muted: "#a6adc8",
	Border: "#6c7086", Selection: "#45475a", SelectionText: "#cdd6f4",
	Accent: "#cba6f7", Success: "#a6e3a1", Warning: "#f9e2af", Error: "#f38ba8",
}

func automaticDefault(dark bool) Scheme {
	variant := defaultDarkVariant
	if !dark {
		variant = defaultLightVariant
	}
	variant.ID = Default
	variant.Name = "Default (matches terminal)"
	variant.Description = "Uses the dark or light palette for the terminal background"
	return variant
}

func qbitctlScheme(id, label, description, base, panel, field, text, muted, accent, key, rule, selectedText, selected, failure, warning, scrimBG, scrimFG string) Scheme {
	kind, success := "dark", "#A6E3A1"
	hues := id != "mono" && id != "terminal"
	if id == "paper" {
		kind, success = "light", "#326745"
	}
	return Scheme{ID: id, Name: label, Description: description, Kind: kind, Hues: hues, Palette: Palette{
		Base: base, Surface: panel, Field: field, Text: text, Muted: muted, Border: rule,
		Selection: selected, SelectionText: selectedText, Accent: accent, Key: key,
		Success: success, Warning: warning, Error: failure,
		ScrimBG: scrimBG, ScrimFG: scrimFG,
	}}
}

// Exact Notes 1.3.6 priority order (39 schemes).
var schemes = []Scheme{
	automaticDefault(true),
	defaultDarkVariant,
	defaultLightVariant,
	arcticVariant,
	qbitctlScheme("ocean", "Ocean", "Deep blue with bright cyan accents", "#0B1220", "#17233A", "#111D32", "#E5F2FF", "#8EA6C2", "#67E8F9", "#7DD3FC", "#355175", "#07121D", "#67E8F9", "#FB7185", "#FBCB7A", "#070B14", "#637D9D"),
	qbitctlScheme("forest", "Forest", "Calm green terminal garden", "#0D1B16", "#17352A", "#122920", "#E8F5EC", "#98BCA7", "#7EE2A8", "#9BE7C2", "#3A6D55", "#092017", "#7EE2A8", "#FF9E9E", "#F6D487", "#09130F", "#648E78"),
	qbitctlScheme("amber", "Amber", "Warm gold on dark brown", "#1F1710", "#382818", "#2B2116", "#FFF3DD", "#BDAE99", "#F4C95D", "#FFD89A", "#715531", "#2A1B06", "#F4C95D", "#FF9B8F", "#FFD17A", "#150E08", "#8B7558"),
	qbitctlScheme("rose", "Rose", "Soft rose and plum", "#21141C", "#3B2431", "#2D1C27", "#FFF0F6", "#C2A6B5", "#F5A3C7", "#FFBCD8", "#70415C", "#29101E", "#F5A3C7", "#FF9B9B", "#FFD39A", "#160C12", "#91677D"),
	qbitctlScheme("violet", "Violet", "Purple surfaces with cool highlights", "#171424", "#2A2140", "#211B35", "#F3EEFF", "#B1A6CB", "#C4A7FF", "#B8D5FF", "#5F4C89", "#21143B", "#C4A7FF", "#FF9FAA", "#FFDA8A", "#100C1A", "#80729F"),
	qbitctlScheme("mono", "Monochrome", "Quiet grayscale with clear hierarchy", "#181A1F", "#2C3038", "#22262D", "#F2F4F7", "#AEB5C0", "#D3DBE6", "#FFFFFF", "#5C6472", "#1A1D23", "#D3DBE6", "#FFB4B4", "#E9C98E", "#101216", "#727A88"),
	qbitctlScheme("tookie", "Tookie", "qbitctl's original palette", "#1D2531", "#334155", "#242F3F", "#E9EEF5", "#AFBCCD", "#85D7C8", "#9AC8FF", "#536478", "#102A2D", "#92DACD", "#FFAEA9", "#FFD18E", "#151C26", "#718195"),
	qbitctlScheme("dracula", "Dracula", "High-contrast purple night", "#1E1F29", "#282A36", "#232532", "#F8F8F2", "#A9A9B7", "#8BE9FD", "#BD93F9", "#6272A4", "#21142E", "#BD93F9", "#FF6E6E", "#FFB86C", "#15161E", "#687091"),
	qbitctlScheme("solarized", "Solarized", "Classic teal and gold", "#002B36", "#073642", "#06313C", "#EEE8D5", "#93A1A1", "#5FD7CB", "#6CC3FF", "#586E75", "#002B36", "#B58900", "#FF6B66", "#F0C674", "#001F27", "#657B83"),
	qbitctlScheme("gruvbox", "Gruvbox", "Earthy retro terminal colors", "#282828", "#3C3836", "#32302F", "#EBDBB2", "#D5C4A1", "#8EC07C", "#A8C9E8", "#665C54", "#282828", "#FABD2F", "#FF9280", "#FE8019", "#1D2021", "#928374"),
	qbitctlScheme("catppuccin", "Catppuccin", "Pastel accents on mocha", "#1E1E2E", "#313244", "#242437", "#CDD6F4", "#A6ADC8", "#94E2D5", "#89B4FA", "#585B70", "#1E1E2E", "#CBA6F7", "#F38BA8", "#F9E2AF", "#11111B", "#7F849C"),
	qbitctlScheme("high-contrast", "High contrast", "Maximum separation for accessibility", "#000000", "#1A1A1A", "#0E0E0E", "#FFFFFF", "#D0D0D0", "#00FFB3", "#4DB8FF", "#777777", "#000000", "#00FFB3", "#FF5F56", "#FFD75F", "#000000", "#999999"),
	qbitctlScheme("paper", "Paper", "Light parchment with ink-blue accents", "#F4F1EA", "#E7E1D7", "#F0ECE4", "#252525", "#4E4A45", "#00645B", "#005FA8", "#B6AEA2", "#FFFFFF", "#00645B", "#A62828", "#8A5A00", "#D2CDC4", "#5C5852"),
	qbitctlScheme("midnight", "Midnight", "Nearly black with electric cyan", "#0A0F1C", "#111A2E", "#0E1626", "#EBF3FF", "#8798B5", "#76E4F2", "#A9C7FF", "#2D476B", "#05131D", "#76E4F2", "#FF8F9C", "#FBD38D", "#060912", "#4E6487"),
	qbitctlScheme("terminal", "Terminal", "Green phosphor with old-school contrast", "#001B0B", "#003219", "#002610", "#B8FFCB", "#5FCB7A", "#21FF7A", "#5CFFAF", "#1B7843", "#001B0B", "#21FF7A", "#FF7777", "#E5FF77", "#001006", "#3EA064"),
	qbitctlScheme("sunset", "Sunset", "Coral light against plum", "#24151D", "#3D2333", "#2D1B28", "#FFF1E8", "#C4A2A8", "#FFB07C", "#FFCF93", "#75445A", "#2A1720", "#FFB07C", "#FF8C8C", "#FFE095", "#180D13", "#976E7B"),
	{"mocha", "Mocha", "Original Notes Mocha", "dark", true, schemesHistory},
	{"frappe", "Frappé", "Soft gray and purple", "dark", true, Palette{Base: "#303446", Surface: "#414559", Text: "#c6d0f5", Muted: "#a5adce", Border: "#737994", Selection: "#51576d", SelectionText: "#c6d0f5", Accent: "#ca9ee6", Success: "#a6d189", Warning: "#e5c890", Error: "#e78284"}},
	{"catppuccin-macchiato", "Catppuccin Macchiato", "Blue-gray and purple", "dark", true, Palette{Base: "#24273a", Surface: "#363a4f", Text: "#cad3f5", Muted: "#a5adcb", Border: "#6e738d", Selection: "#494d64", SelectionText: "#cad3f5", Accent: "#c6a0f6", Success: "#a6da95", Warning: "#eed49f", Error: "#ed8796"}},
	{"catppuccin-latte", "Catppuccin Latte", "Light pastel purple", "light", true, Palette{Base: "#eff1f5", Surface: "#ccd0da", Text: "#4c4f69", Muted: "#5c5f77", Border: "#9ca0b0", Selection: "#bcc0cc", SelectionText: "#303446", Accent: "#8839ef", Success: "#40a02b", Warning: "#df8e1d", Error: "#d20f39"}},
	{"nord", "Nord", "Cool gray and cyan", "dark", true, Palette{Base: "#2e3440", Surface: "#3b4252", Text: "#eceff4", Muted: "#d8dee9", Border: "#4c566a", Selection: "#434c5e", SelectionText: "#eceff4", Accent: "#88c0d0", Success: "#a3be8c", Warning: "#ebcb8b", Error: "#bf616a"}},
	{"gruvbox-dark", "Gruvbox Dark", "Warm charcoal and yellow", "dark", true, Palette{Base: "#282828", Surface: "#3c3836", Text: "#ebdbb2", Muted: "#bdae93", Border: "#7c6f64", Selection: "#504945", SelectionText: "#ebdbb2", Accent: "#fabd2f", Success: "#b8bb26", Warning: "#fe8019", Error: "#fb4934"}},
	{"solarized-light", "Solarized Light", "Warm ivory and blue", "light", true, Palette{Base: "#fdf6e3", Surface: "#eee8d5", Text: "#073642", Muted: "#586e75", Border: "#93a1a1", Selection: "#93a1a1", SelectionText: "#002b36", Accent: "#268bd2", Success: "#859900", Warning: "#b58900", Error: "#dc322f"}},
	{"notes-midnight", "Notes Midnight", "Deep navy and ice blue", "dark", true, Palette{Base: "#101827", Surface: "#1a2638", Text: "#e2ebf7", Muted: "#a0b3cc", Border: "#526782", Selection: "#304965", SelectionText: "#f0f6ff", Accent: "#87c5ff", Success: "#94d9b3", Warning: "#f3d18c", Error: "#ff9baf"}},
	{"graphite", "Graphite", "Neutral charcoal and silver", "dark", false, Palette{Base: "#181a1d", Surface: "#272a2f", Text: "#e4e6e9", Muted: "#adb2bb", Border: "#626975", Selection: "#414852", SelectionText: "#f5f6f8", Accent: "#c1c9d6", Success: "#a8d5b5", Warning: "#e3ca92", Error: "#eaa5a5"}},
	{"notes-ocean", "Notes Ocean", "Deep teal and turquoise", "dark", true, Palette{Base: "#0e2027", Surface: "#19323b", Text: "#d9eff0", Muted: "#9dc0c5", Border: "#4a7784", Selection: "#28505c", SelectionText: "#eaffff", Accent: "#6eddd6", Success: "#a7dfb2", Warning: "#f0d58f", Error: "#ffa8a0"}},
	{"pine", "Pine", "Forest green and sage", "dark", true, Palette{Base: "#16211b", Surface: "#26362b", Text: "#e0ecdb", Muted: "#a8bfa5", Border: "#5a795d", Selection: "#3a5140", SelectionText: "#f0fae9", Accent: "#a4d69c", Success: "#86d4ad", Warning: "#e5cf91", Error: "#f2a597"}},
	{"ember", "Ember", "Warm soot and copper", "dark", true, Palette{Base: "#241a17", Surface: "#372722", Text: "#f4e5d8", Muted: "#ceb3a0", Border: "#89614e", Selection: "#5b3b2d", SelectionText: "#fff1e6", Accent: "#ffba87", Success: "#b4d79d", Warning: "#f7d382", Error: "#ff9b8d"}},
	{"amethyst", "Amethyst", "Deep plum and lavender", "dark", true, Palette{Base: "#20192c", Surface: "#32263f", Text: "#eee2f7", Muted: "#bfaacc", Border: "#7d6491", Selection: "#503b62", SelectionText: "#f9efff", Accent: "#d1adff", Success: "#a5dcb5", Warning: "#eed29c", Error: "#f6a4be"}},
	{"notes-rose", "Notes Rose", "Burgundy and dusty pink", "dark", true, Palette{Base: "#281a23", Surface: "#3d2833", Text: "#f5e1ea", Muted: "#cba9bb", Border: "#8e647a", Selection: "#5c3b4d", SelectionText: "#fff0f6", Accent: "#f3a8cd", Success: "#b3d5ac", Warning: "#edd299", Error: "#ffa59e"}},
	{"sand", "Sand", "Warm cream and ochre", "light", true, Palette{Base: "#faf4e8", Surface: "#eee3ce", Text: "#493c2c", Muted: "#74634d", Border: "#aa9273", Selection: "#d9c49f", SelectionText: "#35291c", Accent: "#805620", Success: "#42683c", Warning: "#855413", Error: "#a23e35"}},
	{"mint", "Mint", "Pale green and deep teal", "light", true, Palette{Base: "#f0f8f2", Surface: "#dcece1", Text: "#233c32", Muted: "#506c5d", Border: "#83a68e", Selection: "#b9d7c4", SelectionText: "#19352a", Accent: "#216452", Success: "#35663b", Warning: "#805919", Error: "#a33f4b"}},
	{"blueprint", "Blueprint", "Cool white and vivid blue", "light", true, Palette{Base: "#f3f7fc", Surface: "#e0e9f5", Text: "#22364f", Muted: "#536c88", Border: "#87a3c4", Selection: "#bed2eb", SelectionText: "#18304f", Accent: "#215caa", Success: "#326745", Warning: "#835919", Error: "#ac3d50"}},
	{"terminal-native", "Terminal Native", "Inherit terminal colors", "terminal", true, Palette{}},
	{"history", "History", "Previous Notes default (Mocha)", "dark", true, schemesHistory},
}

var aliases = map[string]string{
	"catppuccin-mocha":  "mocha",
	"catppuccin-frappe": "frappe",
}

// List returns a defensive copy of all 39 themes in Notes priority order.
func List() []Scheme {
	return append([]Scheme(nil), schemes...)
}

// Names returns the 39 canonical theme IDs in priority order.
func Names() []string {
	names := make([]string, len(schemes))
	for i, s := range schemes {
		names[i] = s.ID
	}
	return names
}

// AcceptedNames returns the 39 canonical IDs plus the 2 legacy aliases.
func AcceptedNames() []string {
	return append(Names(), "catppuccin-mocha", "catppuccin-frappe")
}

// Aliases returns a copy of the legacy theme alias mapping.
func Aliases() map[string]string {
	out := make(map[string]string, len(aliases))
	for k, v := range aliases {
		out[k] = v
	}
	return out
}

// CanonicalID resolves legacy aliases to their canonical theme ID.
func CanonicalID(name string) (string, bool) {
	if s, ok := Lookup(name); ok {
		return s.ID, true
	}
	return "", false
}

// Lookup finds a scheme by canonical ID or legacy alias.
func Lookup(name string) (Scheme, bool) {
	if id, ok := aliases[name]; ok {
		name = id
	}
	for _, s := range schemes {
		if s.ID == name {
			return s, true
		}
	}
	return Scheme{}, false
}

// Get returns the palette for a scheme ID or alias, falling back to default.
func Get(name string) Palette {
	if s, ok := Lookup(name); ok {
		return s.Palette
	}
	return schemes[0].Palette
}

// ResolveDefaultID maps only the terminal-aware "default" ID to default-dark or default-light.
func ResolveDefaultID(id string, dark bool) string {
	if id != Default {
		return id
	}
	if dark {
		return DefaultDarkID
	}
	return DefaultLightID
}

// Resolve returns the effective scheme for an ID given the terminal background.
func Resolve(name string, dark bool) Scheme {
	if name != Default {
		if scheme, ok := Lookup(name); ok {
			return scheme
		}
	}
	scheme, _ := Lookup(ResolveDefaultID(Default, dark))
	return scheme
}

// Enabled determines whether ANSI styling is active for a stream.
func Enabled(mode string, terminal bool) bool {
	return EnabledWithEnv(mode, terminal, os.Getenv)
}

// EnabledWithEnv determines whether ANSI styling is active using an injectable env reader.
func EnabledWithEnv(mode string, terminal bool, env func(string) string) bool {
	if env == nil {
		env = os.Getenv
	}
	switch mode {
	case "never":
		return false
	case "always":
		return true
	default:
		return terminal && env("NO_COLOR") == "" && strings.ToLower(env("TERM")) != "dumb"
	}
}

// SwatchValues returns the ordered swatch hex colors for a scheme (omitting empty Field/Key).
func SwatchValues(scheme Scheme) []string {
	if scheme.ID == "terminal-native" {
		return nil
	}
	p := scheme.Palette
	candidates := []string{
		p.Base, p.Surface, p.Field, p.Text, p.Muted, p.Accent, p.Key,
		p.Border, p.SelectionText, p.Selection, p.Success, p.Error, p.Warning,
	}
	out := make([]string, 0, len(candidates))
	for _, v := range candidates {
		if v != "" {
			out = append(out, strings.ToUpper(v))
		}
	}
	return out
}

// FormatSwatches renders colored background blocks on color profiles or plain uppercase hex values otherwise.
func FormatSwatches(scheme Scheme, profile colorprofile.Profile) string {
	if scheme.ID == "terminal-native" {
		return "Inherits terminal colors"
	}
	values := SwatchValues(scheme)
	swatches := make([]string, 0, len(values))
	for _, value := range values {
		if profile < colorprofile.ANSI {
			swatches = append(swatches, value)
			continue
		}
		hex, err := strconv.ParseUint(strings.TrimPrefix(value, "#"), 16, 24)
		if err != nil {
			continue
		}
		swatch := ansi.Style{}.BackgroundColor(profile.Convert(ansi.RGBColor{
			R: uint8(hex >> 16), G: uint8(hex >> 8), B: uint8(hex),
		})).Styled(" ")
		swatches = append(swatches, swatch)
	}
	if profile < colorprofile.ANSI {
		return strings.Join(swatches, " ")
	}
	return strings.Join(swatches, "")
}

// StyleForeground wraps text in a foreground color adapted to the given colorprofile.
// For terminal-native, fallbackANSI is an ANSI SGR parameter (e.g. "36", "2", "31", "33", "32").
func StyleForeground(text, hexColor, fallbackANSI string, profile colorprofile.Profile, bold bool) string {
	if profile < colorprofile.ANSI || text == "" {
		return text
	}
	if hexColor == "" {
		if fallbackANSI == "" {
			return text
		}
		prefix := fallbackANSI
		if bold {
			prefix = "1;" + prefix
		}
		return "\x1b[" + prefix + "m" + text + "\x1b[0m"
	}
	hex, err := strconv.ParseUint(strings.TrimPrefix(hexColor, "#"), 16, 24)
	if err != nil {
		return text
	}
	st := ansi.Style{}.ForegroundColor(profile.Convert(ansi.RGBColor{
		R: uint8(hex >> 16), G: uint8(hex >> 8), B: uint8(hex),
	}))
	if bold {
		st = st.Bold()
	}
	return st.Styled(text)
}
