//go:build !plan9

package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/naterator/roscope/internal/theme"
	"github.com/naterator/roscope/pkg/roscope"
)

// ---------------------------------------------------------------------------
// Test helpers and synthetic telemetry factories
// ---------------------------------------------------------------------------

func graphsTestModel(t *testing.T, noColor bool) *Model {
	t.Helper()
	opts := Options{ThemeID: theme.Default, WindowLabel: "30m"}
	if noColor {
		opts.NoColor = true
		opts.ColorMode = "never"
	} else {
		opts.ColorMode = "always"
		opts.Profile = colorprofile.TrueColor
	}
	m := NewModel(context.Background(), opts)
	t.Cleanup(func() { m.cancel() })
	return m
}

func graphsTestSession(t *testing.T) *roscope.Session {
	t.Helper()
	cfg, err := roscope.LoadConfig("../../config/example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	session, err := roscope.Open(context.Background(), roscope.Options{Config: cfg, LogDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func graphsFloatPtr(v float64) *float64 { return &v }
func graphsIntPtr(v int) *int           { return &v }

func graphsTestSeedTelemetry(store *roscope.MetricsStore) {
	const sampleCount = 40
	const step = 15 * time.Second
	t0 := time.Now().Add(-time.Duration(sampleCount-1) * step)

	var (
		aEth1RX, aEth1TX, aEth1PktRX, aEth1PktTX, aEth1Err uint64
		aEth2RX, aEth2TX, aEth2PktRX, aEth2PktTX, aEth2Drp uint64
		aWg0RX, aWg0TX, aWg0PktRX, aWg0PktTX               uint64
		aLaptopRX, aLaptopTX, aPhoneRX, aPhoneTX           uint64
		bSfpRX, bSfpTX, bSfpPktRX, bSfpPktTX               uint64
		bVlanRX, bVlanTX, bVlanPktRX, bVlanPktTX           uint64
		bWgRX, bWgTX                                       uint64
	)
	varPer := func(base uint64, mod int, idx int) uint64 {
		return base + uint64(idx%mod)*base/10
	}

	for i := 0; i < sampleCount; i++ {
		ts := t0.Add(time.Duration(i) * step)
		if i > 0 {
			aEth1RX += varPer(6_000_000, 5, i) * 15
			aEth1TX += varPer(1_500_000, 3, i) * 15
			aEth1PktRX += varPer(4200, 4, i) * 15
			aEth1PktTX += varPer(1800, 4, i) * 15
			aEth1Err++
			aEth2RX += varPer(2_200_000, 4, i) * 15
			aEth2TX += varPer(900_000, 5, i) * 15
			aEth2PktRX += varPer(1900, 4, i) * 15
			aEth2PktTX += varPer(800, 4, i) * 15
			aEth2Drp++
			aWg0RX += 600_000 * 15
			aWg0TX += 300_000 * 15
			aWg0PktRX += 650 * 15
			aWg0PktTX += 420 * 15
			aLaptopRX += 500_000 * 15
			aLaptopTX += 200_000 * 15
			aPhoneRX += 120_000 * 15
			aPhoneTX += 60_000 * 15
			bSfpRX += varPer(2_500_000, 3, i) * 15
			bSfpTX += varPer(500_000, 4, i) * 15
			bSfpPktRX += varPer(2100, 3, i) * 15
			bSfpPktTX += varPer(620, 3, i) * 15
			bVlanRX += 400_000 * 15
			bVlanTX += 200_000 * 15
			bVlanPktRX += 380 * 15
			bVlanPktTX += 190 * 15
			bWgRX += 350_000 * 15
			bWgTX += 150_000 * 15
		}

		aCPU := 28 + (i*7)%50
		aMemPct := 58.0 + float64(i%10)
		aMemTotal := uint64(1 << 30)
		aMemFree := uint64(float64(aMemTotal) * (100 - aMemPct) / 100)
		aDiskTotal := uint64(128 << 20)
		aDiskPct := 31.0 + float64(i%4)
		aDiskFree := uint64(float64(aDiskTotal) * (100 - aDiskPct) / 100)
		aTemp := 46.0 + float64(i%6)
		aVolt := 24.0 + float64(i%3)*0.1
		aFan := 4100 + i*5
		aAvg := -60 - (i % 7)
		aMin := -71 - (i % 5)
		aActive := 1200 + i*11

		store.Ingest(roscope.RouterTelemetrySample{
			Timestamp:   ts,
			InputName:   "edge-a-api",
			Router:      "edge-a",
			Reachable:   true,
			BoardName:   "RB5009UG+S+IN",
			Version:     "7.15.2",
			Uptime:      "12d4h5m",
			CPUCount:    4,
			CPUFreqMHz:  1400,
			CPULoadPct:  aCPU,
			PerCoreCPU:  []int{min(99, 20+i%60), min(99, 35+i%45), min(99, 10+i%80), min(99, 5+i%25)},
			MemTotal:    aMemTotal,
			MemFree:     aMemFree,
			MemUsedPct:  aMemPct,
			DiskTotal:   aDiskTotal,
			DiskFree:    aDiskFree,
			DiskUsedPct: aDiskPct,
			TempC:       graphsFloatPtr(aTemp),
			VoltageV:    graphsFloatPtr(aVolt),
			FanRPM:      graphsIntPtr(aFan),
			Interfaces: []roscope.InterfaceCounter{
				{Name: "ether1", Type: "ether", Comment: "uplink", Running: true, RXBytes: aEth1RX, TXBytes: aEth1TX, RXPackets: aEth1PktRX, TXPackets: aEth1PktTX, RXErrors: aEth1Err},
				{Name: "ether2", Type: "ether", Comment: "lan", Running: true, RXBytes: aEth2RX, TXBytes: aEth2TX, RXPackets: aEth2PktRX, TXPackets: aEth2PktTX, TXDrops: aEth2Drp},
				{Name: "wg0", Type: "wireguard", Running: true, RXBytes: aWg0RX, TXBytes: aWg0TX, RXPackets: aWg0PktRX, TXPackets: aWg0PktTX},
			},
			ConntrackAvailable: true,
			ConntrackActive:    aActive,
			ConntrackMax:       10000,
			WiFiAvailable:      true,
			WiFiClients:        4 + i%3,
			WiFiAvgSignalDBm:   graphsIntPtr(aAvg),
			WiFiMinSignalDBm:   graphsIntPtr(aMin),
			WiFiByInterface:    map[string]int{"wlan1": 2 + i%2, "wlan2": 2},
			WGAvailable:        true,
			WGPeers: []roscope.WireGuardPeerCounter{
				{Interface: "wg0", Name: "laptop", LastHandshake: 20 * time.Second, HasHandshake: true, RXBytes: aLaptopRX, TXBytes: aLaptopTX},
				{Interface: "wg0", Name: "phone", LastHandshake: 90 * time.Second, HasHandshake: true, RXBytes: aPhoneRX, TXBytes: aPhoneTX},
				{Interface: "wg0", Name: "tablet", LastHandshake: 10 * time.Minute, HasHandshake: false},
			},
		})

		bCPU := 62 + (i%3)*8
		bMemPct := 44.0 + float64(i%5)
		bMemTotal := uint64(512 << 20)
		bMemFree := uint64(float64(bMemTotal) * (100 - bMemPct) / 100)
		bDiskTotal := uint64(64 << 20)
		bDiskPct := 22.0
		bDiskFree := uint64(float64(bDiskTotal) * (100 - bDiskPct) / 100)
		store.Ingest(roscope.RouterTelemetrySample{
			Timestamp:   ts,
			InputName:   "edge-b-api",
			Router:      "edge-b",
			Reachable:   true,
			BoardName:   "CCR2004-1G-12S+2XS",
			Version:     "7.14.3",
			Uptime:      "3d2h10m",
			CPUCount:    2,
			CPUFreqMHz:  1700,
			CPULoadPct:  bCPU,
			PerCoreCPU:  []int{min(99, 50+i%20), min(99, 70+i%25)},
			MemTotal:    bMemTotal,
			MemFree:     bMemFree,
			MemUsedPct:  bMemPct,
			DiskTotal:   bDiskTotal,
			DiskFree:    bDiskFree,
			DiskUsedPct: bDiskPct,
			TempC:       graphsFloatPtr(58.0),
			VoltageV:    graphsFloatPtr(12.2),
			Interfaces: []roscope.InterfaceCounter{
				{Name: "sfp1", Type: "ether", Comment: "wan", Running: true, RXBytes: bSfpRX, TXBytes: bSfpTX, RXPackets: bSfpPktRX, TXPackets: bSfpPktTX},
				{Name: "vlan10", Type: "vlan", Comment: "lan", Running: true, RXBytes: bVlanRX, TXBytes: bVlanTX, RXPackets: bVlanPktRX, TXPackets: bVlanPktTX},
			},
			ConntrackAvailable: true,
			ConntrackActive:    500 + i*3,
			ConntrackMax:       5000,
			WiFiAvailable:      false,
			WGAvailable:        true,
			WGPeers: []roscope.WireGuardPeerCounter{
				{Interface: "wg1", Name: "laptop-b", LastHandshake: 40 * time.Second, HasHandshake: true, RXBytes: bWgRX, TXBytes: bWgTX},
				{Interface: "wg1", Name: "tablet-b", HasHandshake: false},
			},
		})
	}

	for i := 0; i < 5; i++ {
		ts := t0.Add(time.Duration(sampleCount-5+i) * step)
		store.Ingest(roscope.RouterTelemetrySample{
			Timestamp: ts,
			InputName: "edge-c-api",
			Router:    "edge-c",
			Reachable: false,
			LastError: "dial tcp edge-c.example:8729: connection refused",
		})
	}
}

func graphsTestSeedLogFlow(flow *roscope.LogFlowAggregator, now time.Time) {
	add := func(router, topic string, level roscope.Level, ago time.Duration) {
		flow.Add(roscope.Entry{
			Timestamp:    now.Add(-ago),
			Router:       router,
			PrimaryTopic: topic,
			Topics:       []string{topic},
			Level:        level,
		})
	}
	// edge-a: 8 events within the last minute, plus 1 INFO event 2m ago.
	for _, ago := range []time.Duration{5 * time.Second, 15 * time.Second, 25 * time.Second, 35 * time.Second} {
		add("edge-a", "firewall", roscope.LevelInfo, ago)
	}
	add("edge-a", "bridge", roscope.LevelWarn, 10*time.Second)
	add("edge-a", "bridge", roscope.LevelWarn, 20*time.Second)
	add("edge-a", "system", roscope.LevelError, 30*time.Second)
	add("edge-a", "account", roscope.LevelAuth, 40*time.Second)
	add("edge-a", "script", roscope.LevelInfo, 2*time.Minute)
	// edge-b: 4 events.
	add("edge-b", "wireless", roscope.LevelInfo, 8*time.Second)
	add("edge-b", "wireless", roscope.LevelInfo, 18*time.Second)
	add("edge-b", "wireless", roscope.LevelInfo, 28*time.Second)
	add("edge-b", "wireless", roscope.LevelWarn, 38*time.Second)
	// edge-c: 2 events.
	add("edge-c", "system", roscope.LevelInfo, 12*time.Second)
	add("edge-c", "system", roscope.LevelInfo, 22*time.Second)
}

func graphsTestSeedModel(m *Model) {
	if m.graphs.store == nil {
		m.graphs.store = roscope.NewMetricsStore(0)
	}
	if m.graphs.logFlow == nil {
		m.graphs.logFlow = roscope.NewLogFlowAggregator(0, 0)
	}
	graphsTestSeedTelemetry(m.graphs.store)
	graphsTestSeedLogFlow(m.graphs.logFlow, time.Now())
}

func graphsTestBody(t *testing.T, m *Model, w, h int) string {
	t.Helper()
	rows := m.renderGraphsBody(w, h)
	return ansi.Strip(strings.Join(rows, "\n"))
}

// graphsTestScrollCollect walks every scroll offset and concatenates the
// stripped viewport so tests can verify panels are reachable via scrolling.
func graphsTestScrollCollect(t *testing.T, m *Model, w, h int) string {
	t.Helper()
	var all []string
	for offset := 0; offset < 200; offset++ {
		m.graphs.scroll = offset
		rows := m.renderGraphsBody(w, h)
		all = append(all, ansi.Strip(strings.Join(rows, "\n")))
		if m.graphs.scroll < offset {
			break
		}
		if offset > 0 && strings.Join(rows, "\n") == "" {
			break
		}
	}
	return strings.Join(all, "\n")
}

func graphsTestAssertGeometry(t *testing.T, name string, rows []string, w, h int, noColor bool) {
	t.Helper()
	if len(rows) != h {
		t.Fatalf("%s: got %d rows, want %d", name, len(rows), h)
	}
	joined := strings.Join(rows, "\n")
	for i, row := range rows {
		if cw := ansi.StringWidth(row); cw != w {
			t.Errorf("%s: row %d width=%d, want %d: %q", name, i, cw, w, row)
		}
		if noColor && strings.Contains(row, "\x1b[") {
			t.Errorf("%s: row %d contains ANSI escape in NoColor mode: %q", name, i, row)
		}
	}
	if noColor && strings.Contains(joined, "\x1b[") {
		t.Errorf("%s: NoColor output contains ANSI escapes", name)
	}
	if !noColor && !strings.Contains(joined, "\x1b[") {
		t.Errorf("%s: TrueColor output contains no ANSI styling", name)
	}
}

// ---------------------------------------------------------------------------
// State, controls, and action registry
// ---------------------------------------------------------------------------

func TestGraphsNewGraphsStateDefaults(t *testing.T) {
	st := newGraphsState(nil, nil, 0)
	if st == nil {
		t.Fatal("newGraphsState returned nil")
	}
	if st.store == nil || st.logFlow == nil {
		t.Fatal("newGraphsState must initialize store and logFlow")
	}
	if st.window != 5*time.Minute {
		t.Errorf("window = %v, want 5m", st.window)
	}
	if st.pollInterval != roscope.DefaultMetricsInterval {
		t.Errorf("pollInterval = %v, want %v", st.pollInterval, roscope.DefaultMetricsInterval)
	}
	if st.selectedRouter != 0 || st.selectedIface != 0 || st.drilldown || st.paused || st.scroll != 0 {
		t.Errorf("unexpected initial graphs state: %+v", *st)
	}

	store := roscope.NewMetricsStore(12)
	flow := roscope.NewLogFlowAggregator(0, 0)
	st2 := newGraphsState(store, flow, 5*time.Second)
	if st2.store != store || st2.logFlow != flow {
		t.Error("newGraphsState did not preserve supplied store/flow")
	}
	if st2.pollInterval != 5*time.Second {
		t.Errorf("pollInterval = %v, want 5s", st2.pollInterval)
	}
}

func TestGraphsControlsRouterInterfaceWindowPollPause(t *testing.T) {
	m := graphsTestModel(t, false)
	graphsTestSeedModel(m)

	routers := m.graphs.store.Routers()
	wantRouters := []string{"edge-a", "edge-b", "edge-c"}
	if strings.Join(routers, ",") != strings.Join(wantRouters, ",") {
		t.Fatalf("routers = %v, want %v", routers, wantRouters)
	}

	// Router cycling: All -> 1..N -> All, with drilldown synced and resets.
	if m.graphs.selectedRouter != 0 || m.graphs.drilldown {
		t.Fatalf("expected initial overview, got %+v", *m.graphs)
	}
	m.graphsSelectRouter(1)
	if m.graphs.selectedRouter != 1 || !m.graphs.drilldown || m.graphs.selectedIface != 0 || m.graphs.scroll != 0 {
		t.Fatalf("after select 1: %+v", *m.graphs)
	}
	m.graphsSelectRouter(1)
	m.graphsSelectRouter(1)
	if m.graphs.selectedRouter != 3 || !m.graphs.drilldown {
		t.Fatalf("after selecting edge-c: %+v", *m.graphs)
	}
	m.graphs.scroll = 9
	m.graphs.selectedIface = 2
	m.graphsSelectRouter(1)
	if m.graphs.selectedRouter != 0 || m.graphs.drilldown || m.graphs.selectedIface != 0 || m.graphs.scroll != 0 {
		t.Fatalf("wrap to All must reset drilldown/iface/scroll: %+v", *m.graphs)
	}
	m.graphsSelectRouter(-1)
	if m.graphs.selectedRouter != 3 || !m.graphs.drilldown {
		t.Fatalf("previous from All should wrap to last router: %+v", *m.graphs)
	}
	m.graphsSelectRouter(-2)
	if m.graphs.selectedRouter != 1 || !m.graphs.drilldown {
		t.Fatalf("previous twice from 3 should land on 1: %+v", *m.graphs)
	}

	// Enter drilldown / overview toggle.
	m.graphsSelectRouter(-1) // back to All
	m.graphsToggleDrilldown()
	if m.graphs.selectedRouter != 1 || !m.graphs.drilldown || m.graphs.selectedIface != 0 || m.graphs.scroll != 0 {
		t.Fatalf("drilldown from All should pick router 1: %+v", *m.graphs)
	}
	m.graphs.scroll = 4
	m.graphs.selectedIface = 1
	m.graphsToggleDrilldown()
	if m.graphs.selectedRouter != 0 || m.graphs.drilldown || m.graphs.selectedIface != 0 || m.graphs.scroll != 0 {
		t.Fatalf("drilldown toggle back to overview: %+v", *m.graphs)
	}

	// Interface cycling: 0 (Aggregate) -> 1..len(InterfaceRates) -> 0.
	m.graphsSelectRouter(1)
	sample, ok := m.graphs.store.Latest("edge-a")
	if !ok {
		t.Fatal("missing edge-a sample")
	}
	n := len(sample.InterfaceRates)
	if n < 3 {
		t.Fatalf("expected at least 3 interface rates for edge-a, got %d", n)
	}
	for i := 1; i <= n; i++ {
		m.graphsMoveInterface(1)
		if m.graphs.selectedIface != i {
			t.Fatalf("after %d moves selectedIface=%d, want %d", i, m.graphs.selectedIface, i)
		}
	}
	m.graphsMoveInterface(1)
	if m.graphs.selectedIface != 0 {
		t.Errorf("interface cycle did not wrap to Aggregate: %d", m.graphs.selectedIface)
	}
	m.graphsMoveInterface(-1)
	if m.graphs.selectedIface != n {
		t.Errorf("interface negative cycle selectedIface=%d, want %d", m.graphs.selectedIface, n)
	}

	// Overview movement scrolls rather than selecting an interface.
	m.graphsToggleDrilldown()
	if m.graphs.drilldown {
		t.Fatal("expected overview after toggling drilldown off")
	}
	m.graphs.scroll = 0
	m.graphsMoveInterface(1)
	m.graphsMoveInterface(3)
	if m.graphs.scroll != 4 {
		t.Errorf("overview scroll=%d, want 4", m.graphs.scroll)
	}
	m.graphsMoveInterface(-10)
	if m.graphs.scroll != 0 {
		t.Errorf("overview scroll=%d, want 0 after scrolling up", m.graphs.scroll)
	}
	m.graphsScrollBy(5)
	m.graphsScrollBy(-2)
	if m.graphs.scroll != 3 {
		t.Errorf("graphsScrollBy scroll=%d, want 3", m.graphs.scroll)
	}

	// Window cycling: default 5m -> 15m -> 1m -> 5m.
	if m.graphs.window != 5*time.Minute {
		t.Fatalf("default window = %v, want 5m", m.graphs.window)
	}
	wantWindows := []time.Duration{15 * time.Minute, time.Minute, 5 * time.Minute}
	for _, want := range wantWindows {
		m.graphsCycleWindow()
		if m.graphs.window != want {
			t.Errorf("window = %v, want %v", m.graphs.window, want)
		}
		if !strings.Contains(m.noticeText, graphsWindowLabel(want)) {
			t.Errorf("noticeText = %q, want window label %q", m.noticeText, graphsWindowLabel(want))
		}
	}

	// Poll interval cycling: default 2s -> 5s -> 10s -> 1s -> 2s.
	if m.graphs.pollInterval != 2*time.Second {
		t.Fatalf("default pollInterval = %v, want 2s", m.graphs.pollInterval)
	}
	wantPolls := []time.Duration{5 * time.Second, 10 * time.Second, time.Second, 2 * time.Second}
	for _, want := range wantPolls {
		m.graphsCyclePollInterval()
		if m.graphs.pollInterval != want {
			t.Errorf("pollInterval = %v, want %v", m.graphs.pollInterval, want)
		}
		if !strings.Contains(m.noticeText, graphsPollLabel(want)) {
			t.Errorf("noticeText = %q, want poll label %q", m.noticeText, graphsPollLabel(want))
		}
	}

	// Pause toggling.
	if m.graphs.paused {
		t.Fatal("graphs should start unpaused")
	}
	m.graphsTogglePause()
	if !m.graphs.paused {
		t.Error("graphsTogglePause did not pause")
	}
	m.graphsTogglePause()
	if m.graphs.paused {
		t.Error("graphsTogglePause did not resume")
	}

	// Empty store controls degrade safely.
	empty := graphsTestModel(t, false)
	empty.graphsSelectRouter(1)
	if empty.graphs.selectedRouter != 0 || empty.graphs.drilldown {
		t.Errorf("empty store selectRouter: %+v", *empty.graphs)
	}
	empty.graphsToggleDrilldown()
	if empty.graphs.selectedRouter != 0 || empty.graphs.drilldown {
		t.Errorf("empty store toggleDrilldown: %+v", *empty.graphs)
	}
	empty.graphsMoveInterface(3)
	if empty.graphs.scroll != 3 {
		t.Errorf("empty store moveInterface should scroll, got %d", empty.graphs.scroll)
	}
}

func TestGraphsActionsNoShortcutCollisions(t *testing.T) {
	m := graphsTestModel(t, false)
	graphsTestSeedModel(m)

	actions := m.graphsActions()
	if len(actions) == 0 {
		t.Fatal("graphsActions returned no actions")
	}
	byID := make(map[string]Action, len(actions))
	owner := make(map[string]string)
	for _, act := range actions {
		if act.ID == "" || act.Label == "" {
			t.Errorf("action missing ID or Label: %+v", act)
		}
		if _, dup := byID[act.ID]; dup {
			t.Errorf("duplicate action ID %q", act.ID)
		}
		byID[act.ID] = act
		if act.Run == nil {
			t.Errorf("action %q has nil Run", act.ID)
		}
		for _, sc := range act.Shortcuts {
			if prev, dup := owner[sc]; dup && prev != act.ID {
				t.Errorf("shortcut %q collision between %q and %q", sc, prev, act.ID)
			}
			owner[sc] = act.ID
		}
	}

	required := map[string]string{
		"left":   "graphs.prev-router",
		"[":      "graphs.prev-router",
		"right":  "graphs.next-router",
		"]":      "graphs.next-router",
		"up":     "graphs.up",
		"k":      "graphs.up",
		"down":   "graphs.down",
		"j":      "graphs.down",
		"enter":  "graphs.drilldown",
		"t":      "graphs.window",
		"m":      "graphs.poll-interval",
		"space":  "graphs.pause",
		" ":      "graphs.pause",
		"r":      "graphs.poll-now",
		"pgup":   "graphs.pgup",
		"pgdown": "graphs.pgdown",
		"?":      "global.help",
		"q":      "global.quit",
		"ctrl+q": "global.quit",
	}
	for shortcut, wantID := range required {
		got, ok := owner[shortcut]
		if !ok {
			t.Errorf("missing action for shortcut %q", shortcut)
			continue
		}
		if got != wantID {
			t.Errorf("shortcut %q maps to %q, want %q", shortcut, got, wantID)
		}
	}

	// Actions drive the graphs state.
	if _, ok := m.dispatchGraphsTestAction(actions, "right"); !ok {
		t.Fatal("missing right action")
	}
	if m.graphs.selectedRouter != 1 || !m.graphs.drilldown {
		t.Errorf("right shortcut did not select router 1: %+v", *m.graphs)
	}
	if _, ok := m.runGraphsTestAction(actions, "down"); !ok {
		t.Fatal("missing down action")
	}
	if m.graphs.selectedIface != 1 {
		t.Errorf("down shortcut did not select interface 1: %+v", *m.graphs)
	}
	if _, ok := m.runGraphsTestAction(actions, "t"); !ok {
		t.Fatal("missing t action")
	}
	if m.graphs.window != 15*time.Minute {
		t.Errorf("t shortcut window=%v, want 15m", m.graphs.window)
	}
	if _, ok := m.runGraphsTestAction(actions, "m"); !ok {
		t.Fatal("missing m action")
	}
	if m.graphs.pollInterval != 5*time.Second {
		t.Errorf("m shortcut pollInterval=%v, want 5s", m.graphs.pollInterval)
	}
	if _, ok := m.runGraphsTestAction(actions, "space"); !ok {
		t.Fatal("missing space action")
	}
	if !m.graphs.paused {
		t.Error("space shortcut did not pause graphs")
	}
	if _, ok := m.runGraphsTestAction(actions, "enter"); !ok {
		t.Fatal("missing enter action")
	}
	if m.graphs.drilldown || m.graphs.selectedRouter != 0 {
		t.Errorf("enter shortcut did not return to overview: %+v", *m.graphs)
	}
	if _, ok := m.runGraphsTestAction(actions, "pgdown"); !ok {
		t.Fatal("missing pgdown action")
	}
	if m.graphs.scroll <= 0 {
		t.Errorf("pgdown shortcut scroll=%d, want >0", m.graphs.scroll)
	}
	if _, ok := m.runGraphsTestAction(actions, "pgup"); !ok {
		t.Fatal("missing pgup action")
	}
	if m.graphs.scroll != 0 {
		t.Errorf("pgup shortcut scroll=%d, want 0", m.graphs.scroll)
	}
}

func (m *Model) runGraphsTestAction(actions []Action, shortcut string) (tea.Cmd, bool) {
	return m.dispatchGraphsTestAction(actions, shortcut)
}

func (m *Model) dispatchGraphsTestAction(actions []Action, shortcut string) (tea.Cmd, bool) {
	for _, act := range actions {
		for _, sc := range act.Shortcuts {
			if sc == shortcut {
				return act.Run(m), true
			}
		}
	}
	return nil, false
}

func TestGraphsPollNowCmd(t *testing.T) {
	noSession := graphsTestModel(t, true)
	if cmd := noSession.graphsPollNowCmd(); cmd != nil {
		t.Error("graphsPollNowCmd with nil session should return nil")
	}

	session := graphsTestSession(t)
	m := graphsTestModel(t, true)
	m.session = session
	graphsTestSeedModel(m)
	cmd := m.graphsPollNowCmd()
	if cmd == nil {
		t.Fatal("graphsPollNowCmd returned nil with session")
	}
	msg := cmd()
	res, ok := msg.(telemetryPollResultMsg)
	if !ok {
		t.Fatalf("graphsPollNowCmd returned %T, want telemetryPollResultMsg", msg)
	}
	// The legacy fixture config has no live RouterOS inputs, so PollTelemetryOnce
	// returns nil samples without any network activity.
	if len(res.samples) != 0 {
		t.Errorf("unexpected samples for file-only config: %d", len(res.samples))
	}
}

// ---------------------------------------------------------------------------
// Overview, drilldown, and fallback content
// ---------------------------------------------------------------------------

func TestGraphsOverviewRenderContent(t *testing.T) {
	m := graphsTestModel(t, false)
	graphsTestSeedModel(m)

	body := graphsTestBody(t, m, 120, 40)
	for _, want := range []string{
		"[ All Routers ]",
		"edge-a",
		"edge-b",
		"edge-c",
		"●",
		"✕",
		"LIVE",
		"5m · 2s",
		"Fleet Telemetry",
		"3 routers · 2 online",
		"CPU ",
		"RAM ",
		"Flows 1629/10000",
		"WiFi 4",
		"-64dBm",
		"WG 2/3",
		"Disk 34%",
		"RB5009UG+S+IN",
		"7.15.2",
		"49°C",
		"24.0V",
		"CCR2004-1G-12S+2XS",
		"58°C",
		"12.2V",
		"Error: dial tcp edge-c.example:8729: connection refused",
		"Fleet Aggregate Flow (RX/TX)",
		"● RX ",
		"● TX ",
		"(peak ",
		"Log Activity Flow · Fleet",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("120x40 overview missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(strings.ToLower(body), "edge0") || strings.Contains(strings.ToLower(body), "alpha") || strings.Contains(strings.ToLower(body), "bravo") {
		t.Error("overview output contains hardcoded router/site names")
	}

	// 80x24 stack: fleet panels appear after scrolling.
	m.graphs.scroll = 0
	top80 := graphsTestBody(t, m, 80, 24)
	if !strings.Contains(top80, "Fleet Telemetry") || !strings.Contains(top80, "edge-a") || !strings.Contains(top80, "edge-c") {
		t.Errorf("80x24 top overview missing cards:\n%s", top80)
	}
	all80 := graphsTestScrollCollect(t, m, 80, 24)
	if !strings.Contains(all80, "Fleet Aggregate Flow (RX/TX)") || !strings.Contains(all80, "Log Activity Flow · Fleet") {
		t.Errorf("80x24 scrolled overview missing fleet panels:\n%s", all80)
	}
	if m.graphs.scroll <= 0 {
		t.Errorf("expected clamped scroll > 0, got %d", m.graphs.scroll)
	}

	// 40x12 compact rows: scrolling reveals fleet telemetry.
	m.graphs.scroll = 0
	top40 := graphsTestBody(t, m, 40, 12)
	if !strings.Contains(top40, "All Routers") || !strings.Contains(top40, "edge-a") {
		t.Errorf("40x12 compact overview missing selector/router:\n%s", top40)
	}
	if !strings.Contains(top40, "5m · 2s") {
		t.Errorf("40x12 controls badge missing on compact strip:\n%s", top40)
	}
	all40 := graphsTestScrollCollect(t, m, 40, 12)
	if !strings.Contains(all40, "Fleet Aggregate Flow") || !strings.Contains(all40, "Log Activity Flow") {
		t.Errorf("40x12 scrolled overview missing fleet section:\n%s", all40)
	}
}

func TestGraphsDrilldownRenderContent(t *testing.T) {
	m := graphsTestModel(t, false)
	graphsTestSeedModel(m)
	m.graphsSelectRouter(1) // edge-a

	body := graphsTestBody(t, m, 120, 40)
	for _, want := range []string{
		"[● edge-a]",
		"Interface Traffic Flow · Aggregate",
		"CPU & System Health",
		"Connections, Wi-Fi & WireGuard",
		"Log Activity Flow · edge-a",
		"● RX ",
		"● TX ",
		"(peak ",
		"Top Interfaces",
		"Aggregate",
		"ether1",
		"ether2",
		"wg0",
		"err=",
		"drop=",
		"Core 0",
		"Core 1",
		"Core 2",
		"Core 3",
		"RAM ",
		"Disk ",
		"Temp 49°C",
		"Voltage 24.0V",
		"Fan 4295 RPM",
		"Board RB5009UG+S+IN",
		"Version 7.15.2",
		"Uptime 12d4h5m",
		"Flows 1629/10000",
		"WiFi 4 clients",
		"avg -64dBm",
		"worst -75dBm",
		"wlan1 3",
		"wlan2 2",
		"WG 2/3 peers",
		"Total 9",
		"WARN 2",
		"ERROR 1",
		"AUTH 1",
		"Top Topics",
		"firewall",
		"bridge",
		"script",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("120x40 edge-a drilldown missing %q:\n%s", want, body)
		}
	}

	// Selecting an interface updates panel title & highlight but keeps state.
	m.graphsMoveInterface(1)
	sample, _ := m.graphs.store.Latest("edge-a")
	firstIface := sample.InterfaceRates[0].Name
	if firstIface == "" {
		t.Fatal("edge-a has no interface rates")
	}
	selectedBody := graphsTestBody(t, m, 120, 40)
	if !strings.Contains(selectedBody, "Interface Traffic Flow · "+firstIface) {
		t.Errorf("selected interface title missing %q:\n%s", firstIface, selectedBody)
	}
	if !strings.Contains(selectedBody, "› ") {
		t.Errorf("selected interface row not highlighted:\n%s", selectedBody)
	}

	// edge-b: fewer cores, no Wi-Fi, missing fan sensor.
	m.graphsSelectRouter(1) // edge-b
	bodyB := graphsTestBody(t, m, 120, 40)
	for _, want := range []string{
		"[● edge-b]",
		"Log Activity Flow · edge-b",
		"Core 0",
		"Core 1",
		"Temp 58°C",
		"Voltage 12.2V",
		"Fan —",
		"sfp1",
		"vlan10",
		"WiFi — unavailable",
		"WG 1/2 peers",
		"Total 4",
		"WARN 1",
		"ERROR 0",
		"AUTH 0",
	} {
		if !strings.Contains(bodyB, want) {
			t.Errorf("120x40 edge-b drilldown missing %q:\n%s", want, bodyB)
		}
	}
	if strings.Contains(bodyB, "Core 2") {
		t.Errorf("edge-b should only render two core bars:\n%s", bodyB)
	}

	// edge-c: unreachable error banner while panels remain rendered.
	m.graphsSelectRouter(1) // edge-c
	bodyC := graphsTestBody(t, m, 120, 40)
	for _, want := range []string{
		"[✕ edge-c]",
		"edge-c: dial tcp edge-c.example:8729: connection refused",
		"Interface Traffic Flow · Aggregate",
		"CPU & System Health",
		"Connections, Wi-Fi & WireGuard",
		"Log Activity Flow · edge-c",
		"Flows — unavailable",
		"WiFi — unavailable",
		"WG — unavailable",
		"Total 2",
	} {
		if !strings.Contains(bodyC, want) {
			t.Errorf("120x40 edge-c drilldown missing %q:\n%s", want, bodyC)
		}
	}

	// Stacked drilldown at 80x24 scrolls through all four panels.
	m.graphsSelectRouter(-2) // 3 -> 1 = edge-a
	if m.graphs.selectedRouter != 1 {
		t.Fatalf("expected edge-a, got %+v", *m.graphs)
	}
	m.graphs.scroll = 0
	topStack := graphsTestBody(t, m, 80, 24)
	if !strings.Contains(topStack, "Interface Traffic Flow · Aggregate") {
		t.Errorf("80x24 drilldown top missing traffic panel:\n%s", topStack)
	}
	if strings.Contains(topStack, "Log Activity Flow · edge-a") {
		t.Errorf("80x24 drilldown unexpectedly fit every panel without scrolling:\n%s", topStack)
	}
	m.graphs.scroll = 9999
	bottomStack := graphsTestBody(t, m, 80, 24)
	if !strings.Contains(bottomStack, "Log Activity Flow · edge-a") {
		t.Errorf("80x24 drilldown bottom missing log panel:\n%s", bottomStack)
	}
}

func TestGraphsFileOnlyFallbackAndWindow(t *testing.T) {
	m := graphsTestModel(t, false)
	graphsTestSeedLogFlow(m.graphs.logFlow, time.Now())

	body := graphsTestBody(t, m, 120, 40)
	for _, want := range []string{
		"[ All Routers ]",
		"Log Flow & Event Telemetry",
		"Events/min · last 5m",
		"Total 15",
		"WARN 3",
		"ERROR 1",
		"AUTH 1",
		"Per-Router Volume",
		"edge-a",
		"edge-b",
		"edge-c",
		"9 ev",
		"4 ev",
		"2 ev",
		"Top Topics",
		"wireless",
		"firewall",
		"system",
		"bridge",
		"account",
		"script",
		"Tip: configure a routeros-api or routeros-rest input (roscope setup --api)",
		"Wi-Fi, and",
		"WireGuard graphs.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("file-only 120x40 missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(strings.ToLower(body), "edge0") || strings.Contains(strings.ToLower(body), "alpha") {
		t.Error("file-only output contains hardcoded router/site names")
	}

	// Window 1m excludes the 2-minute-old script event -> total 14.
	m.graphsCycleWindow() // 15m
	m.graphsCycleWindow() // 1m
	if m.graphs.window != time.Minute {
		t.Fatalf("window = %v, want 1m", m.graphs.window)
	}
	body1m := graphsTestBody(t, m, 120, 40)
	if !strings.Contains(body1m, "Events/min · last 1m") {
		t.Errorf("1m fallback missing window header:\n%s", body1m)
	}
	if !strings.Contains(body1m, "Total 14") {
		t.Errorf("1m fallback should total 14 events:\n%s", body1m)
	}
	if strings.Contains(body1m, "script") {
		t.Errorf("1m fallback should exclude 2-minute-old script topic:\n%s", body1m)
	}

	// 40x12 fallback scrolls down to reveal per-router bars, topics, and tip.
	m.graphsCycleWindow() // back to 5m
	m.graphs.scroll = 0
	top40 := graphsTestBody(t, m, 40, 12)
	if !strings.Contains(top40, "Log Flow & Event Telemetry") {
		t.Errorf("40x12 fallback top missing title:\n%s", top40)
	}
	if strings.Contains(top40, "Tip:") {
		t.Errorf("40x12 fallback should require scroll before showing tip:\n%s", top40)
	}
	all40 := graphsTestScrollCollect(t, m, 40, 12)
	for _, want := range []string{"Per-Router Volume", "edge-a", "Top Topics", "Tip:", "roscope setup", "--api", "Wi-Fi, and WireGuard graphs."} {
		if !strings.Contains(all40, want) {
			t.Errorf("40x12 fallback scrolled content missing %q:\n%s", want, all40)
		}
	}
	normalized40 := strings.Join(strings.Fields(all40), " ")
	if !strings.Contains(normalized40, "Tip: configure a routeros-api or routeros-rest input (roscope setup --api) for live CPU, interface flow, Wi-Fi, and WireGuard graphs.") {
		t.Errorf("40x12 fallback tip text incomplete:\n%s", all40)
	}
	if m.graphs.scroll <= 0 {
		t.Errorf("expected positive clamped scroll in fallback, got %d", m.graphs.scroll)
	}
}

// ---------------------------------------------------------------------------
// Exact geometry and NO_COLOR guarantees across modes and terminal sizes
// ---------------------------------------------------------------------------

func TestGraphsGeometryAndNoColor(t *testing.T) {
	sizes := []struct {
		name string
		w, h int
	}{
		{"40x12", 40, 12},
		{"80x24", 80, 24},
		{"120x40", 120, 40},
	}
	modes := []struct {
		name    string
		noColor bool
	}{
		{"TrueColor", false},
		{"NoColor", true},
	}
	scenarios := []struct {
		name  string
		setup func(*Model)
	}{
		{
			name:  "overview",
			setup: func(m *Model) { graphsTestSeedModel(m) },
		},
		{
			name: "drilldown-edge-a",
			setup: func(m *Model) {
				graphsTestSeedModel(m)
				m.graphsSelectRouter(1)
			},
		},
		{
			name: "drilldown-edge-b",
			setup: func(m *Model) {
				graphsTestSeedModel(m)
				m.graphsSelectRouter(2)
			},
		},
		{
			name: "drilldown-edge-c-error",
			setup: func(m *Model) {
				graphsTestSeedModel(m)
				m.graphsSelectRouter(3)
			},
		},
		{
			name: "file-only-fallback",
			setup: func(m *Model) {
				graphsTestSeedLogFlow(m.graphs.logFlow, time.Now())
			},
		},
		{
			name:  "empty-no-data",
			setup: func(m *Model) {},
		},
		{
			name: "paused-empty-overview",
			setup: func(m *Model) {
				graphsTestSeedModel(m)
				m.graphsTogglePause()
			},
		},
	}

	for _, mode := range modes {
		for _, scenario := range scenarios {
			for _, sz := range sizes {
				name := mode.name + "/" + scenario.name + "/" + sz.name
				t.Run(name, func(t *testing.T) {
					m := graphsTestModel(t, mode.noColor)
					scenario.setup(m)

					rows := m.renderGraphsBody(sz.w, sz.h)
					graphsTestAssertGeometry(t, name, rows, sz.w, sz.h, mode.noColor)

					// Scrolled frames must hold exact geometry too.
					m.graphs.scroll = 9999
					scrolled := m.renderGraphsBody(sz.w, sz.h)
					graphsTestAssertGeometry(t, name+"/scrolled", scrolled, sz.w, sz.h, mode.noColor)

					// Exercise paging-style negative scroll too.
					m.graphs.scroll = 0
					m.graphsMoveInterface(7)
					moved := m.renderGraphsBody(sz.w, sz.h)
					graphsTestAssertGeometry(t, name+"/moved", moved, sz.w, sz.h, mode.noColor)
				})
			}
		}
	}
}

func TestGraphsManyInterfacesMasonryFlowAndScrollableWindow(t *testing.T) {
	m := graphsTestModel(t, false)
	store := roscope.NewMetricsStore(60)
	t0 := time.Date(2026, 12, 23, 5, 0, 0, 0, time.UTC)

	// Build a router with 32 interfaces (like a multi-radio CAPsMAN router) so
	// an unbounded interface table would otherwise push Connections off-screen.
	makeIfaces := func(step uint64) []roscope.InterfaceCounter {
		out := make([]roscope.InterfaceCounter, 32)
		for i := range out {
			rx := uint64(0)
			tx := uint64(0)
			if i < 10 {
				rx = step * uint64((10-i)*250000)
				tx = step * uint64((10-i)*400000)
			}
			out[i] = roscope.InterfaceCounter{
				Name:      fmt.Sprintf("iface-%02d", i+1),
				Type:      "wifi",
				Running:   i < 16,
				RXBytes:   rx,
				TXBytes:   tx,
				RXPackets: rx / 500,
				TXPackets: tx / 500,
			}
		}
		return out
	}
	for s := uint64(1); s <= 4; s++ {
		temp := 68.0
		avg := -58
		store.Ingest(roscope.RouterTelemetrySample{
			Router:             "edge-many",
			Timestamp:          t0.Add(time.Duration(s*2) * time.Second),
			Reachable:          true,
			BoardName:          "hAP Test",
			Version:            "7.25.3",
			Uptime:             "1w2d",
			CPULoadPct:         12,
			PerCoreCPU:         []int{10, 14, 9, 15},
			MemTotal:           2 << 30,
			MemFree:            1 << 30,
			TempC:              &temp,
			ConntrackAvailable: true,
			ConntrackActive:    420,
			ConntrackMax:       16384,
			WiFiAvailable:      true,
			WiFiClients:        14,
			WiFiAvgSignalDBm:   &avg,
			WiFiByInterface:    map[string]int{"wifi1": 8, "wifi2": 6},
			WGAvailable:        true,
			WGPeers: []roscope.WireGuardPeerCounter{
				{Interface: "wg0", Name: "peer-1", LastHandshake: 15 * time.Second, HasHandshake: true, RXBytes: s * 10000, TXBytes: s * 8000},
				{Interface: "wg0", Name: "peer-2", LastHandshake: 45 * time.Second, HasHandshake: true, RXBytes: s * 5000, TXBytes: s * 4000},
			},
			Interfaces: makeIfaces(s),
		})
	}
	m.goToTab(tabGraphs)
	m.graphs.store = store
	m.graphs.selectedRouter = 1
	m.graphs.drilldown = true
	m.graphs.scroll = 0
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 44})

	// At 140x40 body height, masonry flow puts Connections, Wi-Fi & WireGuard
	// directly into the second column below CPU & System Health — visible at scroll=0!
	rows := m.renderGraphsBody(136, 39)
	graphsTestAssertGeometry(t, "many-ifaces-140x44", rows, 136, 39, false)
	plain := ansi.Strip(strings.Join(rows, "\n"))
	for _, want := range []string{
		"Interface Traffic Flow · Aggregate",
		"Top Interfaces (1–",
		"of 33)",
		"CPU & System Health",
		"Connections, Wi-Fi & WireGuard",
		"Log Activity",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("140x44 drilldown with 32 interfaces missing %q at scroll=0:\n%s", want, plain)
		}
	}

	// Arrowing down past the initial window scrolls the interface window smoothly
	// and updates the chart title to the selected interface.
	for i := 0; i < 20; i++ {
		m.graphsMoveInterface(1)
	}
	moved := ansi.Strip(strings.Join(m.renderGraphsBody(136, 39), "\n"))
	if !strings.Contains(moved, "Interface Traffic Flow · iface-") || strings.Contains(moved, "Top Interfaces (1–") {
		t.Errorf("expected sliding interface window after moving down 20 interfaces:\n%s", moved)
	}

	// On a shorter terminal where panels overflow, J/K page-scroll and overflow hint work.
	m.graphs.scroll = 0
	shortRows := m.renderGraphsBody(120, 24)
	graphsTestAssertGeometry(t, "many-ifaces-120x24", shortRows, 120, 24, false)
	shortPlain := ansi.Strip(strings.Join(shortRows, "\n"))
	if !strings.Contains(shortPlain, "J/K or PgUp/PgDn to scroll") {
		t.Errorf("expected overflow scroll hint at 120x24:\n%s", shortPlain)
	}
	m.Update(tea.KeyPressMsg{Code: 'J', Text: "J"})
	if m.graphs.scroll <= 0 {
		t.Fatalf("expected 'J' to scroll graphs page down, got scroll=%d", m.graphs.scroll)
	}
	m.Update(tea.KeyPressMsg{Code: 'K', Text: "K"})
	if m.graphs.scroll != 0 {
		t.Fatalf("expected 'K' to scroll graphs page back to 0, got scroll=%d", m.graphs.scroll)
	}
}

func TestGraphsPanelFocusAndFullscreenDrilldown(t *testing.T) {
	m := graphsTestModel(t, false)
	graphsTestSeedModel(m)
	m.goToTab(tabGraphs)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.graphsSelectRouter(1) // edge-a drilldown

	// Panel 0 (Interface Traffic Flow) is focused by default with double border and [f zoom].
	base := graphsTestBody(t, m, 116, 35)
	if !strings.Contains(base, "╔") || !strings.Contains(base, "▸ Interface Traffic Flow") || !strings.Contains(base, "[f zoom]") {
		t.Fatalf("expected Panel 0 focus chrome in drilldown:\n%s", base)
	}

	// 'p' cycles through panels 0 -> 1 -> 2 -> 3 -> 0; 'P' cycles backward.
	m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	if m.graphs.selectedPanel != 1 || m.graphs.zoomedPanel {
		t.Fatalf("after p: panel=%d zoomed=%v, want 1/false", m.graphs.selectedPanel, m.graphs.zoomedPanel)
	}
	if body := graphsTestBody(t, m, 116, 35); !strings.Contains(body, "▸ CPU & System Health") {
		t.Errorf("expected CPU & System Health focused:\n%s", body)
	}
	m.Update(tea.KeyPressMsg{Code: 'P', Text: "P"})
	if m.graphs.selectedPanel != 0 {
		t.Fatalf("after P: panel=%d, want 0", m.graphs.selectedPanel)
	}

	// Zoom Panel 0 (Interface Traffic Flow) via 'f'.
	m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	if !m.graphs.zoomedPanel || m.graphs.selectedPanel != 0 {
		t.Fatalf("after f: panel=%d zoomed=%v, want 0/true", m.graphs.selectedPanel, m.graphs.zoomedPanel)
	}
	p0 := graphsTestBody(t, m, 116, 35)
	for _, want := range []string{"◆ Interface Traffic Flow", "[FULLSCREEN · f/Esc back]", "Top Interfaces", "ether1"} {
		if !strings.Contains(p0, want) {
			t.Errorf("zoomed Panel 0 missing %q:\n%s", want, p0)
		}
	}
	if strings.Contains(p0, "CPU & System Health") {
		t.Errorf("zoomed Panel 0 should not render sibling CPU panel:\n%s", p0)
	}
	// While zoomed on Panel 0, down arrow selects interfaces.
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.graphs.selectedIface != 1 {
		t.Errorf("down arrow on zoomed Traffic panel should select interface 1, got %d", m.graphs.selectedIface)
	}

	// Pressing 'p' while zoomed moves directly to zoomed Panel 1 (CPU & System Health).
	m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	if !m.graphs.zoomedPanel || m.graphs.selectedPanel != 1 {
		t.Fatalf("p while zoomed: panel=%d zoomed=%v, want 1/true", m.graphs.selectedPanel, m.graphs.zoomedPanel)
	}
	p1 := graphsTestBody(t, m, 116, 35)
	for _, want := range []string{"◆ CPU & System Health", "Memory Utilization History", "CPUs 4 · Freq 1400 MHz", "RAM", "Disk"} {
		if !strings.Contains(p1, want) {
			t.Errorf("zoomed Panel 1 missing %q:\n%s", want, p1)
		}
	}
	// On non-traffic zoomed panels, down arrow scrolls instead of changing selectedIface.
	prevIface := m.graphs.selectedIface
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.graphs.selectedIface != prevIface || m.graphs.scroll != 1 {
		t.Errorf("down arrow on zoomed CPU panel: iface=%d (want %d) scroll=%d (want 1)", m.graphs.selectedIface, prevIface, m.graphs.scroll)
	}

	// Panel 2 (Connections, Wi-Fi & WireGuard): full WireGuard peer table + per-radio gauges.
	m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	if m.graphs.selectedPanel != 2 {
		t.Fatalf("expected panel 2, got %d", m.graphs.selectedPanel)
	}
	p2 := graphsTestScrollCollect(t, m, 116, 35)
	for _, want := range []string{"◆ Connections, Wi-Fi & WireGuard", "WireGuard Peers", "laptop", "phone", "wlan1", "wlan2"} {
		if !strings.Contains(p2, want) {
			t.Errorf("zoomed Panel 2 missing %q:\n%s", want, p2)
		}
	}

	// Panel 3 (Log Activity Flow): fullscreen Braille chart + topics.
	m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	if m.graphs.selectedPanel != 3 {
		t.Fatalf("expected panel 3, got %d", m.graphs.selectedPanel)
	}
	p3 := graphsTestBody(t, m, 116, 35)
	for _, want := range []string{"◆ Log Activity Flow · edge-a", "Top Topics", "firewall"} {
		if !strings.Contains(p3, want) {
			t.Errorf("zoomed Panel 3 missing %q:\n%s", want, p3)
		}
	}

	// Esc exits fullscreen cleanly while staying on the same router.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.graphs.zoomedPanel || !m.graphs.drilldown || m.graphs.selectedRouter != 1 {
		t.Fatalf("after Esc: zoomed=%v drill=%v router=%d", m.graphs.zoomedPanel, m.graphs.drilldown, m.graphs.selectedRouter)
	}

	// 'z' also toggles fullscreen on and off.
	m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if !m.graphs.zoomedPanel {
		t.Fatal("expected 'z' to toggle fullscreen on")
	}
	m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if m.graphs.zoomedPanel {
		t.Fatal("expected second 'z' to toggle fullscreen off")
	}

	// Verify exact geometry for every zoomed panel across sizes and color modes.
	sizes := []struct{ w, h int }{{40, 12}, {80, 24}, {120, 40}}
	for _, noColor := range []bool{false, true} {
		for panel := 0; panel < graphsDrilldownPanelCount; panel++ {
			for _, sz := range sizes {
				gm := graphsTestModel(t, noColor)
				graphsTestSeedModel(gm)
				gm.graphsSelectRouter(1)
				gm.graphs.selectedPanel = panel
				gm.graphs.zoomedPanel = true
				rows := gm.renderGraphsBody(sz.w, sz.h)
				label := fmt.Sprintf("noColor=%v/panel=%d/%dx%d", noColor, panel, sz.w, sz.h)
				graphsTestAssertGeometry(t, label, rows, sz.w, sz.h, noColor)
			}
		}
	}
}

func TestGraphsOverviewPanelFocusAndFullscreen(t *testing.T) {
	m := graphsTestModel(t, false)
	graphsTestSeedModel(m)
	m.goToTab(tabGraphs)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	// Overview has 3 router cards (0..2) + Fleet Aggregate Flow (3) + Log Activity Flow (4).
	m.graphsSelectPanel(3)
	if m.graphs.selectedPanel != 3 {
		t.Fatalf("selectedPanel=%d, want 3 (Fleet Aggregate Flow)", m.graphs.selectedPanel)
	}
	m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	if !m.graphs.zoomedPanel {
		t.Fatal("expected Fleet Aggregate Flow panel to zoom fullscreen")
	}
	fleetFlow := graphsTestBody(t, m, 116, 35)
	for _, want := range []string{"◆ Fleet Aggregate Flow (RX/TX)", "Per-Router Traffic Breakdown", "edge-a", "edge-b"} {
		if !strings.Contains(fleetFlow, want) {
			t.Errorf("zoomed Fleet Aggregate Flow missing %q:\n%s", want, fleetFlow)
		}
	}

	// 'p' switches directly to zoomed Fleet Log Activity panel.
	m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	if !m.graphs.zoomedPanel || m.graphs.selectedPanel != 4 {
		t.Fatalf("after p in overview zoom: zoomed=%v panel=%d, want true/4", m.graphs.zoomedPanel, m.graphs.selectedPanel)
	}
	fleetLog := graphsTestScrollCollect(t, m, 116, 35)
	for _, want := range []string{"◆ Log Activity Flow · Fleet", "Top Topics", "Per-Router Volume"} {
		if !strings.Contains(fleetLog, want) {
			t.Errorf("zoomed Fleet Log Activity missing %q:\n%s", want, fleetLog)
		}
	}

	// Esc exits fullscreen, then selecting router card #1 (edge-b) and pressing 'f' drills into edge-b.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.graphs.zoomedPanel {
		t.Fatal("expected Esc to exit overview fullscreen")
	}
	m.graphs.selectedPanel = 1 // edge-b card
	m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	if !m.graphs.drilldown || m.graphs.selectedRouter != 2 || m.graphs.zoomedPanel {
		t.Fatalf("zooming router card 1 should drill into edge-b: drill=%v router=%d zoomed=%v",
			m.graphs.drilldown, m.graphs.selectedRouter, m.graphs.zoomedPanel)
	}
}
