package roscope

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	defaultRESTTimeout      = 15 * time.Second
	defaultRESTPollInterval = 2 * time.Second
	maxRESTResponseBytes    = 16 << 20
)

type restFlexibleString string

func (s *restFlexibleString) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*s = ""
		return nil
	}
	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		*s = restFlexibleString(str)
		return nil
	}
	var b bool
	if err := json.Unmarshal(data, &b); err == nil {
		if b {
			*s = "true"
		} else {
			*s = "false"
		}
		return nil
	}
	*s = restFlexibleString(trimmed)
	return nil
}

type restLogRow struct {
	ID      string             `json:".id"`
	Time    string             `json:"time"`
	Topics  string             `json:"topics"`
	Message string             `json:"message"`
	Buffer  string             `json:"buffer"`
	Dead    restFlexibleString `json:".dead"`
}

func isIgnorableRESTLogRow(row restLogRow) bool {
	dead := strings.TrimSpace(string(row.Dead))
	if strings.EqualFold(dead, "yes") || strings.EqualFold(dead, "true") {
		return true
	}
	return strings.TrimSpace(row.Time) == "" &&
		strings.TrimSpace(row.Topics) == "" &&
		strings.TrimSpace(row.Message) == ""
}

// routerOSRESTInput implements Input using RouterOS HTTPS REST API (/rest/log)
// with bounded short polling requests well below RouterOS's 60-second request cap.
type routerOSRESTInput struct {
	cfg        *Config
	spec       InputSpec
	resolve    CredentialResolver
	httpClient *http.Client
	now        func() time.Time

	mu     sync.RWMutex
	health InputHealth
}

func newRouterOSRESTInput(cfg *Config, spec InputSpec, opts SessionInputOptions) *routerOSRESTInput {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	res := opts.ResolveCredential
	if res == nil {
		res = DefaultResolveCredential
	}
	return &routerOSRESTInput{
		cfg:        cfg,
		spec:       spec,
		resolve:    res,
		httpClient: opts.HTTPClient,
		now:        nowFn,
		health: InputHealth{
			Name:   spec.Name,
			Type:   InputRouterOSREST,
			Router: spec.Router,
			Site:   spec.Site,
			Stream: spec.Stream,
			State:  "idle",
		},
	}
}

func (r *routerOSRESTInput) Spec() InputSpec { return r.spec }

func (r *routerOSRESTInput) Health() InputHealth {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.health
}

func (r *routerOSRESTInput) setHealth(fn func(*InputHealth)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fn(&r.health)
}

func (r *routerOSRESTInput) fetchLogs(ctx context.Context) ([]restLogRow, error) {
	cred, err := r.resolve(ctx, r.spec.CredentialsRef)
	if err != nil {
		r.setHealth(func(h *InputHealth) { h.State = "auth-error"; h.LastError = err.Error() })
		return nil, fmt.Errorf("%w: %v", ErrAuthFailed, err)
	}
	client := r.httpClient
	if client == nil {
		tlsCfg, err := BuildTLSConfig(r.spec.Address, r.spec.ServerName, r.spec.TLSCertB64, r.now)
		if err != nil {
			r.setHealth(func(h *InputHealth) { h.State = "error"; h.LastError = err.Error() })
			return nil, err
		}
		tr := &http.Transport{
			TLSClientConfig:       tlsCfg,
			ResponseHeaderTimeout: defaultRESTTimeout,
		}
		client = &http.Client{Transport: tr, Timeout: defaultRESTTimeout}
	}

	endpoint := r.spec.Address
	if !strings.HasPrefix(endpoint, "https://") && !strings.HasPrefix(endpoint, "http://") {
		endpoint = "https://" + endpoint
	}
	endpoint = strings.TrimRight(endpoint, "/") + "/rest/log"

	reqCtx, cancel := context.WithTimeout(ctx, defaultRESTTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(cred.Username, cred.Password)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		r.setHealth(func(h *InputHealth) { h.State = "offline"; h.LastError = err.Error() })
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		err = fmt.Errorf("%w: HTTP %s", ErrAuthFailed, resp.Status)
		r.setHealth(func(h *InputHealth) { h.State = "auth-error"; h.LastError = err.Error() })
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("routeros REST %s: HTTP %s", endpoint, resp.Status)
		r.setHealth(func(h *InputHealth) { h.State = "error"; h.LastError = err.Error() })
		return nil, err
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRESTResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxRESTResponseBytes {
		return nil, fmt.Errorf("routeros REST response exceeded %d bytes", maxRESTResponseBytes)
	}
	var rows []restLogRow
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("decode routeros REST log JSON: %w", err)
	}
	r.setHealth(func(h *InputHealth) { h.State = "connected"; h.LastError = "" })
	return rows, nil
}

func (r *routerOSRESTInput) Snapshot(ctx context.Context, limit int, f Filter) ([]Entry, []SourceDiagnostic, error) {
	rows, err := r.fetchLogs(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, []SourceDiagnostic{{Time: r.now(), Kind: "source", File: r.spec.Name, Message: err.Error()}}, nil
	}
	now := r.now()
	entries := make([]Entry, 0, len(rows))
	for _, row := range rows {
		if isIgnorableRESTLogRow(row) {
			continue
		}
		entries = append(entries, r.cfg.BuildStructuredEntry(RawLogRecord{
			RecordID:   row.ID,
			Time:       row.Time,
			Topics:     row.Topics,
			Message:    row.Message,
			Buffer:     row.Buffer,
			ReceivedAt: now,
		}, r.spec, now))
	}
	entries = trimRecentEntries(entries, r.spec.RecentEntries, limit)
	entries = filterWindowEntries(entries, f)
	r.recordBounds(entries)
	return entries, nil, nil
}

func (r *routerOSRESTInput) Watch(ctx context.Context, startAtEnd bool, out chan<- InputEvent) error {
	interval := r.spec.PollInterval
	if interval <= 0 {
		interval = defaultRESTPollInterval
	}
	var lastID string
	seenFirst := false

	pollOnce := func() error {
		rows, err := r.fetchLogs(ctx)
		if err != nil {
			return err
		}
		validRows := make([]restLogRow, 0, len(rows))
		for _, row := range rows {
			if isIgnorableRESTLogRow(row) {
				continue
			}
			validRows = append(validRows, row)
		}
		rows = validRows
		now := r.now()
		if !seenFirst {
			seenFirst = true
			if len(rows) > 0 {
				lastID = rows[len(rows)-1].ID
			}
			if startAtEnd {
				return nil
			}
			start := 0
			if r.spec.RecentEntries > 0 && len(rows) > r.spec.RecentEntries {
				start = len(rows) - r.spec.RecentEntries
			}
			for _, row := range rows[start:] {
				e := r.cfg.BuildStructuredEntry(RawLogRecord{
					RecordID: row.ID, Time: row.Time, Topics: row.Topics, Message: row.Message, Buffer: row.Buffer, ReceivedAt: now,
				}, r.spec, now)
				r.recordBounds([]Entry{e})
				if !sendInputEvent(ctx, out, InputEvent{Entry: &e}) {
					return ctx.Err()
				}
			}
			return nil
		}

		// Reconcile overlap using lastID cursor.
		startIdx := 0
		if lastID != "" {
			found := -1
			for i := len(rows) - 1; i >= 0; i-- {
				if rows[i].ID == lastID {
					found = i
					break
				}
			}
			if found >= 0 {
				startIdx = found + 1
			} else if len(rows) > 0 {
				// Cursor rolled off or router rebooted: record explicit gap.
				r.setHealth(func(h *InputHealth) { h.GapCount++ })
				emitInputDiag(ctx, out, SourceDiagnostic{
					Time:    now,
					Kind:    "gap",
					File:    r.spec.Name,
					Message: fmt.Sprintf("router %s REST cursor %s rolled out of buffer; possible missed entries", r.spec.Router, lastID),
				})
			}
		}
		for _, row := range rows[startIdx:] {
			e := r.cfg.BuildStructuredEntry(RawLogRecord{
				RecordID: row.ID, Time: row.Time, Topics: row.Topics, Message: row.Message, Buffer: row.Buffer, ReceivedAt: now,
			}, r.spec, now)
			r.recordBounds([]Entry{e})
			if !sendInputEvent(ctx, out, InputEvent{Entry: &e}) {
				return ctx.Err()
			}
			if row.ID != "" {
				lastID = row.ID
			}
		}
		return nil
	}

	backoff := interval
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := pollOnce()
		if err != nil {
			if errors.Is(err, ErrAuthFailed) {
				emitInputDiag(ctx, out, SourceDiagnostic{Time: r.now(), Kind: "auth", File: r.spec.Name, Message: err.Error()})
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r.setHealth(func(h *InputHealth) { h.State = "reconnecting"; h.LastError = err.Error() })
			emitInputDiag(ctx, out, SourceDiagnostic{Time: r.now(), Kind: "source", File: r.spec.Name, Message: err.Error()})
			if !sleepWithJitter(ctx, backoff) {
				return ctx.Err()
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = interval
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (r *routerOSRESTInput) recordBounds(entries []Entry) {
	if len(entries) == 0 {
		return
	}
	r.setHealth(func(h *InputHealth) {
		for _, e := range entries {
			if e.Timestamp.IsZero() {
				continue
			}
			if h.EarliestEvent.IsZero() || e.Timestamp.Before(h.EarliestEvent) {
				h.EarliestEvent = e.Timestamp
			}
			if e.Timestamp.After(h.LastEvent) {
				h.LastEvent = e.Timestamp
			}
		}
	})
}
