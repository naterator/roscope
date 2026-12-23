package roscopecmd

import (
	"fmt"
	"io"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/naterator/roscope/internal/settings"
	"github.com/naterator/roscope/internal/theme"
	"github.com/naterator/roscope/pkg/roscope"
	"github.com/spf13/cobra"
)

type cliStyler struct {
	prefs    settings.Preferences
	darkBG   bool
	scheme   theme.Scheme
	outColor bool
	errColor bool
	outProf  colorprofile.Profile
	errProf  colorprofile.Profile
}

func newCLIStyler(prefs settings.Preferences, deps Deps, noColor bool) cliStyler {
	mode := prefs.Color
	if noColor {
		mode = "never"
	}
	if mode == "" {
		mode = settings.DefaultColor
	}
	themeID := prefs.Theme
	if themeID == "" {
		themeID = settings.DefaultTheme
	}
	outColor := theme.EnabledWithEnv(mode, deps.IsOutTTY(), deps.Env)
	errColor := theme.EnabledWithEnv(mode, deps.IsErrTTY(), deps.Env)
	darkBG := terminalDarkFast(deps)
	scheme := theme.Resolve(themeID, darkBG)

	detectProf := func(w io.Writer, enabled bool) colorprofile.Profile {
		if !enabled {
			return colorprofile.NoTTY
		}
		if mode == "always" {
			return colorprofile.TrueColor
		}
		p := colorprofile.Detect(w, os.Environ())
		if p < colorprofile.ANSI {
			return colorprofile.TrueColor
		}
		return p
	}

	return cliStyler{
		prefs:    prefs,
		darkBG:   darkBG,
		scheme:   scheme,
		outColor: outColor,
		errColor: errColor,
		outProf:  detectProf(deps.Out, outColor),
		errProf:  detectProf(deps.Err, errColor),
	}
}

// terminalDarkFast infers light/dark background without blocking on OSC 11 queries.
func terminalDarkFast(deps Deps) bool {
	if deps.DarkBG != nil {
		return deps.DarkBG()
	}
	if cfg := strings.TrimSpace(deps.Env("COLORFGBG")); cfg != "" {
		parts := strings.Split(cfg, ";")
		last := strings.TrimSpace(parts[len(parts)-1])
		// Classic xterm COLORFGBG: 0-6,8 are dark; 7,9-15 are light.
		switch last {
		case "7", "9", "10", "11", "12", "13", "14", "15":
			return false
		}
	}
	return true
}

func terminalDark(deps Deps) bool {
	if deps.DarkBG != nil {
		return deps.DarkBG()
	}
	if deps.Env("COLORFGBG") != "" {
		return terminalDarkFast(deps)
	}
	if !deps.IsInTTY() || !deps.IsOutTTY() {
		return true
	}
	in, inOK := deps.In.(*os.File)
	out, outOK := deps.Out.(*os.File)
	if !inOK || !outOK {
		return true
	}
	return lipgloss.HasDarkBackground(in, out)
}

func (s cliStyler) styleOut(hex string, bold bool, text string) string {
	if !s.outColor {
		return text
	}
	return s.renderStyled(s.outProf, hex, bold, text)
}

func (s cliStyler) styleErr(hex string, bold bool, text string) string {
	if !s.errColor {
		return text
	}
	return s.renderStyled(s.errProf, hex, bold, text)
}

func (s cliStyler) renderStyled(prof colorprofile.Profile, hex string, bold bool, text string) string {
	if prof < colorprofile.ANSI {
		return text
	}
	if s.scheme.Kind == "terminal" || s.scheme.ID == "terminal-native" || hex == "" {
		return theme.StyleForeground(text, "", "36", prof, bold)
	}
	if !s.scheme.Hues && hex != s.scheme.Palette.Error && hex != s.scheme.Palette.Text && hex != s.scheme.Palette.Muted {
		hex = s.scheme.Palette.Text
	}
	return theme.StyleForeground(text, hex, "", prof, bold)
}

func (s cliStyler) outHeading(text string) string {
	return s.styleOut(s.scheme.Palette.Accent, true, text)
}

func (s cliStyler) outKey(text string) string {
	return s.styleOut(s.scheme.KeyColor(), true, text)
}

func (s cliStyler) outMuted(text string) string {
	if !s.outColor {
		return text
	}
	if s.scheme.Kind == "terminal" || s.scheme.ID == "terminal-native" {
		return lipgloss.NewStyle().Faint(true).Render(text)
	}
	return s.styleOut(s.scheme.Palette.Muted, false, text)
}

func (s cliStyler) outOK(text string) string {
	return s.styleOut(s.scheme.Palette.Success, true, text)
}

func (s cliStyler) errText(text string) string {
	if !s.errColor {
		return text
	}
	if s.scheme.Kind == "terminal" || s.scheme.ID == "terminal-native" {
		return lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true).Render(text)
	}
	return s.styleErr(s.scheme.Palette.Error, true, text)
}

func (s cliStyler) errWarn(text string) string {
	if !s.errColor {
		return text
	}
	if s.scheme.Kind == "terminal" || s.scheme.ID == "terminal-native" {
		return lipgloss.NewStyle().Foreground(lipgloss.Color("3")).Bold(true).Render(text)
	}
	return s.styleErr(s.scheme.Palette.Warning, true, text)
}

func (s cliStyler) level(lvl roscope.Level, text string, useColor bool) string {
	if !useColor || !s.outColor {
		return text
	}
	if s.scheme.Kind == "terminal" || s.scheme.ID == "terminal-native" {
		switch lvl {
		case roscope.LevelCritical, roscope.LevelError:
			return lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true).Render(text)
		case roscope.LevelWarn:
			return lipgloss.NewStyle().Foreground(lipgloss.Color("3")).Bold(true).Render(text)
		case roscope.LevelOK:
			return lipgloss.NewStyle().Foreground(lipgloss.Color("2")).Bold(true).Render(text)
		case roscope.LevelAuth:
			return lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true).Render(text)
		case roscope.LevelFlag:
			return lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true).Underline(true).Render(text)
		case roscope.LevelInfo, roscope.LevelDebug:
			return lipgloss.NewStyle().Faint(true).Render(text)
		default:
			return text
		}
	}
	p := s.scheme.Palette
	switch lvl {
	case roscope.LevelCritical, roscope.LevelError:
		return s.renderStyled(s.outProf, p.Error, true, text)
	case roscope.LevelWarn:
		return s.renderStyled(s.outProf, p.Warning, true, text)
	case roscope.LevelOK:
		return s.renderStyled(s.outProf, p.Success, true, text)
	case roscope.LevelAuth:
		return s.renderStyled(s.outProf, p.Accent, true, text)
	case roscope.LevelFlag:
		out := s.renderStyled(s.outProf, p.Error, true, text)
		return "\x1b[4m" + out + "\x1b[0m"
	case roscope.LevelInfo, roscope.LevelDebug:
		return s.renderStyled(s.outProf, p.Muted, false, text)
	default:
		return text
	}
}

// writeThemeList prints the exact 39-theme table matching Notes 1.3.6.
// Colored swatches appear on a color TTY; plain output prints exact uppercase hex values.
func writeThemeList(out io.Writer, styler cliStyler) error {
	profile := colorprofile.NoTTY
	if styler.outColor {
		profile = styler.outProf
	}
	schemes := theme.List()
	for i := range schemes {
		if schemes[i].ID == theme.Default {
			variant := theme.Resolve(theme.Default, styler.darkBG)
			schemes[i].Palette = variant.Palette
			break
		}
	}
	nameWidth, titleWidth := len("NAME"), len("TITLE")
	for _, sc := range schemes {
		nameWidth = max(nameWidth, len(sc.ID))
		titleWidth = max(titleWidth, len(sc.Name))
	}
	hdr := fmt.Sprintf("%-*s  %-*s  %s", nameWidth, "NAME", titleWidth, "TITLE", "SWATCHES")
	if styler.outColor {
		hdr = styler.outHeading(hdr)
	}
	if _, err := fmt.Fprintln(out, hdr); err != nil {
		return err
	}
	for _, sc := range schemes {
		idText := fmt.Sprintf("%-*s", nameWidth, sc.ID)
		titleText := fmt.Sprintf("%-*s", titleWidth, sc.Name)
		if styler.outColor {
			idText = styler.outKey(idText)
		}
		if _, err := fmt.Fprintf(out, "%s  %s  %s\n", idText, titleText, theme.FormatSwatches(sc, profile)); err != nil {
			return err
		}
	}
	return nil
}

// configureThemedHelp wires Cobra's help/usage templates so help text reflects
// the resolved theme on color TTYs and stays completely ANSI-free otherwise.
func configureThemedHelp(root *cobra.Command, cf *commonFlags, deps Deps) {
	cobra.AddTemplateFunc("roHead", func(s string) string {
		if cf.styler.outColor {
			return cf.styler.outHeading(s)
		}
		return s
	})
	cobra.AddTemplateFunc("roKey", func(s string) string {
		if cf.styler.outColor {
			return cf.styler.outKey(s)
		}
		return s
	})
	cobra.AddTemplateFunc("roMuted", func(s string) string {
		if cf.styler.outColor {
			return cf.styler.outMuted(s)
		}
		return s
	})
	cobra.AddTemplateFunc("roPad", func(s string, padding int) string {
		w := ansi.StringWidth(s)
		if w >= padding {
			return s
		}
		return s + strings.Repeat(" ", padding-w)
	})

	usageTpl := `{{roHead "Usage:"}}{{if .Runnable}}
  {{roKey .UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{roKey .CommandPath}} [command]{{end}}{{if gt (len .Aliases) 0}}

{{roHead "Aliases:"}}
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

{{roHead "Examples:"}}
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}{{$cmds := .Commands}}{{if eq (len .Groups) 0}}

{{roHead "Available Commands:"}}{{range $cmds}}{{if (or .IsAvailableCommand (eq .Name "help"))}}
  {{roKey (roPad .Name .NamePadding)}} {{.Short}}{{end}}{{end}}{{else}}{{range $group := .Groups}}

{{roHead .Title}}{{range $cmds}}{{if (and (eq .GroupID $group.ID) (or .IsAvailableCommand (eq .Name "help")))}}
  {{roKey (roPad .Name .NamePadding)}} {{.Short}}{{end}}{{end}}{{end}}{{if not .AllChildCommandsHaveGroup}}

{{roHead "Additional Commands:"}}{{range $cmds}}{{if (and (eq .GroupID "") (or .IsAvailableCommand (eq .Name "help")))}}
  {{roKey (roPad .Name .NamePadding)}} {{.Short}}{{end}}{{end}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

{{roHead "Flags:"}}
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}

{{roHead "Global Flags:"}}
{{.InheritedFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasHelpSubCommands}}

{{roHead "Additional help topics:"}}{{range .Commands}}{{if .IsAdditionalHelpTopicCommand}}
  {{roKey (roPad .CommandPath .CommandPathPadding)}} {{.Short}}{{end}}{{end}}{{end}}{{if .HasAvailableSubCommands}}

{{roMuted (printf "Use \"%s [command] --help\" for more information about a command." .CommandPath)}}{{end}}
`
	root.SetUsageTemplate(usageTpl)
	_ = term.IsTerminal // ensure term import remains available if extended
}
