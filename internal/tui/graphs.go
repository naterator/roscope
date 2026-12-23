//go:build !plan9

package tui

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/naterator/roscope/pkg/roscope"
)

var graphsWindowOptions = []time.Duration{
	time.Minute,
	5 * time.Minute,
	15 * time.Minute,
}

var graphsPollOptions = []time.Duration{
	time.Second,
	2 * time.Second,
	5 * time.Second,
	10 * time.Second,
}

// newGraphsState constructs an initialized Graphs tab state with sane defaults.
func newGraphsState(store *roscope.MetricsStore, flow *roscope.LogFlowAggregator, interval time.Duration) *graphsState {
	if store == nil {
		store = roscope.NewMetricsStore(0)
	}
	if flow == nil {
		flow = roscope.NewLogFlowAggregator(0, 0)
	}
	if interval <= 0 {
		interval = roscope.DefaultMetricsInterval
	}
	return &graphsState{
		store:        store,
		logFlow:      flow,
		window:       5 * time.Minute,
		pollInterval: interval,
	}
}

func (m *Model) ensureGraphsState() *graphsState {
	if m.graphs == nil {
		m.graphs = newGraphsState(nil, nil, 0)
	}
	if m.graphs.store == nil {
		m.graphs.store = roscope.NewMetricsStore(0)
	}
	if m.graphs.logFlow == nil {
		m.graphs.logFlow = roscope.NewLogFlowAggregator(0, 0)
	}
	if m.graphs.window <= 0 {
		m.graphs.window = 5 * time.Minute
	}
	return m.graphs
}

// ---------------------------------------------------------------------------
// Labels and small numeric helpers
// ---------------------------------------------------------------------------

func graphsWindowLabel(d time.Duration) string {
	if d <= 0 {
		return "—"
	}
	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	if d%time.Second == 0 {
		return fmt.Sprintf("%ds", int(d/time.Second))
	}
	return d.String()
}

func graphsPollLabel(d time.Duration) string {
	if d <= 0 {
		return "off"
	}
	if d%time.Second == 0 {
		return fmt.Sprintf("%ds", int(d/time.Second))
	}
	return d.String()
}

func graphsClampPct(pct float64) float64 {
	if math.IsNaN(pct) || pct < 0 {
		return 0
	}
	if math.IsInf(pct, 1) || pct > 100 {
		return 100
	}
	return pct
}

func graphsCycleValue(cur, delta, count int) int {
	if count <= 0 {
		return 0
	}
	cur %= count
	if cur < 0 {
		cur += count
	}
	next := (cur + delta) % count
	if next < 0 {
		next += count
	}
	return next
}

func graphsPeak(values []float64) float64 {
	peak := 0.0
	for _, v := range values {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			continue
		}
		if v > peak {
			peak = v
		}
	}
	return peak
}

func graphsSum(values []float64) float64 {
	total := 0.0
	for _, v := range values {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			continue
		}
		total += v
	}
	return total
}

func graphsHasPositive(values []float64) bool {
	for _, v := range values {
		if v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0) {
			return true
		}
	}
	return false
}

func graphsLastValue(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	v := values[len(values)-1]
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	return v
}

func graphsLastValueOr(values []float64, fallback float64) float64 {
	if len(values) == 0 {
		if math.IsNaN(fallback) || math.IsInf(fallback, 0) || fallback < 0 {
			return 0
		}
		return fallback
	}
	return graphsLastValue(values)
}

func graphsSegmentsWidth(parts []string, sep string) int {
	if len(parts) == 0 {
		return 0
	}
	total := ansi.StringWidth(sep) * (len(parts) - 1)
	for _, part := range parts {
		total += ansi.StringWidth(part)
	}
	return total
}

// graphsJoinSegments joins styled segments greedily within width and pads the
// result to an exact cell width.
func graphsJoinSegments(parts []string, sep string, width int) string {
	if width <= 0 {
		return ""
	}
	sepW := ansi.StringWidth(sep)
	line := ""
	used := 0
	for _, part := range parts {
		if part == "" {
			continue
		}
		pw := ansi.StringWidth(part)
		if pw > width {
			part = viewFit(part, width)
			pw = ansi.StringWidth(part)
		}
		add := pw
		if used > 0 {
			add += sepW
		}
		if used > 0 && used+add > width {
			break
		}
		if used == 0 {
			line = part
			used = pw
		} else {
			line += sep + part
			used += sepW + pw
		}
		if used >= width {
			break
		}
	}
	return viewColumn(line, width)
}

// graphsWrapSegments lays out styled segments separated by sep, wrapping onto
// additional lines whenever the next segment would exceed width.
func graphsWrapSegments(parts []string, sep string, width int) []string {
	if width <= 0 {
		return nil
	}
	sepW := ansi.StringWidth(sep)
	var lines []string
	cur := ""
	curW := 0
	for _, part := range parts {
		if part == "" {
			continue
		}
		pw := ansi.StringWidth(part)
		if pw > width {
			part = viewFit(part, width)
			pw = ansi.StringWidth(part)
		}
		if curW == 0 {
			cur = part
			curW = pw
			continue
		}
		if curW+sepW+pw <= width {
			cur += sep + part
			curW += sepW + pw
			continue
		}
		lines = append(lines, viewColumn(cur, width))
		cur = part
		curW = pw
	}
	if curW > 0 {
		lines = append(lines, viewColumn(cur, width))
	}
	if len(lines) == 0 {
		lines = append(lines, viewColumn("", width))
	}
	return lines
}

func graphsInnerWidth(width int) int {
	if width < 4 {
		return max(1, width)
	}
	return width - 4
}

// graphsBox renders a rounded panel/card box of exact width. When title is
// empty no title row is inserted (cards draw their own header inside body).
func graphsBox(title string, titleStyle, borderStyle lipgloss.Style, body []string, width int) []string {
	return graphsBoxStyled(title, titleStyle, borderStyle, body, width, false, false, "", borderStyle)
}

// graphsBoxStyled renders a panel box with optional focus (double-line border
// and `[f zoom]` hint) or fullscreen zoom (`[FULLSCREEN · f/Esc back]`) chrome.
func graphsBoxStyled(title string, titleStyle, borderStyle lipgloss.Style, body []string, width int, focused, zoomed bool, hintText string, hintStyle lipgloss.Style) []string {
	if width <= 0 {
		return nil
	}
	tl, tr, bl, br, hCh, vCh := "╭", "╮", "╰", "╯", "─", "│"
	if focused || zoomed {
		tl, tr, bl, br, hCh, vCh = "╔", "╗", "╚", "╝", "═", "║"
	}
	if width < 4 {
		lines := make([]string, 0, len(body)+2)
		lines = append(lines, borderStyle.Render(strings.Repeat(hCh, width)))
		for _, line := range body {
			lines = append(lines, viewColumn(line, width))
		}
		lines = append(lines, borderStyle.Render(strings.Repeat(hCh, width)))
		return lines
	}
	innerW := width - 4
	side := borderStyle.Render(vCh)
	top := borderStyle.Render(tl + strings.Repeat(hCh, width-2) + tr)
	bottom := borderStyle.Render(bl + strings.Repeat(hCh, width-2) + br)
	lines := make([]string, 0, len(body)+3)
	lines = append(lines, top)
	if title != "" {
		prefix := ""
		if zoomed {
			prefix = "◆ "
		} else if focused {
			prefix = "▸ "
		}
		left := titleStyle.Render(viewFit(prefix+title, innerW))
		titleRow := left
		if hintText != "" && innerW >= 24 {
			right := hintStyle.Render(hintText)
			if ansi.StringWidth(left)+2+ansi.StringWidth(right) <= innerW {
				titleRow = viewRightAligned(innerW, left, right)
			}
		}
		lines = append(lines, side+" "+viewColumn(titleRow, innerW)+" "+side)
	}
	for _, line := range body {
		lines = append(lines, side+" "+viewColumn(line, innerW)+" "+side)
	}
	lines = append(lines, bottom)
	return lines
}

func (m *Model) graphsPanelBox(title string, borderStyle lipgloss.Style, body []string, width int, focused, zoomed bool) []string {
	titleStyle := m.theme.PanelTitle
	bStyle := borderStyle
	hint := ""
	if zoomed {
		hint = "[FULLSCREEN · f/Esc back]"
		if !m.theme.NoColor {
			titleStyle = m.theme.DialogHead
		}
	} else if focused {
		hint = "[f zoom]"
		if !m.theme.NoColor {
			titleStyle = m.theme.DialogHead
			bStyle = m.theme.DialogHead
		}
	}
	return graphsBoxStyled(title, titleStyle, bStyle, body, width, focused, zoomed, hint, m.theme.Muted)
}

func graphsZipColumns(left, right []string, leftW, rightW, gap int) []string {
	if gap < 0 {
		gap = 0
	}
	height := max(len(left), len(right))
	lines := make([]string, 0, height)
	pad := strings.Repeat(" ", gap)
	for i := 0; i < height; i++ {
		l, r := "", ""
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		lines = append(lines, viewColumn(l, leftW)+pad+viewColumn(r, rightW))
	}
	return lines
}

// ---------------------------------------------------------------------------
// Data helpers
// ---------------------------------------------------------------------------

func (m *Model) graphsRouterList() []string {
	if m.graphs == nil || m.graphs.store == nil {
		return nil
	}
	return m.graphs.store.Routers()
}

func (m *Model) graphsLatest(rtr string) (roscope.RouterTelemetrySample, bool) {
	if m.graphs == nil || m.graphs.store == nil {
		return roscope.RouterTelemetrySample{}, false
	}
	return m.graphs.store.Latest(rtr)
}

func (m *Model) graphsRouterNameStyle(rtr string) lipgloss.Style {
	st := m.theme.RouterStyle(rtr)
	if !m.theme.NoColor {
		st = st.Bold(true)
	}
	return st
}

func (m *Model) graphsRouterStatus(rtr string) (string, lipgloss.Style) {
	sample, ok := m.graphsLatest(rtr)
	if !ok {
		return "◌", m.theme.StatusDotWarn
	}
	if sample.Reachable {
		return "●", m.theme.StatusDotOK
	}
	if strings.TrimSpace(sample.LastError) != "" {
		return "✕", m.theme.StatusDotErr
	}
	return "◌", m.theme.StatusDotWarn
}

func graphsMemUsedBytes(s roscope.RouterTelemetrySample) uint64 {
	if s.MemTotal == 0 || s.MemFree >= s.MemTotal {
		return 0
	}
	return s.MemTotal - s.MemFree
}

func graphsDiskUsedBytes(s roscope.RouterTelemetrySample) uint64 {
	if s.DiskTotal == 0 || s.DiskFree >= s.DiskTotal {
		return 0
	}
	return s.DiskTotal - s.DiskFree
}

func graphsMemUsedPct(s roscope.RouterTelemetrySample) float64 {
	if s.MemUsedPct > 0 {
		return graphsClampPct(s.MemUsedPct)
	}
	if s.MemTotal > 0 && s.MemFree <= s.MemTotal {
		return graphsClampPct(float64(s.MemTotal-s.MemFree) / float64(s.MemTotal) * 100)
	}
	return graphsClampPct(s.MemUsedPct)
}

func graphsDiskUsedPct(s roscope.RouterTelemetrySample) float64 {
	if s.DiskUsedPct > 0 {
		return graphsClampPct(s.DiskUsedPct)
	}
	if s.DiskTotal > 0 && s.DiskFree <= s.DiskTotal {
		return graphsClampPct(float64(s.DiskTotal-s.DiskFree) / float64(s.DiskTotal) * 100)
	}
	return graphsClampPct(s.DiskUsedPct)
}

func (m *Model) graphsEffectiveRouterIndex(routers []string) (int, bool) {
	if m.graphs == nil || len(routers) == 0 {
		return 0, false
	}
	st := m.graphs
	if st.selectedRouter > 0 || st.drilldown {
		idx := st.selectedRouter
		if idx < 1 {
			idx = 1
		}
		if idx > len(routers) {
			idx = len(routers)
		}
		return idx, true
	}
	return 0, false
}

func (m *Model) graphsEffectiveRouter(routers []string) (int, string, bool) {
	idx, ok := m.graphsEffectiveRouterIndex(routers)
	if !ok {
		return 0, "", false
	}
	return idx, routers[idx-1], true
}

type graphsCount struct {
	Name  string
	Count int
}

func graphsSortedCounts(mp map[string]int) []graphsCount {
	if len(mp) == 0 {
		return nil
	}
	out := make([]graphsCount, 0, len(mp))
	for name, count := range mp {
		if strings.TrimSpace(name) == "" {
			continue
		}
		out = append(out, graphsCount{Name: name, Count: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// graphsLogCounts recovers raw router event counts from rate buckets using the
// aggregator's RouterTotal tally, falling back to peak rates when unavailable.
func graphsLogCounts(series roscope.LogFlowSeries) (total, warn, errs, auth int) {
	for _, n := range series.RouterTotal {
		total += n
	}
	sumTotal := graphsSum(series.Total)
	if sumTotal <= 0 {
		return 0, 0, 0, 0
	}
	if total > 0 {
		scale := sumTotal / float64(total)
		return total,
			int(math.Round(graphsSum(series.Warn) / scale)),
			int(math.Round(graphsSum(series.Error) / scale)),
			int(math.Round(graphsSum(series.Auth) / scale))
	}
	return int(math.Round(series.PeakPerMin)),
		int(math.Round(graphsPeak(series.Warn))),
		int(math.Round(graphsPeak(series.Error))),
		int(math.Round(graphsPeak(series.Auth)))
}

func (m *Model) graphsLogSeries(router string) roscope.LogFlowSeries {
	if m.graphs == nil || m.graphs.logFlow == nil {
		return roscope.LogFlowSeries{}
	}
	window := m.graphs.window
	if window <= 0 {
		window = 5 * time.Minute
	}
	return m.graphs.logFlow.Series(router, window, time.Now())
}

func (m *Model) graphsLogIntensityStyle(v, peak float64) lipgloss.Style {
	if peak <= 0 || v <= 0 {
		return m.theme.Charts.Muted
	}
	ratio := v / peak
	switch {
	case ratio >= 0.75:
		return m.theme.Charts.Err
	case ratio >= 0.40:
		return m.theme.Charts.Flows
	default:
		return m.theme.Charts.WG
	}
}

func graphsEventsPerMinAxis(v float64) string {
	return fmt.Sprintf("%.0f/m", v)
}

// ---------------------------------------------------------------------------
// Top router selector and controls strip
// ---------------------------------------------------------------------------

func (m *Model) graphsAllPill(focused bool) string {
	if focused {
		return m.theme.Selected.Render("[ All Routers ]")
	}
	return m.theme.TabInactive.Render("[ All Routers ]")
}

func (m *Model) graphsRouterPill(rtr string, focused bool, maxName int) string {
	name := roscope.SanitizeDisplay(rtr)
	if maxName < 4 {
		maxName = 4
	}
	name = viewFit(name, maxName)
	glyph, dotStyle := m.graphsRouterStatus(rtr)
	if focused {
		return m.theme.Selected.Render("[" + glyph + " " + name + "]")
	}
	return m.theme.Muted.Render("[") + dotStyle.Render(glyph) + " " + m.graphsRouterNameStyle(rtr).Render(name) + m.theme.Muted.Render("]")
}

func (m *Model) graphsControlBadge() string {
	st := m.ensureGraphsState()
	win := graphsWindowLabel(st.window)
	cadence := graphsPollLabel(st.pollInterval)
	if st.paused {
		return m.theme.PauseBadge.Render(" PAUSED ") + " " + m.theme.WarnText.Render(win+" · "+cadence)
	}
	return m.theme.LiveBadge.Render(" LIVE ") + " " + m.theme.KeyHint.Render(win) + m.theme.Muted.Render(" · ") + m.theme.AuthText.Render(cadence)
}

func (m *Model) graphsRenderControls(w int, routers []string) []string {
	if w <= 0 {
		return nil
	}
	badge := m.graphsControlBadge()
	badgeW := ansi.StringWidth(badge)
	effIdx, drill := m.graphsEffectiveRouterIndex(routers)
	maxName := 18
	if w < 56 {
		maxName = 12
	}
	type pillItem struct {
		text string
		w    int
	}
	items := make([]pillItem, 0, len(routers)+1)
	all := m.graphsAllPill(!drill)
	items = append(items, pillItem{text: all, w: ansi.StringWidth(all)})
	for i, rtr := range routers {
		text := m.graphsRouterPill(rtr, drill && effIdx == i+1, maxName)
		items = append(items, pillItem{text: text, w: ansi.StringWidth(text)})
	}

	totalLeft := 0
	for i, it := range items {
		if i > 0 {
			totalLeft++
		}
		totalLeft += it.w
	}
	if totalLeft+2+badgeW <= w {
		var b strings.Builder
		for i, it := range items {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(it.text)
		}
		return []string{viewColumn(viewRightAligned(w, b.String(), badge), w)}
	}

	// Pack pills across two rows, reserving the right side of the second row
	// for the controls badge.
	var row1 strings.Builder
	row1W := 0
	consumed := 0
	for i, it := range items {
		add := it.w
		if row1W > 0 {
			add++
		}
		if row1W > 0 && row1W+add > w {
			break
		}
		if row1W == 0 && it.w > w {
			fit := viewFit(it.text, w)
			row1.WriteString(fit)
			row1W = ansi.StringWidth(fit)
		} else {
			if row1W > 0 {
				row1.WriteByte(' ')
				row1W++
			}
			row1.WriteString(it.text)
			row1W += it.w
		}
		consumed = i + 1
	}
	line1 := viewColumn(row1.String(), w)
	remaining := items[consumed:]
	if len(remaining) == 0 {
		return []string{line1, viewColumn(viewRightAligned(w, "", badge), w)}
	}
	remTotal := 0
	for i, it := range remaining {
		if i > 0 {
			remTotal++
		}
		remTotal += it.w
	}
	if remTotal+2+badgeW <= w {
		var b strings.Builder
		for i, it := range remaining {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(it.text)
		}
		return []string{line1, viewColumn(viewRightAligned(w, b.String(), badge), w)}
	}

	leftBudget := w - badgeW - 2
	if leftBudget < 0 {
		leftBudget = 0
	}
	var row2 strings.Builder
	row2W := 0
	for i, it := range remaining {
		add := it.w
		if row2W > 0 {
			add++
		}
		if row2W+add > leftBudget {
			break
		}
		if i > 0 {
			row2.WriteByte(' ')
			row2W++
		}
		row2.WriteString(it.text)
		row2W += it.w
	}
	leftStr := row2.String()
	if row2W > 0 {
		ell := m.theme.Muted.Render("…")
		if row2W+2+ansi.StringWidth(ell) <= leftBudget {
			leftStr += " " + ell
		}
	}
	line2 := viewColumn(viewRightAligned(w, leftStr, badge), w)
	return []string{line1, line2}
}

// ---------------------------------------------------------------------------
// Mode A: multi-router overview cards and fleet telemetry
// ---------------------------------------------------------------------------

func (m *Model) graphsCardHeader(rtr string, sample roscope.RouterTelemetrySample, hasSample bool, width int) string {
	glyph, dotStyle := "◌", m.theme.StatusDotWarn
	if hasSample {
		if sample.Reachable {
			glyph, dotStyle = "●", m.theme.StatusDotOK
		} else if strings.TrimSpace(sample.LastError) != "" {
			glyph, dotStyle = "✕", m.theme.StatusDotErr
		}
	}
	var badges []string
	if hasSample {
		if sample.TempC != nil {
			badges = append(badges, m.theme.TempStyle(*sample.TempC).Render(fmt.Sprintf("%.0f°C", *sample.TempC)))
		}
		if sample.VoltageV != nil {
			badges = append(badges, m.theme.Charts.RX.Render(fmt.Sprintf("%.1fV", *sample.VoltageV)))
		}
		if !sample.Reachable {
			if strings.TrimSpace(sample.LastError) != "" {
				badges = append(badges, m.theme.ErrorText.Render("offline"))
			} else {
				badges = append(badges, m.theme.WarnText.Render("offline"))
			}
		}
	} else {
		badges = append(badges, m.theme.WarnText.Render("no data"))
	}
	badgeStr := strings.Join(badges, " ")
	for len(badges) > 0 && ansi.StringWidth(badgeStr) > max(0, width-12) {
		badges = badges[:len(badges)-1]
		badgeStr = strings.Join(badges, " ")
	}
	badgeW := ansi.StringWidth(badgeStr)
	leftBudget := width
	if badgeW > 0 {
		leftBudget = width - badgeW - 2
	}
	if leftBudget < 4 {
		leftBudget = width
	}
	nameBudget := max(1, min(18, leftBudget-2))
	name := viewFit(roscope.SanitizeDisplay(rtr), nameBudget)
	left := dotStyle.Render(glyph) + " " + m.graphsRouterNameStyle(rtr).Render(name)
	leftW := ansi.StringWidth(left)
	if hasSample {
		var meta []string
		if b := strings.TrimSpace(roscope.SanitizeDisplay(sample.BoardName)); b != "" {
			meta = append(meta, b)
		}
		if v := strings.TrimSpace(roscope.SanitizeDisplay(sample.Version)); v != "" {
			meta = append(meta, v)
		}
		if u := strings.TrimSpace(roscope.SanitizeDisplay(sample.Uptime)); u != "" {
			meta = append(meta, "up "+u)
		}
		for _, part := range meta {
			pw := ansi.StringWidth(part)
			if leftW+1+pw <= leftBudget {
				left += " " + m.theme.Muted.Render(part)
				leftW += 1 + pw
			}
		}
	}
	if badgeW == 0 {
		return viewColumn(left, width)
	}
	if leftW+badgeW <= width {
		return left + strings.Repeat(" ", width-leftW-badgeW) + badgeStr
	}
	return viewColumn(viewRightAligned(width, left, badgeStr), width)
}

func (m *Model) graphsCPUCardRow(rtr string, sample roscope.RouterTelemetrySample, width int) string {
	pct := graphsClampPct(float64(sample.CPULoadPct))
	cpuStyle := m.theme.CPUStyle(pct)
	tag := cpuStyle.Render("CPU ")
	var series []float64
	if m.graphs != nil && m.graphs.store != nil {
		series = m.graphs.store.CPUSeries(rtr, m.graphs.window)
	}
	sparkW := 0
	if width >= 28 {
		sparkW = min(18, max(6, width/4))
		if width-4-1-sparkW < 9 {
			sparkW = 0
		}
	}
	barW := width - 4
	if sparkW > 0 {
		barW = width - 4 - 1 - sparkW
	}
	if barW < 5 {
		barW = max(0, width-4)
		if barW < 5 {
			return viewColumn(tag, width)
		}
		return viewColumn(tag+viewProgressBar(pct, barW, cpuStyle, m.theme.Muted, cpuStyle), width)
	}
	bar := viewProgressBar(pct, barW, cpuStyle, m.theme.Muted, cpuStyle)
	if sparkW <= 0 {
		return viewColumn(tag+bar, width)
	}
	spark := RenderSparkline(series, sparkW, 100, func(v float64) lipgloss.Style {
		return m.theme.CPUStyle(v)
	})
	return viewColumn(tag+bar+" "+spark, width)
}

func (m *Model) graphsRAMCardRow(sample roscope.RouterTelemetrySample, width int) string {
	pct := graphsMemUsedPct(sample)
	bytesText := "—"
	if sample.MemTotal > 0 {
		bytesText = FormatBytesHuman(graphsMemUsedBytes(sample)) + "/" + FormatBytesHuman(sample.MemTotal)
	}
	diskPct := graphsDiskUsedPct(sample)
	diskText := ""
	if sample.DiskTotal > 0 || sample.DiskUsedPct > 0 {
		diskText = fmt.Sprintf("Disk %.0f%%", diskPct)
	}
	label := "RAM "
	labelStyled := m.theme.Charts.Mem.Render(label)
	fill := m.theme.Charts.Mem
	type cand struct {
		plain  string
		styled string
	}
	var cands []cand
	bytesStyled := m.theme.NormalText.Render(bytesText)
	if diskText != "" {
		cands = append(cands, cand{
			plain:  bytesText + "  " + diskText,
			styled: bytesStyled + "  " + m.theme.CPUStyle(diskPct).Render(diskText),
		})
	}
	cands = append(cands, cand{plain: bytesText, styled: bytesStyled})
	compact := strings.ReplaceAll(bytesText, " ", "")
	if compact != bytesText {
		cands = append(cands, cand{plain: compact, styled: m.theme.NormalText.Render(compact)})
	}
	for i, c := range cands {
		rightW := ansi.StringWidth(c.plain)
		barW := width - 4 - 1 - rightW
		if barW >= 9 || (i == len(cands)-1 && barW >= 5) {
			return viewColumn(labelStyled+viewProgressBar(pct, barW, fill, m.theme.Muted, fill)+" "+c.styled, width)
		}
	}
	return m.graphsGaugeRow(label, m.theme.Charts.Mem, fill, pct, bytesText, width)
}

func (m *Model) graphsCardFlowRow(rtr string, sample roscope.RouterTelemetrySample, width int) string {
	rx := sample.TotalRXBps
	tx := sample.TotalTXBps
	pps := sample.TotalRXPps + sample.TotalTXPps
	rxPart := m.theme.Charts.RX.Render("↓ " + FormatBitsPerSec(rx))
	txPart := m.theme.Charts.TX.Render("↑ " + FormatBitsPerSec(tx))
	ppsPart := m.theme.Muted.Render(FormatPacketsPerSec(pps))
	baseW := ansi.StringWidth(rxPart) + 1 + ansi.StringWidth(txPart) + 1 + ansi.StringWidth(ppsPart)
	line := rxPart + " " + txPart + " " + ppsPart
	remaining := width - baseW
	if remaining >= 5 && m.graphs != nil && m.graphs.store != nil {
		sparkW := min(20, remaining-1)
		if sparkW >= 4 {
			rxSeries, _ := m.graphs.store.InterfaceSeries(rtr, "", m.graphs.window)
			spark := RenderSparkline(rxSeries, sparkW, 0, func(float64) lipgloss.Style {
				return m.theme.Charts.RX
			})
			line += " " + spark
		}
	}
	return viewColumn(line, width)
}

func (m *Model) graphsCardBadgesRow(sample roscope.RouterTelemetrySample, reachable bool, width int) string {
	var flows string
	if reachable && sample.ConntrackAvailable {
		if sample.ConntrackMax > 0 {
			flows = m.theme.Charts.Flows.Render(fmt.Sprintf("Flows %d/%d", sample.ConntrackActive, sample.ConntrackMax))
		} else {
			flows = m.theme.Charts.Flows.Render(fmt.Sprintf("Flows %d", sample.ConntrackActive))
		}
	} else {
		flows = m.theme.Charts.Flows.Render("Flows") + " " + m.theme.Muted.Render("—")
	}
	wifiShort, wifiFull := "", ""
	if reachable && sample.WiFiAvailable {
		base := m.theme.Charts.WiFi.Render(fmt.Sprintf("WiFi %d", sample.WiFiClients))
		wifiShort = base
		wifiFull = base
		if sample.WiFiAvgSignalDBm != nil {
			wifiFull = base + " " + m.theme.RSSIStyle(*sample.WiFiAvgSignalDBm).Render(fmt.Sprintf("%ddBm", *sample.WiFiAvgSignalDBm))
		}
	} else {
		wifiShort = m.theme.Charts.WiFi.Render("WiFi") + " " + m.theme.Muted.Render("—")
		wifiFull = wifiShort
	}
	wgShort, wgFull := "", ""
	if reachable && (sample.WGAvailable || sample.WGTotalPeers > 0) {
		wgShort = m.theme.Charts.WG.Render(fmt.Sprintf("WG %d/%d", sample.WGActivePeers, sample.WGTotalPeers))
		wgFull = wgShort
		if sample.WGRXBps > 0 || sample.WGTXBps > 0 {
			wgFull = wgShort + " " + m.theme.Charts.WG.Render("↓ "+FormatBitsPerSec(sample.WGRXBps)+" ↑ "+FormatBitsPerSec(sample.WGTXBps))
		}
	} else {
		wgShort = m.theme.Charts.WG.Render("WG") + " " + m.theme.Muted.Render("—")
		wgFull = wgShort
	}
	attempts := []struct {
		parts []string
		sep   string
	}{
		{[]string{flows, wifiFull, wgFull}, " · "},
		{[]string{flows, wifiFull, wgFull}, " "},
		{[]string{flows, wifiFull, wgShort}, " · "},
		{[]string{flows, wifiFull, wgShort}, " "},
		{[]string{flows, wifiShort, wgShort}, " · "},
		{[]string{flows, wifiShort, wgShort}, " "},
	}
	for _, a := range attempts {
		if graphsSegmentsWidth(a.parts, a.sep) <= width {
			return graphsJoinSegments(a.parts, a.sep, width)
		}
	}
	return graphsJoinSegments([]string{flows, wifiShort, wgShort}, " ", width)
}

func (m *Model) graphsRouterCardContent(rtr string, sample roscope.RouterTelemetrySample, hasSample bool, width int) []string {
	reachable := hasSample && sample.Reachable
	lines := []string{m.graphsCardHeader(rtr, sample, hasSample, width)}
	if !reachable {
		errText := ""
		if hasSample {
			errText = strings.TrimSpace(roscope.SanitizeDisplay(sample.LastError))
		}
		if errText != "" {
			for _, ln := range wrapText("Error: "+errText, width) {
				lines = append(lines, m.theme.ErrorText.Render(viewColumn(ln, width)))
			}
		} else if !hasSample {
			lines = append(lines, m.theme.Muted.Render(viewColumn("Waiting for first telemetry sample.", width)))
		} else {
			lines = append(lines, m.theme.WarnText.Render(viewColumn("Router unreachable (no error detail reported).", width)))
		}
		lines = append(lines,
			m.theme.Muted.Render(viewColumn("CPU —", width)),
			m.theme.Muted.Render(viewColumn("RAM —", width)),
			m.theme.Muted.Render(viewColumn("↓ —  ↑ —", width)),
			m.graphsCardBadgesRow(roscope.RouterTelemetrySample{}, false, width),
		)
		return lines
	}
	lines = append(lines,
		m.graphsCPUCardRow(rtr, sample, width),
		m.graphsRAMCardRow(sample, width),
		m.graphsCardFlowRow(rtr, sample, width),
		m.graphsCardBadgesRow(sample, true, width),
	)
	return lines
}

func (m *Model) graphsRenderCard(rtr string, width int, boxed, focused bool) []string {
	sample, has := m.graphsLatest(rtr)
	if boxed {
		innerW := graphsInnerWidth(width)
		content := m.graphsRouterCardContent(rtr, sample, has, innerW)
		rs := m.theme.RouterStyle(rtr)
		border := rs
		if focused && !m.theme.NoColor {
			border = m.theme.DialogHead
		}
		return graphsBoxStyled("", rs, border, content, width, focused, false, "", m.theme.Muted)
	}
	return m.graphsRouterCardContent(rtr, sample, has, width)
}

func (m *Model) graphsFleetFlowPanel(width, chartH int, focused, zoomed bool) []string {
	innerW := graphsInnerWidth(width)
	var rx, tx []float64
	if m.graphs != nil && m.graphs.store != nil {
		rx, tx = m.graphs.store.FleetFlowSeries(m.graphs.window)
	}
	curRX, curTX := graphsLastValue(rx), graphsLastValue(tx)
	rxLeg := m.theme.Charts.RX.Render(fmt.Sprintf("● RX %s (peak %s)", FormatBitsPerSec(curRX), FormatBitsPerSec(graphsPeak(rx))))
	txLeg := m.theme.Charts.TX.Render(fmt.Sprintf("● TX %s (peak %s)", FormatBitsPerSec(curTX), FormatBitsPerSec(graphsPeak(tx))))
	body := graphsWrapSegments([]string{rxLeg, txLeg}, "  ", innerW)
	chart := RenderDualBrailleFlow(rx, tx, innerW, max(1, chartH), m.theme.Charts.RX, m.theme.Charts.TX, m.theme.Charts.Axis, FormatBitsPerSec)
	body = append(body, chart...)
	if zoomed {
		routers := m.graphsRouterList()
		if len(routers) > 0 {
			body = append(body, "")
			body = append(body, viewColumn(m.theme.TableHead.Render("Per-Router Traffic Breakdown"), innerW))
			for _, rtr := range routers {
				sample, ok := m.graphsLatest(rtr)
				if !ok {
					continue
				}
				body = append(body, m.graphsInterfaceRow(
					rtr, fmt.Sprintf("CPU %d%%", sample.CPULoadPct), sample.Reachable,
					sample.TotalRXBps, sample.TotalTXBps, sample.TotalRXPps, sample.TotalTXPps,
					0, 0, false, innerW,
				)...)
			}
		}
	}
	return m.graphsPanelBox("Fleet Aggregate Flow (RX/TX)", m.theme.Charts.RX, body, width, focused, zoomed)
}

func (m *Model) graphsLogBadgeParts(series roscope.LogFlowSeries) []string {
	total, warn, errs, auth := graphsLogCounts(series)
	return []string{
		m.theme.TableHead.Render(fmt.Sprintf("Total %d", total)),
		m.theme.WarnText.Render(fmt.Sprintf("WARN %d", warn)),
		m.theme.ErrorText.Render(fmt.Sprintf("ERROR %d", errs)),
		m.theme.AuthText.Render(fmt.Sprintf("AUTH %d", auth)),
	}
}

func (m *Model) graphsLogPanelBody(router string, width, chartH, maxTopics int) []string {
	series := m.graphsLogSeries(router)
	lines := graphsWrapSegments(m.graphsLogBadgeParts(series), "  ", width)
	peak := graphsPeak(series.Total)
	if series.PeakPerMin > peak {
		peak = series.PeakPerMin
	}
	colorFn := func(v float64) lipgloss.Style {
		return m.graphsLogIntensityStyle(v, peak)
	}
	chart := RenderBrailleChart(series.Total, width, max(1, chartH), 0, colorFn, m.theme.Charts.Axis, graphsEventsPerMinAxis)
	lines = append(lines, chart...)
	if maxTopics > 0 {
		lines = append(lines, viewColumn(m.theme.TableHead.Render("Top Topics"), width))
		lines = append(lines, m.graphsTopicBars(series, width, maxTopics)...)
	}
	return lines
}

func (m *Model) graphsFleetLogPanel(width, chartH int, focused, zoomed bool) []string {
	innerW := graphsInnerWidth(width)
	maxTopics := 0
	if zoomed {
		maxTopics = 15
	}
	body := m.graphsLogPanelBody("", innerW, max(1, chartH), maxTopics)
	if zoomed {
		series := m.graphsLogSeries("")
		body = append(body, "")
		body = append(body, viewColumn(m.theme.TableHead.Render("Per-Router Volume"), innerW))
		body = append(body, m.graphsRouterVolumeBars(series, innerW)...)
	}
	return m.graphsPanelBox("Log Activity Flow · Fleet", m.theme.Charts.WG, body, width, focused, zoomed)
}

func (m *Model) graphsOverviewContent(w, h int, routers []string) []string {
	st := m.ensureGraphsState()
	panelCount := len(routers) + 2
	selPanel := graphsCycleValue(st.selectedPanel, 0, panelCount)
	if st.zoomedPanel {
		chartH := max(6, min(14, h/3))
		switch selPanel {
		case len(routers):
			return m.graphsFleetFlowPanel(w, chartH, true, true)
		case len(routers) + 1:
			return m.graphsFleetLogPanel(w, chartH, true, true)
		}
		st.zoomedPanel = false
	}

	online := 0
	for _, rtr := range routers {
		if s, ok := m.graphsLatest(rtr); ok && s.Reachable {
			online++
		}
	}
	heading := []string{
		m.theme.PanelTitle.Render("Fleet Telemetry"),
		m.theme.Muted.Render(fmt.Sprintf("%d routers · %d online", len(routers), online)),
		m.theme.StatusDotOK.Render("● online") + "  " + m.theme.StatusDotWarn.Render("◌ offline") + "  " + m.theme.StatusDotErr.Render("✕ error"),
	}
	lines := []string{graphsJoinSegments(heading, "  ", w)}
	compact := w < 56
	if w >= 104 {
		colW := (w - 2) / 2
		rightW := w - 2 - colW
		for i := 0; i < len(routers); i += 2 {
			left := m.graphsRenderCard(routers[i], colW, true, selPanel == i)
			var right []string
			if i+1 < len(routers) {
				right = m.graphsRenderCard(routers[i+1], rightW, true, selPanel == i+1)
			}
			lines = append(lines, graphsZipColumns(left, right, colW, rightW, 2)...)
		}
	} else if compact {
		for i, rtr := range routers {
			if i > 0 {
				lines = append(lines, m.theme.Rule.Render(strings.Repeat("─", w)))
			}
			lines = append(lines, m.graphsRenderCard(rtr, w, false, selPanel == i)...)
		}
	} else {
		for i, rtr := range routers {
			lines = append(lines, m.graphsRenderCard(rtr, w, true, selPanel == i)...)
		}
	}

	lines = append(lines, "")
	chartH := 8
	if h >= 32 {
		chartH = 10
	} else if h < 20 {
		chartH = 5
	}
	flowIdx := len(routers)
	logIdx := len(routers) + 1
	if w >= 104 {
		colW := (w - 2) / 2
		rightW := w - 2 - colW
		left := m.graphsFleetFlowPanel(colW, chartH, selPanel == flowIdx, false)
		right := m.graphsFleetLogPanel(rightW, chartH, selPanel == logIdx, false)
		lines = append(lines, graphsZipColumns(left, right, colW, rightW, 2)...)
	} else {
		lines = append(lines, m.graphsFleetFlowPanel(w, chartH, selPanel == flowIdx, false)...)
		lines = append(lines, "")
		lines = append(lines, m.graphsFleetLogPanel(w, chartH, selPanel == logIdx, false)...)
	}
	return lines
}

// ---------------------------------------------------------------------------
// Mode B: single-router drilldown panels
// ---------------------------------------------------------------------------

const graphsDrilldownPanelCount = 4

func (m *Model) graphsDrilldownContent(w, h int, router string) []string {
	st := m.ensureGraphsState()
	selPanel := graphsCycleValue(st.selectedPanel, 0, graphsDrilldownPanelCount)

	var lines []string
	sample, has := m.graphsLatest(router)
	if !has {
		lines = append(lines, m.theme.WarnText.Render(viewColumn("◌ "+roscope.SanitizeDisplay(router)+": waiting for first telemetry sample", w)))
	} else if !sample.Reachable {
		errText := strings.TrimSpace(roscope.SanitizeDisplay(sample.LastError))
		msg := "◌ " + roscope.SanitizeDisplay(router) + ": router unreachable"
		style := m.theme.WarnText
		if errText != "" {
			msg = "✕ " + roscope.SanitizeDisplay(router) + ": " + errText
			style = m.theme.ErrorText
		}
		for _, ln := range wrapText(msg, w) {
			lines = append(lines, style.Render(viewColumn(ln, w)))
		}
	}

	if st.zoomedPanel {
		avail := max(8, h-len(lines))
		chartH := max(6, min(12, avail/3))
		switch selPanel {
		case 0:
			// Fullscreen traffic panel shows a taller Braille chart + viewport-sized
			// sliding interface list so ↑/↓ keeps the selected interface visible even
			// on routers with 30+ interfaces.
			maxIfaceRows := max(8, avail-chartH-6)
			lines = append(lines, m.graphsTrafficPanel(router, w, chartH, maxIfaceRows, true, true)...)
		case 1:
			lines = append(lines, m.graphsSystemPanel(router, w, max(6, min(10, avail/4)), true, true)...)
		case 2:
			lines = append(lines, m.graphsConnectionsPanel(router, w, true, true)...)
		case 3:
			lines = append(lines, m.graphsLogPanel(router, w, chartH, 20, true, true)...)
		}
		return lines
	}

	grid := w >= 104 && h >= 20
	if grid {
		colW := (w - 2) / 2
		rightW := w - 2 - colW
		maxIfaceRows := max(6, min(12, h-24))
		p1 := m.graphsTrafficPanel(router, colW, 5, maxIfaceRows, selPanel == 0, false)
		p2 := m.graphsSystemPanel(router, rightW, 5, selPanel == 1, false)
		p3 := m.graphsConnectionsPanel(router, rightW, selPanel == 2, false)
		p4 := m.graphsLogPanel(router, colW, 5, 5, selPanel == 3, false)
		// Flow lower panels into the shorter column (masonry) so a router with
		// many interfaces never pushes Connections, Wi-Fi & WireGuard off-screen
		// while leaving blank space under CPU & System Health.
		leftCol := append([]string(nil), p1...)
		rightCol := append([]string(nil), p2...)
		if len(rightCol) <= len(leftCol) {
			rightCol = append(rightCol, "")
			rightCol = append(rightCol, p3...)
			if len(leftCol) <= len(rightCol) {
				leftCol = append(leftCol, "")
				leftCol = append(leftCol, p4...)
			} else {
				p4Right := m.graphsLogPanel(router, rightW, 5, 5, selPanel == 3, false)
				rightCol = append(rightCol, "")
				rightCol = append(rightCol, p4Right...)
			}
		} else {
			p3Left := m.graphsConnectionsPanel(router, colW, selPanel == 2, false)
			leftCol = append(leftCol, "")
			leftCol = append(leftCol, p3Left...)
			if len(rightCol) <= len(leftCol) {
				p4Right := m.graphsLogPanel(router, rightW, 5, 5, selPanel == 3, false)
				rightCol = append(rightCol, "")
				rightCol = append(rightCol, p4Right...)
			} else {
				leftCol = append(leftCol, "")
				leftCol = append(leftCol, p4...)
			}
		}
		lines = append(lines, graphsZipColumns(leftCol, rightCol, colW, rightW, 2)...)
	} else {
		lines = append(lines, m.graphsTrafficPanel(router, w, 4, 8, selPanel == 0, false)...)
		lines = append(lines, "")
		lines = append(lines, m.graphsSystemPanel(router, w, 5, selPanel == 1, false)...)
		lines = append(lines, "")
		lines = append(lines, m.graphsConnectionsPanel(router, w, selPanel == 2, false)...)
		lines = append(lines, "")
		lines = append(lines, m.graphsLogPanel(router, w, 5, 5, selPanel == 3, false)...)
	}
	return lines
}

func (m *Model) graphsTrafficPanel(router string, width, chartH, maxIfaceRows int, focused, zoomed bool) []string {
	innerW := graphsInnerWidth(width)
	st := m.ensureGraphsState()
	sample, has := m.graphsLatest(router)
	var rates []roscope.InterfaceRate
	if has {
		rates = sample.InterfaceRates
	}
	sel := st.selectedIface
	if sel < 0 || sel > len(rates) {
		sel = 0
	}
	ifaceName := ""
	if sel > 0 {
		ifaceName = rates[sel-1].Name
	}
	var rxSeries, txSeries []float64
	if st.store != nil {
		rxSeries, txSeries = st.store.InterfaceSeries(router, ifaceName, st.window)
	}
	fallbackRX, fallbackTX := sample.TotalRXBps, sample.TotalTXBps
	if sel > 0 {
		fallbackRX, fallbackTX = rates[sel-1].RXBps, rates[sel-1].TXBps
	}
	curRX := graphsLastValueOr(rxSeries, fallbackRX)
	curTX := graphsLastValueOr(txSeries, fallbackTX)
	peakRX, peakTX := graphsPeak(rxSeries), graphsPeak(txSeries)
	if peakRX < curRX {
		peakRX = curRX
	}
	if peakTX < curTX {
		peakTX = curTX
	}
	rxLeg := m.theme.Charts.RX.Render(fmt.Sprintf("● RX %s (peak %s)", FormatBitsPerSec(curRX), FormatBitsPerSec(peakRX)))
	txLeg := m.theme.Charts.TX.Render(fmt.Sprintf("● TX %s (peak %s)", FormatBitsPerSec(curTX), FormatBitsPerSec(peakTX)))
	body := graphsWrapSegments([]string{rxLeg, txLeg}, "  ", innerW)
	chart := RenderDualBrailleFlow(rxSeries, txSeries, innerW, max(4, chartH), m.theme.Charts.RX, m.theme.Charts.TX, m.theme.Charts.Axis, FormatBitsPerSec)
	body = append(body, chart...)

	totalIfaces := 1 + len(rates)
	winStart, winEnd := 0, totalIfaces
	if maxIfaceRows > 0 && totalIfaces > maxIfaceRows {
		winStart = sel - maxIfaceRows/2
		if winStart < 0 {
			winStart = 0
		}
		if winStart+maxIfaceRows > totalIfaces {
			winStart = totalIfaces - maxIfaceRows
		}
		winEnd = winStart + maxIfaceRows
	}
	ifaceHeading := m.theme.TableHead.Render("Top Interfaces")
	if winEnd-winStart < totalIfaces {
		ifaceHeading += " " + m.theme.Muted.Render(fmt.Sprintf("(%d–%d of %d) ↑/↓ select", winStart+1, winEnd, totalIfaces))
	} else {
		ifaceHeading += " " + m.theme.Muted.Render("↑/↓ select")
	}
	body = append(body, viewColumn(ifaceHeading, innerW))

	var aggErrs, aggDrops uint64
	for _, r := range rates {
		aggErrs += r.RXErrDelta + r.TXErrDelta
		aggDrops += r.RXDrpDelta + r.TXDrpDelta
	}
	for idx := winStart; idx < winEnd; idx++ {
		if idx == 0 {
			body = append(body, m.graphsInterfaceRow(
				"Aggregate", "all", has && sample.Reachable,
				sample.TotalRXBps, sample.TotalTXBps, sample.TotalRXPps, sample.TotalTXPps,
				aggErrs, aggDrops, sel == 0, innerW,
			)...)
			continue
		}
		r := rates[idx-1]
		body = append(body, m.graphsInterfaceRow(
			r.Name, r.Type, r.Running, r.RXBps, r.TXBps, r.RXPps, r.TXPps,
			r.RXErrDelta+r.TXErrDelta, r.RXDrpDelta+r.TXDrpDelta,
			sel == idx, innerW,
		)...)
	}
	title := "Interface Traffic Flow · Aggregate"
	if sel > 0 && ifaceName != "" {
		title = "Interface Traffic Flow · " + roscope.SanitizeDisplay(ifaceName)
	}
	return m.graphsPanelBox(title, m.theme.Charts.RX, body, width, focused, zoomed)
}

func (m *Model) graphsInterfaceRow(name, typ string, running bool, rx, tx, rxp, txp float64, errs, drops uint64, selected bool, width int) []string {
	if width <= 0 {
		return nil
	}
	glyph, dotStyle := "●", m.theme.StatusDotOK
	if !running {
		glyph, dotStyle = "◌", m.theme.StatusDotWarn
	}
	rxRaw := "↓ " + FormatBitsPerSec(rx)
	txRaw := "↑ " + FormatBitsPerSec(tx)
	ppsRaw := FormatPacketsPerSec(rxp + txp)
	rxW, txW, ppsW := ansi.StringWidth(rxRaw), ansi.StringWidth(txRaw), ansi.StringWidth(ppsRaw)
	suffixW := rxW + 1 + txW + 1 + ppsW
	errRaw := ""
	if errs > 0 || drops > 0 {
		var parts []string
		if errs > 0 {
			parts = append(parts, fmt.Sprintf("err=%d", errs))
		}
		if drops > 0 {
			parts = append(parts, fmt.Sprintf("drop=%d", drops))
		}
		errRaw = strings.Join(parts, " ")
	}
	cleanName := roscope.SanitizeDisplay(name)
	cleanType := roscope.SanitizeDisplay(typ)
	marker := "  "
	if selected {
		marker = "› "
	}
	lead := 4 // marker(2) + dot(1) + space(1)
	nameW := -1
	typeW := 0
	useType := false
	typeNeed := ansi.StringWidth(cleanType)
	if width >= 50 && typeNeed > 0 {
		tw := min(typeNeed, 9)
		if nw := width - (lead + 1 + tw + 1 + suffixW); nw >= 5 {
			nameW = nw
			typeW = tw
			useType = true
		}
	}
	if nameW < 0 {
		if nw := width - (lead + 1 + suffixW); nw >= 5 {
			nameW = nw
		}
	}
	if nameW >= 5 {
		nameText := viewFit(cleanName, nameW)
		typeText := ""
		if useType {
			typeText = viewFit(cleanType, typeW)
		}
		if selected {
			plain := marker + glyph + " " + viewColumn(nameText, nameW)
			if useType {
				plain += " " + typeText
			}
			plain += " " + rxRaw + " " + txRaw + " " + ppsRaw
			lines := []string{m.theme.Selected.Render(viewColumn(plain, width))}
			if errRaw != "" {
				lines = append(lines, viewColumn("  "+m.theme.Charts.Err.Render(errRaw), width))
			}
			return lines
		}
		line := marker + dotStyle.Render(glyph) + " " + viewColumn(m.theme.NormalText.Render(nameText), nameW)
		if useType {
			line += " " + m.theme.Muted.Render(typeText)
		}
		line += " " + m.theme.Charts.RX.Render(rxRaw) + " " + m.theme.Charts.TX.Render(txRaw) + " " + m.theme.Muted.Render(ppsRaw)
		lines := []string{viewColumn(line, width)}
		if errRaw != "" {
			lines = append(lines, viewColumn("  "+m.theme.Charts.Err.Render(errRaw), width))
		}
		return lines
	}

	// Narrow terminals: two-line compact layout.
	typeBudget := 0
	if cleanType != "" && width >= 24 {
		typeBudget = min(typeNeed, min(9, max(4, width/4)))
	}
	nameBudget := width - lead - 1
	if typeBudget > 0 {
		nameBudget -= typeBudget + 1
	}
	if nameBudget < 4 {
		typeBudget = 0
		nameBudget = width - lead
	}
	nameBudget = max(1, nameBudget)
	nameText := viewFit(cleanName, nameBudget)
	if selected {
		plain := marker + glyph + " " + nameText
		if typeBudget > 0 {
			plain += " " + viewFit(cleanType, typeBudget)
		}
		lines := []string{m.theme.Selected.Render(viewColumn(plain, width))}
		lines = append(lines, m.graphsInterfaceSuffixLines(rxRaw, txRaw, ppsRaw, errRaw, 2, width)...)
		return lines
	}
	line1 := marker + dotStyle.Render(glyph) + " " + m.theme.NormalText.Render(nameText)
	if typeBudget > 0 {
		line1 += " " + m.theme.Muted.Render(viewFit(cleanType, typeBudget))
	}
	lines := []string{viewColumn(line1, width)}
	lines = append(lines, m.graphsInterfaceSuffixLines(rxRaw, txRaw, ppsRaw, errRaw, 2, width)...)
	return lines
}

func (m *Model) graphsInterfaceSuffixLines(rxRaw, txRaw, ppsRaw, errRaw string, indent, width int) []string {
	rxW, txW, ppsW := ansi.StringWidth(rxRaw), ansi.StringWidth(txRaw), ansi.StringWidth(ppsRaw)
	prefix := strings.Repeat(" ", max(0, indent))
	prefixW := len(prefix)
	var lines []string
	styled := []string{
		m.theme.Charts.RX.Render(rxRaw),
		m.theme.Charts.TX.Render(txRaw),
		m.theme.Muted.Render(ppsRaw),
	}
	if prefixW+rxW+1+txW+1+ppsW <= width {
		lines = append(lines, viewColumn(prefix+styled[0]+" "+styled[1]+" "+styled[2], width))
	} else if prefixW+rxW+1+txW <= width {
		lines = append(lines, viewColumn(prefix+styled[0]+" "+styled[1], width))
		lines = append(lines, viewColumn(prefix+styled[2], width))
	} else {
		for _, seg := range styled {
			lines = append(lines, viewColumn(prefix+seg, width))
		}
	}
	if errRaw != "" {
		lines = append(lines, viewColumn(prefix+m.theme.Charts.Err.Render(errRaw), width))
	}
	return lines
}

func (m *Model) graphsGaugeRow(label string, labelStyle, fillStyle lipgloss.Style, pct float64, rightText string, width int) string {
	if width <= 0 {
		return ""
	}
	labelW := ansi.StringWidth(label)
	if width <= labelW {
		return viewColumn(labelStyle.Render(viewFit(label, width)), width)
	}
	rightW := ansi.StringWidth(rightText)
	if rightText != "" {
		if barW := width - labelW - 1 - rightW; barW >= 9 {
			return viewColumn(labelStyle.Render(label)+viewProgressBar(pct, barW, fillStyle, m.theme.Muted, fillStyle)+" "+m.theme.NormalText.Render(rightText), width)
		}
	}
	barW := width - labelW
	if barW >= 5 {
		return viewColumn(labelStyle.Render(label)+viewProgressBar(pct, barW, fillStyle, m.theme.Muted, fillStyle), width)
	}
	return viewColumn(labelStyle.Render(label)+m.theme.NormalText.Render(rightText), width)
}

func (m *Model) graphsRAMRow(sample roscope.RouterTelemetrySample, width int) string {
	pct := graphsMemUsedPct(sample)
	bytesText := "—"
	if sample.MemTotal > 0 {
		bytesText = FormatBytesHuman(graphsMemUsedBytes(sample)) + "/" + FormatBytesHuman(sample.MemTotal)
	}
	return m.graphsGaugeRow("RAM ", m.theme.Charts.Mem, m.theme.Charts.Mem, pct, bytesText, width)
}

func (m *Model) graphsCoreBars(cpu []int, width int) []string {
	if len(cpu) == 0 {
		return nil
	}
	cols := 1
	gap := 2
	cellW := width
	if width >= 48 {
		cols = 2
		cellW = (width - gap) / 2
	}
	if cellW < 12 {
		cols = 1
		cellW = width
	}
	var lines []string
	for i := 0; i < len(cpu); i += cols {
		line := ""
		for c := 0; c < cols; c++ {
			idx := i + c
			if idx >= len(cpu) {
				break
			}
			if c > 0 {
				line += strings.Repeat(" ", gap)
			}
			pct := graphsClampPct(float64(cpu[idx]))
			style := m.theme.CPUStyle(pct)
			tag := fmt.Sprintf("Core %d ", idx)
			tagW := ansi.StringWidth(tag)
			barW := cellW - tagW
			cell := style.Render(tag)
			if barW >= 5 {
				cell += viewProgressBar(pct, barW, style, m.theme.Muted, style)
			} else {
				cell = style.Render(viewFit(tag+fmt.Sprintf("%.0f%%", pct), cellW))
			}
			line += viewColumn(cell, cellW)
		}
		lines = append(lines, viewColumn(line, width))
	}
	return lines
}

func (m *Model) graphsSystemStrip(sample roscope.RouterTelemetrySample, width int) []string {
	tempSeg := m.theme.Muted.Render("Temp —")
	if sample.TempC != nil {
		tempSeg = m.theme.TempStyle(*sample.TempC).Render(fmt.Sprintf("Temp %.0f°C", *sample.TempC))
	}
	voltSeg := m.theme.Muted.Render("Voltage —")
	if sample.VoltageV != nil {
		voltSeg = m.theme.Charts.RX.Render(fmt.Sprintf("Voltage %.1fV", *sample.VoltageV))
	}
	fanSeg := m.theme.Muted.Render("Fan —")
	if sample.FanRPM != nil {
		fanSeg = m.theme.Charts.WG.Render(fmt.Sprintf("Fan %d RPM", *sample.FanRPM))
	}
	kv := func(label, value string) string {
		v := strings.TrimSpace(roscope.SanitizeDisplay(value))
		if v == "" {
			v = "—"
		}
		return m.theme.Muted.Render(label+" ") + m.theme.NormalText.Render(v)
	}
	segs := []string{
		tempSeg,
		voltSeg,
		fanSeg,
		kv("Board", sample.BoardName),
		kv("Version", sample.Version),
		kv("Uptime", sample.Uptime),
	}
	return graphsWrapSegments(segs, " · ", width)
}

func (m *Model) graphsSystemPanel(router string, width, chartH int, focused, zoomed bool) []string {
	innerW := graphsInnerWidth(width)
	st := m.ensureGraphsState()
	sample, has := m.graphsLatest(router)
	var cpuSeries []float64
	if st.store != nil {
		cpuSeries = st.store.CPUSeries(router, st.window)
	}
	chart := RenderBrailleChart(cpuSeries, innerW, max(4, chartH), 100, func(v float64) lipgloss.Style {
		return m.theme.CPUStyle(v)
	}, m.theme.Charts.Axis, func(v float64) string {
		return fmt.Sprintf("%.0f%%", v)
	})
	body := append([]string{}, chart...)
	if has && len(sample.PerCoreCPU) > 0 {
		body = append(body, m.graphsCoreBars(sample.PerCoreCPU, innerW)...)
	} else {
		body = append(body, m.theme.Muted.Render(viewColumn("Per-core CPU —", innerW)))
	}
	body = append(body, m.graphsRAMRow(sample, innerW))
	if zoomed && st.store != nil {
		memSeries := st.store.MemSeries(router, st.window)
		body = append(body, viewColumn(m.theme.TableHead.Render("Memory Utilization History"), innerW))
		memChart := RenderBrailleChart(memSeries, innerW, max(4, min(7, chartH)), 100, func(float64) lipgloss.Style {
			return m.theme.Charts.Mem
		}, m.theme.Charts.Axis, func(v float64) string {
			return fmt.Sprintf("%.0f%%", v)
		})
		body = append(body, memChart...)
	}
	diskPct := graphsDiskUsedPct(sample)
	diskRight := "—"
	if sample.DiskTotal > 0 {
		diskRight = FormatBytesHuman(graphsDiskUsedBytes(sample)) + "/" + FormatBytesHuman(sample.DiskTotal)
	} else if sample.DiskUsedPct > 0 {
		diskRight = fmt.Sprintf("%.0f%%", diskPct)
	}
	body = append(body, m.graphsGaugeRow("Disk ", m.theme.Charts.WG, m.theme.Charts.WG, diskPct, diskRight, innerW))
	if zoomed && has && (sample.CPUCount > 0 || sample.CPUFreqMHz > 0) {
		hw := fmt.Sprintf("CPUs %d · Freq %d MHz · Load %d%%", sample.CPUCount, sample.CPUFreqMHz, sample.CPULoadPct)
		body = append(body, m.theme.Muted.Render(viewColumn(hw, innerW)))
	}
	body = append(body, m.graphsSystemStrip(sample, innerW)...)
	return m.graphsPanelBox("CPU & System Health", m.theme.Charts.CPUOk, body, width, focused, zoomed)
}

func (m *Model) graphsPrefixedSpark(label string, values []float64, width int, colorFn func(float64) lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	labelW := ansi.StringWidth(label)
	if width <= labelW+2 {
		return viewColumn(RenderSparkline(values, width, 0, colorFn), width)
	}
	return viewColumn(m.theme.Muted.Render(label)+RenderSparkline(values, width-labelW, 0, colorFn), width)
}

func (m *Model) graphsConnectionsPanel(router string, width int, focused, zoomed bool) []string {
	innerW := graphsInnerWidth(width)
	st := m.ensureGraphsState()
	sample, has := m.graphsLatest(router)
	var body []string

	// Conntrack flows.
	var ctSeries []float64
	if st.store != nil {
		ctSeries = st.store.ConntrackSeries(router, st.window)
	}
	if (has && sample.ConntrackAvailable) || sample.ConntrackActive > 0 || graphsHasPositive(ctSeries) {
		active, maxEntries := sample.ConntrackActive, sample.ConntrackMax
		prefix := m.theme.Charts.Flows.Render("Flows ")
		if maxEntries > 0 {
			prefix += m.theme.Charts.Flows.Render(fmt.Sprintf("%d/%d", active, maxEntries))
		} else {
			prefix += m.theme.Charts.Flows.Render(fmt.Sprintf("%d/—", active))
		}
		pct := 0.0
		if maxEntries > 0 {
			pct = graphsClampPct(float64(active) / float64(maxEntries) * 100)
		}
		prefixW := ansi.StringWidth(prefix)
		if barW := innerW - prefixW - 1; barW >= 5 {
			body = append(body, viewColumn(prefix+" "+viewProgressBar(pct, barW, m.theme.Charts.Flows, m.theme.Muted, m.theme.Charts.Flows), innerW))
		} else {
			body = append(body, viewColumn(prefix, innerW))
		}
		if zoomed {
			ctChart := RenderBrailleChart(ctSeries, innerW, 5, 0, func(float64) lipgloss.Style {
				return m.theme.Charts.Flows
			}, m.theme.Charts.Axis, func(v float64) string {
				return fmt.Sprintf("%.0f", v)
			})
			body = append(body, ctChart...)
		} else {
			body = append(body, m.graphsPrefixedSpark("trend ", ctSeries, innerW, func(float64) lipgloss.Style {
				return m.theme.Charts.Flows
			}))
		}
	} else {
		body = append(body, m.theme.Muted.Render(viewColumn("Flows — unavailable", innerW)))
	}

	if zoomed {
		body = append(body, "")
	}

	// Wi-Fi clients and signal.
	var wifiSeries []float64
	if st.store != nil {
		wifiSeries = st.store.WiFiSeries(router, st.window)
	}
	wifiAvail := (has && sample.WiFiAvailable) || sample.WiFiClients > 0 || len(sample.WiFiByInterface) > 0 || graphsHasPositive(wifiSeries)
	if wifiAvail {
		segs := []string{m.theme.Charts.WiFi.Render(fmt.Sprintf("WiFi %d clients", sample.WiFiClients))}
		if sample.WiFiAvgSignalDBm != nil {
			segs = append(segs, m.theme.Muted.Render("avg ")+m.theme.RSSIStyle(*sample.WiFiAvgSignalDBm).Render(fmt.Sprintf("%ddBm", *sample.WiFiAvgSignalDBm)))
		}
		if sample.WiFiMinSignalDBm != nil {
			segs = append(segs, m.theme.Muted.Render("worst ")+m.theme.RSSIStyle(*sample.WiFiMinSignalDBm).Render(fmt.Sprintf("%ddBm", *sample.WiFiMinSignalDBm)))
		}
		body = append(body, graphsWrapSegments(segs, "  ", innerW)...)
		if zoomed {
			wifiChart := RenderBrailleChart(wifiSeries, innerW, 4, 0, func(float64) lipgloss.Style {
				return m.theme.Charts.WiFi
			}, m.theme.Charts.Axis, func(v float64) string {
				return fmt.Sprintf("%.0f", v)
			})
			body = append(body, wifiChart...)
		} else {
			body = append(body, m.graphsPrefixedSpark("clients ", wifiSeries, innerW, func(float64) lipgloss.Style {
				return m.theme.Charts.WiFi
			}))
		}
		if len(sample.WiFiByInterface) > 0 {
			radios := graphsSortedCounts(sample.WiFiByInterface)
			if zoomed {
				maxRadio := 1
				for _, rc := range radios {
					if rc.Count > maxRadio {
						maxRadio = rc.Count
					}
				}
				for _, rc := range radios {
					if strings.TrimSpace(rc.Name) == "" {
						continue
					}
					pct := float64(rc.Count) / float64(maxRadio) * 100
					label := fmt.Sprintf("%-18s ", viewFit(roscope.SanitizeDisplay(rc.Name), 18))
					body = append(body, m.graphsGaugeRow(label, m.theme.Charts.WiFi, m.theme.Charts.WiFi, pct, fmt.Sprintf("%d clients", rc.Count), innerW))
				}
			} else {
				var radioSegs []string
				for _, rc := range radios {
					if strings.TrimSpace(rc.Name) == "" {
						continue
					}
					radioSegs = append(radioSegs, m.theme.Charts.WiFi.Render(fmt.Sprintf("%s %d", roscope.SanitizeDisplay(rc.Name), rc.Count)))
				}
				if len(radioSegs) > 0 {
					body = append(body, graphsWrapSegments(radioSegs, " · ", innerW)...)
				}
			}
		}
	} else {
		body = append(body, m.theme.Muted.Render(viewColumn("WiFi — unavailable", innerW)))
	}

	if zoomed {
		body = append(body, "")
	}

	// WireGuard peers and tunnel flow.
	var wgRx, wgTx []float64
	if st.store != nil {
		wgRx, wgTx = st.store.WGFlowSeries(router, st.window)
	}
	wgAvail := (has && sample.WGAvailable) || sample.WGTotalPeers > 0 || len(sample.WGPeers) > 0 || graphsHasPositive(wgRx) || graphsHasPositive(wgTx)
	if wgAvail {
		total, active := sample.WGTotalPeers, sample.WGActivePeers
		if total == 0 && len(sample.WGPeers) > 0 {
			total = len(sample.WGPeers)
		}
		segs := []string{
			m.theme.Charts.WG.Render(fmt.Sprintf("WG %d/%d peers", active, total)),
			m.theme.Charts.WG.Render("↓ " + FormatBitsPerSec(sample.WGRXBps)),
			m.theme.Charts.WG.Render("↑ " + FormatBitsPerSec(sample.WGTXBps)),
		}
		body = append(body, graphsWrapSegments(segs, "  ", innerW)...)
		if zoomed {
			wgChart := RenderDualBrailleFlow(wgRx, wgTx, innerW, 5, m.theme.Charts.RX, m.theme.Charts.TX, m.theme.Charts.Axis, FormatBitsPerSec)
			body = append(body, wgChart...)
			if len(sample.WGPeers) > 0 {
				body = append(body, viewColumn(m.theme.TableHead.Render("WireGuard Peers"), innerW))
				for _, peer := range sample.WGPeers {
					dot := m.theme.StatusDotWarn.Render("◌")
					hs := "no handshake"
					if peer.HasHandshake {
						if peer.LastHandshake <= 3*time.Minute {
							dot = m.theme.StatusDotOK.Render("●")
						}
						hs = peer.LastHandshake.Round(time.Second).String() + " ago"
					}
					pName := strings.TrimSpace(roscope.SanitizeDisplay(peer.Name))
					if pName == "" {
						pName = "(unnamed peer)"
					}
					pIface := roscope.SanitizeDisplay(peer.Interface)
					row := fmt.Sprintf("  %s %-18s %-12s %-14s ↓ %s  ↑ %s",
						dot,
						viewFit(pName, 18),
						viewFit(pIface, 12),
						hs,
						FormatBytesHuman(peer.RXBytes),
						FormatBytesHuman(peer.TXBytes),
					)
					body = append(body, viewColumn(viewFit(row, innerW), innerW))
				}
			}
		} else {
			n := max(len(wgRx), len(wgTx))
			combined := make([]float64, n)
			for i := 0; i < n; i++ {
				if i < len(wgRx) {
					combined[i] += wgRx[i]
				}
				if i < len(wgTx) {
					combined[i] += wgTx[i]
				}
			}
			body = append(body, m.graphsPrefixedSpark("tunnel ", combined, innerW, func(float64) lipgloss.Style {
				return m.theme.Charts.WG
			}))
		}
	} else {
		body = append(body, m.theme.Muted.Render(viewColumn("WG — unavailable", innerW)))
	}
	return m.graphsPanelBox("Connections, Wi-Fi & WireGuard", m.theme.Charts.Flows, body, width, focused, zoomed)
}

func (m *Model) graphsLogPanel(router string, width, chartH, maxTopics int, focused, zoomed bool) []string {
	innerW := graphsInnerWidth(width)
	body := m.graphsLogPanelBody(router, innerW, chartH, maxTopics)
	title := "Log Activity Flow · " + roscope.SanitizeDisplay(router)
	return m.graphsPanelBox(title, m.theme.Charts.WG, body, width, focused, zoomed)
}

// ---------------------------------------------------------------------------
// Topics and file-only fallback
// ---------------------------------------------------------------------------

func (m *Model) graphsTopicBars(series roscope.LogFlowSeries, width, maxRows int) []string {
	counts := graphsSortedCounts(series.TopicTotal)
	if len(counts) == 0 {
		return []string{m.theme.Muted.Render(viewColumn("No topics recorded in this window.", width))}
	}
	if maxRows > 0 && len(counts) > maxRows {
		counts = counts[:maxRows]
	}
	maxCount := 1
	for _, tc := range counts {
		if tc.Count > maxCount {
			maxCount = tc.Count
		}
	}
	lines := make([]string, 0, len(counts))
	for _, tc := range counts {
		nameW := max(8, min(18, width/4))
		if nameW > width-12 {
			nameW = max(4, width-12)
		}
		countText := fmt.Sprintf("%d", tc.Count)
		countW := ansi.StringWidth(countText)
		barW := width - nameW - 1 - 1 - countW
		if barW < 5 {
			name := m.theme.NormalText.Render(viewFit(roscope.SanitizeDisplay(tc.Name), width-4))
			lines = append(lines, viewColumn(name+" "+m.theme.Muted.Render(countText), width))
			continue
		}
		pct := float64(tc.Count) / float64(maxCount) * 100
		name := viewColumn(m.theme.NormalText.Render(viewFit(roscope.SanitizeDisplay(tc.Name), nameW)), nameW)
		bar := viewProgressBar(pct, barW, m.theme.Charts.WG, m.theme.Muted, m.theme.Charts.WG)
		lines = append(lines, name+" "+bar+" "+m.theme.Muted.Render(countText))
	}
	return lines
}

func (m *Model) graphsRouterVolumeBars(series roscope.LogFlowSeries, width int) []string {
	counts := graphsSortedCounts(series.RouterTotal)
	if len(counts) == 0 {
		return []string{m.theme.Muted.Render(viewColumn("No router activity in this window.", width))}
	}
	maxCount := 1
	for _, rc := range counts {
		if rc.Count > maxCount {
			maxCount = rc.Count
		}
	}
	maxRows := len(counts)
	if maxRows > 8 {
		maxRows = 8
	}
	lines := make([]string, 0, maxRows)
	for _, rc := range counts[:maxRows] {
		rstyle := m.theme.RouterStyle(rc.Name)
		nameStyle := m.graphsRouterNameStyle(rc.Name)
		countText := fmt.Sprintf("%d ev", rc.Count)
		countW := ansi.StringWidth(countText)
		nameW := max(10, min(20, width/4))
		if nameW > width-16 {
			nameW = max(4, width-16)
		}
		barW := width - nameW - 1 - 1 - countW
		if barW < 5 {
			name := nameStyle.Render(viewFit(roscope.SanitizeDisplay(rc.Name), width-6))
			lines = append(lines, viewColumn(name+" "+m.theme.Muted.Render(countText), width))
			continue
		}
		pct := float64(rc.Count) / float64(maxCount) * 100
		name := viewColumn(nameStyle.Render(viewFit(roscope.SanitizeDisplay(rc.Name), nameW)), nameW)
		bar := viewProgressBar(pct, barW, rstyle, m.theme.Muted, rstyle)
		lines = append(lines, name+" "+bar+" "+m.theme.Muted.Render(countText))
	}
	return lines
}

func (m *Model) graphsFileOnlyContent(w, h int) []string {
	st := m.ensureGraphsState()
	series := m.graphsLogSeries("")
	subtitle := "File-only mode · no live RouterOS telemetry inputs detected"
	tip := "Tip: configure a routeros-api or routeros-rest input (roscope setup --api) for live CPU, interface flow, Wi-Fi, and WireGuard graphs."
	if st.liveInputsPresent {
		if st.pollInterval <= 0 {
			subtitle = "Live telemetry polling is off (metrics_interval: off) · press 'm' to enable or 'r' to poll once"
			tip = "Tip: change Metrics poll interval in 4 Settings or press 'm' to start live RouterOS graphs."
		} else {
			subtitle = "Waiting for first live RouterOS telemetry sample… (press 'r' to poll now)"
			tip = "Live RouterOS telemetry inputs are configured; showing log activity until the first router sample arrives."
		}
	}
	lines := []string{
		viewColumn(m.theme.PanelTitle.Render("Log Flow & Event Telemetry"), w),
		viewColumn(m.theme.Muted.Render(subtitle), w),
	}
	lines = append(lines, graphsWrapSegments(m.graphsLogBadgeParts(series), "  ", w)...)
	lines = append(lines, viewColumn(m.theme.TableHead.Render(fmt.Sprintf("Events/min · last %s", graphsWindowLabel(st.window))), w))
	chartH := 8
	switch {
	case h >= 32:
		chartH = 12
	case h >= 20:
		chartH = 9
	case h < 14:
		chartH = 5
	}
	peak := graphsPeak(series.Total)
	if series.PeakPerMin > peak {
		peak = series.PeakPerMin
	}
	chart := RenderBrailleChart(series.Total, w, chartH, 0, func(v float64) lipgloss.Style {
		return m.graphsLogIntensityStyle(v, peak)
	}, m.theme.Charts.Axis, graphsEventsPerMinAxis)
	lines = append(lines, chart...)
	lines = append(lines, "")
	lines = append(lines, viewColumn(m.theme.TableHead.Render("Per-Router Volume"), w))
	lines = append(lines, m.graphsRouterVolumeBars(series, w)...)
	lines = append(lines, "")
	lines = append(lines, viewColumn(m.theme.TableHead.Render("Top Topics"), w))
	lines = append(lines, m.graphsTopicBars(series, w, 8)...)
	lines = append(lines, "")
	for _, line := range wrapText(tip, w) {
		lines = append(lines, m.theme.Muted.Render(viewColumn(line, w)))
	}
	return lines
}

// ---------------------------------------------------------------------------
// Main Graphs tab body renderer
// ---------------------------------------------------------------------------

// renderGraphsBody renders the 2 Graphs tab body at exact w × h terminal cells.
func (m *Model) renderGraphsBody(w, h int) []string {
	if w <= 0 || h <= 0 {
		return nil
	}
	st := m.ensureGraphsState()
	routers := m.graphsRouterList()
	header := m.graphsRenderControls(w, routers)
	if len(header) >= h {
		return viewFitLines(header, w, h)
	}
	availH := h - len(header)

	var content []string
	if len(routers) == 0 {
		content = m.graphsFileOnlyContent(w, availH)
	} else if _, router, ok := m.graphsEffectiveRouter(routers); ok {
		content = m.graphsDrilldownContent(w, availH, router)
	} else {
		content = m.graphsOverviewContent(w, availH, routers)
	}

	bodyRows := availH
	hasOverflow := len(content) > availH
	if hasOverflow && availH >= 2 {
		bodyRows = availH - 1
	}
	maxScroll := max(0, len(content)-bodyRows)
	if st.scroll < 0 {
		st.scroll = 0
	}
	if st.scroll > maxScroll {
		st.scroll = maxScroll
	}
	start := min(st.scroll, len(content))
	end := min(len(content), start+bodyRows)
	visible := append([]string(nil), content[start:end]...)
	if hasOverflow && availH >= 2 {
		hint := fmt.Sprintf("↕ lines %d–%d of %d · J/K or PgUp/PgDn to scroll", start+1, end, len(content))
		visible = append(visible, viewColumn(m.theme.Muted.Render(viewFit(hint, w)), w))
	}
	body := viewFitLines(visible, w, availH)
	rows := make([]string, 0, h)
	rows = append(rows, header...)
	rows = append(rows, body...)
	return viewFitLines(rows, w, h)
}

// ---------------------------------------------------------------------------
// Interactive controls and action registry
// ---------------------------------------------------------------------------

func (m *Model) graphsSelectRouter(delta int) {
	st := m.ensureGraphsState()
	routers := m.graphsRouterList()
	count := len(routers) + 1
	cur := st.selectedRouter
	if cur < 0 || cur >= count {
		cur = graphsCycleValue(cur, 0, count)
	}
	next := graphsCycleValue(cur, delta, count)
	st.selectedRouter = next
	st.selectedIface = 0
	st.selectedPanel = 0
	st.zoomedPanel = false
	st.scroll = 0
	st.drilldown = next > 0
}

func (m *Model) graphsToggleDrilldown() {
	st := m.ensureGraphsState()
	if st.drilldown || st.selectedRouter > 0 {
		st.selectedRouter = 0
		st.drilldown = false
		st.selectedIface = 0
		st.selectedPanel = 0
		st.zoomedPanel = false
		st.scroll = 0
		return
	}
	routers := m.graphsRouterList()
	if len(routers) == 0 {
		return
	}
	sel := graphsCycleValue(st.selectedPanel, 0, len(routers)+2)
	if sel >= len(routers) {
		// Focused on a Fleet panel in Overview: Enter zooms that panel fullscreen.
		st.zoomedPanel = !st.zoomedPanel
		st.scroll = 0
		return
	}
	st.selectedRouter = sel + 1
	st.drilldown = true
	st.selectedIface = 0
	st.selectedPanel = 0
	st.zoomedPanel = false
	st.scroll = 0
}

func (m *Model) graphsSelectPanel(delta int) {
	st := m.ensureGraphsState()
	routers := m.graphsRouterList()
	if len(routers) == 0 {
		return
	}
	if _, _, drill := m.graphsEffectiveRouter(routers); drill {
		st.selectedPanel = graphsCycleValue(st.selectedPanel, delta, graphsDrilldownPanelCount)
		st.scroll = 0
		return
	}
	panelCount := len(routers) + 2
	if st.zoomedPanel {
		// When zoomed on a Fleet panel in Overview, cycle between the two Fleet panels.
		if st.selectedPanel == len(routers) {
			st.selectedPanel = len(routers) + 1
		} else {
			st.selectedPanel = len(routers)
		}
		st.scroll = 0
		return
	}
	st.selectedPanel = graphsCycleValue(st.selectedPanel, delta, panelCount)
	st.scroll = 0
}

func (m *Model) graphsToggleZoom() {
	st := m.ensureGraphsState()
	routers := m.graphsRouterList()
	if len(routers) == 0 {
		return
	}
	if st.zoomedPanel {
		st.zoomedPanel = false
		st.scroll = 0
		return
	}
	if _, _, drill := m.graphsEffectiveRouter(routers); drill {
		st.selectedPanel = graphsCycleValue(st.selectedPanel, 0, graphsDrilldownPanelCount)
		st.zoomedPanel = true
		st.scroll = 0
		return
	}
	sel := graphsCycleValue(st.selectedPanel, 0, len(routers)+2)
	if sel < len(routers) {
		// Zooming a router card from Overview opens that router's full dashboard.
		st.selectedRouter = sel + 1
		st.drilldown = true
		st.selectedIface = 0
		st.selectedPanel = 0
		st.zoomedPanel = false
		st.scroll = 0
		return
	}
	st.selectedPanel = sel
	st.zoomedPanel = true
	st.scroll = 0
}

func (m *Model) graphsExitZoom() {
	st := m.ensureGraphsState()
	if st.zoomedPanel {
		st.zoomedPanel = false
		st.scroll = 0
	}
}

func (m *Model) graphsMoveInterface(delta int) {
	if delta == 0 {
		return
	}
	st := m.ensureGraphsState()
	routers := m.graphsRouterList()
	if _, router, ok := m.graphsEffectiveRouter(routers); ok {
		if st.zoomedPanel && graphsCycleValue(st.selectedPanel, 0, graphsDrilldownPanelCount) != 0 {
			st.scroll = max(0, st.scroll+delta)
			return
		}
		n := 0
		if sample, has := m.graphsLatest(router); has {
			n = len(sample.InterfaceRates)
		}
		st.selectedIface = graphsCycleValue(st.selectedIface, delta, n+1)
		return
	}
	st.scroll = max(0, st.scroll+delta)
}

func (m *Model) graphsScrollBy(delta int) {
	st := m.ensureGraphsState()
	st.scroll = max(0, st.scroll+delta)
}

func (m *Model) graphsPageStep() int {
	step := m.height - 10
	if step < 4 {
		step = 4
	}
	return step
}

func (m *Model) graphsCycleWindow() {
	st := m.ensureGraphsState()
	idx := -1
	for i, opt := range graphsWindowOptions {
		if opt == st.window {
			idx = i
			break
		}
	}
	next := graphsWindowOptions[(idx+1)%len(graphsWindowOptions)]
	st.window = next
	m.noticeText = "Graphs window: " + graphsWindowLabel(next)
}

func (m *Model) graphsCyclePollInterval() {
	st := m.ensureGraphsState()
	idx := -1
	for i, opt := range graphsPollOptions {
		if opt == st.pollInterval {
			idx = i
			break
		}
	}
	next := graphsPollOptions[(idx+1)%len(graphsPollOptions)]
	st.pollInterval = next
	m.noticeText = "Graphs poll interval: " + graphsPollLabel(next)
}

func (m *Model) graphsTogglePause() {
	_ = m.graphsTogglePauseCmd()
}

func (m *Model) graphsTogglePauseCmd() tea.Cmd {
	st := m.ensureGraphsState()
	st.paused = !st.paused
	if st.paused {
		m.stopTelemetry()
		m.noticeText = "Graphs paused"
		return nil
	}
	m.noticeText = "Graphs resumed"
	if m.live && m.session != nil && st.pollInterval > 0 && m.session.HasLiveTelemetryInputs() {
		return m.startTelemetryCmd()
	}
	return nil
}

func (m *Model) graphsPollNowCmd() tea.Cmd {
	if m.graphs != nil && m.graphs.paused {
		m.noticeText = "Graphs paused — press Space to resume"
		return nil
	}
	session := m.session
	if session == nil {
		return nil
	}
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return func() tea.Msg {
		return telemetryPollResultMsg{samples: session.PollTelemetryOnce(ctx)}
	}
}

// graphsActions returns every context action available on the 2 Graphs tab.
func (m *Model) graphsActions() []Action {
	inDrill := m.graphs != nil && (m.graphs.drilldown || m.graphs.selectedRouter > 0)
	drillLabel := "Drill into router dashboard"
	if inDrill {
		drillLabel = "Return to All Routers overview"
	}
	upLabel := "Scroll graphs up"
	downLabel := "Scroll graphs down"
	if inDrill && !(m.graphs != nil && m.graphs.zoomedPanel && graphsCycleValue(m.graphs.selectedPanel, 0, graphsDrilldownPanelCount) != 0) {
		upLabel = "Previous interface / Aggregate"
		downLabel = "Next interface / Aggregate"
	} else if m.graphs != nil && m.graphs.zoomedPanel {
		upLabel = "Scroll panel up"
		downLabel = "Scroll panel down"
	}
	pauseLabel := "Pause graph updates"
	if m.graphs != nil && m.graphs.paused {
		pauseLabel = "Resume graph updates"
	}
	actions := []Action{
		{
			ID: "graphs.prev-router", Group: "Graphs", GroupOrder: 1,
			Label: "Previous router / All Routers", Aliases: []string{"previous router", "all routers", "router back", "["},
			Shortcuts: []string{"left", "["}, DisplayKeys: "← / [",
			Run: func(m *Model) tea.Cmd { m.graphsSelectRouter(-1); return nil },
		},
		{
			ID: "graphs.next-router", Group: "Graphs", GroupOrder: 1,
			Label: "Next router / All Routers", Aliases: []string{"next router", "router forward", "]"},
			Shortcuts: []string{"right", "]"}, DisplayKeys: "→ / ]",
			Run: func(m *Model) tea.Cmd { m.graphsSelectRouter(1); return nil },
		},
		{
			ID: "graphs.next-panel", Group: "Graphs", GroupOrder: 1,
			Label: "Select next panel", Aliases: []string{"next panel", "focus panel", "panel", "p"},
			Shortcuts: []string{"p"}, DisplayKeys: "p",
			Run: func(m *Model) tea.Cmd { m.graphsSelectPanel(1); return nil },
		},
		{
			ID: "graphs.prev-panel", Group: "Graphs", GroupOrder: 1,
			Label: "Select previous panel", Aliases: []string{"previous panel", "prev panel", "P"},
			Shortcuts: []string{"P"}, DisplayKeys: "P",
			Run: func(m *Model) tea.Cmd { m.graphsSelectPanel(-1); return nil },
		},
		{
			ID: "graphs.zoom", Group: "Graphs", GroupOrder: 1,
			Label: func() string {
				if m.graphs != nil && m.graphs.zoomedPanel {
					return "Exit panel fullscreen"
				}
				return "Fullscreen selected panel"
			}(),
			Aliases:   []string{"fullscreen", "zoom", "expand panel", "maximize", "f", "z"},
			Shortcuts: []string{"f", "z"}, DisplayKeys: "f / z",
			Run: func(m *Model) tea.Cmd { m.graphsToggleZoom(); return nil },
		},
		{
			ID: "graphs.exit-zoom", Group: "Graphs", GroupOrder: 1,
			Label: "Exit panel fullscreen", Aliases: []string{"unzoom", "back", "esc"},
			Shortcuts: []string{"esc"}, DisplayKeys: "Esc",
			When: func(m *Model) bool { return m.graphs != nil && m.graphs.zoomedPanel },
			Run:  func(m *Model) tea.Cmd { m.graphsExitZoom(); return nil },
		},
		{
			ID: "graphs.drilldown", Group: "Graphs", GroupOrder: 1,
			Label: drillLabel, Aliases: []string{"drilldown", "overview", "enter", "detail"},
			Shortcuts: []string{"enter"}, DisplayKeys: "Enter",
			Run: func(m *Model) tea.Cmd { m.graphsToggleDrilldown(); return nil },
		},
		{
			ID: "graphs.up", Group: "Graphs", GroupOrder: 2,
			Label: upLabel, Aliases: []string{"up", "previous interface", "scroll up", "k"},
			Shortcuts: []string{"up", "k"}, DisplayKeys: "↑ / k",
			Run: func(m *Model) tea.Cmd { m.graphsMoveInterface(-1); return nil },
		},
		{
			ID: "graphs.down", Group: "Graphs", GroupOrder: 2,
			Label: downLabel, Aliases: []string{"down", "next interface", "scroll down", "j"},
			Shortcuts: []string{"down", "j"}, DisplayKeys: "↓ / j",
			Run: func(m *Model) tea.Cmd { m.graphsMoveInterface(1); return nil },
		},
		{
			ID: "graphs.scroll-up", Group: "Graphs", GroupOrder: 2,
			Label: "Scroll graphs view up", Aliases: []string{"scroll page up", "K"},
			Shortcuts: []string{"K"}, DisplayKeys: "K",
			Run: func(m *Model) tea.Cmd { m.graphsScrollBy(-3); return nil },
		},
		{
			ID: "graphs.scroll-down", Group: "Graphs", GroupOrder: 2,
			Label: "Scroll graphs view down", Aliases: []string{"scroll page down", "J"},
			Shortcuts: []string{"J"}, DisplayKeys: "J",
			Run: func(m *Model) tea.Cmd { m.graphsScrollBy(3); return nil },
		},
		{
			ID: "graphs.pgup", Group: "Graphs", GroupOrder: 2,
			Label: "Page graphs up", Aliases: []string{"page up", "ctrl+u"},
			Shortcuts: []string{"pgup", "ctrl+u"}, DisplayKeys: "PgUp / ^U",
			Run: func(m *Model) tea.Cmd { m.graphsScrollBy(-m.graphsPageStep()); return nil },
		},
		{
			ID: "graphs.pgdown", Group: "Graphs", GroupOrder: 2,
			Label: "Page graphs down", Aliases: []string{"page down", "ctrl+d"},
			Shortcuts: []string{"pgdown", "ctrl+d"}, DisplayKeys: "PgDn / ^D",
			Run: func(m *Model) tea.Cmd { m.graphsScrollBy(m.graphsPageStep()); return nil },
		},
		{
			ID: "graphs.top", Group: "Graphs", GroupOrder: 2,
			Label: "Scroll graphs to top", Aliases: []string{"home", "top"},
			Shortcuts: []string{"home"}, DisplayKeys: "Home",
			Run: func(m *Model) tea.Cmd { m.ensureGraphsState().scroll = 0; return nil },
		},
		{
			ID: "graphs.bottom", Group: "Graphs", GroupOrder: 2,
			Label: "Scroll graphs to bottom", Aliases: []string{"end", "bottom"},
			Shortcuts: []string{"end"}, DisplayKeys: "End",
			Run: func(m *Model) tea.Cmd { m.graphsScrollBy(10000); return nil },
		},
		{
			ID: "graphs.window", Group: "Graphs", GroupOrder: 3,
			Label: "Cycle time window (1m / 5m / 15m)", Aliases: []string{"window", "time", "range", "t"},
			Shortcuts: []string{"t"}, DisplayKeys: "t",
			Run: func(m *Model) tea.Cmd { m.graphsCycleWindow(); return nil },
		},
		{
			ID: "graphs.poll-interval", Group: "Graphs", GroupOrder: 3,
			Label: "Cycle poll interval (1s / 2s / 5s / 10s)", Aliases: []string{"poll", "interval", "cadence", "m"},
			Shortcuts: []string{"m"}, DisplayKeys: "m",
			Run: func(m *Model) tea.Cmd {
				m.graphsCyclePollInterval()
				if m.live && m.session != nil && m.graphs != nil && !m.graphs.paused && m.session.HasLiveTelemetryInputs() {
					return m.startTelemetryCmd()
				}
				return nil
			},
		},
		{
			ID: "graphs.pause", Group: "Graphs", GroupOrder: 3,
			Label: pauseLabel, Aliases: []string{"pause", "resume", "freeze", "space"},
			Shortcuts: []string{"space", " "}, DisplayKeys: "Space",
			Run: func(m *Model) tea.Cmd { return m.graphsTogglePauseCmd() },
		},
		{
			ID: "graphs.poll-now", Group: "Graphs", GroupOrder: 3,
			Label: "Poll telemetry now", Aliases: []string{"refresh", "poll now", "r"},
			Shortcuts: []string{"r"}, DisplayKeys: "r",
			Run: func(m *Model) tea.Cmd { return m.graphsPollNowCmd() },
		},
	}
	actions = append(actions, m.globalModalActions(true)...)
	return actions
}
