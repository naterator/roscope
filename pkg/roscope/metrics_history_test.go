package roscope

import (
	"fmt"
	"math"
	"sync"
	"testing"
	"time"
)

func mhApprox(t *testing.T, name string, got, want float64) {
	t.Helper()
	tol := 1e-6 * math.Max(1, math.Abs(want))
	if math.Abs(got-want) > tol {
		t.Fatalf("%s = %v, want %v", name, got, want)
	}
}

func mhFindRate(t *testing.T, rates []InterfaceRate, name string) InterfaceRate {
	t.Helper()
	for _, rate := range rates {
		if rate.Name == name {
			return rate
		}
	}
	t.Fatalf("interface rate %q not found in %+v", name, rates)
	return InterfaceRate{}
}

func TestMetricsStoreIngestDerivesInterfaceRatesAndTotals(t *testing.T) {
	store := NewMetricsStore(10)
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	first := RouterTelemetrySample{
		Timestamp: base,
		Router:    "edge-a",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "ether1", Type: "ether", Running: true, RXBytes: 1_000_000, TXBytes: 2_000_000, RXPackets: 1000, TXPackets: 2000, RXErrors: 1, TXErrors: 2, RXDrops: 3, TXDrops: 4},
			{Name: "bridge", Type: "bridge", Running: true, RXBytes: 50_000_000, TXBytes: 60_000_000, RXPackets: 10_000, TXPackets: 20_000},
			{Name: "vlan10", Type: "vlan", Running: true, RXBytes: 40_000_000, TXBytes: 30_000_000},
			{Name: "loopback", Type: "loopback", Running: true, RXBytes: 100, TXBytes: 200},
			{Name: "ether2", Type: "ether", Running: false, Disabled: true, RXBytes: 5, TXBytes: 5},
			{Name: "wg0", Type: "wireguard", Running: true, RXBytes: 1_000_000, TXBytes: 500_000, RXPackets: 100, TXPackets: 50},
		},
		WGPeers: []WireGuardPeerCounter{
			{Interface: "wg0", Name: "laptop", HasHandshake: true, LastHandshake: 30 * time.Second, RXBytes: 1000, TXBytes: 2000},
			{Interface: "wg0", Name: "phone", HasHandshake: true, LastHandshake: 2 * time.Minute, RXBytes: 500, TXBytes: 500},
			{Interface: "wg0", Name: "stale", HasHandshake: true, LastHandshake: 3 * time.Minute, RXBytes: 100, TXBytes: 100},
			{Interface: "wg0", Name: "disabled", Disabled: true, HasHandshake: true, LastHandshake: 10 * time.Second, RXBytes: 1, TXBytes: 1},
			{Interface: "wg0", Name: "nohandshake", HasHandshake: false, LastHandshake: 10 * time.Second, RXBytes: 1, TXBytes: 1},
			{Interface: "wg0", Name: "negative", HasHandshake: true, LastHandshake: -time.Second, RXBytes: 1, TXBytes: 1},
		},
	}
	firstOut := store.Ingest(first)
	if firstOut.Router != "edge-a" {
		t.Fatalf("Router = %q, want edge-a", firstOut.Router)
	}
	if firstOut.WGTotalPeers != 6 || firstOut.WGActivePeers != 2 {
		t.Fatalf("first sample WG peers total=%d active=%d, want 6/2", firstOut.WGTotalPeers, firstOut.WGActivePeers)
	}
	if len(firstOut.InterfaceRates) != 5 {
		t.Fatalf("first sample InterfaceRates len = %d, want 5: %+v", len(firstOut.InterfaceRates), firstOut.InterfaceRates)
	}
	wantFirstOrder := []string{"bridge", "ether1", "loopback", "vlan10", "wg0"}
	for i, wantName := range wantFirstOrder {
		if firstOut.InterfaceRates[i].Name != wantName {
			t.Fatalf("first sample rate[%d] = %q, want %q", i, firstOut.InterfaceRates[i].Name, wantName)
		}
		rate := firstOut.InterfaceRates[i]
		if rate.RXBps != 0 || rate.TXBps != 0 || rate.RXPps != 0 || rate.TXPps != 0 {
			t.Fatalf("first sample rate %+v, want all zero", rate)
		}
	}
	if firstOut.TotalRXBps != 0 || firstOut.TotalTXBps != 0 || firstOut.TotalRXPps != 0 || firstOut.TotalTXPps != 0 {
		t.Fatalf("first sample totals = %+v, want zero", firstOut)
	}
	if firstOut.WGRXBps != 0 || firstOut.WGTXBps != 0 {
		t.Fatalf("first sample WG rates = %v/%v, want 0/0", firstOut.WGRXBps, firstOut.WGTXBps)
	}

	second := RouterTelemetrySample{
		Timestamp: base.Add(2 * time.Second),
		Router:    "edge-a",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "ether1", Type: "ether", Running: true, RXBytes: 3_000_000, TXBytes: 3_000_000, RXPackets: 3000, TXPackets: 3000, RXErrors: 3, TXErrors: 5, RXDrops: 7, TXDrops: 9},
			{Name: "bridge", Type: "bridge", Running: true, RXBytes: 60_000_000, TXBytes: 65_000_000, RXPackets: 20_000, TXPackets: 25_000},
			{Name: "vlan10", Type: "vlan", Running: true, RXBytes: 41_000_000, TXBytes: 31_000_000},
			{Name: "loopback", Type: "loopback", Running: true, RXBytes: 100, TXBytes: 200},
			{Name: "ether2", Type: "ether", Running: false, Disabled: true, RXBytes: 5, TXBytes: 5},
			{Name: "wg0", Type: "wireguard", Running: true, RXBytes: 2_000_000, TXBytes: 1_000_000, RXPackets: 600, TXPackets: 300},
		},
		WGPeers: []WireGuardPeerCounter{
			{Interface: "wg0", Name: "laptop", HasHandshake: true, LastHandshake: 15 * time.Second, RXBytes: 101_000, TXBytes: 52_000},
			{Interface: "wg0", Name: "phone", HasHandshake: true, LastHandshake: time.Minute, RXBytes: 20_500, TXBytes: 10_500},
			{Interface: "wg0", Name: "stale", HasHandshake: true, LastHandshake: 3 * time.Minute, RXBytes: 100, TXBytes: 100},
			{Interface: "wg0", Name: "disabled", Disabled: true, HasHandshake: true, LastHandshake: 10 * time.Second, RXBytes: 1, TXBytes: 1},
			{Interface: "wg0", Name: "nohandshake", HasHandshake: false, LastHandshake: 10 * time.Second, RXBytes: 1, TXBytes: 1},
			{Interface: "wg0", Name: "negative", HasHandshake: true, LastHandshake: -time.Second, RXBytes: 1, TXBytes: 1},
			{Interface: "wg0", Name: "extra", HasHandshake: false, RXBytes: 999_999, TXBytes: 999_999},
		},
	}
	secondOut := store.Ingest(second)
	wantOrder := []string{"bridge", "ether1", "vlan10", "wg0", "ether2", "loopback"}
	if len(secondOut.InterfaceRates) != len(wantOrder) {
		t.Fatalf("second sample InterfaceRates len = %d, want %d: %+v", len(secondOut.InterfaceRates), len(wantOrder), secondOut.InterfaceRates)
	}
	for i, wantName := range wantOrder {
		if secondOut.InterfaceRates[i].Name != wantName {
			t.Fatalf("second sample rate[%d] = %q, want %q (all=%+v)", i, secondOut.InterfaceRates[i].Name, wantName, secondOut.InterfaceRates)
		}
	}
	ether1 := mhFindRate(t, secondOut.InterfaceRates, "ether1")
	mhApprox(t, "ether1 RXBps", ether1.RXBps, 8_000_000)
	mhApprox(t, "ether1 TXBps", ether1.TXBps, 4_000_000)
	mhApprox(t, "ether1 RXPps", ether1.RXPps, 1000)
	mhApprox(t, "ether1 TXPps", ether1.TXPps, 500)
	if ether1.RXErrDelta != 2 || ether1.TXErrDelta != 3 || ether1.RXDrpDelta != 4 || ether1.TXDrpDelta != 5 {
		t.Fatalf("ether1 deltas = err %d/%d drop %d/%d, want 2/3 4/5", ether1.RXErrDelta, ether1.TXErrDelta, ether1.RXDrpDelta, ether1.TXDrpDelta)
	}
	bridgeRate := mhFindRate(t, secondOut.InterfaceRates, "bridge")
	mhApprox(t, "bridge RXBps", bridgeRate.RXBps, 40_000_000)
	mhApprox(t, "bridge TXBps", bridgeRate.TXBps, 20_000_000)
	wgRate := mhFindRate(t, secondOut.InterfaceRates, "wg0")
	mhApprox(t, "wg0 RXBps", wgRate.RXBps, 4_000_000)
	mhApprox(t, "wg0 TXBps", wgRate.TXBps, 2_000_000)
	mhApprox(t, "wg0 RXPps", wgRate.RXPps, 250)
	mhApprox(t, "wg0 TXPps", wgRate.TXPps, 125)

	// Aggregate excludes bridge/vlan/loopback and disabled/stopped interfaces.
	mhApprox(t, "TotalRXBps", secondOut.TotalRXBps, 12_000_000)
	mhApprox(t, "TotalTXBps", secondOut.TotalTXBps, 6_000_000)
	mhApprox(t, "TotalRXPps", secondOut.TotalRXPps, 1250)
	mhApprox(t, "TotalTXPps", secondOut.TotalTXPps, 625)

	// WireGuard totals and peer deltas.
	if secondOut.WGTotalPeers != 7 || secondOut.WGActivePeers != 2 {
		t.Fatalf("second sample WG peers total=%d active=%d, want 7/2", secondOut.WGTotalPeers, secondOut.WGActivePeers)
	}
	mhApprox(t, "WGRXBps", secondOut.WGRXBps, 480_000)
	mhApprox(t, "WGTXBps", secondOut.WGTXBps, 240_000)

	// Mutating the caller's input after Ingest must not alter stored history.
	second.Interfaces[0].Name = "mutated"
	second.Interfaces[0].RXBytes = 0
	second.WGPeers[0].RXBytes = 0
	latest, ok := store.Latest("edge-a")
	if !ok {
		t.Fatal("Latest(edge-a) not found")
	}
	latestEther := mhFindRate(t, latest.InterfaceRates, "ether1")
	mhApprox(t, "stored ether1 RXBps after input mutation", latestEther.RXBps, 8_000_000)
	if latest.WGPeers[0].RXBytes != 101_000 {
		t.Fatalf("stored WG peer RXBytes = %d, want 101000", latest.WGPeers[0].RXBytes)
	}
	if got := len(store.History("edge-a", 0)); got != 2 {
		t.Fatalf("History len = %d, want 2", got)
	}
}

func TestMetricsStoreInterfaceRateTieBreakSort(t *testing.T) {
	store := NewMetricsStore(5)
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	first := RouterTelemetrySample{
		Timestamp: base,
		Router:    "tie",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "c", Type: "ether", Running: true, RXBytes: 100},
			{Name: "b", Type: "ether", Running: true, RXBytes: 100},
			{Name: "a", Type: "ether", Running: true, RXBytes: 100},
			{Name: "top", Type: "ether", Running: true, RXBytes: 100},
		},
	}
	out := store.Ingest(first)
	wantZeroOrder := []string{"a", "b", "c", "top"}
	for i, name := range wantZeroOrder {
		if out.InterfaceRates[i].Name != name {
			t.Fatalf("zero-rate order[%d] = %q, want %q", i, out.InterfaceRates[i].Name, name)
		}
	}

	second := RouterTelemetrySample{
		Timestamp: base.Add(2 * time.Second),
		Router:    "tie",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "c", Type: "ether", Running: true, RXBytes: 101},
			{Name: "b", Type: "ether", Running: true, RXBytes: 1100},
			{Name: "a", Type: "ether", Running: true, RXBytes: 1100},
			{Name: "top", Type: "ether", Running: true, RXBytes: 2100},
		},
	}
	out = store.Ingest(second)
	wantOrder := []string{"top", "a", "b", "c"}
	for i, name := range wantOrder {
		if out.InterfaceRates[i].Name != name {
			t.Fatalf("sorted order[%d] = %q, want %q (all=%+v)", i, out.InterfaceRates[i].Name, name, out.InterfaceRates)
		}
	}
	mhApprox(t, "top sum", out.InterfaceRates[0].RXBps+out.InterfaceRates[0].TXBps, 8000)
	mhApprox(t, "a sum", out.InterfaceRates[1].RXBps+out.InterfaceRates[1].TXBps, 4000)
	mhApprox(t, "b sum", out.InterfaceRates[2].RXBps+out.InterfaceRates[2].TXBps, 4000)
	mhApprox(t, "c sum", out.InterfaceRates[3].RXBps+out.InterfaceRates[3].TXBps, 4)
}

func TestMetricsStoreCounterResetAndTimestampSafety(t *testing.T) {
	store := NewMetricsStore(10)
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	// Counter reset / wrap: every cur < prev must yield zero rate and zero delta.
	store.Ingest(RouterTelemetrySample{
		Timestamp: base,
		Router:    "reset",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "ether1", Type: "ether", Running: true, RXBytes: 10_000, TXBytes: 20_000, RXPackets: 100, TXPackets: 200, RXErrors: 10, TXErrors: 20, RXDrops: 30, TXDrops: 40},
		},
		WGPeers: []WireGuardPeerCounter{
			{Interface: "wg0", Name: "p1", HasHandshake: true, LastHandshake: 5 * time.Second, RXBytes: 5000, TXBytes: 6000},
		},
	})
	resetOut := store.Ingest(RouterTelemetrySample{
		Timestamp: base.Add(2 * time.Second),
		Router:    "reset",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "ether1", Type: "ether", Running: true, RXBytes: 100, TXBytes: 50, RXPackets: 10, TXPackets: 5, RXErrors: 1, TXErrors: 2, RXDrops: 3, TXDrops: 4},
		},
		WGPeers: []WireGuardPeerCounter{
			{Interface: "wg0", Name: "p1", HasHandshake: true, LastHandshake: 5 * time.Second, RXBytes: 4000, TXBytes: 1000},
		},
	})
	if len(resetOut.InterfaceRates) != 1 {
		t.Fatalf("reset InterfaceRates len = %d, want 1", len(resetOut.InterfaceRates))
	}
	rate := resetOut.InterfaceRates[0]
	if rate.RXBps != 0 || rate.TXBps != 0 || rate.RXPps != 0 || rate.TXPps != 0 {
		t.Fatalf("reset rates = %+v, want zero", rate)
	}
	if rate.RXErrDelta != 0 || rate.TXErrDelta != 0 || rate.RXDrpDelta != 0 || rate.TXDrpDelta != 0 {
		t.Fatalf("reset deltas = %+v, want zero", rate)
	}
	if resetOut.TotalRXBps != 0 || resetOut.TotalTXBps != 0 || resetOut.TotalRXPps != 0 || resetOut.TotalTXPps != 0 {
		t.Fatalf("reset totals = %+v, want zero", resetOut)
	}
	if resetOut.WGRXBps != 0 || resetOut.WGTXBps != 0 {
		t.Fatalf("reset WG rates = %v/%v, want 0/0", resetOut.WGRXBps, resetOut.WGTXBps)
	}

	// 64-bit counter wrap/reset safety.
	const maxUint64 = ^uint64(0)
	store.Ingest(RouterTelemetrySample{
		Timestamp: base,
		Router:    "wrap",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "ether1", Type: "ether", Running: true, RXBytes: (uint64(1) << 63) + 100, TXBytes: maxUint64 - 10},
		},
	})
	wrap1 := store.Ingest(RouterTelemetrySample{
		Timestamp: base.Add(2 * time.Second),
		Router:    "wrap",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "ether1", Type: "ether", Running: true, RXBytes: 10, TXBytes: maxUint64},
		},
	})
	wrap1Rate := wrap1.InterfaceRates[0]
	if wrap1Rate.RXBps != 0 {
		t.Fatalf("wrapped RXBps = %v, want 0", wrap1Rate.RXBps)
	}
	mhApprox(t, "non-wrapped TXBps", wrap1Rate.TXBps, 40) // 10 bytes over 2s

	wrap2 := store.Ingest(RouterTelemetrySample{
		Timestamp: base.Add(4 * time.Second),
		Router:    "wrap",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "ether1", Type: "ether", Running: true, RXBytes: maxUint64, TXBytes: maxUint64 - 5},
		},
	})
	wrap2Rate := wrap2.InterfaceRates[0]
	wantLarge := float64(maxUint64-10) * 8 / 2
	mhApprox(t, "large RXBps", wrap2Rate.RXBps, wantLarge)
	if wrap2Rate.TXBps != 0 {
		t.Fatalf("wrapped TXBps = %v, want 0", wrap2Rate.TXBps)
	}

	// Non-increasing timestamps must not compute bogus negative rates and must
	// not replace the most recent reachable baseline.
	store.Ingest(RouterTelemetrySample{
		Timestamp: base,
		Router:    "clock",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "ether1", Type: "ether", Running: true, RXBytes: 1000},
		},
	})
	clockBack := store.Ingest(RouterTelemetrySample{
		Timestamp: base.Add(-2 * time.Second),
		Router:    "clock",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "ether1", Type: "ether", Running: true, RXBytes: 9_000_000},
		},
	})
	mhApprox(t, "backwards timestamp RXBps", clockBack.InterfaceRates[0].RXBps, 0)
	clockForward := store.Ingest(RouterTelemetrySample{
		Timestamp: base.Add(2 * time.Second),
		Router:    "clock",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "ether1", Type: "ether", Running: true, RXBytes: 2000},
		},
	})
	mhApprox(t, "baseline preserved RXBps", clockForward.InterfaceRates[0].RXBps, 4000)

	// Equal timestamps produce zero rates but update the counter baseline.
	store.Ingest(RouterTelemetrySample{
		Timestamp: base,
		Router:    "equal",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "ether1", Type: "ether", Running: true, RXBytes: 0},
		},
	})
	equal1 := store.Ingest(RouterTelemetrySample{
		Timestamp: base,
		Router:    "equal",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "ether1", Type: "ether", Running: true, RXBytes: 100},
		},
	})
	mhApprox(t, "equal timestamp RXBps", equal1.InterfaceRates[0].RXBps, 0)
	equal2 := store.Ingest(RouterTelemetrySample{
		Timestamp: base.Add(2 * time.Second),
		Router:    "equal",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "ether1", Type: "ether", Running: true, RXBytes: 300},
		},
	})
	mhApprox(t, "post-equal RXBps", equal2.InterfaceRates[0].RXBps, 800)

	// Unreachable polls must not derive deltas or replace the reachable baseline.
	store.Ingest(RouterTelemetrySample{
		Timestamp: base,
		Router:    "down",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "ether1", Type: "ether", Running: true, RXBytes: 1000, TXBytes: 1000, RXPackets: 10, TXPackets: 10},
		},
	})
	down := store.Ingest(RouterTelemetrySample{
		Timestamp: base.Add(2 * time.Second),
		Router:    "down",
		Reachable: false,
	})
	if down.TotalRXBps != 0 || down.TotalTXBps != 0 || len(down.InterfaceRates) != 0 {
		t.Fatalf("unreachable sample derived data = %+v, want zero/empty", down)
	}
	recovered := store.Ingest(RouterTelemetrySample{
		Timestamp: base.Add(4 * time.Second),
		Router:    "down",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "ether1", Type: "ether", Running: true, RXBytes: 3000, TXBytes: 5000, RXPackets: 30, TXPackets: 50},
		},
	})
	// Delta is against the last reachable sample 4s earlier: 2000 bytes * 8 / 4s.
	mhApprox(t, "recovered RXBps", recovered.TotalRXBps, 4000)
	mhApprox(t, "recovered TXBps", recovered.TotalTXBps, 8000)
	mhApprox(t, "recovered RXPps", recovered.TotalRXPps, 5)
	mhApprox(t, "recovered TXPps", recovered.TotalTXPps, 10)
}

func TestMetricsStoreBridgeFallbackAggregation(t *testing.T) {
	store := NewMetricsStore(10)
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	// Router with only bridge/vlan/loopback must fall back to all running
	// non-loopback interfaces.
	store.Ingest(RouterTelemetrySample{
		Timestamp: base,
		Router:    "bronly",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "br0", Type: "bridge", Running: true},
			{Name: "vlan20", Type: "vlan", Running: true},
			{Name: "lo", Type: "loopback", Running: true},
			{Name: "dead", Type: "bridge", Running: false, Disabled: true},
		},
	})
	brOut := store.Ingest(RouterTelemetrySample{
		Timestamp: base.Add(2 * time.Second),
		Router:    "bronly",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "br0", Type: "bridge", Running: true, RXBytes: 1_000_000, TXBytes: 500_000, RXPackets: 1000, TXPackets: 500},
			{Name: "vlan20", Type: "vlan", Running: true, RXBytes: 2_000_000, TXBytes: 1_000_000, RXPackets: 2000, TXPackets: 1000},
			{Name: "lo", Type: "loopback", Running: true, RXBytes: 50_000_000, TXBytes: 50_000_000, RXPackets: 1_000_000, TXPackets: 1_000_000},
			{Name: "dead", Type: "bridge", Running: false, Disabled: true},
		},
	})
	if len(brOut.InterfaceRates) != 4 {
		t.Fatalf("bronly InterfaceRates len = %d, want 4", len(brOut.InterfaceRates))
	}
	mhApprox(t, "bridge fallback TotalRXBps", brOut.TotalRXBps, 12_000_000)
	mhApprox(t, "bridge fallback TotalTXBps", brOut.TotalTXBps, 6_000_000)
	mhApprox(t, "bridge fallback TotalRXPps", brOut.TotalRXPps, 1500)
	mhApprox(t, "bridge fallback TotalTXPps", brOut.TotalTXPps, 750)

	// Mixed router excludes bridge/vlan/bond/vrrp and disabled physical ports.
	store.Ingest(RouterTelemetrySample{
		Timestamp: base,
		Router:    "mixed",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "bond0", Type: "bond", Running: true},
			{Name: "vrrp0", Type: "vrrp", Running: true},
			{Name: "vlan5", Type: "vlan", Running: true},
			{Name: "ether1", Type: "ether", Running: true},
			{Name: "ether9", Type: "ether", Running: true, Disabled: true},
		},
	})
	mixedOut := store.Ingest(RouterTelemetrySample{
		Timestamp: base.Add(2 * time.Second),
		Router:    "mixed",
		Reachable: true,
		Interfaces: []InterfaceCounter{
			{Name: "bond0", Type: "bond", Running: true, RXBytes: 3_000_000, TXBytes: 3_000_000},
			{Name: "vrrp0", Type: "vrrp", Running: true, RXBytes: 3_000_000, TXBytes: 3_000_000},
			{Name: "vlan5", Type: "vlan", Running: true, RXBytes: 3_000_000, TXBytes: 3_000_000},
			{Name: "ether1", Type: "ether", Running: true, RXBytes: 100_000, TXBytes: 50_000, RXPackets: 100, TXPackets: 50},
			{Name: "ether9", Type: "ether", Running: true, Disabled: true, RXBytes: 9_000_000, TXBytes: 9_000_000},
		},
	})
	if len(mixedOut.InterfaceRates) != 5 {
		t.Fatalf("mixed InterfaceRates len = %d, want 5", len(mixedOut.InterfaceRates))
	}
	mhApprox(t, "mixed TotalRXBps", mixedOut.TotalRXBps, 400_000)
	mhApprox(t, "mixed TotalTXBps", mixedOut.TotalTXBps, 200_000)
	mhApprox(t, "mixed TotalRXPps", mixedOut.TotalRXPps, 50)
	mhApprox(t, "mixed TotalTXPps", mixedOut.TotalTXPps, 25)
}

func TestMetricsStoreRingBufferDefaultsAndDefensiveCopies(t *testing.T) {
	if got := NewMetricsStore(0).maxSamples; got != 450 {
		t.Fatalf("default maxSamples = %d, want 450", got)
	}
	if got := NewMetricsStore(-7).maxSamples; got != 450 {
		t.Fatalf("negative maxSamples default = %d, want 450", got)
	}

	store := NewMetricsStore(3)
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		store.Ingest(RouterTelemetrySample{
			Timestamp:  base.Add(time.Duration(i) * 2 * time.Second),
			Router:     "r",
			Reachable:  true,
			CPULoadPct: (i + 1) * 10,
			Interfaces: []InterfaceCounter{
				{Name: "ether1", Type: "ether", Running: true, RXBytes: uint64(i) * 1000},
			},
		})
	}
	hist := store.History("r", 0)
	if len(hist) != 3 {
		t.Fatalf("History len = %d, want 3", len(hist))
	}
	wantCPU := []int{30, 40, 50}
	for i, want := range wantCPU {
		if hist[i].CPULoadPct != want {
			t.Fatalf("History[%d].CPULoadPct = %d, want %d", i, hist[i].CPULoadPct, want)
		}
		wantTS := base.Add(time.Duration(i+2) * 2 * time.Second)
		if !hist[i].Timestamp.Equal(wantTS) {
			t.Fatalf("History[%d].Timestamp = %v, want %v", i, hist[i].Timestamp, wantTS)
		}
	}
	latest, ok := store.Latest("r")
	if !ok {
		t.Fatal("Latest(r) not found")
	}
	if latest.CPULoadPct != 50 || !latest.Timestamp.Equal(base.Add(8*time.Second)) {
		t.Fatalf("Latest(r) = cpu %d ts %v", latest.CPULoadPct, latest.Timestamp)
	}

	// Mutating returned history must not affect the store.
	hist[0].Interfaces[0].RXBytes = 123456
	hist[0].InterfaceRates[0].RXBps = -1
	latest.Interfaces[0].RXBytes = 999
	latest, _ = store.Latest("r")
	if latest.Interfaces[0].RXBytes != 4000 {
		t.Fatalf("stored RXBytes mutated via returned copy: %d", latest.Interfaces[0].RXBytes)
	}
	hist = store.History("r", 0)
	if hist[0].Interfaces[0].RXBytes != 2000 || hist[0].InterfaceRates[0].RXBps != 4000 {
		t.Fatalf("stored history mutated via returned copy: %+v", hist[0])
	}

	// Router ordering.
	store.Ingest(RouterTelemetrySample{Timestamp: base, Router: "z", Reachable: true})
	store.Ingest(RouterTelemetrySample{Timestamp: base, Router: "a", Reachable: true})
	store.Ingest(RouterTelemetrySample{Timestamp: base, Router: "m", Reachable: true})
	routers := store.Routers()
	wantRouters := []string{"a", "m", "r", "z"}
	if len(routers) != len(wantRouters) {
		t.Fatalf("Routers = %v, want %v", routers, wantRouters)
	}
	for i, want := range wantRouters {
		if routers[i] != want {
			t.Fatalf("Routers[%d] = %q, want %q", i, routers[i], want)
		}
	}
	all := store.LatestAll()
	if len(all) != len(wantRouters) {
		t.Fatalf("LatestAll len = %d, want %d", len(all), len(wantRouters))
	}
	for i, want := range wantRouters {
		if all[i].Router != want {
			t.Fatalf("LatestAll[%d].Router = %q, want %q", i, all[i].Router, want)
		}
	}
	if _, ok := store.Latest("missing"); ok {
		t.Fatal("Latest(missing) should not exist")
	}
	if got := store.History("missing", time.Minute); got != nil {
		t.Fatalf("History(missing) = %+v, want nil", got)
	}

	// maxSamples == 1 keeps only the newest sample.
	oneStore := NewMetricsStore(1)
	oneStore.Ingest(RouterTelemetrySample{Timestamp: base, Router: "one", Reachable: true, CPULoadPct: 7})
	oneStore.Ingest(RouterTelemetrySample{Timestamp: base.Add(2 * time.Second), Router: "one", Reachable: true, CPULoadPct: 8})
	oneHist := oneStore.History("one", 0)
	if len(oneHist) != 1 || oneHist[0].CPULoadPct != 8 {
		t.Fatalf("maxSamples=1 history = %+v", oneHist)
	}

	// Ingest clones nested input data; mutating the input after Ingest must not
	// affect stored samples.
	iso := NewMetricsStore(4)
	temp := 41.5
	voltage := 24.1
	fan := 1500
	wifiAvg := -60
	wifiMin := -70
	input := RouterTelemetrySample{
		Timestamp:        base,
		Router:           "iso",
		Reachable:        true,
		CPUCount:         2,
		PerCoreCPU:       []int{1, 2},
		TempC:            &temp,
		VoltageV:         &voltage,
		FanRPM:           &fan,
		WiFiAvgSignalDBm: &wifiAvg,
		WiFiMinSignalDBm: &wifiMin,
		WiFiByInterface:  map[string]int{"wifi0": 3},
		Interfaces:       []InterfaceCounter{{Name: "ether1", Type: "ether", Running: true}},
		WGPeers: []WireGuardPeerCounter{
			{Interface: "wg0", Name: "p", HasHandshake: true, LastHandshake: time.Second},
		},
	}
	iso.Ingest(input)
	input.PerCoreCPU[0] = 99
	*input.TempC = 99
	*input.VoltageV = 99
	*input.FanRPM = 99
	*input.WiFiAvgSignalDBm = 99
	*input.WiFiMinSignalDBm = 99
	input.WiFiByInterface["wifi0"] = 99
	input.Interfaces[0].Name = "bad"
	input.WGPeers[0].Name = "bad"

	got, ok := iso.Latest("iso")
	if !ok {
		t.Fatal("Latest(iso) not found")
	}
	if got.PerCoreCPU[0] != 1 || *got.TempC != 41.5 || *got.VoltageV != 24.1 || *got.FanRPM != 1500 {
		t.Fatalf("scalar/per-core input mutation leaked: %+v", got)
	}
	if *got.WiFiAvgSignalDBm != -60 || *got.WiFiMinSignalDBm != -70 || got.WiFiByInterface["wifi0"] != 3 {
		t.Fatalf("wifi input mutation leaked: %+v", got)
	}
	if len(got.Interfaces) != 1 || got.Interfaces[0].Name != "ether1" {
		t.Fatalf("interface input mutation leaked: %+v", got.Interfaces)
	}
	if len(got.WGPeers) != 1 || got.WGPeers[0].Name != "p" {
		t.Fatalf("wg input mutation leaked: %+v", got.WGPeers)
	}
	if got.WGTotalPeers != 1 || got.WGActivePeers != 1 {
		t.Fatalf("iso WG peers total=%d active=%d, want 1/1", got.WGTotalPeers, got.WGActivePeers)
	}
	if len(got.InterfaceRates) != 1 || got.InterfaceRates[0].Name != "ether1" || got.InterfaceRates[0].RXBps != 0 {
		t.Fatalf("iso first-sample InterfaceRates = %+v", got.InterfaceRates)
	}
}

func TestMetricsStoreWindowSlicingAndSeries(t *testing.T) {
	store := NewMetricsStore(500)
	base := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	const count = 451
	var rxBytes, txBytes, wgRX, wgTX uint64
	for i := 0; i < count; i++ {
		if i > 0 {
			rxBytes += uint64(1_000_000 * i)
			txBytes += uint64(500_000 * i)
			wgRX += uint64(10_000 * i)
			wgTX += uint64(5_000 * i)
		}
		store.Ingest(RouterTelemetrySample{
			Timestamp:       base.Add(time.Duration(i) * 2 * time.Second),
			Router:          "edge-a",
			Reachable:       true,
			CPULoadPct:      i % 101,
			MemUsedPct:      25 + float64(i%50),
			ConntrackActive: 100 + i,
			WiFiClients:     i % 11,
			Interfaces:      []InterfaceCounter{{Name: "ether1", Type: "ether", Running: true, RXBytes: rxBytes, TXBytes: txBytes, RXPackets: uint64(i) * 1000, TXPackets: uint64(i) * 500}},
			WGPeers:         []WireGuardPeerCounter{{Interface: "wg0", Name: "phone", HasHandshake: true, LastHandshake: time.Duration(i%60) * time.Second, RXBytes: wgRX, TXBytes: wgTX}},
		})
	}

	latest, ok := store.Latest("edge-a")
	if !ok {
		t.Fatal("Latest(edge-a) not found")
	}
	wantLatest := base.Add(900 * time.Second)
	if !latest.Timestamp.Equal(wantLatest) {
		t.Fatalf("latest timestamp = %v, want %v", latest.Timestamp, wantLatest)
	}
	if latest.WGTotalPeers != 1 || latest.WGActivePeers != 1 {
		t.Fatalf("latest WG peers total=%d active=%d, want 1/1", latest.WGTotalPeers, latest.WGActivePeers)
	}

	cases := []struct {
		name   string
		window time.Duration
		want   int
	}{
		{"all", 0, 451},
		{"1m", time.Minute, 31},
		{"5m", 5 * time.Minute, 151},
		{"15m", 15 * time.Minute, 451},
		{"3s", 3 * time.Second, 2},
		{"1s", time.Second, 1},
	}
	for _, tc := range cases {
		hist := store.History("edge-a", tc.window)
		if len(hist) != tc.want {
			t.Fatalf("History window %s len = %d, want %d", tc.name, len(hist), tc.want)
		}
	}
	// Boundary check for the 1m window.
	oneMin := store.History("edge-a", time.Minute)
	if !oneMin[0].Timestamp.Equal(base.Add(840*time.Second)) || !oneMin[len(oneMin)-1].Timestamp.Equal(wantLatest) {
		t.Fatalf("1m window timestamps = %v..%v", oneMin[0].Timestamp, oneMin[len(oneMin)-1].Timestamp)
	}
	// Boundary check for the 3s window.
	threeSec := store.History("edge-a", 3*time.Second)
	if !threeSec[0].Timestamp.Equal(base.Add(898*time.Second)) || !threeSec[1].Timestamp.Equal(wantLatest) {
		t.Fatalf("3s window timestamps = %v, %v", threeSec[0].Timestamp, threeSec[1].Timestamp)
	}

	// Aggregate interface series.
	rx, tx := store.InterfaceSeries("edge-a", "", 0)
	if len(rx) != count || len(tx) != count {
		t.Fatalf("aggregate series len = %d/%d, want %d", len(rx), len(tx), count)
	}
	mhApprox(t, "aggregate rx[0]", rx[0], 0)
	mhApprox(t, "aggregate tx[0]", tx[0], 0)
	mhApprox(t, "aggregate rx[1]", rx[1], 4_000_000)
	mhApprox(t, "aggregate tx[1]", tx[1], 2_000_000)
	mhApprox(t, "aggregate rx[450]", rx[450], 1_800_000_000)
	mhApprox(t, "aggregate tx[450]", tx[450], 900_000_000)

	// Named interface series, including window slicing and missing interface.
	namedRX, namedTX := store.InterfaceSeries("edge-a", "ether1", time.Minute)
	if len(namedRX) != 31 || len(namedTX) != 31 {
		t.Fatalf("named 1m series len = %d/%d, want 31", len(namedRX), len(namedTX))
	}
	mhApprox(t, "named rx first", namedRX[0], 4_000_000*420)
	mhApprox(t, "named tx first", namedTX[0], 2_000_000*420)
	mhApprox(t, "named rx last", namedRX[30], 1_800_000_000)
	mhApprox(t, "named tx last", namedTX[30], 900_000_000)
	missingRX, missingTX := store.InterfaceSeries("edge-a", "missing", time.Minute)
	if len(missingRX) != 31 || len(missingTX) != 31 {
		t.Fatalf("missing series len = %d/%d, want 31", len(missingRX), len(missingTX))
	}
	for i := range missingRX {
		if missingRX[i] != 0 || missingTX[i] != 0 {
			t.Fatalf("missing series[%d] = %v/%v, want 0/0", i, missingRX[i], missingTX[i])
		}
	}

	cpu := store.CPUSeries("edge-a", time.Minute)
	if len(cpu) != 31 {
		t.Fatalf("CPUSeries 1m len = %d, want 31", len(cpu))
	}
	mhApprox(t, "cpu first", cpu[0], float64(420%101))
	mhApprox(t, "cpu last", cpu[30], float64(450%101))

	mem := store.MemSeries("edge-a", time.Minute)
	if len(mem) != 31 {
		t.Fatalf("MemSeries 1m len = %d, want 31", len(mem))
	}
	mhApprox(t, "mem first", mem[0], 25+float64(420%50))
	mhApprox(t, "mem last", mem[30], 25+float64(450%50))

	conntrack := store.ConntrackSeries("edge-a", time.Minute)
	if len(conntrack) != 31 {
		t.Fatalf("ConntrackSeries 1m len = %d, want 31", len(conntrack))
	}
	mhApprox(t, "conntrack first", conntrack[0], 520)
	mhApprox(t, "conntrack last", conntrack[30], 550)

	wifi := store.WiFiSeries("edge-a", time.Minute)
	if len(wifi) != 31 {
		t.Fatalf("WiFiSeries 1m len = %d, want 31", len(wifi))
	}
	mhApprox(t, "wifi first", wifi[0], float64(420%11))
	mhApprox(t, "wifi last", wifi[30], float64(450%11))

	wgFlowRX, wgFlowTX := store.WGFlowSeries("edge-a", 0)
	if len(wgFlowRX) != count || len(wgFlowTX) != count {
		t.Fatalf("WGFlowSeries len = %d/%d, want %d", len(wgFlowRX), len(wgFlowTX), count)
	}
	mhApprox(t, "wg rx[0]", wgFlowRX[0], 0)
	mhApprox(t, "wg tx[0]", wgFlowTX[0], 0)
	mhApprox(t, "wg rx[1]", wgFlowRX[1], 40_000)
	mhApprox(t, "wg tx[1]", wgFlowTX[1], 20_000)
	mhApprox(t, "wg rx[450]", wgFlowRX[450], 18_000_000)
	mhApprox(t, "wg tx[450]", wgFlowTX[450], 9_000_000)

	// Returned History samples are deep copies.
	hist := store.History("edge-a", time.Minute)
	hist[0].Interfaces[0].RXBytes = 1
	hist[0].InterfaceRates[0].RXBps = -1
	hist[0].WGPeers[0].RXBytes = 1
	fresh := store.History("edge-a", time.Minute)
	if fresh[0].Interfaces[0].RXBytes != 88_410_000_000 {
		t.Fatalf("history RXBytes mutated through returned copy: %d", fresh[0].Interfaces[0].RXBytes)
	}
	mhApprox(t, "history rate mutated through returned copy", fresh[0].InterfaceRates[0].RXBps, 1_680_000_000)
	if fresh[0].WGPeers[0].RXBytes != 884_100_000 {
		t.Fatalf("history WG RXBytes mutated through returned copy: %d", fresh[0].WGPeers[0].RXBytes)
	}
}

func TestMetricsStoreWireGuardPeerLifecycle(t *testing.T) {
	store := NewMetricsStore(10)
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	first := store.Ingest(RouterTelemetrySample{
		Timestamp: base,
		Router:    "wg",
		Reachable: true,
		WGPeers: []WireGuardPeerCounter{
			{Interface: "wg0", Name: "a", HasHandshake: true, LastHandshake: 3*time.Minute - time.Nanosecond, RXBytes: 1000, TXBytes: 2000},
			{Interface: "wg0", Name: "b", HasHandshake: true, LastHandshake: 3 * time.Minute, RXBytes: 2000, TXBytes: 3000},
			{Interface: "wg0", Name: "b", HasHandshake: true, LastHandshake: 0, RXBytes: 3000, TXBytes: 4000},
			{Interface: "wg0", Name: "", HasHandshake: true, LastHandshake: time.Minute, RXBytes: 4000, TXBytes: 5000},
		},
	})
	if first.WGTotalPeers != 4 || first.WGActivePeers != 3 {
		t.Fatalf("first WG peers total=%d active=%d, want 4/3", first.WGTotalPeers, first.WGActivePeers)
	}
	if first.WGRXBps != 0 || first.WGTXBps != 0 {
		t.Fatalf("first WG rates = %v/%v, want 0/0", first.WGRXBps, first.WGTXBps)
	}

	second := store.Ingest(RouterTelemetrySample{
		Timestamp: base.Add(4 * time.Second),
		Router:    "wg",
		Reachable: true,
		WGPeers: []WireGuardPeerCounter{
			{Interface: "wg0", Name: "a", HasHandshake: true, LastHandshake: 10 * time.Second, RXBytes: 51_000, TXBytes: 27_000},
			{Interface: "wg0", Name: "b", HasHandshake: true, LastHandshake: 4 * time.Minute, RXBytes: 100, TXBytes: 2000},
			{Interface: "wg0", Name: "b", HasHandshake: true, LastHandshake: 0, RXBytes: 13_000, TXBytes: 4000},
			{Interface: "wg0", Name: "", HasHandshake: true, LastHandshake: 2*time.Minute + 59*time.Second, RXBytes: 9000, TXBytes: 10_000},
			{Interface: "wg0", Name: "c", HasHandshake: true, LastHandshake: time.Second, RXBytes: 999_999, TXBytes: 999_999},
		},
	})
	if second.WGTotalPeers != 5 || second.WGActivePeers != 4 {
		t.Fatalf("second WG peers total=%d active=%d, want 5/4", second.WGTotalPeers, second.WGActivePeers)
	}
	// Peer a: 50k/25k; first b reset (0/0); second b 10k/0; unnamed 5k/5k; new c ignored.
	mhApprox(t, "WGRXBps", second.WGRXBps, 130_000)
	mhApprox(t, "WGTXBps", second.WGTXBps, 60_000)
}

func TestMetricsStoreFleetAggregation(t *testing.T) {
	store := NewMetricsStore(20)
	base := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	betaRX := []uint64{0, 100, 300, 600, 1000}
	betaTX := []uint64{0, 10, 30, 60, 100}
	for i := 0; i < 5; i++ {
		store.Ingest(RouterTelemetrySample{
			Timestamp:  base.Add(time.Duration(i) * 2 * time.Second),
			Router:     "beta",
			Reachable:  true,
			CPULoadPct: (i + 1) * 10,
			Interfaces: []InterfaceCounter{
				{Name: "ether1", Type: "ether", Running: true, RXBytes: betaRX[i], TXBytes: betaTX[i]},
			},
		})
	}

	// Alpha has 4 samples with an unreachable poll in the middle.
	alphaSamples := []RouterTelemetrySample{
		{
			Timestamp:  base.Add(2 * time.Second),
			Router:     "alpha",
			Reachable:  true,
			CPULoadPct: 10,
			Interfaces: []InterfaceCounter{{Name: "ether1", Type: "ether", Running: true, RXBytes: 0, TXBytes: 0}},
		},
		{
			Timestamp:  base.Add(4 * time.Second),
			Router:     "alpha",
			Reachable:  false,
			CPULoadPct: 0,
			Interfaces: []InterfaceCounter{{Name: "ether1", Type: "ether", Running: true, RXBytes: 0, TXBytes: 0}},
		},
		{
			Timestamp:  base.Add(6 * time.Second),
			Router:     "alpha",
			Reachable:  true,
			CPULoadPct: 20,
			Interfaces: []InterfaceCounter{{Name: "ether1", Type: "ether", Running: true, RXBytes: 2000, TXBytes: 1000}},
		},
		{
			Timestamp:  base.Add(8 * time.Second),
			Router:     "alpha",
			Reachable:  true,
			CPULoadPct: 30,
			Interfaces: []InterfaceCounter{{Name: "ether1", Type: "ether", Running: true, RXBytes: 2500, TXBytes: 1250}},
		},
	}
	alphaOuts := make([]RouterTelemetrySample, len(alphaSamples))
	for i, sample := range alphaSamples {
		alphaOuts[i] = store.Ingest(sample)
	}
	// a0: first sample; a1: unreachable; a2: delta 2000/1000 over 4s; a3: delta 500/250 over 2s.
	mhApprox(t, "alpha a0 RXBps", alphaOuts[0].TotalRXBps, 0)
	mhApprox(t, "alpha a1 RXBps", alphaOuts[1].TotalRXBps, 0)
	mhApprox(t, "alpha a2 RXBps", alphaOuts[2].TotalRXBps, 4000)
	mhApprox(t, "alpha a2 TXBps", alphaOuts[2].TotalTXBps, 2000)
	mhApprox(t, "alpha a3 RXBps", alphaOuts[3].TotalRXBps, 2000)
	mhApprox(t, "alpha a3 TXBps", alphaOuts[3].TotalTXBps, 1000)

	if got := store.Routers(); len(got) != 2 || got[0] != "alpha" || got[1] != "beta" {
		t.Fatalf("Routers = %v, want [alpha beta]", got)
	}
	all := store.LatestAll()
	if len(all) != 2 || all[0].Router != "alpha" || all[1].Router != "beta" {
		t.Fatalf("LatestAll = %+v", all)
	}
	if all[0].CPULoadPct != 30 || all[1].CPULoadPct != 50 {
		t.Fatalf("LatestAll CPUs = %d/%d, want 30/50", all[0].CPULoadPct, all[1].CPULoadPct)
	}

	// Fleet CPU series retains each router's own length.
	fleetCPU := store.FleetCPUSeries(time.Minute)
	if len(fleetCPU) != 2 {
		t.Fatalf("FleetCPUSeries len = %d, want 2", len(fleetCPU))
	}
	wantAlphaCPU := []float64{10, 0, 20, 30}
	wantBetaCPU := []float64{10, 20, 30, 40, 50}
	for i, want := range wantAlphaCPU {
		mhApprox(t, fmt.Sprintf("fleet alpha cpu[%d]", i), fleetCPU["alpha"][i], want)
	}
	for i, want := range wantBetaCPU {
		mhApprox(t, fmt.Sprintf("fleet beta cpu[%d]", i), fleetCPU["beta"][i], want)
	}
	fleetCPU["beta"][0] = 999
	mhApprox(t, "fleet CPU defensive copy", store.CPUSeries("beta", time.Minute)[0], 10)

	// Fleet flow tail-aligns to the shortest history (alpha, len 4).
	fleetRX, fleetTX := store.FleetFlowSeries(time.Minute)
	wantFleetRX := []float64{400, 800, 5200, 3600}
	wantFleetTX := []float64{40, 80, 2120, 1160}
	if len(fleetRX) != len(wantFleetRX) || len(fleetTX) != len(wantFleetTX) {
		t.Fatalf("FleetFlowSeries len = %d/%d, want %d/%d", len(fleetRX), len(fleetTX), len(wantFleetRX), len(wantFleetTX))
	}
	for i := range wantFleetRX {
		mhApprox(t, fmt.Sprintf("fleet rx[%d]", i), fleetRX[i], wantFleetRX[i])
		mhApprox(t, fmt.Sprintf("fleet tx[%d]", i), fleetTX[i], wantFleetTX[i])
	}

	// Windowed fleet flow uses only samples inside each router's trailing window.
	shortRX, shortTX := store.FleetFlowSeries(time.Second)
	if len(shortRX) != 1 || len(shortTX) != 1 {
		t.Fatalf("FleetFlowSeries 1s len = %d/%d, want 1/1", len(shortRX), len(shortTX))
	}
	mhApprox(t, "fleet 1s rx[0]", shortRX[0], 3600)
	mhApprox(t, "fleet 1s tx[0]", shortTX[0], 1160)
	shortCPU := store.FleetCPUSeries(time.Second)
	mhApprox(t, "fleet 1s alpha cpu", shortCPU["alpha"][0], 30)
	mhApprox(t, "fleet 1s beta cpu", shortCPU["beta"][0], 50)

	// Empty store.
	empty := NewMetricsStore(10)
	if got := empty.Routers(); len(got) != 0 {
		t.Fatalf("empty Routers = %v", got)
	}
	if got := empty.LatestAll(); len(got) != 0 {
		t.Fatalf("empty LatestAll = %v", got)
	}
	if rx, tx := empty.FleetFlowSeries(time.Minute); rx != nil || tx != nil {
		t.Fatalf("empty FleetFlowSeries = %v/%v, want nil/nil", rx, tx)
	}
	if got := empty.FleetCPUSeries(time.Minute); len(got) != 0 {
		t.Fatalf("empty FleetCPUSeries = %v, want empty", got)
	}

	// Single router fleet flow.
	single := NewMetricsStore(10)
	single.Ingest(RouterTelemetrySample{
		Timestamp:  base,
		Router:     "solo",
		Reachable:  true,
		Interfaces: []InterfaceCounter{{Name: "ether1", Type: "ether", Running: true}},
	})
	single.Ingest(RouterTelemetrySample{
		Timestamp:  base.Add(2 * time.Second),
		Router:     "solo",
		Reachable:  true,
		Interfaces: []InterfaceCounter{{Name: "ether1", Type: "ether", Running: true, RXBytes: 100, TXBytes: 50}},
	})
	sRX, sTX := single.FleetFlowSeries(time.Minute)
	if len(sRX) != 2 || len(sTX) != 2 {
		t.Fatalf("single FleetFlowSeries len = %d/%d, want 2/2", len(sRX), len(sTX))
	}
	mhApprox(t, "single rx[0]", sRX[0], 0)
	mhApprox(t, "single rx[1]", sRX[1], 400)
	mhApprox(t, "single tx[1]", sTX[1], 200)
}

func TestLogFlowAggregatorDefaultsAndSeries(t *testing.T) {
	def := NewLogFlowAggregator(0, 0)
	if def.bucketSize != 10*time.Second || def.maxBuckets != 90 {
		t.Fatalf("defaults = bucket %v max %d, want 10s/90", def.bucketSize, def.maxBuckets)
	}
	defNeg := NewLogFlowAggregator(-time.Second, -5)
	if defNeg.bucketSize != 10*time.Second || defNeg.maxBuckets != 90 {
		t.Fatalf("negative defaults = bucket %v max %d, want 10s/90", defNeg.bucketSize, defNeg.maxBuckets)
	}

	now := time.Date(2026, 12, 22, 12, 0, 1, 0, time.UTC)
	def.Add(Entry{
		Timestamp:    now.Add(-10 * time.Second),
		Router:       "r1",
		PrimaryTopic: "firewall",
		Level:        LevelWarn,
	})
	defSeries := def.Series("", 0, now)
	if len(defSeries.Total) != 91 {
		t.Fatalf("default Series len = %d, want 91", len(defSeries.Total))
	}
	mhApprox(t, "default series bucket rate", defSeries.Total[89], 6)
	mhApprox(t, "default series warn rate", defSeries.Warn[89], 6)
	mhApprox(t, "default peak", defSeries.PeakPerMin, 6)

	agg := NewLogFlowAggregator(10*time.Second, 12)
	base := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	now = base.Add(time.Minute) // 12:01:00

	entries := []Entry{
		{Timestamp: base.Add(2 * time.Second), Router: "edge-a", PrimaryTopic: "firewall", Level: LevelWarn},
		{Timestamp: base.Add(5 * time.Second), Router: "edge-a", PrimaryTopic: "firewall", Level: LevelError},
		{Timestamp: base.Add(8 * time.Second), Router: "edge-b", PrimaryTopic: "vpn", Level: LevelCritical},
		{Timestamp: base.Add(12 * time.Second), Router: "edge-a", PrimaryTopic: "firewall", Level: LevelFlag},
		{Timestamp: base.Add(15 * time.Second), Router: "edge-b", PrimaryTopic: "vpn", Level: LevelAuth},
		{Timestamp: base.Add(17 * time.Second), InputName: "edge-a", Topics: []string{"interface"}, Level: LevelInfo},
		{Timestamp: base.Add(23 * time.Second), Router: "edge-a", PrimaryTopic: "firewall", Level: LevelWarn},
		{Timestamp: base.Add(31 * time.Second), Router: "edge-b", PrimaryTopic: "system", Level: LevelError},
		{Timestamp: base.Add(42 * time.Second), Router: "edge-b", PrimaryTopic: "vpn", Level: LevelAuth},
		{Timestamp: base.Add(59 * time.Second), Router: "edge-a", PrimaryTopic: "firewall", Level: LevelDebug},
		// Zero timestamp must be skipped.
		{Timestamp: time.Time{}, Router: "edge-a", PrimaryTopic: "firewall", Level: LevelError},
		// Retained in buckets but outside the queried window.
		{Timestamp: base.Add(-5 * time.Second), Router: "edge-a", PrimaryTopic: "firewall", Level: LevelError},
		{Timestamp: base.Add(95 * time.Second), Router: "edge-b", PrimaryTopic: "vpn", Level: LevelError},
	}
	for _, e := range entries {
		agg.Add(e)
	}

	series := agg.Series("", time.Minute, now)
	if len(series.Total) != 7 || len(series.Warn) != 7 || len(series.Error) != 7 || len(series.Auth) != 7 {
		t.Fatalf("Series slice lens = %d/%d/%d/%d, want 7", len(series.Total), len(series.Warn), len(series.Error), len(series.Auth))
	}
	wantTotal := []float64{18, 18, 6, 6, 6, 6, 0}
	wantWarn := []float64{6, 0, 6, 0, 0, 0, 0}
	wantError := []float64{12, 6, 0, 6, 0, 0, 0}
	wantAuth := []float64{0, 6, 0, 0, 6, 0, 0}
	for i := 0; i < 7; i++ {
		mhApprox(t, fmt.Sprintf("total[%d]", i), series.Total[i], wantTotal[i])
		mhApprox(t, fmt.Sprintf("warn[%d]", i), series.Warn[i], wantWarn[i])
		mhApprox(t, fmt.Sprintf("error[%d]", i), series.Error[i], wantError[i])
		mhApprox(t, fmt.Sprintf("auth[%d]", i), series.Auth[i], wantAuth[i])
	}
	mhApprox(t, "peak per min", series.PeakPerMin, 18)
	if series.RouterTotal["edge-a"] != 6 || series.RouterTotal["edge-b"] != 4 || len(series.RouterTotal) != 2 {
		t.Fatalf("RouterTotal = %v, want edge-a:6 edge-b:4", series.RouterTotal)
	}
	wantTopics := map[string]int{"firewall": 5, "vpn": 3, "interface": 1, "system": 1}
	if len(series.TopicTotal) != len(wantTopics) {
		t.Fatalf("TopicTotal = %v, want %v", series.TopicTotal, wantTopics)
	}
	for topic, want := range wantTopics {
		if series.TopicTotal[topic] != want {
			t.Fatalf("TopicTotal[%q] = %d, want %d", topic, series.TopicTotal[topic], want)
		}
	}

	// Filtered to edge-a.
	filtered := agg.Series("edge-a", time.Minute, now)
	wantFTotal := []float64{12, 12, 6, 0, 0, 6, 0}
	wantFWarn := []float64{6, 0, 6, 0, 0, 0, 0}
	wantFError := []float64{6, 6, 0, 0, 0, 0, 0}
	for i := 0; i < 7; i++ {
		mhApprox(t, fmt.Sprintf("edge-a total[%d]", i), filtered.Total[i], wantFTotal[i])
		mhApprox(t, fmt.Sprintf("edge-a warn[%d]", i), filtered.Warn[i], wantFWarn[i])
		mhApprox(t, fmt.Sprintf("edge-a error[%d]", i), filtered.Error[i], wantFError[i])
		if filtered.Auth[i] != 0 {
			t.Fatalf("edge-a auth[%d] = %v, want 0", i, filtered.Auth[i])
		}
	}
	mhApprox(t, "edge-a peak", filtered.PeakPerMin, 12)
	if len(filtered.RouterTotal) != 1 || filtered.RouterTotal["edge-a"] != 6 {
		t.Fatalf("edge-a RouterTotal = %v, want {edge-a:6}", filtered.RouterTotal)
	}
	wantFTopics := map[string]int{"firewall": 5, "interface": 1}
	if len(filtered.TopicTotal) != len(wantFTopics) {
		t.Fatalf("edge-a TopicTotal = %v, want %v", filtered.TopicTotal, wantFTopics)
	}
	for topic, want := range wantFTopics {
		if filtered.TopicTotal[topic] != want {
			t.Fatalf("edge-a TopicTotal[%q] = %d, want %d", topic, filtered.TopicTotal[topic], want)
		}
	}

	// Unknown router yields all zeros and empty totals.
	none := agg.Series("hap9", time.Minute, now)
	if len(none.Total) != 7 || none.PeakPerMin != 0 || len(none.RouterTotal) != 0 || len(none.TopicTotal) != 0 {
		t.Fatalf("unknown router series = %+v", none)
	}
	for i := range none.Total {
		if none.Total[i] != 0 || none.Warn[i] != 0 || none.Error[i] != 0 || none.Auth[i] != 0 {
			t.Fatalf("unknown router bucket %d nonzero: %+v", i, none)
		}
	}

	// Custom bucket size rate scaling (30s buckets: count * 60 / 30 = count * 2).
	agg30 := NewLogFlowAggregator(30*time.Second, 10)
	agg30.Add(Entry{Timestamp: base.Add(45 * time.Second), Router: "r1", PrimaryTopic: "a", Level: LevelInfo})
	agg30.Add(Entry{Timestamp: base.Add(55 * time.Second), Router: "r1", PrimaryTopic: "a", Level: LevelWarn})
	series30 := agg30.Series("", time.Minute, now)
	if len(series30.Total) != 3 {
		t.Fatalf("30s Series len = %d, want 3", len(series30.Total))
	}
	mhApprox(t, "30s bucket total", series30.Total[1], 4)
	mhApprox(t, "30s bucket warn", series30.Warn[1], 2)
	mhApprox(t, "30s peak", series30.PeakPerMin, 4)
}

func TestLogFlowAggregatorSeedAndEviction(t *testing.T) {
	agg := NewLogFlowAggregator(10*time.Second, 4)
	base := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	agg.Add(Entry{Timestamp: base, Router: "edge-a", PrimaryTopic: "a", Level: LevelInfo})
	agg.Add(Entry{Timestamp: base.Add(10 * time.Second), Router: "edge-a", PrimaryTopic: "a", Level: LevelWarn})
	agg.Add(Entry{Timestamp: base.Add(20 * time.Second), Router: "edge-a", PrimaryTopic: "a", Level: LevelError})

	before := agg.Series("", time.Minute, base.Add(25*time.Second))
	if len(before.Total) != 7 {
		t.Fatalf("pre-seed Series len = %d, want 7", len(before.Total))
	}
	mhApprox(t, "pre-seed total[4]", before.Total[4], 6)
	mhApprox(t, "pre-seed total[5]", before.Total[5], 6)
	mhApprox(t, "pre-seed total[6]", before.Total[6], 6)
	if before.RouterTotal["edge-a"] != 3 || before.TopicTotal["a"] != 3 {
		t.Fatalf("pre-seed totals router=%v topic=%v", before.RouterTotal, before.TopicTotal)
	}

	// Seed with 6 buckets in unsorted order plus a zero timestamp entry; only
	// the newest 4 buckets (12:01:00..12:01:30) survive eviction.
	agg.Seed([]Entry{
		{Timestamp: base.Add(80 * time.Second), Router: "r3", PrimaryTopic: "c", Level: LevelCritical},
		{Timestamp: base.Add(40 * time.Second), Router: "r1", PrimaryTopic: "a", Level: LevelInfo},
		{Timestamp: base.Add(60 * time.Second), Router: "r2", PrimaryTopic: "b", Level: LevelAuth},
		{Timestamp: base.Add(90 * time.Second), Router: "r1", PrimaryTopic: "a", Level: LevelError},
		{Timestamp: base.Add(50 * time.Second), Router: "r2", PrimaryTopic: "b", Level: LevelWarn},
		{Timestamp: base.Add(70 * time.Second), Router: "r3", PrimaryTopic: "c", Level: LevelFlag},
		{Timestamp: time.Time{}, Router: "r9", PrimaryTopic: "z", Level: LevelError},
	})
	now := base.Add(90 * time.Second) // 12:01:30
	series := agg.Series("", 40*time.Second, now)
	if len(series.Total) != 5 {
		t.Fatalf("post-seed Series len = %d, want 5", len(series.Total))
	}
	wantTotal := []float64{0, 6, 6, 6, 6}
	wantWarn := []float64{0, 0, 0, 0, 0}
	wantAuth := []float64{0, 6, 0, 0, 0}
	wantError := []float64{0, 0, 6, 6, 6}
	for i := 0; i < 5; i++ {
		mhApprox(t, fmt.Sprintf("seeded total[%d]", i), series.Total[i], wantTotal[i])
		mhApprox(t, fmt.Sprintf("seeded warn[%d]", i), series.Warn[i], wantWarn[i])
		mhApprox(t, fmt.Sprintf("seeded auth[%d]", i), series.Auth[i], wantAuth[i])
		mhApprox(t, fmt.Sprintf("seeded error[%d]", i), series.Error[i], wantError[i])
	}
	mhApprox(t, "seeded peak", series.PeakPerMin, 6)
	wantRouters := map[string]int{"r1": 1, "r2": 1, "r3": 2}
	if len(series.RouterTotal) != len(wantRouters) {
		t.Fatalf("seeded RouterTotal = %v, want %v", series.RouterTotal, wantRouters)
	}
	for r, want := range wantRouters {
		if series.RouterTotal[r] != want {
			t.Fatalf("seeded RouterTotal[%q] = %d, want %d", r, series.RouterTotal[r], want)
		}
	}
	wantTopics := map[string]int{"a": 1, "b": 1, "c": 2}
	if len(series.TopicTotal) != len(wantTopics) {
		t.Fatalf("seeded TopicTotal = %v, want %v", series.TopicTotal, wantTopics)
	}
	for topic, want := range wantTopics {
		if series.TopicTotal[topic] != want {
			t.Fatalf("seeded TopicTotal[%q] = %d, want %d", topic, series.TopicTotal[topic], want)
		}
	}

	// Adding to an existing retained bucket updates its counts.
	agg.Add(Entry{Timestamp: base.Add(70 * time.Second), Router: "r3", PrimaryTopic: "c", Level: LevelWarn})
	series = agg.Series("", 40*time.Second, now)
	mhApprox(t, "updated bucket total", series.Total[2], 12)
	mhApprox(t, "updated bucket warn", series.Warn[2], 6)
	mhApprox(t, "updated bucket error", series.Error[2], 6)
	if series.RouterTotal["r3"] != 3 {
		t.Fatalf("updated RouterTotal[r3] = %d, want 3", series.RouterTotal["r3"])
	}

	// An out-of-order Add creating an older bucket is evicted immediately.
	agg.Add(Entry{Timestamp: base, Router: "ancient", PrimaryTopic: "old", Level: LevelInfo})
	if len(agg.buckets) != 4 {
		t.Fatalf("bucket count after old add = %d, want 4", len(agg.buckets))
	}
	series = agg.Series("", 40*time.Second, now)
	if _, ok := series.RouterTotal["ancient"]; ok {
		t.Fatalf("evicted old entry still present: %v", series.RouterTotal)
	}

	// Seed clears existing aggregation cleanly.
	agg.Seed(nil)
	cleared := agg.Series("", 40*time.Second, now)
	if len(cleared.Total) != 5 || cleared.PeakPerMin != 0 || len(cleared.RouterTotal) != 0 || len(cleared.TopicTotal) != 0 {
		t.Fatalf("cleared series = %+v", cleared)
	}
	for i := range cleared.Total {
		if cleared.Total[i] != 0 || cleared.Warn[i] != 0 || cleared.Error[i] != 0 || cleared.Auth[i] != 0 {
			t.Fatalf("cleared series bucket %d nonzero: %+v", i, cleared)
		}
	}
	agg.Seed([]Entry{{Timestamp: base.Add(85 * time.Second), Router: "r1", PrimaryTopic: "a", Level: LevelWarn}})
	afterReplay := agg.Series("", 40*time.Second, now)
	if afterReplay.RouterTotal["r1"] != 1 {
		t.Fatalf("replayed RouterTotal = %v, want r1:1", afterReplay.RouterTotal)
	}
}

func TestMetricsStoreConcurrentAccess(t *testing.T) {
	store := NewMetricsStore(100)
	base := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	routers := []string{"r1", "r2", "r3"}

	var wg sync.WaitGroup
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			var rx uint64
			for i := 0; i < 150; i++ {
				router := routers[(worker+i)%len(routers)]
				rx += uint64(1000 + i)
				store.Ingest(RouterTelemetrySample{
					Timestamp:  base.Add(time.Duration(i) * 2 * time.Second),
					Router:     router,
					Reachable:  i%17 != 0,
					CPULoadPct: i % 100,
					Interfaces: []InterfaceCounter{
						{Name: "ether1", Type: "ether", Running: true, RXBytes: rx, TXBytes: rx / 2, RXPackets: uint64(i), TXPackets: uint64(i) / 2},
					},
					WGPeers: []WireGuardPeerCounter{
						{Interface: "wg0", Name: "peer", HasHandshake: true, LastHandshake: time.Duration(i) * time.Second, RXBytes: rx, TXBytes: rx / 2},
					},
				})
			}
		}(worker)
	}
	for reader := 0; reader < 4; reader++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 150; i++ {
				_ = store.Routers()
				_ = store.LatestAll()
				for _, router := range routers {
					_, _ = store.Latest(router)
					if hist := store.History(router, time.Minute); len(hist) > 100 {
						t.Errorf("History len = %d, exceeds maxSamples 100", len(hist))
					}
					rx, tx := store.InterfaceSeries(router, "", time.Minute)
					if len(rx) != len(tx) {
						t.Errorf("InterfaceSeries len mismatch %d/%d", len(rx), len(tx))
					}
					_, _ = store.InterfaceSeries(router, "ether1", 5*time.Minute)
					if cpu := store.CPUSeries(router, time.Minute); len(cpu) > 100 {
						t.Errorf("CPUSeries len = %d, exceeds maxSamples 100", len(cpu))
					}
					_ = store.MemSeries(router, time.Minute)
					_ = store.ConntrackSeries(router, time.Minute)
					_ = store.WiFiSeries(router, time.Minute)
					wgRX, wgTX := store.WGFlowSeries(router, time.Minute)
					if len(wgRX) != len(wgTX) {
						t.Errorf("WGFlowSeries len mismatch %d/%d", len(wgRX), len(wgTX))
					}
				}
				for router, cpu := range store.FleetCPUSeries(time.Minute) {
					if len(cpu) == 0 {
						t.Errorf("FleetCPUSeries[%s] empty", router)
					}
				}
				fRX, fTX := store.FleetFlowSeries(time.Minute)
				if len(fRX) != len(fTX) {
					t.Errorf("FleetFlowSeries len mismatch %d/%d", len(fRX), len(fTX))
				}
			}
		}()
	}
	wg.Wait()
}

func TestLogFlowAggregatorConcurrentAccess(t *testing.T) {
	agg := NewLogFlowAggregator(10*time.Second, 20)
	base := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	levels := []Level{LevelInfo, LevelWarn, LevelError, LevelCritical, LevelAuth, LevelFlag}

	var wg sync.WaitGroup
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				agg.Add(Entry{
					Timestamp:    base.Add(time.Duration(i%120) * time.Second),
					Router:       fmt.Sprintf("r%d", (worker+i)%3),
					PrimaryTopic: fmt.Sprintf("t%d", i%4),
					Level:        levels[i%len(levels)],
				})
			}
		}(worker)
	}
	for reader := 0; reader < 3; reader++ {
		wg.Add(1)
		go func(reader int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				s := agg.Series("", time.Minute, base.Add(2*time.Minute))
				if len(s.Total) == 0 || len(s.Warn) != len(s.Total) || len(s.Error) != len(s.Total) || len(s.Auth) != len(s.Total) {
					t.Errorf("inconsistent series lengths: %d/%d/%d/%d", len(s.Total), len(s.Warn), len(s.Error), len(s.Auth))
				}
				_ = agg.Series("r1", 30*time.Second, base.Add(2*time.Minute))
				if reader == 0 && i%50 == 0 {
					agg.Seed([]Entry{{Timestamp: base, Router: "seeded", PrimaryTopic: "boot", Level: LevelWarn}})
				}
			}
		}(reader)
	}
	wg.Wait()
}
