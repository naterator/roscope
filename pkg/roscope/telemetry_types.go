package roscope

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// DefaultMetricsInterval is the default polling cadence for live RouterOS telemetry graphs.
const DefaultMetricsInterval = 2 * time.Second

// InterfaceCounter captures cumulative RouterOS interface counters from one poll.
type InterfaceCounter struct {
	Name      string `json:"name"`
	Type      string `json:"type,omitempty"`
	Comment   string `json:"comment,omitempty"`
	Running   bool   `json:"running"`
	Disabled  bool   `json:"disabled,omitempty"`
	RXBytes   uint64 `json:"rx_bytes"`
	TXBytes   uint64 `json:"tx_bytes"`
	RXPackets uint64 `json:"rx_packets"`
	TXPackets uint64 `json:"tx_packets"`
	RXErrors  uint64 `json:"rx_errors,omitempty"`
	TXErrors  uint64 `json:"tx_errors,omitempty"`
	RXDrops   uint64 `json:"rx_drops,omitempty"`
	TXDrops   uint64 `json:"tx_drops,omitempty"`
}

// InterfaceRate holds derived per-second traffic flow rates computed between two samples.
type InterfaceRate struct {
	Name       string  `json:"name"`
	Type       string  `json:"type,omitempty"`
	Comment    string  `json:"comment,omitempty"`
	Running    bool    `json:"running"`
	RXBps      float64 `json:"rx_bps"`
	TXBps      float64 `json:"tx_bps"`
	RXPps      float64 `json:"rx_pps"`
	TXPps      float64 `json:"tx_pps"`
	RXErrDelta uint64  `json:"rx_err_delta,omitempty"`
	TXErrDelta uint64  `json:"tx_err_delta,omitempty"`
	RXDrpDelta uint64  `json:"rx_drop_delta,omitempty"`
	TXDrpDelta uint64  `json:"tx_drop_delta,omitempty"`
}

// WireGuardPeerCounter captures non-sensitive WireGuard peer telemetry (never public keys).
type WireGuardPeerCounter struct {
	Interface     string        `json:"interface"`
	Name          string        `json:"name,omitempty"`
	Disabled      bool          `json:"disabled,omitempty"`
	LastHandshake time.Duration `json:"last_handshake_ns,omitempty"`
	HasHandshake  bool          `json:"has_handshake,omitempty"`
	RXBytes       uint64        `json:"rx_bytes"`
	TXBytes       uint64        `json:"tx_bytes"`
}

// RouterTelemetrySample is one point-in-time read-only telemetry poll for a single router.
type RouterTelemetrySample struct {
	Timestamp time.Time     `json:"timestamp"`
	InputName string        `json:"input_name"`
	Router    string        `json:"router"`
	Site      Site          `json:"site,omitempty"`
	Reachable bool          `json:"reachable"`
	Latency   time.Duration `json:"latency_ns,omitempty"`
	LastError string        `json:"last_error,omitempty"`

	// System resource
	BoardName   string  `json:"board_name,omitempty"`
	Version     string  `json:"version,omitempty"`
	Uptime      string  `json:"uptime,omitempty"`
	CPUCount    int     `json:"cpu_count,omitempty"`
	CPUFreqMHz  int     `json:"cpu_freq_mhz,omitempty"`
	CPULoadPct  int     `json:"cpu_load_pct"`
	PerCoreCPU  []int   `json:"per_core_cpu,omitempty"`
	MemTotal    uint64  `json:"mem_total_bytes,omitempty"`
	MemFree     uint64  `json:"mem_free_bytes,omitempty"`
	MemUsedPct  float64 `json:"mem_used_pct,omitempty"`
	DiskTotal   uint64  `json:"disk_total_bytes,omitempty"`
	DiskFree    uint64  `json:"disk_free_bytes,omitempty"`
	DiskUsedPct float64 `json:"disk_used_pct,omitempty"`

	// System health (nil when hardware sensors unavailable)
	TempC    *float64 `json:"temp_c,omitempty"`
	VoltageV *float64 `json:"voltage_v,omitempty"`
	FanRPM   *int     `json:"fan_rpm,omitempty"`

	// Raw interface counters (input to MetricsStore rate derivation)
	Interfaces []InterfaceCounter `json:"interfaces,omitempty"`

	// Derived aggregate & per-interface flow rates (populated by MetricsStore)
	TotalRXBps     float64         `json:"total_rx_bps,omitempty"`
	TotalTXBps     float64         `json:"total_tx_bps,omitempty"`
	TotalRXPps     float64         `json:"total_rx_pps,omitempty"`
	TotalTXPps     float64         `json:"total_tx_pps,omitempty"`
	InterfaceRates []InterfaceRate `json:"interface_rates,omitempty"`

	// Firewall connection tracking
	ConntrackAvailable bool `json:"conntrack_available,omitempty"`
	ConntrackActive    int  `json:"conntrack_active,omitempty"`
	ConntrackMax       int  `json:"conntrack_max,omitempty"`

	// Wireless / CAPsMAN
	WiFiAvailable    bool           `json:"wifi_available,omitempty"`
	WiFiClients      int            `json:"wifi_clients,omitempty"`
	WiFiAvgSignalDBm *int           `json:"wifi_avg_signal_dbm,omitempty"`
	WiFiMinSignalDBm *int           `json:"wifi_min_signal_dbm,omitempty"`
	WiFiByInterface  map[string]int `json:"wifi_by_interface,omitempty"`

	// WireGuard (public/preshared keys strictly excluded)
	WGAvailable   bool                   `json:"wg_available,omitempty"`
	WGPeers       []WireGuardPeerCounter `json:"wg_peers,omitempty"`
	WGActivePeers int                    `json:"wg_active_peers,omitempty"`
	WGTotalPeers  int                    `json:"wg_total_peers,omitempty"`
	WGRXBps       float64                `json:"wg_rx_bps,omitempty"`
	WGTXBps       float64                `json:"wg_tx_bps,omitempty"`
}

// TelemetryEvent carries one fresh router telemetry sample on WatchTelemetry channels.
type TelemetryEvent struct {
	Sample RouterTelemetrySample
}

// RouterTelemetrySource polls a single configured RouterOS input for telemetry.
type RouterTelemetrySource interface {
	Spec() InputSpec
	Poll(ctx context.Context) RouterTelemetrySample
	Close() error
}

// LogFlowSeries holds time-bucketed log activity rates (events/min) for graphs.
type LogFlowSeries struct {
	Total       []float64      `json:"total"`
	Warn        []float64      `json:"warn"`
	Error       []float64      `json:"error"`
	Auth        []float64      `json:"auth"`
	PeakPerMin  float64        `json:"peak_per_min"`
	RouterTotal map[string]int `json:"router_total,omitempty"`
	TopicTotal  map[string]int `json:"topic_total,omitempty"`
}

// ParseRouterOSDuration parses RouterOS duration strings like "42s", "1m20s", "2h5m3s", or "1w2d3h4m5s".
func ParseRouterOSDuration(raw string) (time.Duration, bool) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" || s == "never" || s == "none" {
		return 0, false
	}
	var total time.Duration
	var num int64
	hasDigit := false
	parsedAny := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch >= '0' && ch <= '9' {
			num = num*10 + int64(ch-'0')
			hasDigit = true
			continue
		}
		if !hasDigit {
			return 0, false
		}
		switch ch {
		case 'w':
			total += time.Duration(num) * 7 * 24 * time.Hour
		case 'd':
			total += time.Duration(num) * 24 * time.Hour
		case 'h':
			total += time.Duration(num) * time.Hour
		case 'm':
			if i+1 < len(s) && s[i+1] == 's' {
				total += time.Duration(num) * time.Millisecond
				i++
			} else {
				total += time.Duration(num) * time.Minute
			}
		case 's':
			total += time.Duration(num) * time.Second
		default:
			return 0, false
		}
		num = 0
		hasDigit = false
		parsedAny = true
	}
	if hasDigit || !parsedAny {
		return 0, false
	}
	return total, true
}

// ParseRouterOSSignalDBm extracts an integer dBm signal strength from strings like "-58" or "-62@6Mbps".
func ParseRouterOSSignalDBm(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	if idx := strings.IndexAny(s, "@ "); idx > 0 {
		s = s[:idx]
	}
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, false
	}
	return v, true
}

func parseTelemetryUint64(raw string) uint64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func parseTelemetryInt(raw string) int {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	if idx := strings.IndexAny(s, " %"); idx > 0 {
		s = s[:idx]
	}
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0
	}
	return v
}

func parseTelemetryFloat64(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	if idx := strings.IndexAny(s, " %CV"); idx > 0 {
		s = s[:idx]
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func parseTelemetryBool(raw string) bool {
	s := strings.TrimSpace(strings.ToLower(raw))
	return s == "true" || s == "yes"
}
