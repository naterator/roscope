package roscope

import (
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	metricsDefaultMaxSamples = 450
	metricsWGActiveHandshake = 3 * time.Minute
	logFlowDefaultBucketSize = 10 * time.Second
	logFlowDefaultMaxBuckets = 90
)

// MetricsStore keeps bounded per-router telemetry history and derives rate
// metrics between consecutive reachable polls. All methods are safe for
// concurrent use and return defensive copies.
type MetricsStore struct {
	mu            sync.RWMutex
	maxSamples    int
	history       map[string][]RouterTelemetrySample
	lastReachable map[string]RouterTelemetrySample
}

// NewMetricsStore creates a concurrent-safe telemetry history store. When
// maxSamples <= 0 it defaults to 450 samples per router (15m at 2s).
func NewMetricsStore(maxSamples int) *MetricsStore {
	if maxSamples <= 0 {
		maxSamples = metricsDefaultMaxSamples
	}
	return &MetricsStore{
		maxSamples:    maxSamples,
		history:       make(map[string][]RouterTelemetrySample),
		lastReachable: make(map[string]RouterTelemetrySample),
	}
}

// Ingest enriches a telemetry sample with derived interface and WireGuard
// rates, appends it to the router's bounded history, and returns a defensive
// copy of the enriched sample.
func (s *MetricsStore) Ingest(sample RouterTelemetrySample) RouterTelemetrySample {
	if sample.Router == "" {
		sample.Router = sample.InputName
	}
	router := sample.Router
	enriched := metricsCloneSample(sample)

	// Always recompute derived fields from the raw poll data.
	enriched.TotalRXBps = 0
	enriched.TotalTXBps = 0
	enriched.TotalRXPps = 0
	enriched.TotalTXPps = 0
	enriched.InterfaceRates = nil
	enriched.WGRXBps = 0
	enriched.WGTXBps = 0
	enriched.WGTotalPeers = len(enriched.WGPeers)
	enriched.WGActivePeers = metricsCountActiveWGPeers(enriched.WGPeers)

	s.mu.Lock()
	defer s.mu.Unlock()

	prev, hasPrev := s.lastReachable[router]
	var dt float64
	if enriched.Reachable && hasPrev {
		dt = enriched.Timestamp.Sub(prev.Timestamp).Seconds()
	}

	if enriched.Reachable && hasPrev && dt > 0 {
		metricsDeriveInterfaceRates(&enriched, prev, dt)
		metricsDeriveWireGuardRates(&enriched, prev, dt)
	} else {
		// Even without a previous delta, expose running interfaces so UI
		// tables and pickers can show interface names immediately.
		rates := make([]InterfaceRate, 0, len(enriched.Interfaces))
		for _, iface := range enriched.Interfaces {
			if !iface.Running {
				continue
			}
			rates = append(rates, InterfaceRate{
				Name:    iface.Name,
				Type:    iface.Type,
				Comment: iface.Comment,
				Running: iface.Running,
			})
		}
		metricsSortInterfaceRates(rates)
		enriched.InterfaceRates = rates
	}

	if enriched.Reachable && (!hasPrev || !enriched.Timestamp.Before(prev.Timestamp)) {
		s.lastReachable[router] = enriched
	}

	hist := s.history[router]
	if len(hist) >= s.maxSamples {
		drop := len(hist) - s.maxSamples + 1
		copy(hist, hist[drop:])
		hist = hist[:len(hist)-drop]
	}
	hist = append(hist, enriched)
	s.history[router] = hist

	return metricsCloneSample(enriched)
}

// Routers returns all router keys with history, sorted ascending.
func (s *MetricsStore) Routers() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.routersLocked()
}

// Latest returns the most recent sample for a router.
func (s *MetricsStore) Latest(router string) (RouterTelemetrySample, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	hist := s.history[router]
	if len(hist) == 0 {
		return RouterTelemetrySample{}, false
	}
	return metricsCloneSample(hist[len(hist)-1]), true
}

// LatestAll returns the most recent sample for every router, sorted by Router.
func (s *MetricsStore) LatestAll() []RouterTelemetrySample {
	s.mu.RLock()
	defer s.mu.RUnlock()
	routers := s.routersLocked()
	out := make([]RouterTelemetrySample, 0, len(routers))
	for _, router := range routers {
		hist := s.history[router]
		if len(hist) == 0 {
			continue
		}
		out = append(out, metricsCloneSample(hist[len(hist)-1]))
	}
	return out
}

// History returns samples for a router within the trailing window ending at
// that router's latest sample. A non-positive window returns all retained
// samples.
func (s *MetricsStore) History(router string, window time.Duration) []RouterTelemetrySample {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.historyLocked(router, window)
}

// InterfaceSeries returns per-sample RX/TX bps for one interface, or aggregate
// totals when iface is empty.
func (s *MetricsStore) InterfaceSeries(router, iface string, window time.Duration) (rxBps, txBps []float64) {
	samples := s.History(router, window)
	rxBps = make([]float64, len(samples))
	txBps = make([]float64, len(samples))
	for i, sample := range samples {
		if iface == "" {
			rxBps[i] = sample.TotalRXBps
			txBps[i] = sample.TotalTXBps
			continue
		}
		for _, rate := range sample.InterfaceRates {
			if rate.Name == iface {
				rxBps[i] = rate.RXBps
				txBps[i] = rate.TXBps
				break
			}
		}
	}
	return rxBps, txBps
}

// CPUSeries returns CPU load percentages for a router in the trailing window.
func (s *MetricsStore) CPUSeries(router string, window time.Duration) []float64 {
	samples := s.History(router, window)
	out := make([]float64, len(samples))
	for i, sample := range samples {
		out[i] = float64(sample.CPULoadPct)
	}
	return out
}

// MemSeries returns memory used percentages for a router in the trailing window.
func (s *MetricsStore) MemSeries(router string, window time.Duration) []float64 {
	samples := s.History(router, window)
	out := make([]float64, len(samples))
	for i, sample := range samples {
		out[i] = sample.MemUsedPct
	}
	return out
}

// ConntrackSeries returns active connection tracking counts for a router.
func (s *MetricsStore) ConntrackSeries(router string, window time.Duration) []float64 {
	samples := s.History(router, window)
	out := make([]float64, len(samples))
	for i, sample := range samples {
		out[i] = float64(sample.ConntrackActive)
	}
	return out
}

// WiFiSeries returns connected wireless client counts for a router.
func (s *MetricsStore) WiFiSeries(router string, window time.Duration) []float64 {
	samples := s.History(router, window)
	out := make([]float64, len(samples))
	for i, sample := range samples {
		out[i] = float64(sample.WiFiClients)
	}
	return out
}

// WGFlowSeries returns WireGuard RX/TX bps for a router in the trailing window.
func (s *MetricsStore) WGFlowSeries(router string, window time.Duration) (rxBps, txBps []float64) {
	samples := s.History(router, window)
	rxBps = make([]float64, len(samples))
	txBps = make([]float64, len(samples))
	for i, sample := range samples {
		rxBps[i] = sample.WGRXBps
		txBps[i] = sample.WGTXBps
	}
	return rxBps, txBps
}

// FleetCPUSeries returns per-router CPU series for the trailing window.
func (s *MetricsStore) FleetCPUSeries(window time.Duration) map[string][]float64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	routers := s.routersLocked()
	out := make(map[string][]float64, len(routers))
	for _, router := range routers {
		samples := s.historyLocked(router, window)
		values := make([]float64, len(samples))
		for i, sample := range samples {
			values[i] = float64(sample.CPULoadPct)
		}
		out[router] = values
	}
	return out
}

// FleetFlowSeries sums aggregate RX/TX bps across reachable routers after
// tail-aligning each router's window samples to the shortest common length.
func (s *MetricsStore) FleetFlowSeries(window time.Duration) (rxBps, txBps []float64) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	routers := s.routersLocked()
	histories := make([][]RouterTelemetrySample, 0, len(routers))
	for _, router := range routers {
		hist := s.historyLocked(router, window)
		if len(hist) == 0 {
			continue
		}
		histories = append(histories, hist)
	}
	if len(histories) == 0 {
		return nil, nil
	}

	length := len(histories[0])
	for _, hist := range histories[1:] {
		if len(hist) < length {
			length = len(hist)
		}
	}
	if length == 0 {
		return nil, nil
	}

	rxBps = make([]float64, length)
	txBps = make([]float64, length)
	for _, hist := range histories {
		offset := len(hist) - length
		for i := 0; i < length; i++ {
			sample := hist[offset+i]
			if !sample.Reachable {
				continue
			}
			rxBps[i] += sample.TotalRXBps
			txBps[i] += sample.TotalTXBps
		}
	}
	return rxBps, txBps
}

func (s *MetricsStore) routersLocked() []string {
	routers := make([]string, 0, len(s.history))
	for router, samples := range s.history {
		if len(samples) > 0 {
			routers = append(routers, router)
		}
	}
	sort.Strings(routers)
	return routers
}

func (s *MetricsStore) historyLocked(router string, window time.Duration) []RouterTelemetrySample {
	samples := s.history[router]
	if len(samples) == 0 {
		return nil
	}
	var cutoff time.Time
	if window > 0 {
		cutoff = samples[len(samples)-1].Timestamp.Add(-window)
	}
	out := make([]RouterTelemetrySample, 0, len(samples))
	for _, sample := range samples {
		if window > 0 && sample.Timestamp.Before(cutoff) {
			continue
		}
		out = append(out, metricsCloneSample(sample))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func metricsCloneSample(sample RouterTelemetrySample) RouterTelemetrySample {
	out := sample
	if sample.PerCoreCPU != nil {
		out.PerCoreCPU = append([]int(nil), sample.PerCoreCPU...)
	}
	if sample.TempC != nil {
		v := *sample.TempC
		out.TempC = &v
	}
	if sample.VoltageV != nil {
		v := *sample.VoltageV
		out.VoltageV = &v
	}
	if sample.FanRPM != nil {
		v := *sample.FanRPM
		out.FanRPM = &v
	}
	if sample.WiFiAvgSignalDBm != nil {
		v := *sample.WiFiAvgSignalDBm
		out.WiFiAvgSignalDBm = &v
	}
	if sample.WiFiMinSignalDBm != nil {
		v := *sample.WiFiMinSignalDBm
		out.WiFiMinSignalDBm = &v
	}
	if sample.WiFiByInterface != nil {
		out.WiFiByInterface = make(map[string]int, len(sample.WiFiByInterface))
		for k, v := range sample.WiFiByInterface {
			out.WiFiByInterface[k] = v
		}
	}
	if sample.Interfaces != nil {
		out.Interfaces = append([]InterfaceCounter(nil), sample.Interfaces...)
	}
	if sample.InterfaceRates != nil {
		out.InterfaceRates = append([]InterfaceRate(nil), sample.InterfaceRates...)
	}
	if sample.WGPeers != nil {
		out.WGPeers = append([]WireGuardPeerCounter(nil), sample.WGPeers...)
	}
	return out
}

func metricsCounterDelta(cur, prev uint64) uint64 {
	if cur < prev {
		return 0
	}
	return cur - prev
}

func metricsExcludedAggregateType(ifaceType string) bool {
	switch strings.ToLower(strings.TrimSpace(ifaceType)) {
	case "bridge", "vlan", "loopback", "bond", "vrrp":
		return true
	default:
		return false
	}
}

func metricsSortInterfaceRates(rates []InterfaceRate) {
	sort.Slice(rates, func(i, j int) bool {
		si := rates[i].RXBps + rates[i].TXBps
		sj := rates[j].RXBps + rates[j].TXBps
		if si != sj {
			return si > sj
		}
		return rates[i].Name < rates[j].Name
	})
}

func metricsDeriveInterfaceRates(sample *RouterTelemetrySample, prev RouterTelemetrySample, dt float64) {
	prevByName := make(map[string]InterfaceCounter, len(prev.Interfaces))
	for _, iface := range prev.Interfaces {
		prevByName[iface.Name] = iface
	}

	rates := make([]InterfaceRate, 0, len(sample.Interfaces))
	for _, cur := range sample.Interfaces {
		prevIface, ok := prevByName[cur.Name]
		if !ok {
			continue
		}
		rates = append(rates, InterfaceRate{
			Name:       cur.Name,
			Type:       cur.Type,
			Comment:    cur.Comment,
			Running:    cur.Running,
			RXBps:      float64(metricsCounterDelta(cur.RXBytes, prevIface.RXBytes)) * 8 / dt,
			TXBps:      float64(metricsCounterDelta(cur.TXBytes, prevIface.TXBytes)) * 8 / dt,
			RXPps:      float64(metricsCounterDelta(cur.RXPackets, prevIface.RXPackets)) / dt,
			TXPps:      float64(metricsCounterDelta(cur.TXPackets, prevIface.TXPackets)) / dt,
			RXErrDelta: metricsCounterDelta(cur.RXErrors, prevIface.RXErrors),
			TXErrDelta: metricsCounterDelta(cur.TXErrors, prevIface.TXErrors),
			RXDrpDelta: metricsCounterDelta(cur.RXDrops, prevIface.RXDrops),
			TXDrpDelta: metricsCounterDelta(cur.TXDrops, prevIface.TXDrops),
		})
	}
	metricsSortInterfaceRates(rates)
	sample.InterfaceRates = rates

	rateByName := make(map[string]InterfaceRate, len(rates))
	for _, rate := range rates {
		rateByName[rate.Name] = rate
	}

	// Prefer active physical/routed interfaces to avoid bridge/VLAN double
	// counting. Fall back to all running non-loopback interfaces when a router
	// exposes only bridged/virtual types.
	var aggregate []InterfaceCounter
	for _, iface := range sample.Interfaces {
		if !iface.Running || iface.Disabled {
			continue
		}
		if metricsExcludedAggregateType(iface.Type) {
			continue
		}
		aggregate = append(aggregate, iface)
	}
	if len(aggregate) == 0 {
		for _, iface := range sample.Interfaces {
			if !iface.Running || iface.Disabled {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(iface.Type), "loopback") {
				continue
			}
			aggregate = append(aggregate, iface)
		}
	}

	var rxBps, txBps, rxPps, txPps float64
	for _, iface := range aggregate {
		rate, ok := rateByName[iface.Name]
		if !ok {
			continue
		}
		rxBps += rate.RXBps
		txBps += rate.TXBps
		rxPps += rate.RXPps
		txPps += rate.TXPps
	}
	sample.TotalRXBps = rxBps
	sample.TotalTXBps = txBps
	sample.TotalRXPps = rxPps
	sample.TotalTXPps = txPps
}

func metricsCountActiveWGPeers(peers []WireGuardPeerCounter) int {
	active := 0
	for _, peer := range peers {
		if peer.Disabled || !peer.HasHandshake || peer.LastHandshake < 0 || peer.LastHandshake >= metricsWGActiveHandshake {
			continue
		}
		active++
	}
	return active
}

func metricsWGPeerKeys(peers []WireGuardPeerCounter) []string {
	seen := make(map[string]int, len(peers))
	keys := make([]string, len(peers))
	for i, peer := range peers {
		base := peer.Interface + "\x00" + peer.Name
		idx := seen[base]
		seen[base] = idx + 1
		keys[i] = base + "\x00" + strconv.Itoa(idx)
	}
	return keys
}

func metricsDeriveWireGuardRates(sample *RouterTelemetrySample, prev RouterTelemetrySample, dt float64) {
	prevByKey := make(map[string]WireGuardPeerCounter, len(prev.WGPeers))
	prevKeys := metricsWGPeerKeys(prev.WGPeers)
	for i, peer := range prev.WGPeers {
		prevByKey[prevKeys[i]] = peer
	}
	curKeys := metricsWGPeerKeys(sample.WGPeers)

	var rxDelta, txDelta float64
	for i, peer := range sample.WGPeers {
		prevPeer, ok := prevByKey[curKeys[i]]
		if !ok {
			continue
		}
		rxDelta += float64(metricsCounterDelta(peer.RXBytes, prevPeer.RXBytes))
		txDelta += float64(metricsCounterDelta(peer.TXBytes, prevPeer.TXBytes))
	}
	sample.WGRXBps = rxDelta * 8 / dt
	sample.WGTXBps = txDelta * 8 / dt
}

// LogFlowAggregator maintains rolling time buckets of log activity for
// per-minute flow graphs. All methods are safe for concurrent use.
type LogFlowAggregator struct {
	mu         sync.RWMutex
	bucketSize time.Duration
	maxBuckets int
	buckets    map[int64]*logFlowBucket
}

type logFlowBucket struct {
	start   time.Time
	routers map[string]*logFlowRouterBucket
}

type logFlowRouterBucket struct {
	total      int
	warn       int
	errorCount int
	auth       int
	topics     map[string]int
}

// NewLogFlowAggregator creates a rolling log-flow aggregator. Defaults are
// 10s buckets and 90 buckets (15m) when values are non-positive.
func NewLogFlowAggregator(bucketSize time.Duration, maxBuckets int) *LogFlowAggregator {
	if bucketSize <= 0 {
		bucketSize = logFlowDefaultBucketSize
	}
	if maxBuckets <= 0 {
		maxBuckets = logFlowDefaultMaxBuckets
	}
	return &LogFlowAggregator{
		bucketSize: bucketSize,
		maxBuckets: maxBuckets,
		buckets:    make(map[int64]*logFlowBucket),
	}
}

// Add records one entry into its timestamp bucket.
func (a *LogFlowAggregator) Add(e Entry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.addLocked(e)
}

// Seed clears all buckets and replays a batch of entries atomically.
func (a *LogFlowAggregator) Seed(entries []Entry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.buckets = make(map[int64]*logFlowBucket)
	for _, e := range entries {
		a.addLocked(e)
	}
}

func (a *LogFlowAggregator) addLocked(e Entry) {
	if e.Timestamp.IsZero() {
		return
	}
	router := logFlowEntryRouter(e)
	topic := logFlowEntryTopic(e)
	start := e.Timestamp.Truncate(a.bucketSize)
	key := start.UnixNano()

	bucket, ok := a.buckets[key]
	if !ok {
		bucket = &logFlowBucket{
			start:   start,
			routers: make(map[string]*logFlowRouterBucket),
		}
		a.buckets[key] = bucket
		a.evictLocked()
	}

	rb, ok := bucket.routers[router]
	if !ok {
		rb = &logFlowRouterBucket{topics: make(map[string]int)}
		bucket.routers[router] = rb
	}
	rb.total++
	switch e.Level {
	case LevelWarn:
		rb.warn++
	case LevelError, LevelCritical, LevelFlag:
		rb.errorCount++
	case LevelAuth:
		rb.auth++
	}
	if topic != "" {
		rb.topics[topic]++
	}
}

func (a *LogFlowAggregator) evictLocked() {
	for len(a.buckets) > a.maxBuckets {
		var oldest int64
		found := false
		for key := range a.buckets {
			if !found || key < oldest {
				oldest = key
				found = true
			}
		}
		if !found {
			return
		}
		delete(a.buckets, oldest)
	}
}

// Series returns per-minute event rates across the contiguous buckets
// covering [now-window, now]. When router is non-empty, all series and totals
// are filtered to that router.
func (a *LogFlowAggregator) Series(router string, window time.Duration, now time.Time) LogFlowSeries {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if window <= 0 {
		window = time.Duration(a.maxBuckets) * a.bucketSize
	}
	endStart := now.Truncate(a.bucketSize)
	startStart := now.Add(-window).Truncate(a.bucketSize)
	if endStart.Before(startStart) {
		startStart = endStart
	}
	steps := int(endStart.Sub(startStart)/a.bucketSize) + 1
	if steps < 1 {
		steps = 1
	}
	scale := 60.0 / a.bucketSize.Seconds()

	series := LogFlowSeries{
		Total:       make([]float64, steps),
		Warn:        make([]float64, steps),
		Error:       make([]float64, steps),
		Auth:        make([]float64, steps),
		RouterTotal: make(map[string]int),
		TopicTotal:  make(map[string]int),
	}

	for i := 0; i < steps; i++ {
		start := startStart.Add(time.Duration(i) * a.bucketSize)
		bucket, ok := a.buckets[start.UnixNano()]
		if !ok {
			continue
		}

		var total, warn, errCount, auth int
		if router == "" {
			for routerName, rb := range bucket.routers {
				total += rb.total
				warn += rb.warn
				errCount += rb.errorCount
				auth += rb.auth
				if routerName != "" && rb.total > 0 {
					series.RouterTotal[routerName] += rb.total
				}
				for topic, count := range rb.topics {
					series.TopicTotal[topic] += count
				}
			}
		} else if rb, ok := bucket.routers[router]; ok {
			total = rb.total
			warn = rb.warn
			errCount = rb.errorCount
			auth = rb.auth
			if rb.total > 0 {
				series.RouterTotal[router] += rb.total
			}
			for topic, count := range rb.topics {
				series.TopicTotal[topic] += count
			}
		}

		series.Total[i] = float64(total) * scale
		series.Warn[i] = float64(warn) * scale
		series.Error[i] = float64(errCount) * scale
		series.Auth[i] = float64(auth) * scale
		if series.Total[i] > series.PeakPerMin {
			series.PeakPerMin = series.Total[i]
		}
	}
	return series
}

func logFlowEntryRouter(e Entry) string {
	if e.Router != "" {
		return e.Router
	}
	return e.InputName
}

func logFlowEntryTopic(e Entry) string {
	if e.PrimaryTopic != "" {
		return e.PrimaryTopic
	}
	if len(e.Topics) > 0 {
		return e.Topics[0]
	}
	return ""
}
