package roscope

import (
	"bufio"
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
	"math/big"
	"net"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	apiTelemetryTestCmdResource   = "/system/resource/print"
	apiTelemetryTestCmdCPU        = "/system/resource/cpu/print"
	apiTelemetryTestCmdHealth     = "/system/health/print"
	apiTelemetryTestCmdInterfaces = "/interface/print"
	apiTelemetryTestCmdConntrack  = "/ip/firewall/connection/tracking/print"
	apiTelemetryTestCmdWiFi       = "/interface/wifi/registration-table/print"
	apiTelemetryTestCmdWireless   = "/interface/wireless/registration-table/print"
	apiTelemetryTestCmdWG         = "/interface/wireguard/peers/print"
	apiTelemetryTestCmdLogin      = "/login"
)

type apiTelemetryTestPKI struct {
	caPEM   []byte
	tlsCert tls.Certificate
}

func apiTelemetryTestMakePKI(t *testing.T) apiTelemetryTestPKI {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "ROScope Telemetry Test CA"},
		NotBefore:             time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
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

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "router.telemetry.test"},
		NotBefore:    time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"router.telemetry.test"},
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
	return apiTelemetryTestPKI{caPEM: caPEM, tlsCert: tlsCert}
}

type apiTelemetryTestReply struct {
	rows  []map[string]string
	trap  bool
	fatal bool
}

type apiTelemetryTestServer struct {
	ln         net.Listener
	user, pass string

	mu          sync.Mutex
	replies     map[string]apiTelemetryTestReply
	dropNext    map[string]bool
	queryCounts map[string]int
	active      map[net.Conn]struct{}

	loginCount atomic.Int32
	connCount  atomic.Int32
	acceptDone chan struct{}
	wg         sync.WaitGroup
}

func apiTelemetryTestStartServer(t *testing.T, cert tls.Certificate, user, pass string, replies map[string]apiTelemetryTestReply) *apiTelemetryTestServer {
	t.Helper()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &apiTelemetryTestServer{
		ln:          ln,
		user:        user,
		pass:        pass,
		replies:     replies,
		dropNext:    make(map[string]bool),
		queryCounts: make(map[string]int),
		active:      make(map[net.Conn]struct{}),
		acceptDone:  make(chan struct{}),
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer close(s.acceptDone)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.connCount.Add(1)
			s.mu.Lock()
			s.active[c] = struct{}{}
			s.mu.Unlock()
			s.wg.Add(1)
			go func(c net.Conn) {
				defer s.wg.Done()
				defer func() {
					s.mu.Lock()
					delete(s.active, c)
					s.mu.Unlock()
				}()
				defer c.Close()
				s.handleConn(c)
			}(c)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-s.acceptDone
		s.dropActiveConns()
		s.wg.Wait()
	})
	return s
}

func (s *apiTelemetryTestServer) dropActiveConns() {
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.active))
	for c := range s.active {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (s *apiTelemetryTestServer) dropNextCommand(cmd string) {
	s.mu.Lock()
	s.dropNext[cmd] = true
	s.mu.Unlock()
}

func (s *apiTelemetryTestServer) queryCount(cmd string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queryCounts[cmd]
}

func apiTelemetryTestReadSentence(r *bufio.Reader) ([]string, error) {
	var words []string
	for {
		w, err := readAPIWord(r)
		if err != nil {
			return nil, err
		}
		if w == "" {
			if len(words) > 0 {
				return words, nil
			}
			continue
		}
		words = append(words, w)
	}
}

func apiTelemetryTestWriteSentence(w *bufio.Writer, words ...string) error {
	for _, word := range words {
		if err := writeAPIWord(w, word); err != nil {
			return err
		}
	}
	if err := w.WriteByte(0); err != nil {
		return err
	}
	return w.Flush()
}

func (s *apiTelemetryTestServer) handleConn(c net.Conn) {
	r := bufio.NewReader(c)
	w := bufio.NewWriter(c)
	authed := false
	for {
		words, err := apiTelemetryTestReadSentence(r)
		if err != nil {
			return
		}
		if len(words) == 0 {
			continue
		}
		cmd := words[0]
		attrs := make(map[string]string)
		tag := ""
		for _, word := range words[1:] {
			if strings.HasPrefix(word, ".tag=") {
				tag = strings.TrimPrefix(word, ".tag=")
				continue
			}
			if strings.HasPrefix(word, "=") {
				if k, v, ok := strings.Cut(word[1:], "="); ok {
					attrs[k] = v
				}
			}
		}

		if cmd == apiTelemetryTestCmdLogin {
			s.loginCount.Add(1)
			if attrs["name"] == s.user && attrs["password"] == s.pass {
				authed = true
				if err := apiTelemetryTestWriteSentence(w, "!done"); err != nil {
					return
				}
			} else {
				if err := apiTelemetryTestWriteSentence(w, "!trap", "=message=cannot log in"); err != nil {
					return
				}
				if err := apiTelemetryTestWriteSentence(w, "!done"); err != nil {
					return
				}
			}
			continue
		}
		if !authed {
			_ = apiTelemetryTestWriteSentence(w, "!trap", "=message=not logged in")
			_ = apiTelemetryTestWriteSentence(w, "!done")
			continue
		}

		s.mu.Lock()
		if s.dropNext[cmd] {
			delete(s.dropNext, cmd)
			s.mu.Unlock()
			return
		}
		s.queryCounts[cmd]++
		reply, ok := s.replies[cmd]
		s.mu.Unlock()
		if !ok {
			reply = apiTelemetryTestReply{trap: true}
		}
		if reply.fatal {
			if err := apiTelemetryTestWriteSentence(w, "!fatal", "=message=simulated fatal"); err != nil {
				return
			}
			return
		}
		for _, row := range reply.rows {
			out := []string{"!re"}
			if tag != "" {
				out = append(out, ".tag="+tag)
			}
			keys := make([]string, 0, len(row))
			for k := range row {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				out = append(out, "="+k+"="+row[k])
			}
			if err := apiTelemetryTestWriteSentence(w, out...); err != nil {
				return
			}
		}
		if reply.trap {
			out := []string{"!trap", "=message=simulated trap"}
			if tag != "" {
				out = append(out, ".tag="+tag)
			}
			if err := apiTelemetryTestWriteSentence(w, out...); err != nil {
				return
			}
		}
		done := []string{"!done"}
		if tag != "" {
			done = append(done, ".tag="+tag)
		}
		if err := apiTelemetryTestWriteSentence(w, done...); err != nil {
			return
		}
	}
}

func apiTelemetryTestFullReplies() map[string]apiTelemetryTestReply {
	return map[string]apiTelemetryTestReply{
		apiTelemetryTestCmdResource: {rows: []map[string]string{{
			"board-name":      "RB5009UG+S+",
			"version":         "7.16.2 (stable)",
			"uptime":          "1w2d03:04:05",
			"cpu-count":       "4",
			"cpu-frequency":   "1400",
			"cpu-load":        "17",
			"free-memory":     "4000000",
			"total-memory":    "16000000",
			"free-hdd-space":  "750000000",
			"total-hdd-space": "1000000000",
		}}},
		apiTelemetryTestCmdCPU: {rows: []map[string]string{
			{"cpu": "0", "load": "12"},
			{"cpu": "1", "load": "8"},
			{"cpu": "2", "load": "22"},
			{"cpu": "3", "load": "5"},
		}},
		apiTelemetryTestCmdHealth: {rows: []map[string]string{
			{"name": "temperature", "value": "41"},
			{"name": "cpu-temperature", "value": "47"},
			{"name": "voltage", "value": "24.1"},
			{"name": "fan1-speed", "value": "4320"},
		}},
		apiTelemetryTestCmdInterfaces: {rows: []map[string]string{
			{
				"name":      "ether1",
				"type":      "ether",
				"comment":   "uplink",
				"running":   "true",
				"disabled":  "false",
				"rx-byte":   "1000",
				"tx-byte":   "2000",
				"rx-packet": "10",
				"tx-packet": "20",
				"rx-error":  "1",
				"tx-error":  "2",
				"rx-drop":   "3",
				"tx-drop":   "4",
			},
			{
				"name":      "wg0",
				"type":      "wireguard",
				"running":   "true",
				"disabled":  "false",
				"rx-byte":   "5000",
				"tx-byte":   "6000",
				"rx-packet": "50",
				"tx-packet": "60",
			},
			{
				"name":     "ether2",
				"type":     "ether",
				"running":  "false",
				"disabled": "true",
			},
		}},
		apiTelemetryTestCmdConntrack: {rows: []map[string]string{
			{"total-entries": "1234", "max-entries": "65536"},
		}},
		apiTelemetryTestCmdWiFi: {rows: []map[string]string{
			{"interface": "wlan1", "signal": "-60"},
			{"interface": "wlan1", "signal": "-64@6Mbps"},
			{"interface": "wlan2", "signal": "-68"},
		}},
		apiTelemetryTestCmdWireless: {rows: []map[string]string{
			{"interface": "wlan0", "signal-strength": "-72@6Mbps"},
			{"interface": "wlan1", "signal-strength": "-66"},
		}},
		apiTelemetryTestCmdWG: {rows: []map[string]string{
			{
				"interface":      "wg0",
				"name":           "peer-jump",
				"disabled":       "false",
				"last-handshake": "1m30s",
				"rx":             "1234",
				"tx":             "5678",
				"public-key":     "SECRET_PUBLIC_KEY_A",
				"preshared-key":  "SECRET_PRESHARED_KEY_A",
			},
			{
				"interface":      "wg0",
				"comment":        "laptop-peer",
				"disabled":       "true",
				"last-handshake": "never",
				"rx":             "10",
				"tx":             "20",
				"public-key":     "SECRET_PUBLIC_KEY_B",
			},
		}},
	}
}

func apiTelemetryTestSpec(addr, caB64 string) InputSpec {
	return InputSpec{
		Name:           "edge-telemetry",
		Type:           InputRouterOSAPI,
		Router:         "edge",
		Site:           Site("lab"),
		Stream:         Stream("general"),
		Address:        addr,
		TLSCertB64:     caB64,
		ServerName:     "router.telemetry.test",
		CredentialsRef: "env:TELEMETRY_TEST_CRED",
	}
}

func apiTelemetryTestOptions(user, pass string, now time.Time) SessionInputOptions {
	return SessionInputOptions{
		Now: func() time.Time { return now },
		ResolveCredential: func(_ context.Context, ref string) (Credential, error) {
			if ref != "env:TELEMETRY_TEST_CRED" {
				return Credential{}, errors.New("unexpected credentials ref")
			}
			return Credential{Username: user, Password: pass}, nil
		},
	}
}

func TestAPITelemetryReusesSingleLogin(t *testing.T) {
	pki := apiTelemetryTestMakePKI(t)
	caB64, _, err := ImportCertBytes(pki.caPEM)
	if err != nil {
		t.Fatal(err)
	}
	srv := apiTelemetryTestStartServer(t, pki.tlsCert, "mon", "pw", apiTelemetryTestFullReplies())
	now := time.Now().UTC()
	spec := apiTelemetryTestSpec(srv.ln.Addr().String(), caB64)
	var src RouterTelemetrySource = newRouterOSAPITelemetry(spec, apiTelemetryTestOptions("mon", "pw", now))
	if got := src.Spec(); got.Name != spec.Name || got.Address != spec.Address || got.Router != spec.Router {
		t.Fatalf("Spec mismatch: %+v", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for i := 0; i < 3; i++ {
		sample := src.Poll(ctx)
		if !sample.Reachable {
			t.Fatalf("poll %d: expected reachable, got LastError=%q", i, sample.LastError)
		}
		if !sample.Timestamp.Equal(now) {
			t.Errorf("poll %d: timestamp=%v want %v", i, sample.Timestamp, now)
		}
		if sample.InputName != spec.Name || sample.Router != spec.Router || sample.Site != spec.Site {
			t.Errorf("poll %d: metadata mismatch: %+v", i, sample)
		}
		if len(sample.Interfaces) != 3 {
			t.Errorf("poll %d: interfaces=%d want 3", i, len(sample.Interfaces))
		}
	}

	if got := srv.loginCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 /login for 3 polls, got %d", got)
	}
	if got := srv.connCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 TCP connection for 3 polls, got %d", got)
	}
	if got := srv.queryCount(apiTelemetryTestCmdResource); got != 3 {
		t.Fatalf("expected 3 resource queries across 3 polls, got %d", got)
	}
	if got := srv.queryCount(apiTelemetryTestCmdWiFi); got != 3 {
		t.Fatalf("expected 3 wifi queries across 3 polls, got %d", got)
	}
	if got := srv.queryCount(apiTelemetryTestCmdWireless); got != 0 {
		t.Fatalf("expected no legacy wireless queries when modern path works, got %d", got)
	}
	if err := src.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := src.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
}

func TestAPITelemetryFullEndpointParsing(t *testing.T) {
	pki := apiTelemetryTestMakePKI(t)
	caB64, _, err := ImportCertBytes(pki.caPEM)
	if err != nil {
		t.Fatal(err)
	}
	srv := apiTelemetryTestStartServer(t, pki.tlsCert, "mon", "pw", apiTelemetryTestFullReplies())
	now := time.Now().UTC()
	spec := apiTelemetryTestSpec(srv.ln.Addr().String(), caB64)
	src := newRouterOSAPITelemetry(spec, apiTelemetryTestOptions("mon", "pw", now))
	defer src.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sample := src.Poll(ctx)
	if !sample.Reachable {
		t.Fatalf("expected reachable sample, got LastError=%q", sample.LastError)
	}
	if sample.LastError != "" {
		t.Errorf("expected empty LastError, got %q", sample.LastError)
	}
	if sample.BoardName != "RB5009UG+S+" || sample.Version != "7.16.2 (stable)" || sample.Uptime != "1w2d03:04:05" {
		t.Errorf("resource identity mismatch: %+v", sample)
	}
	if sample.CPUCount != 4 || sample.CPUFreqMHz != 1400 || sample.CPULoadPct != 17 {
		t.Errorf("CPU resource mismatch: count=%d freq=%d load=%d", sample.CPUCount, sample.CPUFreqMHz, sample.CPULoadPct)
	}
	if sample.MemTotal != 16_000_000 || sample.MemFree != 4_000_000 || sample.MemUsedPct != 75 {
		t.Errorf("memory mismatch: total=%d free=%d used=%.4f", sample.MemTotal, sample.MemFree, sample.MemUsedPct)
	}
	if sample.DiskTotal != 1_000_000_000 || sample.DiskFree != 750_000_000 || sample.DiskUsedPct != 25 {
		t.Errorf("disk mismatch: total=%d free=%d used=%.4f", sample.DiskTotal, sample.DiskFree, sample.DiskUsedPct)
	}
	if want := []int{12, 8, 22, 5}; !reflect.DeepEqual(sample.PerCoreCPU, want) {
		t.Errorf("PerCoreCPU=%v want %v", sample.PerCoreCPU, want)
	}
	if sample.TempC == nil || *sample.TempC != 41 {
		t.Errorf("TempC=%v want 41", sample.TempC)
	}
	if sample.VoltageV == nil || *sample.VoltageV != 24.1 {
		t.Errorf("VoltageV=%v want 24.1", sample.VoltageV)
	}
	if sample.FanRPM == nil || *sample.FanRPM != 4320 {
		t.Errorf("FanRPM=%v want 4320", sample.FanRPM)
	}

	if len(sample.Interfaces) != 3 {
		t.Fatalf("Interfaces=%d want 3", len(sample.Interfaces))
	}
	eth1 := sample.Interfaces[0]
	if eth1.Name != "ether1" || eth1.Type != "ether" || eth1.Comment != "uplink" || !eth1.Running || eth1.Disabled {
		t.Errorf("ether1 flags mismatch: %+v", eth1)
	}
	if eth1.RXBytes != 1000 || eth1.TXBytes != 2000 || eth1.RXPackets != 10 || eth1.TXPackets != 20 ||
		eth1.RXErrors != 1 || eth1.TXErrors != 2 || eth1.RXDrops != 3 || eth1.TXDrops != 4 {
		t.Errorf("ether1 counters mismatch: %+v", eth1)
	}
	eth2 := sample.Interfaces[2]
	if eth2.Name != "ether2" || eth2.Running || !eth2.Disabled {
		t.Errorf("ether2 flags mismatch: %+v", eth2)
	}

	if !sample.ConntrackAvailable || sample.ConntrackActive != 1234 || sample.ConntrackMax != 65536 {
		t.Errorf("conntrack mismatch: available=%v active=%d max=%d", sample.ConntrackAvailable, sample.ConntrackActive, sample.ConntrackMax)
	}

	if !sample.WiFiAvailable || sample.WiFiClients != 3 {
		t.Errorf("WiFi mismatch: available=%v clients=%d", sample.WiFiAvailable, sample.WiFiClients)
	}
	if sample.WiFiAvgSignalDBm == nil || *sample.WiFiAvgSignalDBm != -64 {
		t.Errorf("WiFiAvgSignalDBm=%v want -64", sample.WiFiAvgSignalDBm)
	}
	if sample.WiFiMinSignalDBm == nil || *sample.WiFiMinSignalDBm != -68 {
		t.Errorf("WiFiMinSignalDBm=%v want -68", sample.WiFiMinSignalDBm)
	}
	if want := map[string]int{"wlan1": 2, "wlan2": 1}; !reflect.DeepEqual(sample.WiFiByInterface, want) {
		t.Errorf("WiFiByInterface=%v want %v", sample.WiFiByInterface, want)
	}

	if !sample.WGAvailable || len(sample.WGPeers) != 2 {
		t.Fatalf("WireGuard mismatch: available=%v peers=%d", sample.WGAvailable, len(sample.WGPeers))
	}
	peer0 := sample.WGPeers[0]
	if peer0.Interface != "wg0" || peer0.Name != "peer-jump" || peer0.Disabled ||
		!peer0.HasHandshake || peer0.LastHandshake != 90*time.Second || peer0.RXBytes != 1234 || peer0.TXBytes != 5678 {
		t.Errorf("peer0 mismatch: %+v", peer0)
	}
	peer1 := sample.WGPeers[1]
	if peer1.Interface != "wg0" || peer1.Name != "laptop-peer" || !peer1.Disabled ||
		peer1.HasHandshake || peer1.LastHandshake != 0 || peer1.RXBytes != 10 || peer1.TXBytes != 20 {
		t.Errorf("peer1 mismatch: %+v", peer1)
	}

	encoded, err := json.Marshal(sample)
	if err != nil {
		t.Fatal(err)
	}
	jsonText := string(encoded)
	for _, forbidden := range []string{"SECRET_PUBLIC_KEY_A", "SECRET_PRESHARED_KEY_A", "SECRET_PUBLIC_KEY_B", "public-key", "preshared-key"} {
		if strings.Contains(jsonText, forbidden) {
			t.Fatalf("telemetry JSON leaked WireGuard key data %q: %s", forbidden, jsonText)
		}
	}

	if got := srv.loginCount.Load(); got != 1 {
		t.Fatalf("expected 1 login, got %d", got)
	}
	for _, cmd := range []string{
		apiTelemetryTestCmdResource,
		apiTelemetryTestCmdCPU,
		apiTelemetryTestCmdHealth,
		apiTelemetryTestCmdInterfaces,
		apiTelemetryTestCmdConntrack,
		apiTelemetryTestCmdWiFi,
		apiTelemetryTestCmdWG,
	} {
		if got := srv.queryCount(cmd); got != 1 {
			t.Errorf("query count for %s=%d want 1", cmd, got)
		}
	}
	if got := srv.queryCount(apiTelemetryTestCmdWireless); got != 0 {
		t.Errorf("legacy wireless query count=%d want 0", got)
	}
}

func TestAPITelemetryGracefulDegradationAndWirelessFallback(t *testing.T) {
	pki := apiTelemetryTestMakePKI(t)
	caB64, _, err := ImportCertBytes(pki.caPEM)
	if err != nil {
		t.Fatal(err)
	}
	replies := map[string]apiTelemetryTestReply{
		apiTelemetryTestCmdResource: {rows: []map[string]string{{
			"board-name": "hAP-ax",
			"version":    "7.16.2",
			"cpu-load":   "4",
		}}},
		apiTelemetryTestCmdCPU:        {trap: true},
		apiTelemetryTestCmdHealth:     {trap: true},
		apiTelemetryTestCmdInterfaces: {trap: true},
		apiTelemetryTestCmdConntrack:  {trap: true},
		apiTelemetryTestCmdWiFi:       {trap: true},
		apiTelemetryTestCmdWireless: {rows: []map[string]string{
			{"interface": "wlan0", "signal-strength": "-72@6Mbps"},
			{"interface": "wlan1", "signal-strength": "-66"},
		}},
		apiTelemetryTestCmdWG: {trap: true},
	}
	srv := apiTelemetryTestStartServer(t, pki.tlsCert, "mon", "pw", replies)
	now := time.Now().UTC()
	spec := apiTelemetryTestSpec(srv.ln.Addr().String(), caB64)
	src := newRouterOSAPITelemetry(spec, apiTelemetryTestOptions("mon", "pw", now))
	defer src.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for i := 0; i < 2; i++ {
		sample := src.Poll(ctx)
		if !sample.Reachable {
			t.Fatalf("poll %d: expected graceful reachable sample, got LastError=%q", i, sample.LastError)
		}
		if sample.BoardName != "hAP-ax" {
			t.Errorf("poll %d: board=%q", i, sample.BoardName)
		}
		if sample.TempC != nil || sample.VoltageV != nil || sample.FanRPM != nil {
			t.Errorf("poll %d: expected nil health sensors, got temp=%v voltage=%v fan=%v", i, sample.TempC, sample.VoltageV, sample.FanRPM)
		}
		if len(sample.PerCoreCPU) != 0 {
			t.Errorf("poll %d: expected no per-core CPU, got %v", i, sample.PerCoreCPU)
		}
		if len(sample.Interfaces) != 0 {
			t.Errorf("poll %d: expected no interfaces, got %v", i, sample.Interfaces)
		}
		if sample.ConntrackAvailable || sample.ConntrackActive != 0 || sample.ConntrackMax != 0 {
			t.Errorf("poll %d: expected conntrack unavailable: %+v", i, sample)
		}
		if sample.WGAvailable || len(sample.WGPeers) != 0 {
			t.Errorf("poll %d: expected WireGuard unavailable: %+v", i, sample)
		}
		if !sample.WiFiAvailable || sample.WiFiClients != 2 {
			t.Errorf("poll %d: WiFi mismatch available=%v clients=%d", i, sample.WiFiAvailable, sample.WiFiClients)
		}
		if sample.WiFiAvgSignalDBm == nil || *sample.WiFiAvgSignalDBm != -69 {
			t.Errorf("poll %d: WiFiAvgSignalDBm=%v want -69", i, sample.WiFiAvgSignalDBm)
		}
		if sample.WiFiMinSignalDBm == nil || *sample.WiFiMinSignalDBm != -72 {
			t.Errorf("poll %d: WiFiMinSignalDBm=%v want -72", i, sample.WiFiMinSignalDBm)
		}
		if want := map[string]int{"wlan0": 1, "wlan1": 1}; !reflect.DeepEqual(sample.WiFiByInterface, want) {
			t.Errorf("poll %d: WiFiByInterface=%v want %v", i, sample.WiFiByInterface, want)
		}
	}

	if got := srv.queryCount(apiTelemetryTestCmdWiFi); got != 1 {
		t.Fatalf("expected trapped modern wifi path queried only once, got %d", got)
	}
	if got := srv.queryCount(apiTelemetryTestCmdWireless); got != 2 {
		t.Fatalf("expected cached wireless fallback queried twice, got %d", got)
	}
	if got := srv.loginCount.Load(); got != 1 {
		t.Fatalf("expected persistent session with 1 login, got %d", got)
	}
}

func TestAPITelemetryLegacyHealthColumns(t *testing.T) {
	pki := apiTelemetryTestMakePKI(t)
	caB64, _, err := ImportCertBytes(pki.caPEM)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name     string
		rows     []map[string]string
		wantTemp float64
		wantVolt float64
		wantFan  int
	}{
		{
			name:     "all legacy columns",
			rows:     []map[string]string{{"temperature": "45", "cpu-temperature": "52", "voltage": "12.5", "fan-speed": "1900"}},
			wantTemp: 45,
			wantVolt: 12.5,
			wantFan:  1900,
		},
		{
			name:     "cpu-temperature fallback",
			rows:     []map[string]string{{"cpu-temperature": "51", "voltage": "24"}},
			wantTemp: 51,
			wantVolt: 24,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			replies := apiTelemetryTestFullReplies()
			replies[apiTelemetryTestCmdHealth] = apiTelemetryTestReply{rows: tc.rows}
			srv := apiTelemetryTestStartServer(t, pki.tlsCert, "mon", "pw", replies)
			now := time.Now().UTC()
			spec := apiTelemetryTestSpec(srv.ln.Addr().String(), caB64)
			src := newRouterOSAPITelemetry(spec, apiTelemetryTestOptions("mon", "pw", now))
			defer src.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			sample := src.Poll(ctx)
			if !sample.Reachable {
				t.Fatalf("expected reachable sample, got LastError=%q", sample.LastError)
			}
			if sample.TempC == nil || *sample.TempC != tc.wantTemp {
				t.Errorf("TempC=%v want %v", sample.TempC, tc.wantTemp)
			}
			if sample.VoltageV == nil || *sample.VoltageV != tc.wantVolt {
				t.Errorf("VoltageV=%v want %v", sample.VoltageV, tc.wantVolt)
			}
			if tc.wantFan > 0 {
				if sample.FanRPM == nil || *sample.FanRPM != tc.wantFan {
					t.Errorf("FanRPM=%v want %d", sample.FanRPM, tc.wantFan)
				}
			} else if sample.FanRPM != nil {
				t.Errorf("FanRPM=%v want nil", *sample.FanRPM)
			}
		})
	}
}

func TestAPITelemetryReconnectAfterTCPDrop(t *testing.T) {
	pki := apiTelemetryTestMakePKI(t)
	caB64, _, err := ImportCertBytes(pki.caPEM)
	if err != nil {
		t.Fatal(err)
	}
	srv := apiTelemetryTestStartServer(t, pki.tlsCert, "mon", "pw", apiTelemetryTestFullReplies())
	now := time.Now().UTC()
	spec := apiTelemetryTestSpec(srv.ln.Addr().String(), caB64)
	src := newRouterOSAPITelemetry(spec, apiTelemetryTestOptions("mon", "pw", now))
	defer src.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sample := src.Poll(ctx)
	if !sample.Reachable {
		t.Fatalf("initial poll failed: %q", sample.LastError)
	}
	if got := srv.loginCount.Load(); got != 1 {
		t.Fatalf("initial login count=%d want 1", got)
	}
	if got := srv.connCount.Load(); got != 1 {
		t.Fatalf("initial connection count=%d want 1", got)
	}

	// Drop the idle persistent connection; the next Poll must reconnect cleanly.
	srv.dropActiveConns()
	sample = src.Poll(ctx)
	if !sample.Reachable {
		t.Fatalf("poll after idle drop failed: %q", sample.LastError)
	}
	if len(sample.Interfaces) != 3 {
		t.Errorf("poll after idle drop: interfaces=%d want 3", len(sample.Interfaces))
	}
	if got := srv.loginCount.Load(); got != 2 {
		t.Fatalf("login count after idle drop=%d want 2", got)
	}
	if got := srv.connCount.Load(); got != 2 {
		t.Fatalf("connection count after idle drop=%d want 2", got)
	}

	// Drop mid-poll on an optional endpoint; Poll should reconnect and finish.
	srv.dropNextCommand(apiTelemetryTestCmdInterfaces)
	sample = src.Poll(ctx)
	if !sample.Reachable {
		t.Fatalf("poll after mid-poll drop failed: %q", sample.LastError)
	}
	if len(sample.Interfaces) != 3 {
		t.Errorf("poll after mid-poll drop: interfaces=%d want 3", len(sample.Interfaces))
	}
	if got := srv.loginCount.Load(); got != 3 {
		t.Fatalf("login count after mid-poll drop=%d want 3", got)
	}
	if got := srv.connCount.Load(); got != 3 {
		t.Fatalf("connection count after mid-poll drop=%d want 3", got)
	}
}

func TestAPITelemetryAuthFailureStopsRetrying(t *testing.T) {
	pki := apiTelemetryTestMakePKI(t)
	caB64, _, err := ImportCertBytes(pki.caPEM)
	if err != nil {
		t.Fatal(err)
	}
	srv := apiTelemetryTestStartServer(t, pki.tlsCert, "mon", "correct", apiTelemetryTestFullReplies())
	now := time.Now().UTC()
	spec := apiTelemetryTestSpec(srv.ln.Addr().String(), caB64)
	src := newRouterOSAPITelemetry(spec, apiTelemetryTestOptions("mon", "wrong", now))
	defer src.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for i := 0; i < 3; i++ {
		sample := src.Poll(ctx)
		if sample.Reachable {
			t.Fatalf("poll %d: expected auth failure to remain unreachable", i)
		}
		if !strings.Contains(sample.LastError, "authentication failed") {
			t.Fatalf("poll %d: LastError=%q want authentication failed", i, sample.LastError)
		}
	}
	if got := srv.loginCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 login attempt before auth stop, got %d", got)
	}
	if got := srv.connCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 connection attempt before auth stop, got %d", got)
	}
}

func TestAPITelemetryFatalErrorReportsUnreachable(t *testing.T) {
	pki := apiTelemetryTestMakePKI(t)
	caB64, _, err := ImportCertBytes(pki.caPEM)
	if err != nil {
		t.Fatal(err)
	}
	replies := apiTelemetryTestFullReplies()
	replies[apiTelemetryTestCmdResource] = apiTelemetryTestReply{fatal: true}
	srv := apiTelemetryTestStartServer(t, pki.tlsCert, "mon", "pw", replies)
	now := time.Now().UTC()
	spec := apiTelemetryTestSpec(srv.ln.Addr().String(), caB64)
	src := newRouterOSAPITelemetry(spec, apiTelemetryTestOptions("mon", "pw", now))
	defer src.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sample := src.Poll(ctx)
	if sample.Reachable {
		t.Fatal("expected fatal resource reply to be unreachable")
	}
	if !strings.Contains(sample.LastError, "fatal") {
		t.Fatalf("LastError=%q want fatal error", sample.LastError)
	}
	if got := srv.loginCount.Load(); got != 2 {
		t.Fatalf("expected one immediate reconnect retry (2 logins), got %d", got)
	}
}
