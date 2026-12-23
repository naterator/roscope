package roscope_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/naterator/roscope/pkg/roscope"
)

func TestRouterOSConnectionAPIAndREST(t *testing.T) {
	pki := makeTestPKI(t, "edge-test.example.net", []net.IP{net.ParseIP("127.0.0.1")}, []string{"edge-test.example.net"})
	caB64, _, err := roscope.ImportCertBytes(pki.caPEM)
	if err != nil {
		t.Fatal(err)
	}

	// API-SSL success + auth failure.
	srv := startMockRouterOSAPI(t, pki.tlsCert, "mon", "pwOK", nil)
	apiSpec := roscope.InputSpec{
		Name:           "edge-api",
		Type:           roscope.InputRouterOSAPI,
		Router:         "edge",
		Address:        srv.ln.Addr().String(),
		TLSCertB64:     caB64,
		ServerName:     "edge-test.example.net",
		CredentialsRef: "env:TEST_CRED",
	}
	summary, err := roscope.TestRouterOSConnection(context.Background(), apiSpec, &roscope.Credential{Username: "mon", Password: "pwOK"}, roscope.SessionInputOptions{})
	if err != nil {
		t.Fatalf("API-SSL connection test failed: %v", err)
	}
	if !strings.Contains(summary, "API-SSL") {
		t.Fatalf("unexpected API-SSL summary: %q", summary)
	}
	if _, err := roscope.TestRouterOSConnection(context.Background(), apiSpec, &roscope.Credential{Username: "mon", Password: "wrong"}, roscope.SessionInputOptions{}); !errors.Is(err, roscope.ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed on bad password, got %v", err)
	}

	// HTTPS REST success + version/board parsing.
	restSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "mon" || p != "pwOK" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"version":    "7.16.2 (stable)",
			"board-name": "RB5009UG+S+",
		})
	}))
	restSrv.TLS = &tls.Config{Certificates: []tls.Certificate{pki.tlsCert}, MinVersion: tls.VersionTLS12}
	restSrv.StartTLS()
	defer restSrv.Close()

	restSpec := roscope.InputSpec{
		Name:           "edge-rest",
		Type:           roscope.InputRouterOSREST,
		Router:         "edge",
		Address:        restSrv.URL,
		TLSCertB64:     caB64,
		CredentialsRef: "env:TEST_CRED",
	}
	restSummary, err := roscope.TestRouterOSConnection(context.Background(), restSpec, nil, roscope.SessionInputOptions{
		ResolveCredential: func(_ context.Context, _ string) (roscope.Credential, error) {
			return roscope.Credential{Username: "mon", Password: "pwOK"}, nil
		},
	})
	if err != nil {
		t.Fatalf("REST connection test failed: %v", err)
	}
	if !strings.Contains(restSummary, "7.16.2") || !strings.Contains(restSummary, "RB5009UG+S+") {
		t.Fatalf("unexpected REST summary: %q", restSummary)
	}
}
