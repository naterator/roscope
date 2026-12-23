package roscope

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	apiTelemetryQueryTimeout = 5 * time.Second
	apiTelemetryWiFiPath     = "/interface/wifi/registration-table/print"
	apiTelemetryWirelessPath = "/interface/wireless/registration-table/print"
)

var _ RouterTelemetrySource = (*routerOSAPITelemetry)(nil)

// routerOSAPITelemetry polls one RouterOS native API-SSL endpoint for read-only telemetry.
// It keeps one persistent logged-in session across polls to avoid repeated logins.
type routerOSAPITelemetry struct {
	spec    InputSpec
	resolve CredentialResolver
	dialTLS DialTLSFunc
	now     func() time.Time

	mu          sync.Mutex
	conn        *routerOSConn
	authBlocked bool
	authErr     string

	wifiPath        string
	wifiUnavailable bool
}

func newRouterOSAPITelemetry(spec InputSpec, opts SessionInputOptions) *routerOSAPITelemetry {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	resolve := opts.ResolveCredential
	if resolve == nil {
		resolve = DefaultResolveCredential
	}
	return &routerOSAPITelemetry{
		spec:    spec,
		resolve: resolve,
		dialTLS: opts.DialTLS,
		now:     nowFn,
	}
}

func (a *routerOSAPITelemetry) Spec() InputSpec { return a.spec }

func (a *routerOSAPITelemetry) Poll(ctx context.Context) RouterTelemetrySample {
	sample := RouterTelemetrySample{
		Timestamp: a.now(),
		InputName: a.spec.Name,
		Router:    a.spec.Router,
		Site:      a.spec.Site,
	}
	if err := ctx.Err(); err != nil {
		sample.LastError = err.Error()
		return sample
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if a.authBlocked {
		sample.LastError = a.authErr
		if sample.LastError == "" {
			sample.LastError = ErrAuthFailed.Error()
		}
		return sample
	}

	start := time.Now()
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		conn, err := a.apiTelemetryEnsureConnLocked(ctx)
		if err != nil {
			lastErr = err
			if errors.Is(err, ErrAuthFailed) {
				a.authBlocked = true
				a.authErr = err.Error()
			}
			break
		}
		result, connBroken, err := a.apiTelemetryCollectLocked(ctx, conn)
		if err == nil {
			result.Timestamp = sample.Timestamp
			result.InputName = sample.InputName
			result.Router = sample.Router
			result.Site = sample.Site
			result.Reachable = true
			result.Latency = time.Since(start)
			return result
		}
		lastErr = err
		if connBroken {
			_ = a.apiTelemetryCloseConnLocked()
		}
		if connBroken && ctx.Err() == nil && attempt == 0 {
			continue
		}
		break
	}
	sample.Latency = time.Since(start)
	if lastErr != nil {
		sample.LastError = lastErr.Error()
	}
	return sample
}

func (a *routerOSAPITelemetry) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.apiTelemetryCloseConnLocked()
}

func (a *routerOSAPITelemetry) apiTelemetryCloseConnLocked() error {
	if a.conn == nil {
		return nil
	}
	err := a.conn.Close()
	a.conn = nil
	return err
}

func (a *routerOSAPITelemetry) apiTelemetryEnsureConnLocked(ctx context.Context) (*routerOSConn, error) {
	if a.conn != nil {
		return a.conn, nil
	}
	cred, err := a.resolve(ctx, a.spec.CredentialsRef)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrAuthFailed, err)
	}
	tlsCfg, err := BuildTLSConfig(a.spec.Address, a.spec.ServerName, a.spec.TLSCertB64, a.now)
	if err != nil {
		return nil, err
	}
	conn, err := dialRouterOSAPI(ctx, a.spec.Address, tlsCfg, a.dialTLS)
	if err != nil {
		if isTLSVerifyError(err) {
			return nil, fmt.Errorf("routeros telemetry TLS verification failed: %w", err)
		}
		return nil, err
	}
	if err := conn.login(ctx, cred); err != nil {
		_ = conn.Close()
		return nil, err
	}
	a.conn = conn
	return conn, nil
}

// apiTelemetryQuery sends one read-only RouterOS API command and reads its reply.
// A !trap reply is reported via trapped=true with err=nil after draining through !done,
// keeping the persistent connection aligned for subsequent commands.
func apiTelemetryQuery(ctx context.Context, conn *routerOSConn, words ...string) ([]RouterOSAPISentence, bool, error) {
	if conn == nil || conn.conn == nil {
		return nil, false, errors.New("routeros API connection is nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	deadline := time.Now().Add(apiTelemetryQueryTimeout)
	ctxDeadline, hasCtxDeadline := ctx.Deadline()
	boundedByCtx := hasCtxDeadline && ctxDeadline.Before(deadline)
	if boundedByCtx {
		deadline = ctxDeadline
	}
	_ = conn.conn.SetDeadline(deadline)

	stop := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-ctx.Done():
			_ = conn.conn.SetDeadline(time.Now())
		case <-stop:
		}
	}()
	defer func() {
		close(stop)
		<-watcherDone
		_ = conn.conn.SetDeadline(time.Time{})
	}()

	queryErr := func(err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if boundedByCtx && !time.Now().Before(ctxDeadline) {
			return context.DeadlineExceeded
		}
		return err
	}

	if err := conn.writeSentence(words...); err != nil {
		return nil, false, queryErr(err)
	}

	var replies []RouterOSAPISentence
	trapped := false
	for {
		s, err := conn.readSentence()
		if err != nil {
			return replies, trapped, queryErr(err)
		}
		switch s.Word {
		case "!re":
			replies = append(replies, s)
		case "!trap":
			trapped = true
		case "!fatal":
			msg := strings.TrimSpace(s.Attrs["message"])
			if msg == "" {
				msg = "routeros API fatal error"
			}
			return replies, trapped, fmt.Errorf("routeros API fatal: %s", msg)
		case "!done":
			return replies, trapped, nil
		}
	}
}

func (a *routerOSAPITelemetry) apiTelemetryCollectLocked(ctx context.Context, conn *routerOSConn) (RouterTelemetrySample, bool, error) {
	var sample RouterTelemetrySample

	rows, trapped, err := apiTelemetryQuery(ctx, conn, "/system/resource/print")
	if err != nil {
		return sample, true, err
	}
	if trapped {
		return sample, false, errors.New("routeros API rejected /system/resource/print")
	}
	if len(rows) == 0 {
		return sample, false, errors.New("routeros API returned no /system/resource/print row")
	}
	apiTelemetryApplyResource(rows[0].Attrs, &sample)

	rows, trapped, err = apiTelemetryQuery(ctx, conn, "/system/resource/cpu/print")
	if err != nil {
		return sample, true, err
	}
	if !trapped {
		apiTelemetryApplyCPU(rows, &sample)
	}

	rows, trapped, err = apiTelemetryQuery(ctx, conn, "/system/health/print")
	if err != nil {
		return sample, true, err
	}
	if !trapped {
		apiTelemetryApplyHealth(rows, &sample)
	}

	rows, trapped, err = apiTelemetryQuery(ctx, conn, "/interface/print")
	if err != nil {
		return sample, true, err
	}
	if !trapped {
		apiTelemetryApplyInterfaces(rows, &sample)
	}

	rows, trapped, err = apiTelemetryQuery(ctx, conn, "/ip/firewall/connection/tracking/print")
	if err != nil {
		return sample, true, err
	}
	if !trapped {
		apiTelemetryApplyConntrack(rows, &sample)
	}

	if !a.wifiUnavailable {
		if a.wifiPath != "" {
			rows, trapped, err = apiTelemetryQuery(ctx, conn, a.wifiPath)
			if err != nil {
				return sample, true, err
			}
			if !trapped {
				apiTelemetryApplyWiFi(rows, &sample)
			}
		} else {
			rows, trapped, err = apiTelemetryQuery(ctx, conn, apiTelemetryWiFiPath)
			if err != nil {
				return sample, true, err
			}
			if !trapped {
				a.wifiPath = apiTelemetryWiFiPath
				apiTelemetryApplyWiFi(rows, &sample)
			} else {
				rows, trapped, err = apiTelemetryQuery(ctx, conn, apiTelemetryWirelessPath)
				if err != nil {
					return sample, true, err
				}
				if trapped {
					a.wifiUnavailable = true
				} else {
					a.wifiPath = apiTelemetryWirelessPath
					apiTelemetryApplyWiFi(rows, &sample)
				}
			}
		}
	}

	rows, trapped, err = apiTelemetryQuery(ctx, conn, "/interface/wireguard/peers/print")
	if err != nil {
		return sample, true, err
	}
	if !trapped {
		apiTelemetryApplyWireGuard(rows, &sample)
	}

	return sample, false, nil
}

func apiTelemetryParseInt(raw string) int {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	if v := parseTelemetryInt(s); v != 0 {
		return v
	}
	end := 0
	if s[0] == '+' || s[0] == '-' {
		end = 1
	}
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end == 0 || (end == 1 && (s[0] == '+' || s[0] == '-')) {
		return 0
	}
	v, err := strconv.Atoi(s[:end])
	if err != nil {
		return 0
	}
	return v
}

func apiTelemetryFloatPtr(raw string) *float64 {
	v, ok := parseTelemetryFloat64(raw)
	if !ok {
		return nil
	}
	return &v
}

func apiTelemetryApplyResource(attrs map[string]string, sample *RouterTelemetrySample) {
	if attrs == nil {
		return
	}
	sample.BoardName = strings.TrimSpace(attrs["board-name"])
	sample.Version = strings.TrimSpace(attrs["version"])
	sample.Uptime = strings.TrimSpace(attrs["uptime"])
	sample.CPUCount = apiTelemetryParseInt(attrs["cpu-count"])
	sample.CPUFreqMHz = apiTelemetryParseInt(attrs["cpu-frequency"])
	sample.CPULoadPct = apiTelemetryParseInt(attrs["cpu-load"])
	sample.MemFree = parseTelemetryUint64(attrs["free-memory"])
	sample.MemTotal = parseTelemetryUint64(attrs["total-memory"])
	sample.DiskFree = parseTelemetryUint64(attrs["free-hdd-space"])
	sample.DiskTotal = parseTelemetryUint64(attrs["total-hdd-space"])
	if sample.MemTotal > 0 {
		used := sample.MemTotal
		if sample.MemFree <= sample.MemTotal {
			used = sample.MemTotal - sample.MemFree
		}
		sample.MemUsedPct = float64(used) / float64(sample.MemTotal) * 100
	}
	if sample.DiskTotal > 0 {
		used := sample.DiskTotal
		if sample.DiskFree <= sample.DiskTotal {
			used = sample.DiskTotal - sample.DiskFree
		}
		sample.DiskUsedPct = float64(used) / float64(sample.DiskTotal) * 100
	}
}

func apiTelemetryApplyCPU(rows []RouterOSAPISentence, sample *RouterTelemetrySample) {
	type coreLoad struct {
		index    int
		hasIndex bool
		load     int
	}
	cores := make([]coreLoad, 0, len(rows))
	for _, row := range rows {
		attrs := row.Attrs
		if attrs == nil {
			continue
		}
		loadRaw, ok := attrs["load"]
		if !ok {
			loadRaw, ok = attrs["cpu-load"]
		}
		if !ok {
			continue
		}
		cl := coreLoad{load: apiTelemetryParseInt(loadRaw)}
		if idxRaw, hasIdx := attrs["cpu"]; hasIdx {
			if idx, err := strconv.Atoi(strings.TrimSpace(idxRaw)); err == nil {
				cl.index = idx
				cl.hasIndex = true
			}
		}
		cores = append(cores, cl)
	}
	if len(cores) == 0 {
		return
	}
	allIndexed := true
	for _, c := range cores {
		if !c.hasIndex {
			allIndexed = false
			break
		}
	}
	if allIndexed {
		sort.SliceStable(cores, func(i, j int) bool { return cores[i].index < cores[j].index })
	}
	perCore := make([]int, len(cores))
	for i, c := range cores {
		perCore[i] = c.load
	}
	sample.PerCoreCPU = perCore
}

func apiTelemetryApplyHealth(rows []RouterOSAPISentence, sample *RouterTelemetrySample) {
	var boardTemp, cpuTemp, voltage *float64
	var fanRPM *int

	record := func(key, raw string) {
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "temperature":
			if boardTemp == nil {
				boardTemp = apiTelemetryFloatPtr(raw)
			}
		case "cpu-temperature":
			if cpuTemp == nil {
				cpuTemp = apiTelemetryFloatPtr(raw)
			}
		case "voltage":
			if voltage == nil {
				voltage = apiTelemetryFloatPtr(raw)
			}
		case "fan-speed", "fan1-speed":
			if fanRPM == nil {
				if v, ok := parseTelemetryFloat64(raw); ok {
					iv := int(v)
					fanRPM = &iv
				} else if v := apiTelemetryParseInt(raw); v != 0 {
					fanRPM = &v
				}
			}
		}
	}

	for _, row := range rows {
		attrs := row.Attrs
		if attrs == nil {
			continue
		}
		// RouterOS 7 health rows use =name=<sensor>=value=<reading>; older
		// RouterOS versions return a single row of legacy column attributes.
		if name := strings.TrimSpace(attrs["name"]); name != "" {
			if raw, ok := attrs["value"]; ok {
				record(name, raw)
			}
		}
		for _, key := range []string{"temperature", "cpu-temperature", "voltage", "fan-speed"} {
			if raw, ok := attrs[key]; ok {
				record(key, raw)
			}
		}
	}

	if boardTemp != nil {
		sample.TempC = boardTemp
	} else if cpuTemp != nil {
		sample.TempC = cpuTemp
	}
	sample.VoltageV = voltage
	sample.FanRPM = fanRPM
}

func apiTelemetryApplyInterfaces(rows []RouterOSAPISentence, sample *RouterTelemetrySample) {
	out := make([]InterfaceCounter, 0, len(rows))
	for _, row := range rows {
		attrs := row.Attrs
		if attrs == nil {
			continue
		}
		name := strings.TrimSpace(attrs["name"])
		if name == "" {
			continue
		}
		out = append(out, InterfaceCounter{
			Name:      name,
			Type:      strings.TrimSpace(attrs["type"]),
			Comment:   attrs["comment"],
			Running:   parseTelemetryBool(attrs["running"]),
			Disabled:  parseTelemetryBool(attrs["disabled"]),
			RXBytes:   parseTelemetryUint64(attrs["rx-byte"]),
			TXBytes:   parseTelemetryUint64(attrs["tx-byte"]),
			RXPackets: parseTelemetryUint64(attrs["rx-packet"]),
			TXPackets: parseTelemetryUint64(attrs["tx-packet"]),
			RXErrors:  parseTelemetryUint64(attrs["rx-error"]),
			TXErrors:  parseTelemetryUint64(attrs["tx-error"]),
			RXDrops:   parseTelemetryUint64(attrs["rx-drop"]),
			TXDrops:   parseTelemetryUint64(attrs["tx-drop"]),
		})
	}
	if len(out) > 0 {
		sample.Interfaces = out
	}
}

func apiTelemetryApplyConntrack(rows []RouterOSAPISentence, sample *RouterTelemetrySample) {
	sample.ConntrackAvailable = true
	for _, row := range rows {
		attrs := row.Attrs
		if attrs == nil {
			continue
		}
		if raw, ok := attrs["total-entries"]; ok {
			sample.ConntrackActive = apiTelemetryParseInt(raw)
		}
		if raw, ok := attrs["max-entries"]; ok {
			sample.ConntrackMax = apiTelemetryParseInt(raw)
		}
	}
}

func apiTelemetryApplyWiFi(rows []RouterOSAPISentence, sample *RouterTelemetrySample) {
	sample.WiFiAvailable = true
	if len(rows) == 0 {
		return
	}
	byInterface := make(map[string]int)
	clients := 0
	signalSum := 0
	signalCount := 0
	minSignal := 0
	for _, row := range rows {
		attrs := row.Attrs
		if len(attrs) == 0 {
			continue
		}
		iface := strings.TrimSpace(attrs["interface"])
		clients++
		if iface != "" {
			byInterface[iface]++
		}
		raw := attrs["signal"]
		if strings.TrimSpace(raw) == "" {
			raw = attrs["signal-strength"]
		}
		if sig, ok := ParseRouterOSSignalDBm(raw); ok {
			signalSum += sig
			if signalCount == 0 || sig < minSignal {
				minSignal = sig
			}
			signalCount++
		}
	}
	sample.WiFiClients = clients
	if len(byInterface) > 0 {
		sample.WiFiByInterface = byInterface
	}
	if signalCount > 0 {
		avg := signalSum / signalCount
		minVal := minSignal
		sample.WiFiAvgSignalDBm = &avg
		sample.WiFiMinSignalDBm = &minVal
	}
}

func apiTelemetryApplyWireGuard(rows []RouterOSAPISentence, sample *RouterTelemetrySample) {
	sample.WGAvailable = true
	peers := make([]WireGuardPeerCounter, 0, len(rows))
	for _, row := range rows {
		attrs := row.Attrs
		if attrs == nil {
			continue
		}
		// Whitelist only non-sensitive fields; key material is never read or stored.
		peer := WireGuardPeerCounter{
			Interface: strings.TrimSpace(attrs["interface"]),
			Name:      strings.TrimSpace(attrs["name"]),
			Disabled:  parseTelemetryBool(attrs["disabled"]),
			RXBytes:   parseTelemetryUint64(attrs["rx"]),
			TXBytes:   parseTelemetryUint64(attrs["tx"]),
		}
		if peer.Name == "" {
			peer.Name = strings.TrimSpace(attrs["comment"])
		}
		if raw, ok := attrs["last-handshake"]; ok {
			if d, ok := ParseRouterOSDuration(raw); ok && d > 0 {
				peer.LastHandshake = d
				peer.HasHandshake = true
			}
		}
		peers = append(peers, peer)
	}
	if len(peers) > 0 {
		sample.WGPeers = peers
	}
}
