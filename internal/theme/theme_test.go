package theme_test

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/naterator/roscope/internal/theme"
)

const expectedNotesThemeList = `NAME                  TITLE                       SWATCHES
default               Default (matches terminal)  #1A1D23 #23262D #1F2228 #D0D0D0 #8A8F99 #5F87FF #00AFFF #3A404C #F2F4FA #2A3352 #5FD787 #FF5F87 #FFAF5F
default-dark          Default Dark                #1A1D23 #23262D #1F2228 #D0D0D0 #8A8F99 #5F87FF #00AFFF #3A404C #F2F4FA #2A3352 #5FD787 #FF5F87 #FFAF5F
default-light         Default Light               #FAFAFA #EFF0F2 #F4F5F7 #262626 #5F6670 #005FD7 #005F87 #C6CAD1 #1A1D23 #D0DAF5 #007A4D #D7005F #9E5500
arctic                Arctic                      #2E3440 #3B4252 #343C4C #ECEFF4 #AAB4C3 #8FBCBB #88C0D0 #4C566A #1F2D37 #8FBCBB #A6E3A1 #FF8F9C #EBCB8B
ocean                 Ocean                       #0B1220 #17233A #111D32 #E5F2FF #8EA6C2 #67E8F9 #7DD3FC #355175 #07121D #67E8F9 #A6E3A1 #FB7185 #FBCB7A
forest                Forest                      #0D1B16 #17352A #122920 #E8F5EC #98BCA7 #7EE2A8 #9BE7C2 #3A6D55 #092017 #7EE2A8 #A6E3A1 #FF9E9E #F6D487
amber                 Amber                       #1F1710 #382818 #2B2116 #FFF3DD #BDAE99 #F4C95D #FFD89A #715531 #2A1B06 #F4C95D #A6E3A1 #FF9B8F #FFD17A
rose                  Rose                        #21141C #3B2431 #2D1C27 #FFF0F6 #C2A6B5 #F5A3C7 #FFBCD8 #70415C #29101E #F5A3C7 #A6E3A1 #FF9B9B #FFD39A
violet                Violet                      #171424 #2A2140 #211B35 #F3EEFF #B1A6CB #C4A7FF #B8D5FF #5F4C89 #21143B #C4A7FF #A6E3A1 #FF9FAA #FFDA8A
mono                  Monochrome                  #181A1F #2C3038 #22262D #F2F4F7 #AEB5C0 #D3DBE6 #FFFFFF #5C6472 #1A1D23 #D3DBE6 #A6E3A1 #FFB4B4 #E9C98E
tookie                Tookie                      #1D2531 #334155 #242F3F #E9EEF5 #AFBCCD #85D7C8 #9AC8FF #536478 #102A2D #92DACD #A6E3A1 #FFAEA9 #FFD18E
dracula               Dracula                     #1E1F29 #282A36 #232532 #F8F8F2 #A9A9B7 #8BE9FD #BD93F9 #6272A4 #21142E #BD93F9 #A6E3A1 #FF6E6E #FFB86C
solarized             Solarized                   #002B36 #073642 #06313C #EEE8D5 #93A1A1 #5FD7CB #6CC3FF #586E75 #002B36 #B58900 #A6E3A1 #FF6B66 #F0C674
gruvbox               Gruvbox                     #282828 #3C3836 #32302F #EBDBB2 #D5C4A1 #8EC07C #A8C9E8 #665C54 #282828 #FABD2F #A6E3A1 #FF9280 #FE8019
catppuccin            Catppuccin                  #1E1E2E #313244 #242437 #CDD6F4 #A6ADC8 #94E2D5 #89B4FA #585B70 #1E1E2E #CBA6F7 #A6E3A1 #F38BA8 #F9E2AF
high-contrast         High contrast               #000000 #1A1A1A #0E0E0E #FFFFFF #D0D0D0 #00FFB3 #4DB8FF #777777 #000000 #00FFB3 #A6E3A1 #FF5F56 #FFD75F
paper                 Paper                       #F4F1EA #E7E1D7 #F0ECE4 #252525 #4E4A45 #00645B #005FA8 #B6AEA2 #FFFFFF #00645B #326745 #A62828 #8A5A00
midnight              Midnight                    #0A0F1C #111A2E #0E1626 #EBF3FF #8798B5 #76E4F2 #A9C7FF #2D476B #05131D #76E4F2 #A6E3A1 #FF8F9C #FBD38D
terminal              Terminal                    #001B0B #003219 #002610 #B8FFCB #5FCB7A #21FF7A #5CFFAF #1B7843 #001B0B #21FF7A #A6E3A1 #FF7777 #E5FF77
sunset                Sunset                      #24151D #3D2333 #2D1B28 #FFF1E8 #C4A2A8 #FFB07C #FFCF93 #75445A #2A1720 #FFB07C #A6E3A1 #FF8C8C #FFE095
mocha                 Mocha                       #1E1E2E #313244 #CDD6F4 #A6ADC8 #CBA6F7 #6C7086 #CDD6F4 #45475A #A6E3A1 #F38BA8 #F9E2AF
frappe                Frappé                      #303446 #414559 #C6D0F5 #A5ADCE #CA9EE6 #737994 #C6D0F5 #51576D #A6D189 #E78284 #E5C890
catppuccin-macchiato  Catppuccin Macchiato        #24273A #363A4F #CAD3F5 #A5ADCB #C6A0F6 #6E738D #CAD3F5 #494D64 #A6DA95 #ED8796 #EED49F
catppuccin-latte      Catppuccin Latte            #EFF1F5 #CCD0DA #4C4F69 #5C5F77 #8839EF #9CA0B0 #303446 #BCC0CC #40A02B #D20F39 #DF8E1D
nord                  Nord                        #2E3440 #3B4252 #ECEFF4 #D8DEE9 #88C0D0 #4C566A #ECEFF4 #434C5E #A3BE8C #BF616A #EBCB8B
gruvbox-dark          Gruvbox Dark                #282828 #3C3836 #EBDBB2 #BDAE93 #FABD2F #7C6F64 #EBDBB2 #504945 #B8BB26 #FB4934 #FE8019
solarized-light       Solarized Light             #FDF6E3 #EEE8D5 #073642 #586E75 #268BD2 #93A1A1 #002B36 #93A1A1 #859900 #DC322F #B58900
notes-midnight        Notes Midnight              #101827 #1A2638 #E2EBF7 #A0B3CC #87C5FF #526782 #F0F6FF #304965 #94D9B3 #FF9BAF #F3D18C
graphite              Graphite                    #181A1D #272A2F #E4E6E9 #ADB2BB #C1C9D6 #626975 #F5F6F8 #414852 #A8D5B5 #EAA5A5 #E3CA92
notes-ocean           Notes Ocean                 #0E2027 #19323B #D9EFF0 #9DC0C5 #6EDDD6 #4A7784 #EAFFFF #28505C #A7DFB2 #FFA8A0 #F0D58F
pine                  Pine                        #16211B #26362B #E0ECDB #A8BFA5 #A4D69C #5A795D #F0FAE9 #3A5140 #86D4AD #F2A597 #E5CF91
ember                 Ember                       #241A17 #372722 #F4E5D8 #CEB3A0 #FFBA87 #89614E #FFF1E6 #5B3B2D #B4D79D #FF9B8D #F7D382
amethyst              Amethyst                    #20192C #32263F #EEE2F7 #BFAACC #D1ADFF #7D6491 #F9EFFF #503B62 #A5DCB5 #F6A4BE #EED29C
notes-rose            Notes Rose                  #281A23 #3D2833 #F5E1EA #CBA9BB #F3A8CD #8E647A #FFF0F6 #5C3B4D #B3D5AC #FFA59E #EDD299
sand                  Sand                        #FAF4E8 #EEE3CE #493C2C #74634D #805620 #AA9273 #35291C #D9C49F #42683C #A23E35 #855413
mint                  Mint                        #F0F8F2 #DCECE1 #233C32 #506C5D #216452 #83A68E #19352A #B9D7C4 #35663B #A33F4B #805919
blueprint             Blueprint                   #F3F7FC #E0E9F5 #22364F #536C88 #215CAA #87A3C4 #18304F #BED2EB #326745 #AC3D50 #835919
terminal-native       Terminal Native             Inherits terminal colors
history               History                     #1E1E2E #313244 #CDD6F4 #A6ADC8 #CBA6F7 #6C7086 #CDD6F4 #45475A #A6E3A1 #F38BA8 #F9E2AF
`

func TestNotesCatalogExactParity(t *testing.T) {
	schemes := theme.List()
	if len(schemes) != 39 {
		t.Fatalf("expected 39 schemes, got %d", len(schemes))
	}
	nameWidth, titleWidth := len("NAME"), len("TITLE")
	for _, s := range schemes {
		nameWidth = max(nameWidth, len(s.ID))
		titleWidth = max(titleWidth, len(s.Name))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%-*s  %-*s  %s\n", nameWidth, "NAME", titleWidth, "TITLE", "SWATCHES")
	for _, s := range schemes {
		fmt.Fprintf(&b, "%-*s  %-*s  %s\n", nameWidth, s.ID, titleWidth, s.Name, theme.FormatSwatches(s, colorprofile.NoTTY))
	}
	if b.String() != expectedNotesThemeList {
		t.Fatalf("theme list drifted from Notes 1.3.6:\ngot:\n%s\nwant:\n%s", b.String(), expectedNotesThemeList)
	}
}

func TestAliasesVariantsHuesAndProfiles(t *testing.T) {
	if s, ok := theme.Lookup("catppuccin-mocha"); !ok || s.ID != "mocha" {
		t.Fatalf("expected catppuccin-mocha -> mocha, got %+v %v", s, ok)
	}
	if s, ok := theme.Lookup("catppuccin-frappe"); !ok || s.ID != "frappe" {
		t.Fatalf("expected catppuccin-frappe -> frappe, got %+v %v", s, ok)
	}
	if got := theme.Resolve(theme.Default, true); got.ID != theme.DefaultDarkID {
		t.Fatalf("dark default resolved to %s", got.ID)
	}
	if got := theme.Resolve(theme.Default, false); got.ID != theme.DefaultLightID {
		t.Fatalf("light default resolved to %s", got.ID)
	}
	for _, id := range []string{"mono", "graphite", "terminal"} {
		s, ok := theme.Lookup(id)
		if !ok || s.Hues {
			t.Fatalf("expected Hues=false for %s, got %+v", id, s)
		}
	}
	// Canvas/Panel/Field fallbacks.
	mocha, _ := theme.Lookup("mocha")
	if mocha.Canvas() != mocha.Palette.Surface || mocha.Panel() != mocha.Palette.Base || mocha.Field() != mocha.Palette.Base {
		t.Fatalf("older dark scheme fallback broken: %+v", mocha)
	}
	arctic, _ := theme.Lookup("arctic")
	if arctic.Canvas() != arctic.Palette.Base || arctic.Panel() != arctic.Palette.Surface || arctic.Field() != arctic.Palette.Field {
		t.Fatalf("explicit field scheme broken: %+v", arctic)
	}
	sand, _ := theme.Lookup("sand")
	if sand.Canvas() != sand.Palette.Base || sand.Panel() != sand.Palette.Surface || sand.Field() != sand.Palette.Surface {
		t.Fatalf("light scheme fallback broken: %+v", sand)
	}
	// Color depth profiles.
	for _, prof := range []colorprofile.Profile{colorprofile.TrueColor, colorprofile.ANSI256, colorprofile.ANSI} {
		sw := theme.FormatSwatches(arctic, prof)
		if !strings.Contains(sw, "\x1b[") {
			t.Fatalf("expected ANSI swatch for profile %v", prof)
		}
	}
	if sw := theme.FormatSwatches(arctic, colorprofile.NoTTY); strings.Contains(sw, "\x1b[") {
		t.Fatalf("unexpected ANSI in NoTTY swatch: %q", sw)
	}
}

func TestEnabledWithEnv(t *testing.T) {
	noColor := func(k string) string {
		if k == "NO_COLOR" {
			return "1"
		}
		return ""
	}
	dumb := func(k string) string {
		if k == "TERM" {
			return "dumb"
		}
		return ""
	}
	clean := func(string) string { return "" }
	if !theme.EnabledWithEnv("auto", true, clean) {
		t.Fatal("auto on clean TTY should be enabled")
	}
	if theme.EnabledWithEnv("auto", false, clean) {
		t.Fatal("auto on non-TTY should be disabled")
	}
	if theme.EnabledWithEnv("auto", true, noColor) {
		t.Fatal("auto with NO_COLOR should be disabled")
	}
	if theme.EnabledWithEnv("auto", true, dumb) {
		t.Fatal("auto with TERM=dumb should be disabled")
	}
	if !theme.EnabledWithEnv("always", false, noColor) {
		t.Fatal("always should force color")
	}
	if theme.EnabledWithEnv("never", true, clean) {
		t.Fatal("never should disable color")
	}
}

// qbitctlScrimHexes mirrors qbitctl 1.4.1 terminaltheme palette scrim values.
var qbitctlScrimHexes = map[string][2]string{
	"arctic":        {"#242933", "#6E798D"},
	"ocean":         {"#070B14", "#637D9D"},
	"forest":        {"#09130F", "#648E78"},
	"amber":         {"#150E08", "#8B7558"},
	"rose":          {"#160C12", "#91677D"},
	"violet":        {"#100C1A", "#80729F"},
	"mono":          {"#101216", "#727A88"},
	"tookie":        {"#151C26", "#718195"},
	"dracula":       {"#15161E", "#687091"},
	"solarized":     {"#001F27", "#657B83"},
	"gruvbox":       {"#1D2021", "#928374"},
	"catppuccin":    {"#11111B", "#7F849C"},
	"high-contrast": {"#000000", "#999999"},
	"paper":         {"#D2CDC4", "#5C5852"},
	"midnight":      {"#060912", "#4E6487"},
	"terminal":      {"#001006", "#3EA064"},
	"sunset":        {"#180D13", "#976E7B"},
}

func isHexColor(value string) bool {
	if len(value) != 7 || value[0] != '#' {
		return false
	}
	for i := 1; i < len(value); i++ {
		c := value[i]
		if (c < '0' || c > '9') && (c < 'A' || c > 'F') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func parseHexRGB(value string) (int, int, int) {
	v, err := strconv.ParseUint(value[1:], 16, 24)
	if err != nil {
		panic(fmt.Sprintf("invalid hex color %q: %v", value, err))
	}
	return int(v >> 16), int(v>>8) & 0xFF, int(v & 0xFF)
}

func relativeLuminance(value string) float64 {
	r, g, b := parseHexRGB(value)
	linear := func(channel int) float64 {
		v := float64(channel) / 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(r) + 0.7152*linear(g) + 0.0722*linear(b)
}

func contrastRatio(fg, bg string) float64 {
	a, b := relativeLuminance(fg), relativeLuminance(bg)
	if a < b {
		a, b = b, a
	}
	return (a + 0.05) / (b + 0.05)
}

type namedChartColor struct {
	name  string
	value string
}

func chartColorFields(cp theme.ChartPalette) []namedChartColor {
	return []namedChartColor{
		{"RX", cp.RX},
		{"TX", cp.TX},
		{"CPUOk", cp.CPUOk},
		{"CPUWarn", cp.CPUWarn},
		{"CPUCrit", cp.CPUCrit},
		{"Mem", cp.Mem},
		{"Flows", cp.Flows},
		{"WiFi", cp.WiFi},
		{"WG", cp.WG},
		{"Err", cp.Err},
	}
}

func TestScrimColorsAllThemes(t *testing.T) {
	schemes := theme.List()
	if len(schemes) != 39 {
		t.Fatalf("expected 39 schemes, got %d", len(schemes))
	}
	seen := make(map[string]bool, len(schemes))
	for _, s := range schemes {
		seen[s.ID] = true
		if s.ID == "terminal-native" {
			if got := s.ScrimBackground(); got != "" {
				t.Errorf("terminal-native ScrimBackground() = %q, want empty", got)
			}
			if got := s.ScrimForeground(); got != "" {
				t.Errorf("terminal-native ScrimForeground() = %q, want empty", got)
			}
			continue
		}
		bg, fg := s.ScrimBackground(), s.ScrimForeground()
		if !isHexColor(bg) {
			t.Errorf("%s ScrimBackground() = %q, want #RRGGBB", s.ID, bg)
		}
		if !isHexColor(fg) {
			t.Errorf("%s ScrimForeground() = %q, want #RRGGBB", s.ID, fg)
		}
		if expected, ok := qbitctlScrimHexes[s.ID]; ok {
			if bg != expected[0] || fg != expected[1] {
				t.Errorf("%s scrim = %s/%s, want qbitctl %s/%s", s.ID, bg, fg, expected[0], expected[1])
			}
		}
	}
	for id := range qbitctlScrimHexes {
		if !seen[id] {
			t.Errorf("qbitctl scrim palette %q missing from theme catalog", id)
		}
	}
}

func TestScrimFallbackDerivation(t *testing.T) {
	dark, ok := theme.Lookup(theme.DefaultDarkID)
	if !ok {
		t.Fatal("default-dark missing")
	}
	light, ok := theme.Lookup(theme.DefaultLightID)
	if !ok {
		t.Fatal("default-light missing")
	}
	if got, want := dark.ScrimBackground(), "#14161A"; got != want {
		t.Errorf("default-dark ScrimBackground() = %q, want %q", got, want)
	}
	if got, want := dark.ScrimForeground(), "#61656D"; got != want {
		t.Errorf("default-dark ScrimForeground() = %q, want %q", got, want)
	}
	if got, want := light.ScrimBackground(), "#DCDCDC"; got != want {
		t.Errorf("default-light ScrimBackground() = %q, want %q", got, want)
	}
	if got, want := light.ScrimForeground(), "#575E67"; got != want {
		t.Errorf("default-light ScrimForeground() = %q, want %q", got, want)
	}

	for _, s := range theme.List() {
		if s.ID == "terminal-native" {
			continue
		}
		if _, explicit := qbitctlScrimHexes[s.ID]; explicit {
			continue
		}
		if s.Palette.ScrimBG != "" || s.Palette.ScrimFG != "" {
			t.Errorf("%s should derive scrim colors, got explicit %q/%q", s.ID, s.Palette.ScrimBG, s.Palette.ScrimFG)
		}
		bg, fg := s.ScrimBackground(), s.ScrimForeground()
		if !isHexColor(bg) || !isHexColor(fg) {
			t.Errorf("%s derived scrim = %q/%q, want valid #RRGGBB", s.ID, bg, fg)
			continue
		}
		if relativeLuminance(bg) >= relativeLuminance(s.Canvas()) {
			t.Errorf("%s derived scrim background %s is not darker than canvas %s", s.ID, bg, s.Canvas())
		}
		if ratio := contrastRatio(fg, bg); ratio < 3.0 {
			t.Errorf("%s derived scrim foreground contrast = %.2f, want >= 3.0", s.ID, ratio)
		}
	}

	darkRatio := relativeLuminance(dark.ScrimBackground()) / relativeLuminance(dark.Canvas())
	lightRatio := relativeLuminance(light.ScrimBackground()) / relativeLuminance(light.Canvas())
	if !(darkRatio < lightRatio) {
		t.Errorf("expected dark fallback to darken more than light fallback: dark ratio %.3f, light ratio %.3f", darkRatio, lightRatio)
	}
}

func TestChartColorsAllThemes(t *testing.T) {
	for _, s := range theme.List() {
		cp := s.ChartColors()
		if s.ID == "terminal-native" {
			if cp != (theme.ChartPalette{}) {
				t.Errorf("terminal-native ChartColors() = %+v, want zero value", cp)
			}
			continue
		}
		fields := chartColorFields(cp)
		seenFields := make(map[string]string, len(fields))
		for _, f := range fields {
			if !isHexColor(f.value) {
				t.Errorf("%s ChartColors().%s = %q, want #RRGGBB", s.ID, f.name, f.value)
				continue
			}
			if prev, dup := seenFields[f.value]; dup {
				t.Errorf("%s ChartColors().%s duplicates %s (%s)", s.ID, f.name, prev, f.value)
			}
			seenFields[f.value] = f.name
		}

		ringSeen := make(map[string]int, len(cp.RouterRing))
		for i, value := range cp.RouterRing {
			if !isHexColor(value) {
				t.Errorf("%s RouterRing[%d] = %q, want #RRGGBB", s.ID, i, value)
				continue
			}
			if prev, dup := ringSeen[value]; dup {
				t.Errorf("%s RouterRing[%d] duplicates RouterRing[%d] (%s)", s.ID, i, prev, value)
			}
			ringSeen[value] = i
		}

		if s.Hues {
			if cp.RX == cp.TX {
				t.Errorf("%s chart RX and TX must differ, both %q", s.ID, cp.RX)
			}
			if cp.CPUOk == cp.CPUWarn || cp.CPUOk == cp.CPUCrit || cp.CPUWarn == cp.CPUCrit {
				t.Errorf("%s CPU threshold colors not distinct: ok=%s warn=%s crit=%s", s.ID, cp.CPUOk, cp.CPUWarn, cp.CPUCrit)
			}
		} else {
			for _, f := range fields {
				if !isHexColor(f.value) {
					continue
				}
				r, g, b := parseHexRGB(f.value)
				if r != g || g != b {
					t.Errorf("%s ChartColors().%s = %s is not grayscale for hue-suppressed scheme", s.ID, f.name, f.value)
				}
			}
			if cp.RX == cp.TX {
				t.Errorf("%s monochrome RX and TX must differ, both %q", s.ID, cp.RX)
			}
			if cp.CPUOk == cp.CPUWarn || cp.CPUOk == cp.CPUCrit || cp.CPUWarn == cp.CPUCrit {
				t.Errorf("%s monochrome CPU threshold colors not distinct: ok=%s warn=%s crit=%s", s.ID, cp.CPUOk, cp.CPUWarn, cp.CPUCrit)
			}
		}

		bg := s.Canvas()
		if !isHexColor(bg) {
			t.Errorf("%s Canvas() = %q, want #RRGGBB", s.ID, bg)
			continue
		}
		minFieldContrast := 3.0
		if s.Kind == "light" && s.Hues {
			minFieldContrast = 4.0
		}
		for _, f := range fields {
			if !isHexColor(f.value) {
				continue
			}
			if ratio := contrastRatio(f.value, bg); ratio < minFieldContrast {
				t.Errorf("%s ChartColors().%s %s contrast %.2f on %s, want >= %.1f", s.ID, f.name, f.value, ratio, bg, minFieldContrast)
			}
		}
		for i, value := range cp.RouterRing {
			if !isHexColor(value) {
				continue
			}
			if ratio := contrastRatio(value, bg); ratio < 3.0 {
				t.Errorf("%s RouterRing[%d] %s contrast %.2f on %s, want >= 3.0", s.ID, i, value, ratio, bg)
			}
		}
	}
}

func TestChartColorsAdaptToDarkAndLightKind(t *testing.T) {
	dark, ok := theme.Lookup(theme.DefaultDarkID)
	if !ok {
		t.Fatal("default-dark missing")
	}
	light, ok := theme.Lookup(theme.DefaultLightID)
	if !ok {
		t.Fatal("default-light missing")
	}
	dc, lc := dark.ChartColors(), light.ChartColors()
	if dc == lc {
		t.Fatal("expected dark and light chart palettes to differ")
	}
	darkFields := chartColorFields(dc)
	lightFields := chartColorFields(lc)
	for i := range darkFields {
		if relativeLuminance(lightFields[i].value) >= relativeLuminance(darkFields[i].value) {
			t.Errorf("%s light chart color %s should be darker than dark chart color %s", darkFields[i].name, lightFields[i].value, darkFields[i].value)
		}
	}

	lightIDs := []string{"default-light", "paper", "catppuccin-latte", "solarized-light", "sand", "mint", "blueprint"}
	for _, id := range lightIDs {
		s, ok := theme.Lookup(id)
		if !ok {
			t.Fatalf("light theme %q missing", id)
		}
		if s.Kind != "light" || !s.Hues {
			t.Fatalf("%s: expected light color theme, got kind=%q hues=%v", id, s.Kind, s.Hues)
		}
		for _, f := range chartColorFields(s.ChartColors()) {
			if ratio := contrastRatio(f.value, s.Canvas()); ratio < 4.0 {
				t.Errorf("%s chart %s %s contrast %.2f on %s, want >= 4.0", id, f.name, f.value, ratio, s.Canvas())
			}
		}
	}
}

func TestThemeOrderAndSwatchesUnchanged(t *testing.T) {
	wantOrder := []string{
		"default", "default-dark", "default-light", "arctic", "ocean", "forest",
		"amber", "rose", "violet", "mono", "tookie", "dracula", "solarized",
		"gruvbox", "catppuccin", "high-contrast", "paper", "midnight", "terminal",
		"sunset", "mocha", "frappe", "catppuccin-macchiato", "catppuccin-latte",
		"nord", "gruvbox-dark", "solarized-light", "notes-midnight", "graphite",
		"notes-ocean", "pine", "ember", "amethyst", "notes-rose", "sand", "mint",
		"blueprint", "terminal-native", "history",
	}
	gotOrder := theme.Names()
	if len(gotOrder) != len(wantOrder) {
		t.Fatalf("expected %d theme names, got %d", len(wantOrder), len(gotOrder))
	}
	for i := range wantOrder {
		if gotOrder[i] != wantOrder[i] {
			t.Errorf("theme order[%d] = %q, want %q", i, gotOrder[i], wantOrder[i])
		}
	}

	for _, s := range theme.List() {
		got := theme.SwatchValues(s)
		if s.ID == "terminal-native" {
			if got != nil {
				t.Errorf("terminal-native SwatchValues() = %v, want nil", got)
			}
			continue
		}
		p := s.Palette
		candidates := []string{
			p.Base, p.Surface, p.Field, p.Text, p.Muted, p.Accent, p.Key,
			p.Border, p.SelectionText, p.Selection, p.Success, p.Error, p.Warning,
		}
		want := make([]string, 0, len(candidates))
		for _, value := range candidates {
			if value != "" {
				want = append(want, strings.ToUpper(value))
			}
		}
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%s SwatchValues() = %v, want %v", s.ID, got, want)
		}
	}

	arctic, ok := theme.Lookup(theme.ArcticID)
	if !ok {
		t.Fatal("arctic missing")
	}
	wantArctic := "#2E3440 #3B4252 #343C4C #ECEFF4 #AAB4C3 #8FBCBB #88C0D0 #4C566A #1F2D37 #8FBCBB #A6E3A1 #FF8F9C #EBCB8B"
	if got := strings.Join(theme.SwatchValues(arctic), " "); got != wantArctic {
		t.Errorf("arctic SwatchValues() = %q, want %q", got, wantArctic)
	}
}
