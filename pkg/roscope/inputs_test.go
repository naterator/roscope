package roscope_test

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
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/naterator/roscope/pkg/roscope"
)

type testPKI struct {
	caCert   *x509.Certificate
	caPEM    []byte
	leafCert *x509.Certificate
	leafPEM  []byte
	leafKey  *ecdsa.PrivateKey
	tlsCert  tls.Certificate
}

func makeTestPKI(t *testing.T, cn string, ips []net.IP, dnsNames []string) testPKI {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: cn + " Root CA"},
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
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  ips,
		DNSNames:     dnsNames,
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leafCert, err := x509.ParseCertificate(leafDER)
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
	return testPKI{
		caCert: caCert, caPEM: caPEM,
		leafCert: leafCert, leafPEM: leafPEM,
		leafKey: leafKey, tlsCert: tlsCert,
	}
}

func TestImportCertAndPrivateKeyRejection(t *testing.T) {
	pki := makeTestPKI(t, "edge-a.example.net", []net.IP{net.ParseIP("127.0.0.1")}, []string{"edge-a.example.net"})

	// PEM root CA import
	b64, certs, err := roscope.ImportCertBytes(pki.caPEM)
	if err != nil || len(certs) != 1 || b64 == "" {
		t.Fatalf("PEM CA import failed: %v len=%d", err, len(certs))
	}
	// PEM chain import (leaf + CA)
	chain := append(append([]byte(nil), pki.leafPEM...), pki.caPEM...)
	chainB64, chainCerts, err := roscope.ImportCertBytes(chain)
	if err != nil || len(chainCerts) != 2 || chainB64 == "" {
		t.Fatalf("PEM chain import failed: %v len=%d", err, len(chainCerts))
	}
	// Raw DER import
	derB64, derCerts, err := roscope.ImportCertBytes(pki.leafCert.Raw)
	if err != nil || len(derCerts) != 1 || derB64 == "" {
		t.Fatalf("DER import failed: %v", err)
	}
	// Private key must be rejected!
	keyDER, _ := x509.MarshalECPrivateKey(pki.leafKey)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	combined := append(append([]byte(nil), pki.caPEM...), keyPEM...)
	if _, _, err := roscope.ImportCertBytes(combined); !errors.Is(err, roscope.ErrInvalidOption) {
		t.Fatalf("expected ErrInvalidOption when importing private key, got %v", err)
	}
	// Corrupt base64 rejected on decode
	if _, err := roscope.DecodeImportedCerts("not-valid-base64!!!"); !errors.Is(err, roscope.ErrInvalidOption) {
		t.Fatalf("expected invalid base64 rejection, got %v", err)
	}
}

func TestCredentialResolver(t *testing.T) {
	ctx := context.Background()
	if err := roscope.ValidateCredentialRef("admin:secret"); !errors.Is(err, roscope.ErrInvalidOption) {
		t.Fatalf("expected plaintext credential rejection, got %v", err)
	}
	cred, err := roscope.ResolveCredentialWithEnv(ctx, "env:ROS_CRED", func(k string) string {
		if k == "ROS_CRED" {
			return "logreader:pass:with:colons"
		}
		return ""
	})
	if err != nil || cred.Username != "logreader" || cred.Password != "pass:with:colons" {
		t.Fatalf("env credential mismatch: %+v %v", cred, err)
	}

	dir := t.TempDir()
	if runtime.GOOS != "windows" {
		insecure := filepath.Join(dir, "open.cred")
		if err := os.WriteFile(insecure, []byte("u:p\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := roscope.ResolveCredentialWithEnv(ctx, "file:"+insecure, nil); !errors.Is(err, roscope.ErrInvalidOption) {
			t.Fatalf("expected permission check failure on 0644 file, got %v", err)
		}
	}
	secure := filepath.Join(dir, "priv.cred")
	if err := os.WriteFile(secure, []byte("username=mon\npassword=secret123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cred, err = roscope.ResolveCredentialWithEnv(ctx, "file:"+secure, nil)
	if err != nil || cred.Username != "mon" || cred.Password != "secret123" {
		t.Fatalf("file credential mismatch: %+v %v", cred, err)
	}
}

// Mock RouterOS API-SSL server supporting /login, /log/print, and =follow=.
type mockRouterOSServer struct {
	ln         net.Listener
	user, pass string
	mu         sync.Mutex
	records    []map[string]string
	liveCh     chan map[string]string
	loginCount atomic.Int32
	wg         sync.WaitGroup
}

func startMockRouterOSAPI(t *testing.T, tlsCert tls.Certificate, user, pass string, initial []map[string]string) *mockRouterOSServer {
	t.Helper()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{tlsCert},
		MinVersion:   tls.VersionTLS12,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &mockRouterOSServer{
		ln:      ln,
		user:    user,
		pass:    pass,
		records: initial,
		liveCh:  make(chan map[string]string, 16),
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func(c net.Conn) {
				defer s.wg.Done()
				defer c.Close()
				s.handleConn(c)
			}(conn)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		close(s.liveCh)
		s.wg.Wait()
	})
	return s
}

func (s *mockRouterOSServer) handleConn(c net.Conn) {
	r := bufio.NewReader(c)
	w := bufio.NewWriter(c)
	readSentence := func() ([]string, error) {
		var words []string
		for {
			b, err := r.ReadByte()
			if err != nil {
				return nil, err
			}
			length := int(b)
			if b&0x80 != 0 {
				b2, err := r.ReadByte()
				if err != nil {
					return nil, err
				}
				length = (int(b&^0xC0) << 8) | int(b2)
			}
			if length == 0 {
				if len(words) > 0 {
					return words, nil
				}
				continue
			}
			buf := make([]byte, length)
			if _, err := r.Read(buf); err != nil {
				return nil, err
			}
			words = append(words, string(buf))
		}
	}
	writeSentence := func(words ...string) error {
		for _, word := range words {
			n := len(word)
			if n < 0x80 {
				_ = w.WriteByte(byte(n))
			} else {
				v := n | 0x8000
				_, _ = w.Write([]byte{byte(v >> 8), byte(v)})
			}
			_, _ = w.WriteString(word)
		}
		_ = w.WriteByte(0)
		return w.Flush()
	}

	authed := false
	for {
		words, err := readSentence()
		if err != nil {
			return
		}
		cmd := words[0]
		attrs := map[string]string{}
		tag := ""
		for _, word := range words[1:] {
			if strings.HasPrefix(word, ".tag=") {
				tag = strings.TrimPrefix(word, ".tag=")
			} else if strings.HasPrefix(word, "=") {
				k, v, _ := strings.Cut(word[1:], "=")
				attrs[k] = v
			}
		}
		switch cmd {
		case "/login":
			s.loginCount.Add(1)
			if attrs["name"] == s.user && attrs["password"] == s.pass {
				authed = true
				_ = writeSentence("!done")
			} else {
				_ = writeSentence("!trap", "=message=cannot log in")
				_ = writeSentence("!done")
			}
		case "/log/print":
			if !authed {
				_ = writeSentence("!trap", "=message=not logged in")
				return
			}
			_, follow := attrs["follow"]
			_, followOnly := attrs["follow-only"]
			if !followOnly {
				s.mu.Lock()
				recs := append([]map[string]string(nil), s.records...)
				s.mu.Unlock()
				for _, rec := range recs {
					out := []string{"!re"}
					if tag != "" {
						out = append(out, ".tag="+tag)
					}
					for k, v := range rec {
						out = append(out, "="+k+"="+v)
					}
					if err := writeSentence(out...); err != nil {
						return
					}
				}
			}
			if follow || followOnly {
				for rec := range s.liveCh {
					out := []string{"!re"}
					if tag != "" {
						out = append(out, ".tag="+tag)
					}
					for k, v := range rec {
						out = append(out, "="+k+"="+v)
					}
					if err := writeSentence(out...); err != nil {
						return
					}
				}
			}
			done := []string{"!done"}
			if tag != "" {
				done = append(done, ".tag="+tag)
			}
			_ = writeSentence(done...)
		case "/cancel":
			return
		}
	}
}

func TestMultiRouterLiveAPIAndMixedFileInputs(t *testing.T) {
	pkiA := makeTestPKI(t, "edge-a.example.net", []net.IP{net.ParseIP("127.0.0.1")}, []string{"edge-a.example.net"})
	pkiB := makeTestPKI(t, "edge-b.example.net", []net.IP{net.ParseIP("127.0.0.1")}, []string{"edge-b.example.net"})
	pkiREST := makeTestPKI(t, "edge-c.example.net", []net.IP{net.ParseIP("127.0.0.1")}, []string{"edge-c.example.net"})

	caAB64, _, err := roscope.ImportCertBytes(pkiA.caPEM)
	if err != nil {
		t.Fatal(err)
	}
	// Pin leaf cert directly for router B to verify leaf pinning!
	leafBB64, _, err := roscope.ImportCertBytes(pkiB.leafPEM)
	if err != nil {
		t.Fatal(err)
	}
	caRESTB64, _, err := roscope.ImportCertBytes(pkiREST.caPEM)
	if err != nil {
		t.Fatal(err)
	}

	srvA := startMockRouterOSAPI(t, pkiA.tlsCert, "mon", "pwA", []map[string]string{
		{".id": "*1", "time": "2026-12-20 14:00:01", "topics": "system,warning", "message": "edge-a fan warning"},
	})
	srvB := startMockRouterOSAPI(t, pkiB.tlsCert, "mon", "pwB", []map[string]string{
		{".id": "*10", "time": "2026-12-20 14:00:02", "topics": "interface,info", "message": "ether1 link up"},
	})

	// Mock HTTPS REST router C with its own private CA.
	restSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "mon" || p != "pwC" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]string{
			{".id": "*20", "time": "dec/20/2026 14:00:03", "topics": "system,error", "message": "edge-c rest failure"},
		})
	}))
	restSrv.TLS = &tls.Config{Certificates: []tls.Certificate{pkiREST.tlsCert}, MinVersion: tls.VersionTLS12}
	restSrv.StartTLS()
	defer restSrv.Close()

	// Local raw RouterOS log file + syslog-prefixed file!
	dir := t.TempDir()
	rawFile := filepath.Join(dir, "disk.txt")
	if err := os.WriteFile(rawFile, []byte("2026-12-20 14:00:04 system,info raw file line\ndec/20 14:00:05 wireguard,info raw mmm-dd line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	syslogFile := filepath.Join(dir, "core.log")
	if err := os.WriteFile(syslogFile, []byte("2026-12-20T14:00:06Z source=192.0.2.1 host=core.example tag=system,warning  syslog line\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	policy := fmt.Sprintf(`
version: 1
log_dir: %q
clock_skew: 5s
header: '^(?P<timestamp>\S+)(?:\s+received=(?P<received>\S+))?\s+source=(?P<source_ip>\S+)\s+host=(?P<reported_host>\S+)\s+tag=(?P<topics>\S+)(?:\s+(?P<message>.*))?$'
default_stream: general
streams: [{name: general}]
routers:
  - {name: core, site: lab, source_ip: 192.0.2.1, hostname: core.example}
inputs:
  - name: edge-a-live
    type: routeros-api
    router: edge-a
    site: lab
    stream: general
    address: %q
    tls_cert_b64: %q
    server_name: edge-a.example.net
    credentials_ref: env:CRED_A
    recent_entries: 50
  - name: edge-b-live
    type: routeros-api
    router: edge-b
    site: lab
    stream: general
    address: %q
    tls_cert_b64: %q
    server_name: edge-b.example.net
    credentials_ref: env:CRED_B
    recent_entries: 50
  - name: edge-c-rest
    type: routeros-rest
    router: edge-c
    site: lab
    stream: general
    address: %q
    tls_cert_b64: %q
    server_name: edge-c.example.net
    credentials_ref: env:CRED_C
  - name: raw-disk
    type: file
    router: edge-d
    site: lab
    stream: general
    path: %q
    format: raw
  - name: core-syslog
    type: file
    site: lab
    stream: general
    path: core.log
    format: auto
skip_topics: [info, warning, error, critical, debug]
levels:
  - {level: ERROR, when: {topics: [error]}}
  - {level: WARN, when: {topics: [warning]}}
  - {level: INFO}
severity_filters:
  - {name: warn, levels: [WARN, ERROR]}
rules:
  - {id: keep, disposition: show}
`, dir, srvA.ln.Addr().String(), caAB64, srvB.ln.Addr().String(), leafBB64, restSrv.URL, caRESTB64, rawFile)

	cfg, err := roscope.ParseConfig([]byte(policy))
	if err != nil {
		t.Fatalf("ParseConfig failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	creds := func(_ context.Context, ref string) (roscope.Credential, error) {
		switch ref {
		case "env:CRED_A":
			return roscope.Credential{Username: "mon", Password: "pwA"}, nil
		case "env:CRED_B":
			return roscope.Credential{Username: "mon", Password: "pwB"}, nil
		case "env:CRED_C":
			return roscope.Credential{Username: "mon", Password: "pwC"}, nil
		default:
			return roscope.Credential{}, errors.New("unknown ref")
		}
	}

	sess, err := roscope.Open(ctx, roscope.Options{
		Config:            cfg,
		ResolveCredential: creds,
		Now:               func() time.Time { return time.Date(2026, 12, 20, 14, 1, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// All 5 inputs merged chronologically (6 entries total).
	res, err := sess.History(ctx, roscope.Filter{})
	if err != nil {
		t.Fatalf("History failed: %v", err)
	}
	if len(res.Rows) != 6 {
		t.Fatalf("expected 6 merged rows across API-SSL, REST, raw file, and syslog file, got %d (diags=%+v)", len(res.Rows), res.Diagnostics)
	}
	wantRouters := []string{"edge-a", "edge-b", "edge-c", "edge-d", "edge-d", "core"}
	for i, want := range wantRouters {
		if res.Rows[i].Entry.Router != want {
			t.Errorf("row %d router=%q want %q (msg=%q)", i, res.Rows[i].Entry.Router, want, res.Rows[i].Summary)
		}
	}

	// Source filtering: --source api returns only the 3 live routers.
	apiRes, err := sess.History(ctx, roscope.Filter{Source: "api"})
	if err != nil || len(apiRes.Rows) != 3 {
		t.Fatalf("--source api expected 3 rows, got %d err=%v", len(apiRes.Rows), err)
	}
	// Source filtering: --source file returns only the 3 file rows.
	fileRes, err := sess.History(ctx, roscope.Filter{Source: "file"})
	if err != nil || len(fileRes.Rows) != 3 {
		t.Fatalf("--source file expected 3 rows, got %d err=%v", len(fileRes.Rows), err)
	}

	// Wrong-CA rejection test: configure router A with router B's CA -> must fail TLS verification!
	wrongCAPolicy := strings.Replace(policy, caAB64, caRESTB64, 1)
	wrongCfg, err := roscope.ParseConfig([]byte(wrongCAPolicy))
	if err != nil {
		t.Fatal(err)
	}
	wrongSess, err := roscope.Open(ctx, roscope.Options{Config: wrongCfg, ResolveCredential: creds})
	if err != nil {
		t.Fatal(err)
	}
	defer wrongSess.Close()
	wrongRes, err := wrongSess.History(ctx, roscope.Filter{Input: "edge-a-live"})
	if err != nil {
		t.Fatal(err)
	}
	if len(wrongRes.Rows) != 0 || len(wrongRes.Diagnostics) == 0 {
		t.Fatalf("expected TLS verification rejection for wrong CA, got rows=%d diags=%+v", len(wrongRes.Rows), wrongRes.Diagnostics)
	}

	// Auth failure loop protection: wrong password must fail once and NOT hammer /login.
	badCreds := func(_ context.Context, _ string) (roscope.Credential, error) {
		return roscope.Credential{Username: "mon", Password: "wrong"}, nil
	}
	beforeLogins := srvA.loginCount.Load()
	authSess, err := roscope.Open(ctx, roscope.Options{Config: cfg, ResolveCredential: badCreds})
	if err != nil {
		t.Fatal(err)
	}
	defer authSess.Close()
	watchCtx, watchCancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer watchCancel()
	ch, err := authSess.Watch(watchCtx, roscope.Filter{Input: "edge-a-live"}, false)
	if err != nil {
		t.Fatal(err)
	}
	var sawAuthDiag bool
	for ev := range ch {
		if ev.Diagnostic != nil && ev.Diagnostic.Kind == "auth" {
			sawAuthDiag = true
		}
	}
	if !sawAuthDiag {
		t.Fatal("expected auth diagnostic on bad credentials")
	}
	if delta := srvA.loginCount.Load() - beforeLogins; delta != 1 {
		t.Fatalf("expected exactly 1 login attempt before stopping on auth failure, got %d", delta)
	}

	// Live streaming follow test on edge-a.
	liveCtx, liveCancel := context.WithTimeout(ctx, 3*time.Second)
	defer liveCancel()
	liveCh, err := sess.Watch(liveCtx, roscope.Filter{Input: "edge-a-live"}, true)
	if err != nil {
		t.Fatal(err)
	}
	srvA.liveCh <- map[string]string{".id": "*2", "time": "2026-12-20 14:00:10", "topics": "system,warning", "message": "live streamed event"}
	select {
	case ev := <-liveCh:
		if ev.Row == nil || !strings.Contains(ev.Row.Summary, "live streamed event") {
			t.Fatalf("unexpected live event: %+v", ev)
		}
	case <-liveCtx.Done():
		t.Fatal("timed out waiting for live RouterOS API-SSL event")
	}
}

func apiInputTestPolicy(address, caB64 string) string {
	return fmt.Sprintf(`
version: 1
clock_skew: 5s
header: '^(?P<timestamp>\S+)(?:\s+received=(?P<received>\S+))?\s+source=(?P<source_ip>\S+)\s+host=(?P<reported_host>\S+)\s+tag=(?P<topics>\S+)(?:\s+(?P<message>.*))?$'
default_stream: general
streams: [{name: general}]
routers:
  - {name: edge-a, site: lab, source_ip: 192.0.2.1, hostname: edge-a.example.net}
inputs:
  - name: edge-a-live
    type: routeros-api
    router: edge-a
    site: lab
    stream: general
    address: %q
    tls_cert_b64: %q
    server_name: edge-a.example.net
    credentials_ref: env:CRED_A
    recent_entries: 50
skip_topics: [info, warning, error, critical, debug]
levels:
  - {level: ERROR, when: {topics: [error]}}
  - {level: WARN, when: {topics: [warning]}}
  - {level: INFO}
rules:
  - {id: integrity, when: {is: {malformed: 'true'}}, disposition: flag, level: FLAG, reason: 'Check record: ${identity_flags}'}
  - {id: visible, disposition: show, reason: Shown by default}
`, address, caB64)
}

func restInputTestPolicy(address, caB64 string) string {
	return fmt.Sprintf(`
version: 1
clock_skew: 5s
header: '^(?P<timestamp>\S+)(?:\s+received=(?P<received>\S+))?\s+source=(?P<source_ip>\S+)\s+host=(?P<reported_host>\S+)\s+tag=(?P<topics>\S+)(?:\s+(?P<message>.*))?$'
default_stream: general
streams: [{name: general}]
routers:
  - {name: edge-c, site: lab, source_ip: 192.0.2.3, hostname: edge-c.example.net}
inputs:
  - name: edge-c-rest
    type: routeros-rest
    router: edge-c
    site: lab
    stream: general
    address: %q
    tls_cert_b64: %q
    server_name: edge-c.example.net
    credentials_ref: env:CRED_C
    recent_entries: 50
    poll_interval: 50ms
skip_topics: [info, warning, error, critical, debug]
levels:
  - {level: ERROR, when: {topics: [error]}}
  - {level: WARN, when: {topics: [warning]}}
  - {level: INFO}
rules:
  - {id: integrity, when: {is: {malformed: 'true'}}, disposition: flag, level: FLAG, reason: 'Check record: ${identity_flags}'}
  - {id: visible, disposition: show, reason: Shown by default}
`, address, caB64)
}

func TestRouterOSAPIWatchIgnoresDeadAndEmptyLogSentences(t *testing.T) {
	pki := makeTestPKI(t, "edge-a.example.net", []net.IP{net.ParseIP("127.0.0.1")}, []string{"edge-a.example.net"})
	caB64, _, err := roscope.ImportCertBytes(pki.caPEM)
	if err != nil {
		t.Fatal(err)
	}
	srv := startMockRouterOSAPI(t, pki.tlsCert, "mon", "pwA", nil)

	cfg, err := roscope.ParseConfig([]byte(apiInputTestPolicy(srv.ln.Addr().String(), caB64)))
	if err != nil {
		t.Fatalf("ParseConfig failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := roscope.Open(ctx, roscope.Options{
		Config: cfg,
		Now:    func() time.Time { return time.Date(2026, 12, 20, 14, 1, 0, 0, time.UTC) },
		ResolveCredential: func(_ context.Context, _ string) (roscope.Credential, error) {
			return roscope.Credential{Username: "mon", Password: "pwA"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	ch, err := sess.Watch(ctx, roscope.Filter{Input: "edge-a-live"}, true)
	if err != nil {
		t.Fatal(err)
	}

	// Interleave eviction notices, metadata-only/control sentences, a deleted
	// seen ID, and real log records (including one with empty message but valid time/topics).
	live := []map[string]string{
		{".id": "*1", ".dead": "yes"},
		{".id": "*2", ".dead": "true"},
		{".id": "*3"},
		{".section": "1"},
		{".id": "*10", "time": "2026-12-20 14:00:10", "topics": "system,warning", "message": "first valid line"},
		{".id": "*11", "time": "2026-12-20 14:00:11", "topics": "script,info", "message": ""},
		{".id": "*12", "time": "2026-12-20 14:00:12", "topics": "system,info", "message": "before eviction"},
		{".id": "*12", ".dead": "yes"},
		{".id": "*12", "time": "2026-12-20 14:00:13", "topics": "system,info", "message": "after eviction"},
		{".id": "*5", ".dead": "yes"},
		{".id": "*5", "time": "2026-12-20 14:00:14", "topics": "system,info", "message": "reused id after dead stub"},
		{".id": "*13", "time": "2026-12-20 14:00:15", "topics": "script,info", "message": "final sentinel"},
	}
	for _, rec := range live {
		srv.liveCh <- rec
	}

	var got []roscope.WatchEvent
	sentinelSeen := false
	for !sentinelSeen {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("watch channel closed before sentinel; got %d rows", len(got))
			}
			if ev.Diagnostic != nil {
				t.Fatalf("unexpected watch diagnostic: %+v", *ev.Diagnostic)
			}
			if ev.Row == nil && ev.Entry == nil {
				continue
			}
			got = append(got, ev)
			var msg string
			if ev.Row != nil {
				msg = ev.Row.Entry.Message
			} else if ev.Entry != nil {
				msg = ev.Entry.Message
			}
			if msg == "final sentinel" {
				sentinelSeen = true
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for live API-SSL events; got %d rows", len(got))
		}
	}

	wantIDs := []string{"*10", "*11", "*12", "*12", "*5", "*13"}
	wantMessages := []string{"first valid line", "", "before eviction", "after eviction", "reused id after dead stub", "final sentinel"}
	wantTopics := []string{"system,warning", "script,info", "system,info", "system,info", "system,info", "script,info"}
	wantLevels := []roscope.Level{roscope.LevelWarn, roscope.LevelInfo, roscope.LevelInfo, roscope.LevelInfo, roscope.LevelInfo, roscope.LevelInfo}
	if len(got) != len(wantMessages) {
		t.Fatalf("expected %d valid rows with zero dead/empty rows, got %d", len(wantMessages), len(got))
	}
	for i, ev := range got {
		var e roscope.Entry
		if ev.Row != nil {
			e = ev.Row.Entry
		} else if ev.Entry != nil {
			e = *ev.Entry
		}
		if ev.Hidden {
			t.Errorf("row %d unexpectedly hidden", i)
		}
		if e.Level == roscope.LevelFlag || e.Disposition == roscope.DispositionFlag || e.RuleID == "integrity" {
			t.Errorf("row %d emitted as FLAG/integrity: level=%q rule=%q flags=%v", i, e.Level, e.RuleID, e.IdentityFlags)
		}
		if e.Malformed {
			t.Errorf("row %d unexpectedly malformed: %+v", i, e)
		}
		for _, flag := range e.IdentityFlags {
			if flag == "empty-topics" {
				t.Errorf("row %d has empty-topics flag: %+v", i, e)
			}
		}
		if len(e.Topics) == 0 {
			t.Errorf("row %d emitted with empty topics", i)
		}
		if e.SourceRecordID != wantIDs[i] {
			t.Errorf("row %d record ID = %q, want %q", i, e.SourceRecordID, wantIDs[i])
		}
		if e.Message != wantMessages[i] {
			t.Errorf("row %d message = %q, want %q", i, e.Message, wantMessages[i])
		}
		if gotTopics := strings.Join(e.Topics, ","); gotTopics != wantTopics[i] {
			t.Errorf("row %d topics = %q, want %q", i, gotTopics, wantTopics[i])
		}
		if e.Level != wantLevels[i] {
			t.Errorf("row %d level = %q, want %q", i, e.Level, wantLevels[i])
		}
		if e.Timestamp.IsZero() {
			t.Errorf("row %d has zero timestamp", i)
		}
	}
	// Explicitly verify the real script,info line with empty message survived as non-FLAG INFO.
	if got[1].Row == nil || got[1].Row.Entry.Message != "" || strings.Join(got[1].Row.Entry.Topics, ",") != "script,info" || got[1].Row.Entry.Level != roscope.LevelInfo {
		t.Fatalf("empty-message script,info entry not preserved as INFO: %+v", got[1])
	}
}

func TestRouterOSAPISnapshotOmitsPartialHistoryDiagnostic(t *testing.T) {
	pki := makeTestPKI(t, "edge-a.example.net", []net.IP{net.ParseIP("127.0.0.1")}, []string{"edge-a.example.net"})
	caB64, _, err := roscope.ImportCertBytes(pki.caPEM)
	if err != nil {
		t.Fatal(err)
	}
	srv := startMockRouterOSAPI(t, pki.tlsCert, "mon", "pwA", []map[string]string{
		{".id": "*1", "time": "2026-12-20 14:00:01", "topics": "system,info", "message": "buffered recent entry"},
		{".id": "*2", ".dead": "yes"},
		{".id": "*3"},
		{".id": "*4", "time": "2026-12-20 14:00:02", "topics": "script,info", "message": ""},
	})

	cfg, err := roscope.ParseConfig([]byte(apiInputTestPolicy(srv.ln.Addr().String(), caB64)))
	if err != nil {
		t.Fatalf("ParseConfig failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	now := time.Date(2026, 12, 20, 14, 1, 0, 0, time.UTC)
	sess, err := roscope.Open(ctx, roscope.Options{
		Config: cfg,
		Now:    func() time.Time { return now },
		ResolveCredential: func(_ context.Context, _ string) (roscope.Credential, error) {
			return roscope.Credential{Username: "mon", Password: "pwA"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	since := time.Date(2026, 12, 20, 13, 0, 0, 0, time.UTC)
	res, err := sess.History(ctx, roscope.Filter{Input: "edge-a-live", Since: &since})
	if err != nil {
		t.Fatalf("History failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 buffered rows (dead/empty ignored), got %d: %+v", len(res.Rows), res.Rows)
	}
	for _, d := range res.Diagnostics {
		if d.Kind == "partial-history" {
			t.Fatalf("unexpected partial-history diagnostic: %+v", d)
		}
	}
	if len(res.Diagnostics) != 0 {
		t.Fatalf("expected zero diagnostics for snapshot, got %+v", res.Diagnostics)
	}

	var earliest time.Time
	foundHealth := false
	for _, h := range sess.InputHealth() {
		if h.Name == "edge-a-live" {
			foundHealth = true
			earliest = h.EarliestEvent
		}
	}
	if !foundHealth {
		t.Fatalf("missing input health for edge-a-live: %+v", sess.InputHealth())
	}
	wantEarliest := time.Date(2026, 12, 20, 14, 0, 1, 0, time.UTC)
	if earliest.IsZero() {
		t.Fatal("expected InputHealth.EarliestEvent to be populated")
	}
	if !earliest.Equal(wantEarliest) {
		t.Fatalf("EarliestEvent = %s, want %s", earliest.UTC().Format(time.RFC3339), wantEarliest.Format(time.RFC3339))
	}
}

func TestRouterOSRESTSkipsDeadAndEmptyRows(t *testing.T) {
	pki := makeTestPKI(t, "edge-c.example.net", []net.IP{net.ParseIP("127.0.0.1")}, []string{"edge-c.example.net"})
	caB64, _, err := roscope.ImportCertBytes(pki.caPEM)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	rows := []map[string]string{
		{".id": "*10", "time": "2026-12-20 14:00:10", "topics": "system,info", "message": "rest snapshot valid"},
		{".id": "*11", ".dead": "yes"},
		{".id": "*12"},
		{".id": "*13", "time": "2026-12-20 14:00:11", "topics": "script,info", "message": ""},
		{".id": "*14", ".dead": "true"},
	}
	restSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "mon" || p != "pwC" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		cur := append([]map[string]string(nil), rows...)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(cur)
	}))
	restSrv.TLS = &tls.Config{Certificates: []tls.Certificate{pki.tlsCert}, MinVersion: tls.VersionTLS12}
	restSrv.StartTLS()
	defer restSrv.Close()

	cfg, err := roscope.ParseConfig([]byte(restInputTestPolicy(restSrv.URL, caB64)))
	if err != nil {
		t.Fatalf("ParseConfig failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := roscope.Open(ctx, roscope.Options{
		Config: cfg,
		Now:    func() time.Time { return time.Date(2026, 12, 20, 14, 1, 0, 0, time.UTC) },
		ResolveCredential: func(_ context.Context, _ string) (roscope.Credential, error) {
			return roscope.Credential{Username: "mon", Password: "pwC"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Snapshot ignores .dead and metadata-only rows while keeping valid entries.
	res, err := sess.History(ctx, roscope.Filter{Input: "edge-c-rest"})
	if err != nil {
		t.Fatalf("History failed: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("expected 2 valid REST snapshot rows, got %d (diags=%+v)", len(res.Rows), res.Diagnostics)
	}
	for i, row := range res.Rows {
		if row.Entry.Malformed || row.Entry.Level == roscope.LevelFlag || len(row.Entry.Topics) == 0 {
			t.Errorf("REST snapshot row %d unexpectedly FLAG/malformed/empty: %+v", i, row.Entry)
		}
	}
	if res.Rows[0].Entry.SourceRecordID != "*10" || res.Rows[0].Entry.Message != "rest snapshot valid" {
		t.Fatalf("unexpected REST snapshot row 0: %+v", res.Rows[0].Entry)
	}
	if res.Rows[1].Entry.SourceRecordID != "*13" || res.Rows[1].Entry.Message != "" || strings.Join(res.Rows[1].Entry.Topics, ",") != "script,info" || res.Rows[1].Entry.Level != roscope.LevelInfo {
		t.Fatalf("unexpected REST snapshot row 1: %+v", res.Rows[1].Entry)
	}

	// Watch ignores dead/empty rows both in the initial poll and subsequent polls.
	watchCtx, watchCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer watchCancel()
	ch, err := sess.Watch(watchCtx, roscope.Filter{Input: "edge-c-rest"}, false)
	if err != nil {
		t.Fatal(err)
	}

	var got []roscope.WatchEvent
	readUntil := func(match func(roscope.WatchEvent) bool, desc string) []roscope.WatchEvent {
		var collected []roscope.WatchEvent
		for {
			select {
			case ev, ok := <-ch:
				if !ok {
					t.Fatalf("REST watch channel closed while waiting for %s", desc)
				}
				if ev.Diagnostic != nil {
					t.Fatalf("unexpected REST watch diagnostic: %+v", *ev.Diagnostic)
				}
				if ev.Row == nil {
					continue
				}
				collected = append(collected, ev)
				if match != nil && match(ev) {
					return collected
				}
			case <-watchCtx.Done():
				t.Fatalf("timed out waiting for %s; collected=%d", desc, len(collected))
			}
		}
	}

	initial := readUntil(func(ev roscope.WatchEvent) bool {
		return ev.Row.Entry.Message == ""
	}, "initial REST watch rows")
	for _, ev := range initial {
		if ev.Row.Entry.Malformed || ev.Row.Entry.Level == roscope.LevelFlag || len(ev.Row.Entry.Topics) == 0 {
			t.Errorf("initial REST watch row unexpectedly FLAG/malformed/empty: %+v", ev.Row.Entry)
		}
		got = append(got, ev)
	}

	mu.Lock()
	rows = append(rows,
		map[string]string{".id": "*15", ".dead": "yes"},
		map[string]string{".id": "*16", "time": " ", "topics": " ", "message": " "},
		map[string]string{".id": "*17", "time": "2026-12-20 14:00:12", "topics": "system,warning", "message": "rest live valid"},
		map[string]string{".id": "*18", ".dead": "true"},
	)
	mu.Unlock()

	rest := readUntil(func(ev roscope.WatchEvent) bool {
		return ev.Row.Entry.Message == "rest live valid"
	}, "live REST watch row")
	got = append(got, rest...)

	wantIDs := []string{"*10", "*13", "*17"}
	if len(got) != len(wantIDs) {
		t.Fatalf("expected %d valid REST watch rows with zero dead/empty rows, got %d", len(wantIDs), len(got))
	}
	for i, ev := range got {
		e := ev.Row.Entry
		if e.Level == roscope.LevelFlag || e.Disposition == roscope.DispositionFlag || e.RuleID == "integrity" || e.Malformed || len(e.Topics) == 0 {
			t.Errorf("REST watch row %d emitted as FLAG/malformed/empty: %+v", i, e)
		}
		if e.SourceRecordID != wantIDs[i] {
			t.Errorf("REST watch row %d ID = %q, want %q", i, e.SourceRecordID, wantIDs[i])
		}
	}
}
