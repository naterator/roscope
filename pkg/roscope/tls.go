package roscope

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// NormalizeUserPath cleans up paths typed or dragged into a terminal:
// trims spaces, unwraps matching single/double quotes, unescapes backslash-escaped
// spaces from terminal drag-and-drop, and expands a leading ~/ using homeDir (or os.UserHomeDir).
func NormalizeUserPath(raw, homeDir string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if len(s) >= 2 && ((s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"')) {
		s = s[1 : len(s)-1]
	} else {
		// Unescape common shell drag-and-drop escapes like "\ " or "\(".
		var b strings.Builder
		b.Grow(len(s))
		for i := 0; i < len(s); i++ {
			if s[i] == '\\' && i+1 < len(s) {
				next := s[i+1]
				if next == ' ' || next == '(' || next == ')' || next == '\'' || next == '"' || next == '\\' {
					b.WriteByte(next)
					i++
					continue
				}
			}
			b.WriteByte(s[i])
		}
		s = b.String()
	}
	s = strings.TrimSpace(s)
	if s == "~" || strings.HasPrefix(s, "~/") {
		if homeDir == "" {
			homeDir, _ = os.UserHomeDir()
		}
		if homeDir != "" {
			if s == "~" {
				s = homeDir
			} else {
				s = filepath.Join(homeDir, s[2:])
			}
		}
	}
	return s
}

// ImportCertBytes parses one or more X.509 certificates (CA cert, chain, or router/leaf cert)
// from PEM or DER input, rejects any private key material, normalizes to PEM, and returns
// standard base64 along with the parsed certificates.
func ImportCertBytes(data []byte) (string, []*x509.Certificate, error) {
	// Strip UTF-8 BOM if present.
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return "", nil, fmt.Errorf("%w: certificate input is empty", ErrInvalidOption)
	}

	var certs []*x509.Certificate
	var pemFound bool
	rest := trimmed
	for {
		block, next := pem.Decode(rest)
		if block == nil {
			break
		}
		pemFound = true
		upperType := strings.ToUpper(block.Type)
		if strings.Contains(upperType, "PRIVATE KEY") {
			return "", nil, fmt.Errorf("%w: refusing to import private key block (%s); import only public certificates", ErrInvalidOption, block.Type)
		}
		if upperType == "CERTIFICATE" || upperType == "X509 CERTIFICATE" || upperType == "TRUSTED CERTIFICATE" {
			cert, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return "", nil, fmt.Errorf("%w: invalid PEM certificate: %v", ErrInvalidOption, err)
			}
			certs = append(certs, cert)
		}
		rest = next
	}

	if !pemFound {
		// Parse raw binary DER bytes before any whitespace trimming because a
		// valid DER signature can legitimately end with ASCII whitespace bytes
		// (e.g. 0x09..0x0D or 0x20).
		parsed, err := x509.ParseCertificates(data)
		if err != nil || len(parsed) == 0 {
			parsed, err = x509.ParseCertificates(trimmed)
		}
		if err != nil || len(parsed) == 0 {
			return "", nil, fmt.Errorf("%w: file is not a valid PEM or DER X.509 certificate (%v)", ErrInvalidOption, err)
		}
		certs = parsed
	}
	if len(certs) == 0 {
		return "", nil, fmt.Errorf("%w: no X.509 certificates found in input", ErrInvalidOption)
	}

	var normalized bytes.Buffer
	for _, cert := range certs {
		if err := pem.Encode(&normalized, &pem.Block{
			Type:  "CERTIFICATE",
			Bytes: cert.Raw,
		}); err != nil {
			return "", nil, err
		}
	}
	b64 := base64.StdEncoding.EncodeToString(normalized.Bytes())
	return b64, certs, nil
}

// DecodeImportedCerts decodes and validates a base64-encoded PEM certificate bundle stored in config.
func DecodeImportedCerts(b64 string) ([]*x509.Certificate, error) {
	cleaned := strings.TrimSpace(b64)
	if cleaned == "" {
		return nil, nil
	}
	raw, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid base64 in tls_cert_b64: %v", ErrInvalidOption, err)
	}
	_, certs, err := ImportCertBytes(raw)
	if err != nil {
		return nil, err
	}
	return certs, nil
}

// BuildTLSConfig builds a strict TLS configuration for a RouterOS endpoint.
// When certB64 is empty, the OS system root store is used.
// When certB64 contains CA/chain certificates, they serve as that connection's trust roots.
// When certB64 contains only non-CA leaf/router certificate(s), the peer's certificate is
// verified against the pinned leaf cert(s) while still enforcing expiry and hostname verification.
func BuildTLSConfig(address, serverName, certB64 string, now func() time.Time) (*tls.Config, error) {
	host := strings.TrimSpace(serverName)
	if host == "" {
		raw := strings.TrimSpace(address)
		if strings.Contains(raw, "://") {
			if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
				host = u.Hostname()
			}
		}
		if host == "" {
			if h, _, err := net.SplitHostPort(raw); err == nil {
				host = h
			} else {
				host = raw
			}
		}
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return nil, fmt.Errorf("%w: routeros endpoint address must include a host", ErrInvalidOption)
	}

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
	}
	if net.ParseIP(host) == nil {
		tlsCfg.ServerName = host
	}

	if strings.TrimSpace(certB64) == "" {
		return tlsCfg, nil
	}

	certs, err := DecodeImportedCerts(certB64)
	if err != nil {
		return nil, err
	}
	if now == nil {
		now = time.Now
	}

	var caCerts, leafCerts []*x509.Certificate
	for _, c := range certs {
		if c.IsCA {
			caCerts = append(caCerts, c)
		} else {
			leafCerts = append(leafCerts, c)
		}
	}

	if len(caCerts) > 0 {
		roots := x509.NewCertPool()
		intermediates := x509.NewCertPool()
		for _, c := range caCerts {
			roots.AddCert(c)
			intermediates.AddCert(c)
		}
		// Use custom VerifyConnection so both standard CA roots and imported leaf/intermediate
		// chains work consistently across platforms and with injectable time in tests.
		tlsCfg.InsecureSkipVerify = true
		tlsCfg.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("server presented no TLS certificates")
			}
			peerIntermediates := intermediates.Clone()
			for _, ic := range cs.PeerCertificates[1:] {
				peerIntermediates.AddCert(ic)
			}
			leaf := cs.PeerCertificates[0]
			opts := x509.VerifyOptions{
				DNSName:       host,
				Roots:         roots,
				Intermediates: peerIntermediates,
				CurrentTime:   now(),
				KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			}
			if _, err := leaf.Verify(opts); err != nil {
				// If a matching pinned leaf was also imported alongside the CA, check exact match + validity.
				for _, pinned := range leafCerts {
					if leaf.Equal(pinned) {
						return verifyPinnedLeaf(leaf, host, now())
					}
				}
				return fmt.Errorf("TLS certificate verification failed for %s: %w", host, err)
			}
			return nil
		}
		return tlsCfg, nil
	}

	// Only leaf/router certificate(s) imported: enforce exact certificate pin + validity + hostname.
	tlsCfg.InsecureSkipVerify = true
	tlsCfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return errors.New("server presented no TLS certificates")
		}
		leaf := cs.PeerCertificates[0]
		for _, pinned := range leafCerts {
			if leaf.Equal(pinned) {
				return verifyPinnedLeaf(leaf, host, now())
			}
		}
		return fmt.Errorf("TLS certificate presented by %s does not match imported router certificate", host)
	}
	return tlsCfg, nil
}

func verifyPinnedLeaf(leaf *x509.Certificate, host string, now time.Time) error {
	if now.Before(leaf.NotBefore) {
		return fmt.Errorf("imported certificate for %s is not valid until %s", host, leaf.NotBefore.UTC().Format(time.RFC3339))
	}
	if now.After(leaf.NotAfter) {
		return fmt.Errorf("imported certificate for %s expired at %s", host, leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	if err := leaf.VerifyHostname(host); err != nil {
		return fmt.Errorf("imported certificate hostname check failed for %s: %w", host, err)
	}
	return nil
}
