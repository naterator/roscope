package roscope

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// TestRouterOSConnection dials a single RouterOS API-SSL or HTTPS REST input,
// verifies TLS and credentials, and queries basic system resource info with a
// bounded 5-second timeout. If cred is non-nil it is used directly; otherwise
// spec.CredentialsRef is resolved via opts.ResolveCredential.
func TestRouterOSConnection(ctx context.Context, spec InputSpec, cred *Credential, opts SessionInputOptions) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var resolved Credential
	if cred != nil {
		resolved = *cred
	} else {
		resolver := opts.ResolveCredential
		if resolver == nil {
			resolver = DefaultResolveCredential
		}
		var err error
		resolved, err = resolver(tctx, spec.CredentialsRef)
		if err != nil {
			return "", fmt.Errorf("resolve credentials (%s): %w", spec.CredentialsRef, err)
		}
	}
	if strings.TrimSpace(resolved.Username) == "" {
		return "", fmt.Errorf("%w: username is empty", ErrInvalidOption)
	}

	tlsCfg, err := BuildTLSConfig(spec.Address, spec.ServerName, spec.TLSCertB64, opts.Now)
	if err != nil {
		return "", fmt.Errorf("TLS config: %w", err)
	}

	switch spec.effectiveType() {
	case InputRouterOSREST:
		return testRouterOSRESTConnection(tctx, spec, resolved, tlsCfg, opts.HTTPClient)
	case InputRouterOSAPI:
		summary, apiErr := testRouterOSAPIConnection(tctx, spec, resolved, tlsCfg, opts.DialTLS)
		if apiErr == nil {
			return summary, nil
		}
		if spec.FallbackREST && !errors.Is(apiErr, ErrAuthFailed) {
			restSummary, restErr := testRouterOSRESTConnection(tctx, spec, resolved, tlsCfg, opts.HTTPClient)
			if restErr == nil {
				return restSummary + " (API-SSL fallback)", nil
			}
		}
		return "", apiErr
	default:
		return "", fmt.Errorf("%w: connection test only applies to routeros-api or routeros-rest inputs", ErrInvalidOption)
	}
}

func testRouterOSAPIConnection(ctx context.Context, spec InputSpec, cred Credential, tlsCfg *tls.Config, dial DialTLSFunc) (string, error) {
	conn, err := dialRouterOSAPI(ctx, spec.Address, tlsCfg, dial)
	if err != nil {
		return "", err
	}
	defer conn.Close()

	if err := conn.login(ctx, cred); err != nil {
		return "", err
	}

	// Best-effort read-only probe for RouterOS version & board name.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.conn.SetDeadline(time.Now())
		case <-done:
		}
	}()
	_ = conn.conn.SetDeadline(time.Now().Add(4 * time.Second))
	defer conn.conn.SetDeadline(time.Time{})

	if err := conn.writeSentence("/system/resource/print"); err != nil {
		return "Connected via API-SSL (login verified)", nil
	}
	var version, board string
	for {
		s, rerr := conn.readSentence()
		if rerr != nil {
			break
		}
		switch s.Word {
		case "!re":
			if v := strings.TrimSpace(s.Attrs["version"]); v != "" {
				version = v
			}
			if b := strings.TrimSpace(s.Attrs["board-name"]); b != "" {
				board = b
			}
		case "!done", "!trap", "!fatal":
			goto finished
		}
	}
finished:
	switch {
	case version != "" && board != "":
		return fmt.Sprintf("Connected via API-SSL (RouterOS %s · %s)", version, board), nil
	case version != "":
		return fmt.Sprintf("Connected via API-SSL (RouterOS %s)", version), nil
	default:
		return "Connected via API-SSL (login verified)", nil
	}
}

func testRouterOSRESTConnection(ctx context.Context, spec InputSpec, cred Credential, tlsCfg *tls.Config, injected *http.Client) (string, error) {
	client := injected
	if client == nil {
		tr := &http.Transport{TLSClientConfig: tlsCfg}
		defer tr.CloseIdleConnections()
		client = &http.Client{Transport: tr, Timeout: 5 * time.Second}
	}

	baseURL := strings.TrimSpace(spec.Address)
	if !strings.HasPrefix(baseURL, "https://") && !strings.HasPrefix(baseURL, "http://") {
		baseURL = "https://" + baseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/rest/system/resource", nil)
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(cred.Username, cred.Password)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", fmt.Errorf("%w: HTTP %d from %s", ErrAuthFailed, resp.StatusCode, baseURL)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("REST HTTP %d from %s", resp.StatusCode, baseURL)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return "Connected via HTTPS REST", nil
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err == nil {
		version, _ := obj["version"].(string)
		board, _ := obj["board-name"].(string)
		switch {
		case version != "" && board != "":
			return fmt.Sprintf("Connected via HTTPS REST (RouterOS %s · %s)", version, board), nil
		case version != "":
			return fmt.Sprintf("Connected via HTTPS REST (RouterOS %s)", version), nil
		}
	}
	return "Connected via HTTPS REST (login verified)", nil
}
