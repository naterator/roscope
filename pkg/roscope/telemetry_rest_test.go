package roscope

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	restTelemetryTestServerName = "router.telemetry.test"
	restTelemetryTestUser       = "mon"
	restTelemetryTestPass       = "secret"
)

type restTelemetryTestPKI struct {
	tlsCert tls.Certificate
	caB64   string
}

func restTelemetryTestMakePKI(t *testing.T) restTelemetryTestPKI {
	t.Helper()
	now := time.Now().UTC()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "REST Telemetry Test CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(48 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	caB64, _, err := ImportCertBytes(caPEM)
	if err != nil {
		t.Fatal(err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: restTelemetryTestServerName},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(48 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		DNSNames:     []string{restTelemetryTestServerName},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	tlsCert, err := tls.X509KeyPair(leafPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return restTelemetryTestPKI{tlsCert: tlsCert, caB64: caB64}
}

func restTelemetryTestStartServer(t *testing.T, pki restTelemetryTestPKI, handler http.Handler) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var newConns atomic.Int32
	srv := httptest.NewUnstartedServer(handler)
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			newConns.Add(1)
		}
	}
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{pki.tlsCert},
		MinVersion:   tls.VersionTLS12,
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, &newConns
}

type restTelemetryTestRecorder struct {
	mu     sync.Mutex
	counts map[string]int
}

func newRestTelemetryTestRecorder() *restTelemetryTestRecorder {
	return &restTelemetryTestRecorder{counts: make(map[string]int)}
}

func (r *restTelemetryTestRecorder) record(path string) {
	r.mu.Lock()
	r.counts[path]++
	r.mu.Unlock()
}

func (r *restTelemetryTestRecorder) count(path string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.counts[path]
}

func (r *restTelemetryTestRecorder) total() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	total := 0
	for _, c := range r.counts {
		total += c
	}
	return total
}

func restTelemetryTestWriteJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func restTelemetryTestAuthorized(r *http.Request) bool {
	user, pass, ok := r.BasicAuth()
	return ok && user == restTelemetryTestUser && pass == restTelemetryTestPass
}

func restTelemetryTestNewSource(srv *httptest.Server, pki restTelemetryTestPKI, now time.Time, cred Credential) *routerOSRESTTelemetry {
	spec := InputSpec{
		Name:           "edge-rest",
		Type:           InputRouterOSREST,
		Router:         "edge-r1",
		Site:           Site("lab"),
		Address:        srv.URL,
		ServerName:     restTelemetryTestServerName,
		TLSCertB64:     pki.caB64,
		CredentialsRef: "env:REST_TELEMETRY_CRED",
	}
	return newRouterOSRESTTelemetry(spec, SessionInputOptions{
		Now: func() time.Time { return now },
		ResolveCredential: func(_ context.Context, ref string) (Credential, error) {
			if ref != spec.CredentialsRef {
				return Credential{}, errors.New("unexpected credentials_ref")
			}
			return cred, nil
		},
	})
}

func TestRESTTelemetryFullCollection(t *testing.T) {
	pki := restTelemetryTestMakePKI(t)
	rec := newRestTelemetryTestRecorder()
	now := time.Now().UTC().Truncate(time.Second)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r.URL.Path)
		if !restTelemetryTestAuthorized(r) {
			restTelemetryTestWriteJSON(w, http.StatusUnauthorized, `{"error":"unauthorized"}`)
			return
		}
		switch r.URL.Path {
		case restTelemetryPathResource:
			restTelemetryTestWriteJSON(w, http.StatusOK, `{
				".id": "*1",
				"architecture-name": "arm64",
				"board-name": "RB5009UG+S+",
				"version": "7.16.1 (stable)",
				"uptime": "2w3d4h5m6s",
				"cpu-count": 4,
				"cpu-frequency": "1400",
				"cpu-load": 7,
				"total-memory": 1073741824,
				"free-memory": "268435456",
				"total-hdd-space": 1073741824,
				"free-hdd-space": "805306368"
			}`)
		case restTelemetryPathCPU:
			restTelemetryTestWriteJSON(w, http.StatusOK, `[
				{"cpu": "1", "load": "12"},
				{"cpu": "0", "load": 5},
				{"cpu": 3, "load": "0"},
				{"cpu": "2", "load": 8}
			]`)
		case restTelemetryPathHealth:
			restTelemetryTestWriteJSON(w, http.StatusOK, `[
				{"name": "cpu-temperature", "value": "48", "type": "C"},
				{"name": "voltage", "value": 24.1, "type": "V"},
				{"name": "fan1-speed", "value": "1350", "type": "RPM"}
			]`)
		case restTelemetryPathInterfaces:
			restTelemetryTestWriteJSON(w, http.StatusOK, `[
				{
					".id": "*1",
					"name": "ether1",
					"type": "ether",
					"comment": "uplink",
					"running": true,
					"disabled": false,
					"rx-byte": "1000",
					"tx-byte": 2000,
					"rx-packet": 10,
					"tx-packet": "20",
					"rx-error": 1,
					"tx-error": "2",
					"rx-drop": "3",
					"tx-drop": 4
				},
				{
					".id": "*2",
					"name": "ether2",
					"type": "ether",
					"running": "false",
					"disabled": "true"
				}
			]`)
		case restTelemetryPathConntrack:
			restTelemetryTestWriteJSON(w, http.StatusOK, `{
				"active-connections": "123",
				"max-connections": 4096,
				"enabled": "true"
			}`)
		case restTelemetryPathWiFi:
			restTelemetryTestWriteJSON(w, http.StatusOK, `[
				{"interface": "wifi1", "signal-strength": "-58@6Mbps"},
				{"interface": "wifi1", "signal-strength": -62},
				{"interface": "wifi2", "signal": "-70"},
				{"interface": "wifi2"}
			]`)
		case restTelemetryPathWGPeers:
			restTelemetryTestWriteJSON(w, http.StatusOK, `[
				{
					"interface": "wg0",
					"public-key": "PUBKEY_SECRET_ONE",
					"preshared-key": "PSK_SECRET_ONE",
					"name": "laptop",
					"disabled": false,
					"last-handshake": "1m20s",
					"rx": 12345,
					"tx": "6789"
				},
				{
					"interface": "wg0",
					"public-key": "PUBKEY_SECRET_TWO",
					"preshared-key": "PSK_SECRET_TWO",
					"comment": "phone",
					"disabled": "true",
					"last-handshake": "never",
					"rx": "0",
					"tx": "0"
				}
			]`)
		default:
			http.NotFound(w, r)
		}
	})

	srv, newConns := restTelemetryTestStartServer(t, pki, handler)
	src := restTelemetryTestNewSource(srv, pki, now, Credential{Username: restTelemetryTestUser, Password: restTelemetryTestPass})
	if got := src.Spec().Name; got != "edge-rest" {
		t.Fatalf("Spec().Name = %q, want edge-rest", got)
	}

	sample := src.Poll(context.Background())
	if !sample.Reachable {
		t.Fatalf("expected reachable sample, got LastError=%q", sample.LastError)
	}
	if sample.LastError != "" {
		t.Fatalf("unexpected LastError: %q", sample.LastError)
	}
	if !sample.Timestamp.Equal(now) {
		t.Errorf("Timestamp = %v, want %v", sample.Timestamp, now)
	}
	if sample.InputName != "edge-rest" || sample.Router != "edge-r1" || sample.Site != Site("lab") {
		t.Errorf("identity fields mismatch: %+v", sample)
	}
	if sample.BoardName != "RB5009UG+S+" || sample.Version != "7.16.1 (stable)" || sample.Uptime != "2w3d4h5m6s" {
		t.Errorf("resource identity mismatch: board=%q version=%q uptime=%q", sample.BoardName, sample.Version, sample.Uptime)
	}
	if sample.CPUCount != 4 || sample.CPUFreqMHz != 1400 || sample.CPULoadPct != 7 {
		t.Errorf("cpu fields mismatch: count=%d freq=%d load=%d", sample.CPUCount, sample.CPUFreqMHz, sample.CPULoadPct)
	}
	if sample.MemTotal != 1073741824 || sample.MemFree != 268435456 || !restTelemetryTestAlmostEqual(sample.MemUsedPct, 75) {
		t.Errorf("memory mismatch: total=%d free=%d used=%.4f", sample.MemTotal, sample.MemFree, sample.MemUsedPct)
	}
	if sample.DiskTotal != 1073741824 || sample.DiskFree != 805306368 || !restTelemetryTestAlmostEqual(sample.DiskUsedPct, 25) {
		t.Errorf("disk mismatch: total=%d free=%d used=%.4f", sample.DiskTotal, sample.DiskFree, sample.DiskUsedPct)
	}
	wantCPU := []int{5, 12, 8, 0}
	if len(sample.PerCoreCPU) != len(wantCPU) {
		t.Fatalf("PerCoreCPU = %v, want %v", sample.PerCoreCPU, wantCPU)
	}
	for i := range wantCPU {
		if sample.PerCoreCPU[i] != wantCPU[i] {
			t.Errorf("PerCoreCPU = %v, want %v", sample.PerCoreCPU, wantCPU)
			break
		}
	}
	if sample.TempC == nil || *sample.TempC != 48 {
		t.Errorf("TempC = %v, want 48", sample.TempC)
	}
	if sample.VoltageV == nil || math.Abs(*sample.VoltageV-24.1) > 1e-9 {
		t.Errorf("VoltageV = %v, want 24.1", sample.VoltageV)
	}
	if sample.FanRPM == nil || *sample.FanRPM != 1350 {
		t.Errorf("FanRPM = %v, want 1350", sample.FanRPM)
	}
	if len(sample.Interfaces) != 2 {
		t.Fatalf("Interfaces len = %d, want 2", len(sample.Interfaces))
	}
	iface0 := sample.Interfaces[0]
	if iface0.Name != "ether1" || iface0.Type != "ether" || iface0.Comment != "uplink" || !iface0.Running || iface0.Disabled {
		t.Errorf("interface[0] identity mismatch: %+v", iface0)
	}
	if iface0.RXBytes != 1000 || iface0.TXBytes != 2000 || iface0.RXPackets != 10 || iface0.TXPackets != 20 ||
		iface0.RXErrors != 1 || iface0.TXErrors != 2 || iface0.RXDrops != 3 || iface0.TXDrops != 4 {
		t.Errorf("interface[0] counters mismatch: %+v", iface0)
	}
	iface1 := sample.Interfaces[1]
	if iface1.Name != "ether2" || iface1.Running || !iface1.Disabled || iface1.RXBytes != 0 {
		t.Errorf("interface[1] mismatch: %+v", iface1)
	}
	if !sample.ConntrackAvailable || sample.ConntrackActive != 123 || sample.ConntrackMax != 4096 {
		t.Errorf("conntrack mismatch: available=%v active=%d max=%d", sample.ConntrackAvailable, sample.ConntrackActive, sample.ConntrackMax)
	}
	if !sample.WiFiAvailable || sample.WiFiClients != 4 {
		t.Errorf("wifi mismatch: available=%v clients=%d", sample.WiFiAvailable, sample.WiFiClients)
	}
	if sample.WiFiByInterface["wifi1"] != 2 || sample.WiFiByInterface["wifi2"] != 2 || len(sample.WiFiByInterface) != 2 {
		t.Errorf("WiFiByInterface = %v, want wifi1=2 wifi2=2", sample.WiFiByInterface)
	}
	if sample.WiFiAvgSignalDBm == nil || *sample.WiFiAvgSignalDBm != -63 {
		t.Errorf("WiFiAvgSignalDBm = %v, want -63", sample.WiFiAvgSignalDBm)
	}
	if sample.WiFiMinSignalDBm == nil || *sample.WiFiMinSignalDBm != -70 {
		t.Errorf("WiFiMinSignalDBm = %v, want -70", sample.WiFiMinSignalDBm)
	}
	if !sample.WGAvailable || len(sample.WGPeers) != 2 {
		t.Fatalf("wireguard mismatch: available=%v peers=%d", sample.WGAvailable, len(sample.WGPeers))
	}
	peer0 := sample.WGPeers[0]
	if peer0.Interface != "wg0" || peer0.Name != "laptop" || peer0.Disabled || !peer0.HasHandshake ||
		peer0.LastHandshake != 80*time.Second || peer0.RXBytes != 12345 || peer0.TXBytes != 6789 {
		t.Errorf("wg peer[0] mismatch: %+v", peer0)
	}
	peer1 := sample.WGPeers[1]
	if peer1.Interface != "wg0" || peer1.Name != "phone" || !peer1.Disabled || peer1.HasHandshake ||
		peer1.LastHandshake != 0 || peer1.RXBytes != 0 || peer1.TXBytes != 0 {
		t.Errorf("wg peer[1] mismatch: %+v", peer1)
	}

	for _, path := range []string{
		restTelemetryPathResource, restTelemetryPathCPU, restTelemetryPathHealth,
		restTelemetryPathInterfaces, restTelemetryPathConntrack, restTelemetryPathWiFi, restTelemetryPathWGPeers,
	} {
		if rec.count(path) != 1 {
			t.Errorf("expected exactly 1 request to %s, got %d", path, rec.count(path))
		}
	}

	// Polling again must reuse the same keep-alive HTTP client/connection.
	for i := 0; i < 2; i++ {
		next := src.Poll(context.Background())
		if !next.Reachable || next.LastError != "" {
			t.Fatalf("poll %d failed: reachable=%v err=%q", i+2, next.Reachable, next.LastError)
		}
	}
	if got := newConns.Load(); got > 2 {
		t.Errorf("expected keep-alive connection reuse across polls, got %d connections for %d requests", got, rec.total())
	}
	if err := src.Close(); err != nil {
		t.Errorf("Close() error = %v", err)
	}
}

func TestRESTTelemetryOptionalNotFoundAndLegacyWirelessFallback(t *testing.T) {
	pki := restTelemetryTestMakePKI(t)
	rec := newRestTelemetryTestRecorder()
	now := time.Now().UTC().Truncate(time.Second)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r.URL.Path)
		if !restTelemetryTestAuthorized(r) {
			restTelemetryTestWriteJSON(w, http.StatusUnauthorized, `{}`)
			return
		}
		switch r.URL.Path {
		case restTelemetryPathResource:
			restTelemetryTestWriteJSON(w, http.StatusOK, `{
				"board-name": "hAP",
				"version": "7.15",
				"uptime": "1h",
				"cpu-count": "2",
				"cpu-frequency": "800",
				"cpu-load": "3",
				"total-memory": "1000",
				"free-memory": "500",
				"total-hdd-space": "2000",
				"free-hdd-space": "1500"
			}`)
		case restTelemetryPathCPU, restTelemetryPathConntrack, restTelemetryPathWiFi, restTelemetryPathWGPeers:
			restTelemetryTestWriteJSON(w, http.StatusNotFound, `{"error":"not found"}`)
		case restTelemetryPathHealth:
			restTelemetryTestWriteJSON(w, http.StatusBadRequest, `{"error":"no health"}`)
		case restTelemetryPathInterfaces:
			restTelemetryTestWriteJSON(w, http.StatusNotImplemented, `{"error":"not implemented"}`)
		case restTelemetryPathWireless:
			restTelemetryTestWriteJSON(w, http.StatusOK, `[
				{"interface": "wlan1", "signal-strength": "-64@54Mbps"},
				{"interface": "wlan1", "signal-strength": "-72"}
			]`)
		default:
			http.NotFound(w, r)
		}
	})

	srv, _ := restTelemetryTestStartServer(t, pki, handler)
	src := restTelemetryTestNewSource(srv, pki, now, Credential{Username: restTelemetryTestUser, Password: restTelemetryTestPass})

	for poll := 1; poll <= 2; poll++ {
		sample := src.Poll(context.Background())
		if !sample.Reachable {
			t.Fatalf("poll %d: expected reachable, got LastError=%q", poll, sample.LastError)
		}
		if sample.LastError != "" {
			t.Errorf("poll %d: unexpected LastError %q", poll, sample.LastError)
		}
		if sample.BoardName != "hAP" || sample.CPUCount != 2 {
			t.Errorf("poll %d: core resource not parsed: %+v", poll, sample)
		}
		if len(sample.PerCoreCPU) != 0 || sample.TempC != nil || sample.VoltageV != nil || sample.FanRPM != nil || len(sample.Interfaces) != 0 {
			t.Errorf("poll %d: optional 404/400/501 families should be absent: %+v", poll, sample)
		}
		if sample.ConntrackAvailable || sample.ConntrackActive != 0 || sample.ConntrackMax != 0 || sample.WGAvailable || len(sample.WGPeers) != 0 {
			t.Errorf("poll %d: optional 404 families should be unavailable: %+v", poll, sample)
		}
		if !sample.WiFiAvailable || sample.WiFiClients != 2 {
			t.Errorf("poll %d: legacy wireless fallback wifi mismatch: available=%v clients=%d", poll, sample.WiFiAvailable, sample.WiFiClients)
		}
		if sample.WiFiByInterface["wlan1"] != 2 || len(sample.WiFiByInterface) != 1 {
			t.Errorf("poll %d: WiFiByInterface = %v, want wlan1=2", poll, sample.WiFiByInterface)
		}
		if sample.WiFiAvgSignalDBm == nil || *sample.WiFiAvgSignalDBm != -68 {
			t.Errorf("poll %d: WiFiAvgSignalDBm = %v, want -68", poll, sample.WiFiAvgSignalDBm)
		}
		if sample.WiFiMinSignalDBm == nil || *sample.WiFiMinSignalDBm != -72 {
			t.Errorf("poll %d: WiFiMinSignalDBm = %v, want -72", poll, sample.WiFiMinSignalDBm)
		}
	}
	if got := rec.count(restTelemetryPathWiFi); got != 1 {
		t.Errorf("expected modern wifi endpoint attempted only once (fallback cached), got %d", got)
	}
	if got := rec.count(restTelemetryPathWireless); got != 2 {
		t.Errorf("expected legacy wireless endpoint requested on both polls, got %d", got)
	}
}

func TestRESTTelemetryLegacyWirelessFallbackOnBadRequest(t *testing.T) {
	pki := restTelemetryTestMakePKI(t)
	rec := newRestTelemetryTestRecorder()
	now := time.Now().UTC().Truncate(time.Second)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r.URL.Path)
		if !restTelemetryTestAuthorized(r) {
			restTelemetryTestWriteJSON(w, http.StatusUnauthorized, `{}`)
			return
		}
		switch r.URL.Path {
		case restTelemetryPathResource:
			restTelemetryTestWriteJSON(w, http.StatusOK, `{"board-name":"hAP","version":"7.15"}`)
		case restTelemetryPathWiFi:
			restTelemetryTestWriteJSON(w, http.StatusBadRequest, `{"error":"no such command prefix"}`)
		case restTelemetryPathWireless:
			restTelemetryTestWriteJSON(w, http.StatusOK, `[{"interface":"wlan1","signal-strength":"-66@54Mbps"}]`)
		default:
			restTelemetryTestWriteJSON(w, http.StatusNotFound, `{}`)
		}
	})

	srv, _ := restTelemetryTestStartServer(t, pki, handler)
	src := restTelemetryTestNewSource(srv, pki, now, Credential{Username: restTelemetryTestUser, Password: restTelemetryTestPass})

	for poll := 1; poll <= 2; poll++ {
		sample := src.Poll(context.Background())
		if !sample.Reachable {
			t.Fatalf("poll %d: expected reachable, got LastError=%q", poll, sample.LastError)
		}
		if !sample.WiFiAvailable || sample.WiFiClients != 1 {
			t.Fatalf("poll %d: wifi fallback mismatch: available=%v clients=%d", poll, sample.WiFiAvailable, sample.WiFiClients)
		}
		if sample.WiFiAvgSignalDBm == nil || *sample.WiFiAvgSignalDBm != -66 {
			t.Errorf("poll %d: WiFiAvgSignalDBm = %v, want -66", poll, sample.WiFiAvgSignalDBm)
		}
		if sample.WiFiMinSignalDBm == nil || *sample.WiFiMinSignalDBm != -66 {
			t.Errorf("poll %d: WiFiMinSignalDBm = %v, want -66", poll, sample.WiFiMinSignalDBm)
		}
	}
	if got := rec.count(restTelemetryPathWiFi); got != 1 {
		t.Errorf("expected modern wifi endpoint attempted once, got %d", got)
	}
	if got := rec.count(restTelemetryPathWireless); got != 2 {
		t.Errorf("expected legacy wireless endpoint requested twice, got %d", got)
	}
}

func TestRESTTelemetryAuthFailureBlocksRetries(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		wrongCred bool
	}{
		{name: "401", status: http.StatusUnauthorized, wrongCred: true},
		{name: "403", status: http.StatusForbidden, wrongCred: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pki := restTelemetryTestMakePKI(t)
			rec := newRestTelemetryTestRecorder()
			now := time.Now().UTC().Truncate(time.Second)

			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rec.record(r.URL.Path)
				if tc.status == http.StatusForbidden {
					restTelemetryTestWriteJSON(w, tc.status, `{"error":"forbidden"}`)
					return
				}
				if !restTelemetryTestAuthorized(r) {
					restTelemetryTestWriteJSON(w, tc.status, `{"error":"unauthorized"}`)
					return
				}
				restTelemetryTestWriteJSON(w, http.StatusOK, `{}`)
			})

			srv, _ := restTelemetryTestStartServer(t, pki, handler)
			cred := Credential{Username: restTelemetryTestUser, Password: restTelemetryTestPass}
			if tc.wrongCred {
				cred.Password = "wrong-password"
			}
			src := restTelemetryTestNewSource(srv, pki, now, cred)

			for poll := 1; poll <= 3; poll++ {
				sample := src.Poll(context.Background())
				if sample.Reachable {
					t.Fatalf("poll %d: expected unreachable sample on auth failure", poll)
				}
				if !strings.Contains(sample.LastError, "authentication failed") {
					t.Errorf("poll %d: LastError = %q, want authentication failed", poll, sample.LastError)
				}
				if got := rec.total(); got != 1 {
					t.Fatalf("poll %d: expected exactly 1 HTTP request before auth retries are blocked, got %d (counts=%v)", poll, got, rec.counts)
				}
			}
			if got := rec.count(restTelemetryPathResource); got != 1 {
				t.Errorf("expected core resource path requested once, got %d", got)
			}
		})
	}
}

func TestRESTTelemetryWireGuardKeysNeverStored(t *testing.T) {
	pki := restTelemetryTestMakePKI(t)
	now := time.Now().UTC().Truncate(time.Second)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !restTelemetryTestAuthorized(r) {
			restTelemetryTestWriteJSON(w, http.StatusUnauthorized, `{}`)
			return
		}
		switch r.URL.Path {
		case restTelemetryPathResource:
			restTelemetryTestWriteJSON(w, http.StatusOK, `{"board-name":"RB5009"}`)
		case restTelemetryPathWGPeers:
			restTelemetryTestWriteJSON(w, http.StatusOK, `[
				{
					"interface": "wg0",
					"public-key": "WG_PUBLIC_KEY_SECRET_ONE",
					"preshared-key": "WG_PRESHARED_SECRET_ONE",
					"comment": "laptop",
					"disabled": false,
					"last-handshake": "1m30s",
					"rx": "111",
					"tx": "222"
				},
				{
					"interface": "wg1",
					"public-key": "WG_PUBLIC_KEY_SECRET_TWO",
					"preshared-key": "WG_PRESHARED_SECRET_TWO",
					"name": "phone",
					"disabled": "true",
					"last-handshake": "2h5m3s",
					"rx": 333,
					"tx": 444
				}
			]`)
		default:
			restTelemetryTestWriteJSON(w, http.StatusNotFound, `{}`)
		}
	})

	srv, _ := restTelemetryTestStartServer(t, pki, handler)
	src := restTelemetryTestNewSource(srv, pki, now, Credential{Username: restTelemetryTestUser, Password: restTelemetryTestPass})

	sample := src.Poll(context.Background())
	if !sample.Reachable {
		t.Fatalf("expected reachable sample, got LastError=%q", sample.LastError)
	}
	if !sample.WGAvailable || len(sample.WGPeers) != 2 {
		t.Fatalf("wireguard peers mismatch: available=%v peers=%d", sample.WGAvailable, len(sample.WGPeers))
	}
	peer0 := sample.WGPeers[0]
	if peer0.Interface != "wg0" || peer0.Name != "laptop" || peer0.Disabled ||
		!peer0.HasHandshake || peer0.LastHandshake != 90*time.Second || peer0.RXBytes != 111 || peer0.TXBytes != 222 {
		t.Errorf("zero-value peer mismatch: %+v", peer0)
	}
	peer1 := sample.WGPeers[1]
	if peer1.Interface != "wg1" || peer1.Name != "phone" || !peer1.Disabled ||
		!peer1.HasHandshake || peer1.LastHandshake != (2*time.Hour+5*time.Minute+3*time.Second) || peer1.RXBytes != 333 || peer1.TXBytes != 444 {
		t.Errorf("second peer mismatch: %+v", peer1)
	}

	raw, err := json.Marshal(sample)
	if err != nil {
		t.Fatalf("json.Marshal(sample): %v", err)
	}
	serialized := string(raw)
	for _, forbidden := range []string{
		"WG_PUBLIC_KEY_SECRET_ONE", "WG_PUBLIC_KEY_SECRET_TWO",
		"WG_PRESHARED_SECRET_ONE", "WG_PRESHARED_SECRET_TWO",
		"public-key", "preshared-key",
	} {
		if strings.Contains(serialized, forbidden) {
			t.Errorf("serialized RouterTelemetrySample leaked forbidden WireGuard key material %q: %s", forbidden, serialized)
		}
	}
}

func restTelemetryTestAlmostEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}
