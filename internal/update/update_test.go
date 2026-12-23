package update_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/naterator/roscope/internal/update"
)

func TestCheckAndSelfUpdateInstallGzip(t *testing.T) {
	newBin := []byte("#!/bin/sh\necho roscope 1.10.0\n")
	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	_, _ = gzw.Write(newBin)
	_ = gzw.Close()
	gzBytes := gzBuf.Bytes()
	sum := sha256.Sum256(gzBytes)
	hexSum := hex.EncodeToString(sum[:])

	immutable := true
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/naterator/roscope/releases/latest":
			_ = json.NewEncoder(w).Encode(update.Release{
				Tag:       "1.10.0",
				Immutable: &immutable,
				HTMLURL:   "https://github.com/naterator/roscope/releases/tag/1.10.0",
				Assets: []update.Asset{
					{Name: "roscope-linux-amd64.gz", URL: srv.URL + "/assets/roscope-linux-amd64.gz"},
					{Name: "roscope-linux-amd64.gz.sha256", URL: srv.URL + "/assets/roscope-linux-amd64.gz.sha256"},
				},
			})
		case "/assets/roscope-linux-amd64.gz":
			_, _ = w.Write(gzBytes)
		case "/assets/roscope-linux-amd64.gz.sha256":
			_, _ = w.Write([]byte(hexSum + "  roscope-linux-amd64.gz\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	exe := filepath.Join(dir, "roscope")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	verified := false
	client := update.Client{
		HTTP:       srv.Client(),
		APIBase:    srv.URL,
		Executable: exe,
		OS:         "linux",
		Arch:       "amd64",
		VerifyAsset: func(_ context.Context, rel update.Release, asset update.Asset, checksum string) error {
			verified = rel.Tag == "1.10.0" && asset.Name == "roscope-linux-amd64.gz" && checksum == hexSum
			return nil
		},
	}

	// 1.9.0 -> 1.10.0 numerical semver check.
	res, rel, err := client.Check(context.Background(), "1.9.0", "")
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !res.Available || res.Latest != "1.10.0" {
		t.Fatalf("expected 1.10.0 available over 1.9.0: %+v", res)
	}

	if err := client.Install(context.Background(), rel); err != nil {
		t.Fatalf("Install failed: %v", err)
	}
	if !verified {
		t.Fatal("expected VerifyAsset to run before replacement")
	}
	got, err := os.ReadFile(exe)
	if err != nil || !bytes.Equal(got, newBin) {
		t.Fatalf("installed binary mismatch: %q %v", got, err)
	}

	// Already on 1.10.0 -> not available.
	res, _, err = client.Check(context.Background(), "1.10.0", "")
	if err != nil || res.Available {
		t.Fatalf("expected no update on 1.10.0: %+v %v", res, err)
	}
	// Mutable release must be refused.
	mutable := false
	rel.Immutable = &mutable
	if err := client.Install(context.Background(), rel); err == nil || !strings.Contains(err.Error(), "mutable") {
		t.Fatalf("expected mutable release refusal, got %v", err)
	}
}
