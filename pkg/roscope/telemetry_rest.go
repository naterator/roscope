package roscope

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	restTelemetryRequestTimeout   = 5 * time.Second
	restTelemetryMaxResponseBytes = 4 << 20
	restTelemetryDrainLimit       = 64 << 10

	restTelemetryPathResource   = "/rest/system/resource"
	restTelemetryPathCPU        = "/rest/system/resource/cpu"
	restTelemetryPathHealth     = "/rest/system/health"
	restTelemetryPathInterfaces = "/rest/interface"
	restTelemetryPathConntrack  = "/rest/ip/firewall/connection/tracking"
	restTelemetryPathWiFi       = "/rest/interface/wifi/registration-table"
	restTelemetryPathWireless   = "/rest/interface/wireless/registration-table"
	restTelemetryPathWGPeers    = "/rest/interface/wireguard/peers"
)

const (
	restTelemetryWiFiModeUnknown = iota
	restTelemetryWiFiModePrimary
	restTelemetryWiFiModeLegacy
	restTelemetryWiFiModeUnavailable
)

type routerOSRESTTelemetry struct {
	spec    InputSpec
	resolve CredentialResolver
	now     func() time.Time
	baseURL string

	client         *http.Client
	ownedTransport *http.Transport
	initErr        error

	authBlocked atomic.Bool

	wifiMu   sync.Mutex
	wifiMode int
}

type restTelemetryHTTPError struct {
	Path       string
	StatusCode int
	Status     string
}

func (e *restTelemetryHTTPError) Error() string {
	if e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusForbidden {
		return ErrAuthFailed.Error() + ": HTTP " + e.Status
	}
	return fmt.Sprintf("routeros REST %s: HTTP %s", e.Path, e.Status)
}

func (e *restTelemetryHTTPError) Unwrap() error {
	if e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusForbidden {
		return ErrAuthFailed
	}
	return nil
}

func newRouterOSRESTTelemetry(spec InputSpec, opts SessionInputOptions) *routerOSRESTTelemetry {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	resolve := opts.ResolveCredential
	if resolve == nil {
		resolve = DefaultResolveCredential
	}
	t := &routerOSRESTTelemetry{
		spec:    spec,
		resolve: resolve,
		now:     nowFn,
		baseURL: restTelemetryNormalizeBaseURL(spec.Address),
		client:  opts.HTTPClient,
	}
	if t.client == nil {
		tlsCfg, err := BuildTLSConfig(spec.Address, spec.ServerName, spec.TLSCertB64, nowFn)
		if err != nil {
			t.initErr = err
			return t
		}
		tr := &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			TLSClientConfig:       tlsCfg,
			MaxIdleConns:          16,
			MaxIdleConnsPerHost:   8,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   restTelemetryRequestTimeout,
			ResponseHeaderTimeout: restTelemetryRequestTimeout,
			ExpectContinueTimeout: time.Second,
		}
		t.ownedTransport = tr
		t.client = &http.Client{Transport: tr, Timeout: restTelemetryRequestTimeout}
	}
	return t
}

func (t *routerOSRESTTelemetry) Spec() InputSpec { return t.spec }

func (t *routerOSRESTTelemetry) Close() error {
	if t.ownedTransport != nil {
		t.ownedTransport.CloseIdleConnections()
	}
	return nil
}

func (t *routerOSRESTTelemetry) Poll(ctx context.Context) RouterTelemetrySample {
	sample := RouterTelemetrySample{
		Timestamp: t.now(),
		InputName: t.spec.Name,
		Router:    t.spec.Router,
		Site:      t.spec.Site,
	}
	if t.authBlocked.Load() {
		sample.LastError = ErrAuthFailed.Error() + ": retries suppressed"
		return sample
	}
	if t.initErr != nil {
		sample.LastError = t.initErr.Error()
		return sample
	}
	cred, err := t.resolve(ctx, t.spec.CredentialsRef)
	if err != nil {
		sample.LastError = fmt.Errorf("%w: %v", ErrAuthFailed, err).Error()
		return sample
	}

	start := time.Now()
	coreRows, err := t.fetch(ctx, restTelemetryPathResource, cred)
	sample.Latency = time.Since(start)
	if err != nil {
		sample.LastError = err.Error()
		return sample
	}
	sample.Reachable = true
	if len(coreRows) > 0 {
		restTelemetryApplyResource(&sample, coreRows[0])
	}

	if rows, err := t.fetch(ctx, restTelemetryPathCPU, cred); err == nil {
		sample.PerCoreCPU = restTelemetryParsePerCoreCPU(rows)
	} else if restTelemetryOptionalAbort(ctx, &sample, err) {
		return sample
	}

	if rows, err := t.fetch(ctx, restTelemetryPathHealth, cred); err == nil {
		restTelemetryApplyHealth(&sample, rows)
	} else if restTelemetryOptionalAbort(ctx, &sample, err) {
		return sample
	}

	if rows, err := t.fetch(ctx, restTelemetryPathInterfaces, cred); err == nil {
		sample.Interfaces = restTelemetryParseInterfaces(rows)
	} else if restTelemetryOptionalAbort(ctx, &sample, err) {
		return sample
	}

	if rows, err := t.fetch(ctx, restTelemetryPathConntrack, cred); err == nil {
		sample.ConntrackAvailable = true
		if len(rows) > 0 {
			sample.ConntrackActive = parseTelemetryInt(restTelemetryFirst(rows[0], "active-connections", "active"))
			sample.ConntrackMax = parseTelemetryInt(restTelemetryFirst(rows[0], "max-connections", "max"))
		}
	} else if restTelemetryOptionalAbort(ctx, &sample, err) {
		return sample
	}

	if rows, ok, err := t.fetchWiFiRows(ctx, cred); err != nil {
		if restTelemetryOptionalAbort(ctx, &sample, err) {
			return sample
		}
	} else if ok {
		sample.WiFiAvailable = true
		sample.WiFiClients, sample.WiFiByInterface, sample.WiFiAvgSignalDBm, sample.WiFiMinSignalDBm = restTelemetryParseWiFi(rows)
	}

	// WireGuard peers: only non-sensitive counters are extracted.
	if rows, err := t.fetch(ctx, restTelemetryPathWGPeers, cred); err == nil {
		sample.WGAvailable = true
		sample.WGPeers = restTelemetryParseWireGuardPeers(rows)
	} else if restTelemetryOptionalAbort(ctx, &sample, err) {
		return sample
	}

	return sample
}

func (t *routerOSRESTTelemetry) fetch(ctx context.Context, path string, cred Credential) ([]map[string]string, error) {
	if t.client == nil {
		if t.initErr != nil {
			return nil, t.initErr
		}
		return nil, errors.New("routeros REST client is not initialized")
	}
	reqCtx, cancel := context.WithTimeout(ctx, restTelemetryRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, t.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(cred.Username, cred.Password)
	req.Header.Set("Accept", "application/json")

	resp, err := t.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		t.authBlocked.Store(true)
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, restTelemetryDrainLimit))
		return nil, &restTelemetryHTTPError{Path: path, StatusCode: resp.StatusCode, Status: resp.Status}
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, restTelemetryDrainLimit))
		return nil, &restTelemetryHTTPError{Path: path, StatusCode: resp.StatusCode, Status: resp.Status}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, restTelemetryMaxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > restTelemetryMaxResponseBytes {
		return nil, fmt.Errorf("routeros REST %s response exceeded %d bytes", path, restTelemetryMaxResponseBytes)
	}
	rows, err := restTelemetryDecodeRows(body)
	if err != nil {
		return nil, fmt.Errorf("decode routeros REST %s JSON: %w", path, err)
	}
	return rows, nil
}

func (t *routerOSRESTTelemetry) fetchWiFiRows(ctx context.Context, cred Credential) ([]map[string]string, bool, error) {
	mode := t.getWiFiMode()
	if mode == restTelemetryWiFiModeUnavailable {
		return nil, false, nil
	}
	if mode == restTelemetryWiFiModeLegacy {
		rows, err := t.fetch(ctx, restTelemetryPathWireless, cred)
		if err == nil {
			return rows, true, nil
		}
		if errors.Is(err, ErrAuthFailed) || ctx.Err() != nil {
			return nil, false, err
		}
		if restTelemetryIsUnsupportedStatus(err) {
			t.setWiFiMode(restTelemetryWiFiModeUnavailable)
		}
		return nil, false, nil
	}

	rows, err := t.fetch(ctx, restTelemetryPathWiFi, cred)
	if err == nil {
		t.setWiFiMode(restTelemetryWiFiModePrimary)
		return rows, true, nil
	}
	if errors.Is(err, ErrAuthFailed) || ctx.Err() != nil {
		return nil, false, err
	}
	if restTelemetryIsFallbackStatus(err) {
		legacyRows, legacyErr := t.fetch(ctx, restTelemetryPathWireless, cred)
		if legacyErr == nil {
			t.setWiFiMode(restTelemetryWiFiModeLegacy)
			return legacyRows, true, nil
		}
		if errors.Is(legacyErr, ErrAuthFailed) || ctx.Err() != nil {
			return nil, false, legacyErr
		}
		if restTelemetryIsUnsupportedStatus(legacyErr) {
			t.setWiFiMode(restTelemetryWiFiModeUnavailable)
		}
		return nil, false, nil
	}
	if restTelemetryIsUnsupportedStatus(err) {
		t.setWiFiMode(restTelemetryWiFiModeUnavailable)
	}
	return nil, false, nil
}

func (t *routerOSRESTTelemetry) getWiFiMode() int {
	t.wifiMu.Lock()
	defer t.wifiMu.Unlock()
	return t.wifiMode
}

func (t *routerOSRESTTelemetry) setWiFiMode(mode int) {
	t.wifiMu.Lock()
	t.wifiMode = mode
	t.wifiMu.Unlock()
}

func restTelemetryNormalizeBaseURL(address string) string {
	base := strings.TrimSpace(address)
	if base == "" {
		return ""
	}
	if !strings.HasPrefix(base, "https://") && !strings.HasPrefix(base, "http://") {
		base = "https://" + base
	}
	return strings.TrimRight(base, "/")
}

func restTelemetryOptionalAbort(ctx context.Context, sample *RouterTelemetrySample, err error) bool {
	if errors.Is(err, ErrAuthFailed) {
		sample.Reachable = false
		sample.LastError = err.Error()
		return true
	}
	return ctx.Err() != nil
}

func restTelemetryErrorStatus(err error) (int, bool) {
	var httpErr *restTelemetryHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.StatusCode, true
	}
	return 0, false
}

func restTelemetryIsFallbackStatus(err error) bool {
	code, ok := restTelemetryErrorStatus(err)
	return ok && (code == http.StatusBadRequest || code == http.StatusNotFound)
}

func restTelemetryIsUnsupportedStatus(err error) bool {
	code, ok := restTelemetryErrorStatus(err)
	if !ok {
		return false
	}
	return code == http.StatusBadRequest || code == http.StatusNotFound || code == http.StatusNotImplemented
}

func restTelemetryDecodeRows(body []byte) ([]map[string]string, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	switch trimmed[0] {
	case '{':
		var row map[string]any
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&row); err != nil {
			return nil, err
		}
		if row == nil {
			return nil, nil
		}
		return []map[string]string{restTelemetryStringifyRow(row)}, nil
	case '[':
		var rows []map[string]any
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&rows); err != nil {
			return nil, err
		}
		out := make([]map[string]string, 0, len(rows))
		for _, row := range rows {
			if row == nil {
				continue
			}
			out = append(out, restTelemetryStringifyRow(row))
		}
		return out, nil
	default:
		return nil, errors.New("expected JSON object or array")
	}
}

func restTelemetryStringifyRow(row map[string]any) map[string]string {
	out := make(map[string]string, len(row))
	for k, v := range row {
		out[k] = restTelemetryStringifyValue(v)
	}
	return out
}

func restTelemetryStringifyValue(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

func restTelemetryFirst(row map[string]string, keys ...string) string {
	for _, k := range keys {
		if v, ok := row[k]; ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func restTelemetryApplyResource(sample *RouterTelemetrySample, row map[string]string) {
	sample.BoardName = strings.TrimSpace(restTelemetryFirst(row, "board-name", "board"))
	sample.Version = strings.TrimSpace(restTelemetryFirst(row, "version"))
	sample.Uptime = strings.TrimSpace(restTelemetryFirst(row, "uptime"))
	sample.CPUCount = parseTelemetryInt(restTelemetryFirst(row, "cpu-count"))
	sample.CPUFreqMHz = parseTelemetryInt(restTelemetryFirst(row, "cpu-frequency"))
	sample.CPULoadPct = parseTelemetryInt(restTelemetryFirst(row, "cpu-load"))

	sample.MemTotal = parseTelemetryUint64(restTelemetryFirst(row, "total-memory"))
	sample.MemFree = parseTelemetryUint64(restTelemetryFirst(row, "free-memory"))
	if sample.MemTotal > 0 {
		if sample.MemFree >= sample.MemTotal {
			sample.MemUsedPct = 0
		} else {
			sample.MemUsedPct = float64(sample.MemTotal-sample.MemFree) / float64(sample.MemTotal) * 100
		}
	}

	sample.DiskTotal = parseTelemetryUint64(restTelemetryFirst(row, "total-hdd-space", "total-disk-space"))
	sample.DiskFree = parseTelemetryUint64(restTelemetryFirst(row, "free-hdd-space", "free-disk-space"))
	if sample.DiskTotal > 0 {
		if sample.DiskFree >= sample.DiskTotal {
			sample.DiskUsedPct = 0
		} else {
			sample.DiskUsedPct = float64(sample.DiskTotal-sample.DiskFree) / float64(sample.DiskTotal) * 100
		}
	}
}

func restTelemetryParsePerCoreCPU(rows []map[string]string) []int {
	if len(rows) == 0 {
		return nil
	}
	type cpuEntry struct {
		index int
		order int
		load  int
	}
	entries := make([]cpuEntry, 0, len(rows))
	allIndexed := true
	for i, row := range rows {
		load := parseTelemetryInt(restTelemetryFirst(row, "load", "cpu-load"))
		index := 0
		rawIndex := strings.TrimSpace(row["cpu"])
		if rawIndex == "" {
			allIndexed = false
		} else if v, err := strconv.Atoi(rawIndex); err != nil {
			allIndexed = false
		} else {
			index = v
		}
		entries = append(entries, cpuEntry{index: index, order: i, load: load})
	}
	if allIndexed {
		sort.SliceStable(entries, func(i, j int) bool {
			return entries[i].index < entries[j].index
		})
	}
	out := make([]int, len(entries))
	for i, entry := range entries {
		out[i] = entry.load
	}
	return out
}

func restTelemetryApplyHealth(sample *RouterTelemetrySample, rows []map[string]string) {
	values := make(map[string]string)
	for _, row := range rows {
		if name, ok := row["name"]; ok && strings.TrimSpace(name) != "" {
			key := strings.ToLower(strings.TrimSpace(name))
			if _, exists := values[key]; !exists {
				values[key] = row["value"]
			}
			continue
		}
		keys := make([]string, 0, len(row))
		for k := range row {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			lk := strings.ToLower(strings.TrimSpace(k))
			if lk == "" || lk == ".id" || lk == "type" {
				continue
			}
			if _, exists := values[lk]; !exists {
				values[lk] = row[k]
			}
		}
	}
	if len(values) == 0 {
		return
	}
	if v, ok := restTelemetryHealthFloat(values, []string{"cpu-temperature", "temperature"}, []string{"temperature"}); ok {
		val := v
		sample.TempC = &val
	}
	if v, ok := restTelemetryHealthFloat(values, []string{"voltage"}, []string{"voltage"}); ok {
		val := v
		sample.VoltageV = &val
	}
	if v, ok := restTelemetryHealthFloat(values, []string{"fan1-speed", "fan-speed", "fan-speed1", "fan-rpm", "fan1-rpm"}, []string{"fan"}); ok {
		val := int(v)
		sample.FanRPM = &val
	}
}

func restTelemetryHealthFloat(values map[string]string, exact, contains []string) (float64, bool) {
	seen := make(map[string]struct{}, len(exact))
	for _, k := range exact {
		seen[k] = struct{}{}
		if v, ok := values[k]; ok {
			if parsed, ok := restTelemetryParseHealthFloat(v); ok {
				return parsed, true
			}
		}
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		if _, ok := seen[k]; ok {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if len(contains) > 0 {
			matched := false
			for _, sub := range contains {
				if strings.Contains(k, sub) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		if parsed, ok := restTelemetryParseHealthFloat(values[k]); ok {
			return parsed, true
		}
	}
	return 0, false
}

func restTelemetryParseHealthFloat(raw string) (float64, bool) {
	if v, ok := parseTelemetryFloat64(raw); ok {
		return v, true
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	end := 0
	for end < len(s) {
		ch := s[end]
		if (ch >= '0' && ch <= '9') || ch == '.' || ch == '-' || ch == '+' || ch == 'e' || ch == 'E' {
			end++
			continue
		}
		break
	}
	if end == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s[:end]), 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func restTelemetryParseInterfaces(rows []map[string]string) []InterfaceCounter {
	var out []InterfaceCounter
	for _, row := range rows {
		name := strings.TrimSpace(restTelemetryFirst(row, "name", "default-name"))
		if name == "" {
			continue
		}
		out = append(out, InterfaceCounter{
			Name:      name,
			Type:      strings.TrimSpace(row["type"]),
			Comment:   row["comment"],
			Running:   parseTelemetryBool(row["running"]),
			Disabled:  parseTelemetryBool(row["disabled"]),
			RXBytes:   parseTelemetryUint64(restTelemetryFirst(row, "rx-byte", "rx-bytes")),
			TXBytes:   parseTelemetryUint64(restTelemetryFirst(row, "tx-byte", "tx-bytes")),
			RXPackets: parseTelemetryUint64(restTelemetryFirst(row, "rx-packet", "rx-packets")),
			TXPackets: parseTelemetryUint64(restTelemetryFirst(row, "tx-packet", "tx-packets")),
			RXErrors:  parseTelemetryUint64(restTelemetryFirst(row, "rx-error", "rx-errors")),
			TXErrors:  parseTelemetryUint64(restTelemetryFirst(row, "tx-error", "tx-errors")),
			RXDrops:   parseTelemetryUint64(restTelemetryFirst(row, "rx-drop", "rx-drops")),
			TXDrops:   parseTelemetryUint64(restTelemetryFirst(row, "tx-drop", "tx-drops")),
		})
	}
	return out
}

func restTelemetryParseWiFi(rows []map[string]string) (int, map[string]int, *int, *int) {
	clients := len(rows)
	byInterface := make(map[string]int)
	var sum, signalCount, minSignal int
	for _, row := range rows {
		if iface := strings.TrimSpace(restTelemetryFirst(row, "interface")); iface != "" {
			byInterface[iface]++
		}
		raw := restTelemetryFirst(row, "signal-strength", "signal", "signal-strength-ch0", "signal-strength-ch1")
		sig, ok := ParseRouterOSSignalDBm(raw)
		if !ok {
			continue
		}
		if signalCount == 0 || sig < minSignal {
			minSignal = sig
		}
		sum += sig
		signalCount++
	}
	var byInterfaceOut map[string]int
	if len(byInterface) > 0 {
		byInterfaceOut = byInterface
	}
	var avgOut, minOut *int
	if signalCount > 0 {
		avg := sum / signalCount
		min := minSignal
		avgOut = &avg
		minOut = &min
	}
	return clients, byInterfaceOut, avgOut, minOut
}

func restTelemetryParseWireGuardPeers(rows []map[string]string) []WireGuardPeerCounter {
	if len(rows) == 0 {
		return nil
	}
	out := make([]WireGuardPeerCounter, 0, len(rows))
	for _, row := range rows {
		peer := WireGuardPeerCounter{
			Interface: strings.TrimSpace(row["interface"]),
			Name:      strings.TrimSpace(restTelemetryFirst(row, "name", "comment")),
			Disabled:  parseTelemetryBool(row["disabled"]),
			RXBytes:   parseTelemetryUint64(restTelemetryFirst(row, "rx", "rx-byte", "rx-bytes")),
			TXBytes:   parseTelemetryUint64(restTelemetryFirst(row, "tx", "tx-byte", "tx-bytes")),
		}
		if raw := restTelemetryFirst(row, "last-handshake"); raw != "" {
			if dur, ok := ParseRouterOSDuration(raw); ok {
				peer.LastHandshake = dur
				peer.HasHandshake = dur > 0
			}
		}
		out = append(out, peer)
	}
	return out
}
