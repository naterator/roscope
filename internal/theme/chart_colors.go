package theme

// ChartPalette holds vibrant, visually distinct colors for live telemetry charts.
// Empty strings indicate that callers should fall back to terminal ANSI colors
// (terminal-native).
type ChartPalette struct {
	RX, TX                  string
	CPUOk, CPUWarn, CPUCrit string
	Mem, Flows, WiFi, WG    string
	Err                     string
	RouterRing              [6]string
}

// ChartColors returns the chart palette calibrated for the scheme's background
// kind. Dark schemes receive luminous, vivid hues; light schemes receive deeper
// saturated hues that remain high-contrast on light canvases. Schemes with
// hue suppression (mono, graphite) receive distinct grayscale luminance steps,
// and terminal-native returns a zero-value palette so callers use ANSI indices.
func (s Scheme) ChartColors() ChartPalette {
	if s.ID == "terminal-native" || s.Kind == "terminal" {
		return ChartPalette{}
	}
	if !s.Hues {
		if s.Kind == "light" {
			return lightMonoChartPalette
		}
		return darkMonoChartPalette
	}
	if s.Kind == "light" {
		return lightChartPalette
	}
	return darkChartPalette
}

// darkChartPalette is calibrated for dark canvases (vivid, luminous hues).
var darkChartPalette = ChartPalette{
	RX:      "#38BDF8", // vivid sky/cyan
	TX:      "#34D399", // vivid emerald
	CPUOk:   "#4ADE80", // green
	CPUWarn: "#FACC15", // amber/gold
	CPUCrit: "#F87171", // coral red
	Mem:     "#C084FC", // vivid violet
	Flows:   "#FB923C", // vivid orange
	WiFi:    "#F472B6", // magenta/pink
	WG:      "#2DD4BF", // teal/aqua
	Err:     "#FB7185", // rose/red
	RouterRing: [6]string{
		"#F87171", // coral
		"#FBBF24", // gold
		"#4ADE80", // green
		"#38BDF8", // sky
		"#A78BFA", // violet
		"#F472B6", // pink
	},
}

// lightChartPalette is calibrated for light canvases (deep, saturated hues with
// strong contrast against paper-white and cream backgrounds).
var lightChartPalette = ChartPalette{
	RX:      "#0369A1", // deep sky/cyan
	TX:      "#047857", // deep emerald
	CPUOk:   "#15803D", // deep green
	CPUWarn: "#A16207", // deep gold/amber
	CPUCrit: "#DC2626", // coral red
	Mem:     "#7C3AED", // deep violet
	Flows:   "#C2410C", // deep orange
	WiFi:    "#BE185D", // deep magenta/pink
	WG:      "#0F766E", // deep teal/aqua
	Err:     "#BE123C", // deep rose/red
	RouterRing: [6]string{
		"#DC2626", // red
		"#A16207", // gold
		"#15803D", // green
		"#0369A1", // sky
		"#7C3AED", // violet
		"#BE185D", // pink
	},
}

// darkMonoChartPalette preserves hue suppression with distinct grayscale
// luminance steps readable on dark canvases.
var darkMonoChartPalette = ChartPalette{
	RX:      "#F2F2F2",
	TX:      "#C8C8C8",
	CPUOk:   "#A8A8A8",
	CPUWarn: "#D4D4D4",
	CPUCrit: "#FFFFFF",
	Mem:     "#B8B8B8",
	Flows:   "#DEDEDE",
	WiFi:    "#989898",
	WG:      "#E4E4E4",
	Err:     "#F0F0F0",
	RouterRing: [6]string{
		"#FFFFFF",
		"#DDDDDD",
		"#C2C2C2",
		"#A6A6A6",
		"#8C8C8C",
		"#747474",
	},
}

// lightMonoChartPalette preserves hue suppression with distinct grayscale
// luminance steps readable on light canvases.
var lightMonoChartPalette = ChartPalette{
	RX:      "#1A1A1A",
	TX:      "#3D3D3D",
	CPUOk:   "#595959",
	CPUWarn: "#333333",
	CPUCrit: "#000000",
	Mem:     "#474747",
	Flows:   "#262626",
	WiFi:    "#666666",
	WG:      "#0F0F0F",
	Err:     "#141414",
	RouterRing: [6]string{
		"#000000",
		"#262626",
		"#404040",
		"#595959",
		"#737373",
		"#8C8C8C",
	},
}
