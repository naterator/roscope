//go:build !plan9

package tui

import (
	"hash/fnv"
	"image/color"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/naterator/roscope/internal/theme"
	"github.com/naterator/roscope/pkg/roscope"
)

// Theme holds semantic styling roles derived from any of the 39 Notes themes,
// terminal-native, or NO_COLOR monochrome mode.
type Theme struct {
	NoColor  bool
	SchemeID string
	Scheme   theme.Scheme
	Profile  colorprofile.Profile

	// Surface colors for the full-screen canvas and composited overlays.
	CanvasBG color.Color
	PanelBG  color.Color
	FieldBG  color.Color
	ScrimBG  color.Color
	ScrimFG  color.Color
	TextFG   color.Color

	Header     lipgloss.Style
	LiveBadge  lipgloss.Style
	PauseBadge lipgloss.Style
	Rule       lipgloss.Style
	TableHead  lipgloss.Style
	Selected   lipgloss.Style
	Muted      lipgloss.Style
	KeyHint    lipgloss.Style
	StatusBar  lipgloss.Style
	DialogBox  lipgloss.Style
	DialogHead lipgloss.Style
	Highlight  lipgloss.Style
	ErrorText  lipgloss.Style
	WarnText   lipgloss.Style
	OKText     lipgloss.Style
	AuthText   lipgloss.Style
	FlagText   lipgloss.Style
	NormalText lipgloss.Style

	// Chrome and tab styles.
	TabActive     lipgloss.Style
	TabInactive   lipgloss.Style
	PanelTitle    lipgloss.Style
	BrandIcon     lipgloss.Style
	FieldLabel    lipgloss.Style
	FieldValue    lipgloss.Style
	ModalBorder   lipgloss.Style
	StatusDotOK   lipgloss.Style
	StatusDotWarn lipgloss.Style
	StatusDotErr  lipgloss.Style

	// Charts and router identity colors.
	Charts       ChartStyleSet
	RouterColors [6]lipgloss.Style
}

// NewTheme constructs the default semantic theme, honoring NO_COLOR / monochrome mode.
func NewTheme(noColor bool) Theme {
	return BuildTheme(theme.Resolve(theme.Default, true), noColor, colorprofile.TrueColor)
}

// BuildTheme derives all semantic TUI styles from a resolved Notes theme.Scheme.
func BuildTheme(scheme theme.Scheme, noColor bool, profile colorprofile.Profile) Theme {
	if noColor || profile < colorprofile.ANSI {
		plain := lipgloss.NewStyle()
		plainCharts := ChartStyleSet{
			RX:      plain,
			TX:      plain,
			CPUOk:   plain,
			CPUWarn: plain,
			CPUCrit: plain,
			Mem:     plain,
			Flows:   plain,
			WiFi:    plain,
			WG:      plain,
			Err:     plain,
			Axis:    plain,
			Muted:   plain,
			Title:   plain,
			NoColor: true,
		}
		return Theme{
			NoColor:       true,
			SchemeID:      scheme.ID,
			Scheme:        scheme,
			Profile:       colorprofile.NoTTY,
			Header:        plain,
			LiveBadge:     plain,
			PauseBadge:    plain,
			Rule:          plain,
			TableHead:     plain,
			Selected:      plain,
			Muted:         plain,
			KeyHint:       plain,
			StatusBar:     plain,
			DialogBox:     plain,
			DialogHead:    plain,
			Highlight:     plain,
			ErrorText:     plain,
			WarnText:      plain,
			OKText:        plain,
			AuthText:      plain,
			FlagText:      plain,
			NormalText:    plain,
			TabActive:     plain,
			TabInactive:   plain,
			PanelTitle:    plain,
			BrandIcon:     plain,
			FieldLabel:    plain,
			FieldValue:    plain,
			ModalBorder:   plain,
			StatusDotOK:   plain,
			StatusDotWarn: plain,
			StatusDotErr:  plain,
			Charts:        plainCharts,
			RouterColors:  [6]lipgloss.Style{plain, plain, plain, plain, plain, plain},
		}
	}

	if scheme.Kind == "terminal" || scheme.ID == "terminal-native" {
		ansiFG := func(code string) lipgloss.Style {
			return lipgloss.NewStyle().Foreground(lipgloss.Color(code))
		}
		return Theme{
			NoColor:       false,
			SchemeID:      scheme.ID,
			Scheme:        scheme,
			Profile:       profile,
			Header:        lipgloss.NewStyle().Bold(true),
			LiveBadge:     lipgloss.NewStyle().Reverse(true).Bold(true),
			PauseBadge:    lipgloss.NewStyle().Reverse(true).Bold(true),
			Rule:          lipgloss.NewStyle().Faint(true),
			TableHead:     lipgloss.NewStyle().Bold(true),
			Selected:      lipgloss.NewStyle().Reverse(true).Bold(true),
			Muted:         lipgloss.NewStyle().Faint(true),
			KeyHint:       lipgloss.NewStyle().Bold(true),
			StatusBar:     lipgloss.NewStyle(),
			DialogBox:     lipgloss.NewStyle(),
			DialogHead:    lipgloss.NewStyle().Bold(true).Underline(true),
			Highlight:     lipgloss.NewStyle().Bold(true).Underline(true),
			ErrorText:     ansiFG("1").Bold(true),
			WarnText:      ansiFG("3").Bold(true),
			OKText:        ansiFG("2").Bold(true),
			AuthText:      ansiFG("6").Bold(true),
			FlagText:      ansiFG("1").Bold(true).Underline(true),
			NormalText:    lipgloss.NewStyle(),
			TabActive:     lipgloss.NewStyle().Reverse(true).Bold(true),
			TabInactive:   lipgloss.NewStyle().Faint(true),
			PanelTitle:    lipgloss.NewStyle().Bold(true),
			BrandIcon:     lipgloss.NewStyle().Bold(true),
			FieldLabel:    lipgloss.NewStyle().Faint(true),
			FieldValue:    lipgloss.NewStyle(),
			ModalBorder:   lipgloss.NewStyle().Faint(true),
			StatusDotOK:   ansiFG("2").Bold(true),
			StatusDotWarn: ansiFG("3").Bold(true),
			StatusDotErr:  ansiFG("1").Bold(true),
			Charts: ChartStyleSet{
				RX:      ansiFG("6"),
				TX:      ansiFG("2"),
				CPUOk:   ansiFG("2"),
				CPUWarn: ansiFG("3"),
				CPUCrit: ansiFG("1"),
				Mem:     ansiFG("5"),
				Flows:   ansiFG("6"),
				WiFi:    ansiFG("5"),
				WG:      ansiFG("6"),
				Err:     ansiFG("1"),
				Axis:    lipgloss.NewStyle().Faint(true),
				Muted:   lipgloss.NewStyle().Faint(true),
				Title:   lipgloss.NewStyle().Bold(true),
				NoColor: false,
			},
			RouterColors: [6]lipgloss.Style{
				ansiFG("6"),
				ansiFG("2"),
				ansiFG("5"),
				ansiFG("3"),
				ansiFG("4"),
				ansiFG("1"),
			},
		}
	}

	p := scheme.Palette
	c := func(hex string) lipgloss.Style {
		if hex == "" {
			return lipgloss.NewStyle()
		}
		return lipgloss.NewStyle().Foreground(lipgloss.Color(hex))
	}
	chartFG := func(hex string) lipgloss.Style {
		col := hexToColor(hex)
		if col == nil {
			return lipgloss.NewStyle()
		}
		return lipgloss.NewStyle().Foreground(col)
	}

	keyHex := scheme.KeyColor()
	if keyHex == "" {
		keyHex = p.Accent
	}
	panelBg := scheme.Panel()
	fieldBg := scheme.Field()
	selBg := p.Selection
	selFg := p.SelectionText
	if selFg == "" {
		selFg = p.Text
	}

	liveBg := p.Success
	liveFg := p.Base
	if scheme.Kind == "light" {
		liveFg = "#FFFFFF"
	}
	pauseBg := p.Warning
	pauseFg := p.Base
	if scheme.Kind == "light" {
		pauseFg = "#FFFFFF"
	}

	// Preserve Notes' hue suppression for mono, graphite, and terminal.
	authStyle := c(p.Accent).Bold(true)
	flagStyle := c(p.Error).Bold(true).Underline(true)
	if !scheme.Hues {
		authStyle = c(p.Text).Bold(true)
	}

	dialogBox := c(p.Text)
	if panelBg != "" {
		dialogBox = dialogBox.Background(lipgloss.Color(panelBg))
	}

	tabActive := c(p.Text).Bold(true)
	if panelBg != "" {
		tabActive = tabActive.Background(lipgloss.Color(panelBg))
	}
	fieldLabel := c(p.Muted)
	if fieldBg != "" {
		fieldLabel = fieldLabel.Background(lipgloss.Color(fieldBg))
	}
	fieldValue := c(p.Text)
	if panelBg != "" {
		fieldValue = fieldValue.Background(lipgloss.Color(panelBg))
	}

	cp := scheme.ChartColors()
	charts := ChartStyleSet{
		RX:      chartFG(cp.RX),
		TX:      chartFG(cp.TX),
		CPUOk:   chartFG(cp.CPUOk),
		CPUWarn: chartFG(cp.CPUWarn),
		CPUCrit: chartFG(cp.CPUCrit),
		Mem:     chartFG(cp.Mem),
		Flows:   chartFG(cp.Flows),
		WiFi:    chartFG(cp.WiFi),
		WG:      chartFG(cp.WG),
		Err:     chartFG(cp.Err),
		Axis:    c(p.Border),
		Muted:   c(p.Muted),
		Title:   c(p.Text).Bold(true),
		NoColor: false,
	}
	if p.Border == "" {
		charts.Axis = c(p.Muted)
	}
	var routerColors [6]lipgloss.Style
	for i, hex := range cp.RouterRing {
		routerColors[i] = chartFG(hex)
	}

	return Theme{
		NoColor:       false,
		SchemeID:      scheme.ID,
		Scheme:        scheme,
		Profile:       profile,
		CanvasBG:      hexToColor(scheme.Canvas()),
		PanelBG:       hexToColor(panelBg),
		FieldBG:       hexToColor(fieldBg),
		ScrimBG:       hexToColor(scheme.ScrimBackground()),
		ScrimFG:       hexToColor(scheme.ScrimForeground()),
		TextFG:        hexToColor(p.Text),
		Header:        c(p.Text).Bold(true),
		LiveBadge:     lipgloss.NewStyle().Foreground(lipgloss.Color(liveFg)).Background(lipgloss.Color(liveBg)).Bold(true),
		PauseBadge:    lipgloss.NewStyle().Foreground(lipgloss.Color(pauseFg)).Background(lipgloss.Color(pauseBg)).Bold(true),
		Rule:          c(p.Border),
		TableHead:     c(p.Accent).Bold(true),
		Selected:      lipgloss.NewStyle().Foreground(lipgloss.Color(selFg)).Background(lipgloss.Color(selBg)).Bold(true),
		Muted:         c(p.Muted),
		KeyHint:       c(keyHex).Bold(true),
		StatusBar:     c(p.Muted),
		DialogBox:     dialogBox,
		DialogHead:    c(p.Accent).Bold(true),
		Highlight:     c(p.Accent).Bold(true).Underline(true),
		ErrorText:     c(p.Error).Bold(true),
		WarnText:      c(p.Warning).Bold(true),
		OKText:        c(p.Success).Bold(true),
		AuthText:      authStyle,
		FlagText:      flagStyle,
		NormalText:    c(p.Text),
		TabActive:     tabActive,
		TabInactive:   c(p.Muted),
		PanelTitle:    c(p.Accent).Bold(true),
		BrandIcon:     c(p.Accent).Bold(true),
		FieldLabel:    fieldLabel,
		FieldValue:    fieldValue,
		ModalBorder:   c(p.Border),
		StatusDotOK:   c(p.Success).Bold(true),
		StatusDotWarn: c(p.Warning).Bold(true),
		StatusDotErr:  c(p.Error).Bold(true),
		Charts:        charts,
		RouterColors:  routerColors,
	}
}

// RouterStyle returns a deterministic, visually distinct style for a router name.
func (t Theme) RouterStyle(router string) lipgloss.Style {
	if t.NoColor {
		return lipgloss.NewStyle()
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(router))
	idx := int(h.Sum32() % uint32(len(t.RouterColors)))
	return t.RouterColors[idx]
}

// CPUStyle maps a CPU percentage into ok/warn/critical chart colors.
func (t Theme) CPUStyle(pct float64) lipgloss.Style {
	switch {
	case pct < 50:
		return t.Charts.CPUOk
	case pct < 80:
		return t.Charts.CPUWarn
	default:
		return t.Charts.CPUCrit
	}
}

// TempStyle maps a temperature in Celsius into ok/warn/critical chart colors.
func (t Theme) TempStyle(tempC float64) lipgloss.Style {
	switch {
	case tempC < 55:
		return t.Charts.CPUOk
	case tempC < 70:
		return t.Charts.CPUWarn
	default:
		return t.Charts.CPUCrit
	}
}

// RSSIStyle maps a WiFi RSSI in dBm into ok/warn/critical chart colors.
func (t Theme) RSSIStyle(dbm int) lipgloss.Style {
	switch {
	case dbm >= -60:
		return t.Charts.CPUOk
	case dbm >= -72:
		return t.Charts.CPUWarn
	default:
		return t.Charts.CPUCrit
	}
}

func (t Theme) levelStyle(lvl roscope.Level) lipgloss.Style {
	if t.NoColor {
		return t.NormalText
	}
	switch lvl {
	case roscope.LevelCritical, roscope.LevelError:
		return t.ErrorText
	case roscope.LevelWarn:
		return t.WarnText
	case roscope.LevelOK:
		return t.OKText
	case roscope.LevelAuth:
		return t.AuthText
	case roscope.LevelFlag:
		return t.FlagText
	case roscope.LevelInfo, roscope.LevelDebug:
		return t.Muted
	default:
		return t.NormalText
	}
}
