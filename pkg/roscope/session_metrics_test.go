package roscope

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const sessionMetricsCredentialRef = "env:SESSION_METRICS_CRED"

const sessionMetricsFileOnlyPolicy = `
version: 1
log_dir: /unused
clock_skew: 5s
header: '^(?P<timestamp>\S+) (?P<reported_host>\S+) (?P<source_ip>\S+) (?P<topics>\S+) (?P<message>.*)$'
default_stream: events
streams: [{name: events}]
files:
  - {name: core.txt, site: north, stream: events}
routers:
  - {name: border, hostname: r.example, site: north, source_ip: 192.0.2.8}
levels:
  - {level: INFO}
rules:
  - {id: keep, disposition: show}
`

func sessionMetricsSteppingClock() func() time.Time {
	base := time.Now().UTC()
	var tick atomic.Int64
	return func() time.Time {
		return base.Add(time.Duration(tick.Add(1)) * time.Second)
	}
}

func sessionMetricsResolver(_ context.Context, ref string) (Credential, error) {
	if ref != sessionMetricsCredentialRef {
		return Credential{}, fmt.Errorf("unexpected credentials ref %q", ref)
	}
	return Credential{Username: "mon", Password: "secret"}, nil
}

func sessionMetricsLivePolicy(apiAddr, apiCA, restURL, restCA, interval string) string {
	metricsLine := ""
	if interval != "" {
		metricsLine = "metrics_interval: " + interval + "\n"
	}
	return fmt.Sprintf(`
version: 1
clock_skew: 5s
%sdefault_stream: general
streams: [{name: general}]
inputs:
  - name: api-live
    type: routeros-api
    router: zeta-api
    site: lab
    stream: general
    address: %q
    tls_cert_b64: %q
    server_name: router.telemetry.test
    credentials_ref: env:SESSION_METRICS_CRED
    recent_entries: 25
  - name: rest-live
    type: routeros-rest
    router: alpha-rest
    site: lab
    stream: general
    address: %q
    tls_cert_b64: %q
    server_name: %q
    credentials_ref: env:SESSION_METRICS_CRED
skip_topics: []
levels:
  - {level: INFO}
rules:
  - {id: keep, disposition: show}
`, metricsLine, apiAddr, apiCA, restURL, restCA, restTelemetryTestServerName)
}

func sessionMetricsStartRESTServer(t *testing.T, pki restTelemetryTestPKI) (*httptest.Server, *restTelemetryTestRecorder) {
	t.Helper()
	rec := newRestTelemetryTestRecorder()
	var poll atomic.Int64
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r.URL.Path)
		if !restTelemetryTestAuthorized(r) {
			restTelemetryTestWriteJSON(w, http.StatusUnauthorized, `{}`)
			return
		}
		switch r.URL.Path {
		case restTelemetryPathResource:
			poll.Add(1)
			restTelemetryTestWriteJSON(w, http.StatusOK, `{"board-name":"hAP-ax","version":"7.16.2","cpu-load":9}`)
		case restTelemetryPathInterfaces:
			n := poll.Load()
			restTelemetryTestWriteJSON(w, http.StatusOK, fmt.Sprintf(`[
				{"name":"eth-rest","type":"ether","running":true,"disabled":false,"rx-byte":%d,"tx-byte":%d,"rx-packet":%d,"tx-packet":%d}
			]`, n*1000, n*2000, n*10, n*20))
		default:
			restTelemetryTestWriteJSON(w, http.StatusNotFound, `{}`)
		}
	})
	srv, _ := restTelemetryTestStartServer(t, pki, handler)
	return srv, rec
}

type sessionMetricsLiveEnv struct {
	apiSrv  *apiTelemetryTestServer
	apiCA   string
	restSrv *httptest.Server
	restPKI restTelemetryTestPKI
	restRec *restTelemetryTestRecorder
}

func sessionMetricsStartLiveEnv(t *testing.T) sessionMetricsLiveEnv {
	t.Helper()
	apiPKI := apiTelemetryTestMakePKI(t)
	apiCA, _, err := ImportCertBytes(apiPKI.caPEM)
	if err != nil {
		t.Fatal(err)
	}
	apiSrv := apiTelemetryTestStartServer(t, apiPKI.tlsCert, "mon", "secret", apiTelemetryTestFullReplies())
	restPKI := restTelemetryTestMakePKI(t)
	restSrv, restRec := sessionMetricsStartRESTServer(t, restPKI)
	return sessionMetricsLiveEnv{
		apiSrv:  apiSrv,
		apiCA:   apiCA,
		restSrv: restSrv,
		restPKI: restPKI,
		restRec: restRec,
	}
}

func (e sessionMetricsLiveEnv) config(t *testing.T, interval string) *Config {
	t.Helper()
	cfg, err := ParseConfig([]byte(sessionMetricsLivePolicy(
		e.apiSrv.ln.Addr().String(), e.apiCA, e.restSrv.URL, e.restPKI.caB64, interval,
	)))
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	return cfg
}

func (e sessionMetricsLiveEnv) open(t *testing.T, ctx context.Context, interval string) *Session {
	t.Helper()
	sess, err := Open(ctx, Options{
		Config:            e.config(t, interval),
		Now:               sessionMetricsSteppingClock(),
		ResolveCredential: sessionMetricsResolver,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return sess
}

func sessionMetricsSetAPITraffic(srv *apiTelemetryTestServer, rx, tx uint64) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	reply := srv.replies[apiTelemetryTestCmdInterfaces]
	rows := make([]map[string]string, len(reply.rows))
	for i, row := range reply.rows {
		cp := make(map[string]string, len(row))
		for k, v := range row {
			cp[k] = v
		}
		if parseTelemetryBool(cp["running"]) {
			cp["rx-byte"] = fmt.Sprint(rx)
			cp["tx-byte"] = fmt.Sprint(tx)
		}
		rows[i] = cp
	}
	reply.rows = rows
	srv.replies[apiTelemetryTestCmdInterfaces] = reply
}

func sessionMetricsHasPositiveRate(rates []InterfaceRate) bool {
	for _, rate := range rates {
		if rate.RXBps > 0 && rate.TXBps > 0 {
			return true
		}
	}
	return false
}

func sessionMetricsWaitClosed(t *testing.T, ch <-chan TelemetryEvent, timeout time.Duration) {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-timer.C:
			t.Fatal("telemetry channel did not close after cancellation")
		}
	}
}

func TestSessionFileOnlyTelemetryMode(t *testing.T) {
	cfg, err := ParseConfig([]byte(sessionMetricsFileOnlyPolicy))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := Open(ctx, Options{Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if sess.HasLiveTelemetryInputs() {
		t.Fatal("file-only config reported live telemetry inputs")
	}
	if samples := sess.PollTelemetryOnce(ctx); samples != nil {
		t.Fatalf("PollTelemetryOnce on file-only config = %+v, want nil", samples)
	}
	ch, err := sess.WatchTelemetry(ctx, 25*time.Millisecond)
	if err != nil {
		t.Fatalf("WatchTelemetry error: %v", err)
	}
	select {
	case ev, ok := <-ch:
		if ok {
			t.Fatalf("expected closed telemetry channel, got event %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("expected immediately closed telemetry channel")
	}
	store := sess.MetricsStore()
	if store == nil {
		t.Fatal("MetricsStore returned nil")
	}
	if store != sess.MetricsStore() {
		t.Fatal("MetricsStore did not return the same singleton")
	}
}

func TestSessionWatchTelemetryRejectsCanceledContext(t *testing.T) {
	env := sessionMetricsStartLiveEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	sess := env.open(t, context.Background(), "")
	defer sess.Close()
	cancel()

	ch, err := sess.WatchTelemetry(ctx, time.Second)
	if err == nil {
		t.Fatal("WatchTelemetry with canceled context returned nil error")
	}
	if ch != nil {
		t.Fatalf("WatchTelemetry with canceled context returned channel %v", ch)
	}
	if got := env.apiSrv.loginCount.Load(); got != 0 {
		t.Fatalf("canceled WatchTelemetry dialed API router: loginCount=%d", got)
	}
	if got := env.restRec.total(); got != 0 {
		t.Fatalf("canceled WatchTelemetry dialed REST router: HTTP requests=%d", got)
	}
}

func TestSessionWatchTelemetryMultiRouter(t *testing.T) {
	env := sessionMetricsStartLiveEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	sess := env.open(t, ctx, "")
	defer sess.Close()

	if !sess.HasLiveTelemetryInputs() {
		t.Fatal("live config reported no live telemetry inputs")
	}

	watchCtx, watchCancel := context.WithCancel(ctx)
	ch, err := sess.WatchTelemetry(watchCtx, 150*time.Millisecond)
	if err != nil {
		t.Fatalf("WatchTelemetry failed: %v", err)
	}

	seen := map[string]int{}
	secondRates := map[string][]InterfaceRate{}
	upgradedAPI := false
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for seen["alpha-rest"] < 2 || seen["zeta-api"] < 2 {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("telemetry channel closed early; seen=%v", seen)
			}
			sample := ev.Sample
			seen[sample.Router]++
			if !sample.Reachable {
				t.Fatalf("unexpected unreachable sample for %s: %s", sample.Router, sample.LastError)
			}
			if sample.Site != Site("lab") {
				t.Fatalf("sample for %s has site %q, want lab", sample.Router, sample.Site)
			}
			if sample.Router == "zeta-api" && seen["zeta-api"] == 1 && !upgradedAPI {
				sessionMetricsSetAPITraffic(env.apiSrv, 500_000, 700_000)
				upgradedAPI = true
			}
			if seen[sample.Router] == 2 {
				secondRates[sample.Router] = sample.InterfaceRates
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for two telemetry samples per router; seen=%v", seen)
		}
	}

	if got := env.apiSrv.loginCount.Load(); got != 1 {
		t.Fatalf("expected API-SSL connection reuse with 1 login, got %d logins", got)
	}
	if rec := env.restRec.count(restTelemetryPathResource); rec < 2 {
		t.Fatalf("expected at least 2 REST resource polls, got %d", rec)
	}
	for _, router := range []string{"alpha-rest", "zeta-api"} {
		if !sessionMetricsHasPositiveRate(secondRates[router]) {
			t.Errorf("router %s: expected derived positive interface rates, got %+v", router, secondRates[router])
		}
	}

	store := sess.MetricsStore()
	latest := store.LatestAll()
	if len(latest) != 2 || latest[0].Router != "alpha-rest" || latest[1].Router != "zeta-api" {
		t.Fatalf("LatestAll = %+v, want alpha-rest then zeta-api", latest)
	}
	for _, sample := range latest {
		if len(sample.InterfaceRates) == 0 {
			t.Errorf("router %s: latest sample has no InterfaceRates", sample.Router)
		}
	}

	watchCancel()
	sessionMetricsWaitClosed(t, ch, 5*time.Second)
	if got := env.apiSrv.loginCount.Load(); got != 1 {
		t.Fatalf("canceled watch reopened API-SSL connection: loginCount=%d", got)
	}

	// A fresh WatchTelemetry call must restart cleanly with new sources.
	restartCtx, restartCancel := context.WithCancel(ctx)
	restartCh, err := sess.WatchTelemetry(restartCtx, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("restarted WatchTelemetry failed: %v", err)
	}
	restartSeen := map[string]int{}
	restartDeadline := time.NewTimer(10 * time.Second)
	defer restartDeadline.Stop()
	for restartSeen["alpha-rest"] < 1 || restartSeen["zeta-api"] < 1 {
		select {
		case ev, ok := <-restartCh:
			if !ok {
				t.Fatalf("restarted telemetry channel closed early; seen=%v", restartSeen)
			}
			if !ev.Sample.Reachable {
				t.Fatalf("restarted watch unreachable sample for %s: %s", ev.Sample.Router, ev.Sample.LastError)
			}
			restartSeen[ev.Sample.Router]++
		case <-restartDeadline.C:
			t.Fatalf("timed out waiting for restarted telemetry samples; seen=%v", restartSeen)
		}
	}
	restartCancel()
	sessionMetricsWaitClosed(t, restartCh, 5*time.Second)
}

func TestSessionPollTelemetryOnceSortedAndEnriched(t *testing.T) {
	env := sessionMetricsStartLiveEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sess := env.open(t, ctx, "")
	defer sess.Close()

	first := sess.PollTelemetryOnce(ctx)
	if len(first) != 2 {
		t.Fatalf("first PollTelemetryOnce returned %d samples, want 2", len(first))
	}
	if first[0].Router != "alpha-rest" || first[0].InputName != "rest-live" ||
		first[1].Router != "zeta-api" || first[1].InputName != "api-live" {
		t.Fatalf("first samples not sorted by Router/InputName: %+v", first)
	}
	for _, sample := range first {
		if !sample.Reachable || sample.LastError != "" {
			t.Errorf("router %s: expected reachable first sample, got reachable=%v err=%q", sample.Router, sample.Reachable, sample.LastError)
		}
		if sample.Site != Site("lab") {
			t.Errorf("router %s: site=%q want lab", sample.Router, sample.Site)
		}
		if len(sample.InterfaceRates) == 0 {
			t.Errorf("router %s: expected enriched InterfaceRates on first sample", sample.Router)
		}
	}

	sessionMetricsSetAPITraffic(env.apiSrv, 600_000, 800_000)
	second := sess.PollTelemetryOnce(ctx)
	if len(second) != 2 {
		t.Fatalf("second PollTelemetryOnce returned %d samples, want 2", len(second))
	}
	if second[0].Router != "alpha-rest" || second[1].Router != "zeta-api" {
		t.Fatalf("second samples not sorted: %+v", second)
	}
	for _, sample := range second {
		if !sample.Reachable || sample.LastError != "" {
			t.Errorf("router %s: expected reachable second sample, got reachable=%v err=%q", sample.Router, sample.Reachable, sample.LastError)
		}
		if !sessionMetricsHasPositiveRate(sample.InterfaceRates) {
			t.Errorf("router %s: expected derived positive interface rates, got %+v", sample.Router, sample.InterfaceRates)
		}
	}

	store := sess.MetricsStore()
	if got := store.Routers(); len(got) != 2 || got[0] != "alpha-rest" || got[1] != "zeta-api" {
		t.Fatalf("MetricsStore.Routers() = %v, want [alpha-rest zeta-api]", got)
	}
	for _, router := range []string{"alpha-rest", "zeta-api"} {
		hist := store.History(router, 0)
		if len(hist) != 2 {
			t.Fatalf("router %s history len=%d, want 2", router, len(hist))
		}
		if !sessionMetricsHasPositiveRate(hist[1].InterfaceRates) {
			t.Errorf("router %s: stored second sample missing derived rates: %+v", router, hist[1].InterfaceRates)
		}
	}
}

func TestSessionWatchTelemetryMetricsIntervalOff(t *testing.T) {
	env := sessionMetricsStartLiveEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess := env.open(t, ctx, "off")
	defer sess.Close()

	ch, err := sess.WatchTelemetry(ctx, 0)
	if err != nil {
		t.Fatalf("WatchTelemetry error: %v", err)
	}
	select {
	case ev, ok := <-ch:
		if ok {
			t.Fatalf("expected closed channel when metrics_interval is off, got %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("telemetry channel did not close immediately when metrics_interval is off")
	}
	if got := env.apiSrv.loginCount.Load(); got != 0 {
		t.Fatalf("metrics_interval off dialed API router: loginCount=%d", got)
	}
	if got := env.restRec.total(); got != 0 {
		t.Fatalf("metrics_interval off dialed REST router: HTTP requests=%d", got)
	}
}
