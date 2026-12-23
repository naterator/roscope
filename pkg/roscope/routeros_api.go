package roscope

import (
	"bufio"
	"context"
	"crypto/md5"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultRouterOSAPIPort   = "8729"
	defaultAPIDialTimeout    = 10 * time.Second
	defaultAPICommandTimeout = 15 * time.Second
	maxRouterOSAPIWordLength = 4 << 20
)

// DialTLSFunc allows tests to inject custom TLS dialers for RouterOS API-SSL connections.
type DialTLSFunc func(ctx context.Context, network, addr string, cfg *tls.Config) (net.Conn, error)

// RouterOSAPISentence is a decoded reply sentence from a RouterOS native API session.
type RouterOSAPISentence struct {
	Word  string
	Tag   string
	Attrs map[string]string
}

type routerOSConn struct {
	conn net.Conn
	r    *bufio.Reader
	w    *bufio.Writer
	mu   sync.Mutex
}

func dialRouterOSAPI(ctx context.Context, addr string, tlsCfg *tls.Config, dial DialTLSFunc) (*routerOSConn, error) {
	if !strings.Contains(addr, ":") {
		addr = net.JoinHostPort(addr, defaultRouterOSAPIPort)
	}
	dialCtx, cancel := context.WithTimeout(ctx, defaultAPIDialTimeout)
	defer cancel()
	var conn net.Conn
	var err error
	if dial != nil {
		conn, err = dial(dialCtx, "tcp", addr, tlsCfg)
	} else {
		d := &tls.Dialer{
			NetDialer: &net.Dialer{Timeout: defaultAPIDialTimeout, KeepAlive: 30 * time.Second},
			Config:    tlsCfg,
		}
		conn, err = d.DialContext(dialCtx, "tcp", addr)
	}
	if err != nil {
		return nil, err
	}
	return &routerOSConn{
		conn: conn,
		r:    bufio.NewReaderSize(conn, 32*1024),
		w:    bufio.NewWriterSize(conn, 8*1024),
	}, nil
}

func (c *routerOSConn) Close() error {
	return c.conn.Close()
}

func (c *routerOSConn) writeSentence(words ...string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, w := range words {
		if err := writeAPIWord(c.w, w); err != nil {
			return err
		}
	}
	if err := c.w.WriteByte(0); err != nil {
		return err
	}
	return c.w.Flush()
}

func (c *routerOSConn) readSentence() (RouterOSAPISentence, error) {
	var s RouterOSAPISentence
	for {
		w, err := readAPIWord(c.r)
		if err != nil {
			return RouterOSAPISentence{}, err
		}
		if w == "" {
			if s.Word != "" {
				return s, nil
			}
			continue
		}
		if s.Word == "" {
			s.Word = w
			continue
		}
		if strings.HasPrefix(w, ".tag=") {
			s.Tag = strings.TrimPrefix(w, ".tag=")
			continue
		}
		if strings.HasPrefix(w, "=") {
			rest := w[1:]
			k, v, ok := strings.Cut(rest, "=")
			if ok {
				if s.Attrs == nil {
					s.Attrs = make(map[string]string, 4)
				}
				s.Attrs[k] = v
			}
		}
	}
}

func (c *routerOSConn) login(ctx context.Context, cred Credential) error {
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = c.conn.SetDeadline(time.Now())
		case <-done:
		}
	}()
	_ = c.conn.SetDeadline(time.Now().Add(defaultAPICommandTimeout))
	defer c.conn.SetDeadline(time.Time{})

	if err := c.writeSentence("/login", "=name="+cred.Username, "=password="+cred.Password); err != nil {
		return err
	}
	for {
		s, err := c.readSentence()
		if err != nil {
			return err
		}
		switch s.Word {
		case "!done":
			// Legacy pre-6.43 challenge-response login support.
			if challenge, ok := s.Attrs["ret"]; ok && challenge != "" {
				chalBytes, derr := hex.DecodeString(challenge)
				if derr != nil {
					return fmt.Errorf("invalid RouterOS login challenge: %w", derr)
				}
				h := md5.New()
				h.Write([]byte{0})
				h.Write([]byte(cred.Password))
				h.Write(chalBytes)
				resp := "00" + hex.EncodeToString(h.Sum(nil))
				if err := c.writeSentence("/login", "=name="+cred.Username, "=response="+resp); err != nil {
					return err
				}
				continue
			}
			return nil
		case "!trap":
			msg := s.Attrs["message"]
			if isRouterOSAuthTrap(msg) {
				return fmt.Errorf("%w: %s", ErrAuthFailed, msg)
			}
			return fmt.Errorf("routeros login rejected: %s", msg)
		case "!fatal":
			return fmt.Errorf("routeros fatal during login: %s", s.Attrs["message"])
		}
	}
}

func isRouterOSAuthTrap(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "cannot log in") ||
		strings.Contains(low, "invalid user name or password") ||
		strings.Contains(low, "not enough permissions") ||
		strings.Contains(low, "authentication")
}

// isIgnorableLogSentence reports whether a !re sentence is a table-diff eviction
// notice (.dead) or a metadata-only control/section marker rather than a log record.
func isIgnorableLogSentence(s RouterOSAPISentence) bool {
	dead := strings.TrimSpace(s.Attrs[".dead"])
	if strings.EqualFold(dead, "yes") || strings.EqualFold(dead, "true") {
		return true
	}
	return strings.TrimSpace(s.Attrs["time"]) == "" &&
		strings.TrimSpace(s.Attrs["topics"]) == "" &&
		strings.TrimSpace(s.Attrs["message"]) == ""
}

// writeAPIWord encodes one MikroTik API word length + UTF-8 bytes per MikroTik's API spec.
func writeAPIWord(w *bufio.Writer, word string) error {
	n := uint32(len(word))
	var err error
	switch {
	case n < 0x80:
		err = w.WriteByte(byte(n))
	case n < 0x4000:
		v := n | 0x8000
		_, err = w.Write([]byte{byte(v >> 8), byte(v)})
	case n < 0x200000:
		v := n | 0xC00000
		_, err = w.Write([]byte{byte(v >> 16), byte(v >> 8), byte(v)})
	case n < 0x10000000:
		v := n | 0xE0000000
		_, err = w.Write([]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
	default:
		_, err = w.Write([]byte{0xF0, byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)})
	}
	if err != nil {
		return err
	}
	if n > 0 {
		_, err = w.WriteString(word)
	}
	return err
}

// readAPIWord decodes one MikroTik API word length + bytes.
func readAPIWord(r *bufio.Reader) (string, error) {
	b0, err := r.ReadByte()
	if err != nil {
		return "", err
	}
	var length int
	switch {
	case b0&0x80 == 0:
		length = int(b0)
	case b0&0xC0 == 0x80:
		b1, err := r.ReadByte()
		if err != nil {
			return "", err
		}
		length = (int(b0&^0xC0) << 8) | int(b1)
	case b0&0xE0 == 0xC0:
		var buf [2]byte
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return "", err
		}
		length = (int(b0&^0xE0) << 16) | (int(buf[0]) << 8) | int(buf[1])
	case b0&0xF0 == 0xE0:
		var buf [3]byte
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return "", err
		}
		length = (int(b0&^0xF0) << 24) | (int(buf[0]) << 16) | (int(buf[1]) << 8) | int(buf[2])
	case b0 == 0xF0:
		var buf [4]byte
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			return "", err
		}
		length = (int(buf[0]) << 24) | (int(buf[1]) << 16) | (int(buf[2]) << 8) | int(buf[3])
	default:
		return "", fmt.Errorf("invalid RouterOS API word length prefix 0x%02x", b0)
	}
	if length < 0 || length > maxRouterOSAPIWordLength {
		return "", fmt.Errorf("RouterOS API word length %d exceeds limit", length)
	}
	if length == 0 {
		return "", nil
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(r, data); err != nil {
		return "", err
	}
	return string(data), nil
}

// routerOSAPIInput implements Input for a live RouterOS native API-SSL endpoint.
type routerOSAPIInput struct {
	cfg      *Config
	spec     InputSpec
	resolve  CredentialResolver
	dialTLS  DialTLSFunc
	now      func() time.Time
	restFall *routerOSRESTInput

	mu     sync.RWMutex
	health InputHealth
}

func newRouterOSAPIInput(cfg *Config, spec InputSpec, opts SessionInputOptions) *routerOSAPIInput {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	res := opts.ResolveCredential
	if res == nil {
		res = DefaultResolveCredential
	}
	inp := &routerOSAPIInput{
		cfg:     cfg,
		spec:    spec,
		resolve: res,
		dialTLS: opts.DialTLS,
		now:     nowFn,
		health: InputHealth{
			Name:   spec.Name,
			Type:   InputRouterOSAPI,
			Router: spec.Router,
			Site:   spec.Site,
			Stream: spec.Stream,
			State:  "idle",
		},
	}
	if spec.FallbackREST {
		restSpec := spec
		restSpec.Type = InputRouterOSREST
		if h, p, err := net.SplitHostPort(restSpec.Address); err == nil && p == defaultRouterOSAPIPort {
			restSpec.Address = net.JoinHostPort(h, "443")
		}
		inp.restFall = newRouterOSRESTInput(cfg, restSpec, opts)
	}
	return inp
}

func isTLSVerifyError(err error) bool {
	if err == nil {
		return false
	}
	var hostErr x509.HostnameError
	var certErr x509.CertificateInvalidError
	var authErr x509.UnknownAuthorityError
	var sysErr x509.SystemRootsError
	if errors.As(err, &hostErr) || errors.As(err, &certErr) || errors.As(err, &authErr) || errors.As(err, &sysErr) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "x509:") || strings.Contains(low, "tls: failed to verify")
}

func (a *routerOSAPIInput) Spec() InputSpec { return a.spec }

func (a *routerOSAPIInput) Health() InputHealth {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.health
}

func (a *routerOSAPIInput) setHealth(fn func(*InputHealth)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	fn(&a.health)
}

func (a *routerOSAPIInput) connect(ctx context.Context) (*routerOSConn, error) {
	a.setHealth(func(h *InputHealth) { h.State = "connecting"; h.LastError = "" })
	cred, err := a.resolve(ctx, a.spec.CredentialsRef)
	if err != nil {
		a.setHealth(func(h *InputHealth) { h.State = "auth-error"; h.LastError = err.Error() })
		return nil, fmt.Errorf("%w: %v", ErrAuthFailed, err)
	}
	tlsCfg, err := BuildTLSConfig(a.spec.Address, a.spec.ServerName, a.spec.TLSCertB64, a.now)
	if err != nil {
		a.setHealth(func(h *InputHealth) { h.State = "error"; h.LastError = err.Error() })
		return nil, err
	}
	conn, err := dialRouterOSAPI(ctx, a.spec.Address, tlsCfg, a.dialTLS)
	if err != nil {
		state := "offline"
		if isTLSVerifyError(err) {
			state = "tls-error"
		}
		a.setHealth(func(h *InputHealth) { h.State = state; h.LastError = err.Error() })
		return nil, err
	}
	if err := conn.login(ctx, cred); err != nil {
		_ = conn.Close()
		if errors.Is(err, ErrAuthFailed) {
			a.setHealth(func(h *InputHealth) { h.State = "auth-error"; h.LastError = err.Error() })
		} else {
			a.setHealth(func(h *InputHealth) { h.State = "error"; h.LastError = err.Error() })
		}
		return nil, err
	}
	a.setHealth(func(h *InputHealth) { h.State = "connected"; h.LastError = "" })
	return conn, nil
}

func (a *routerOSAPIInput) Snapshot(ctx context.Context, limit int, f Filter) ([]Entry, []SourceDiagnostic, error) {
	conn, err := a.connect(ctx)
	if err != nil {
		if a.restFall != nil && !errors.Is(err, ErrAuthFailed) && !isTLSVerifyError(err) {
			entries, diags, rerr := a.restFall.Snapshot(ctx, limit, f)
			if len(entries) > 0 || (rerr == nil && len(diags) == 0) {
				return entries, diags, rerr
			}
			// Preserve primary API-SSL error alongside any REST fallback diagnostic.
			allDiags := append([]SourceDiagnostic{{Time: a.now(), Kind: "source", File: a.spec.Name, Message: fmt.Sprintf("API-SSL failed: %v", err)}}, diags...)
			return entries, allDiags, rerr
		}
		return nil, []SourceDiagnostic{{Time: a.now(), Kind: "source", File: a.spec.Name, Message: err.Error()}}, nil
	}
	defer conn.Close()

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.conn.SetDeadline(time.Now())
		case <-done:
		}
	}()
	_ = conn.conn.SetDeadline(time.Now().Add(defaultAPICommandTimeout))

	if err := conn.writeSentence("/log/print", ".tag=snap"); err != nil {
		return nil, []SourceDiagnostic{{Time: a.now(), Kind: "source", File: a.spec.Name, Message: err.Error()}}, nil
	}

	var entries []Entry
	for {
		s, err := conn.readSentence()
		if err != nil {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			return entries, []SourceDiagnostic{{Time: a.now(), Kind: "source", File: a.spec.Name, Message: err.Error()}}, nil
		}
		switch s.Word {
		case "!re":
			if isIgnorableLogSentence(s) {
				continue
			}
			e := a.cfg.BuildStructuredEntry(RawLogRecord{
				RecordID:   s.Attrs[".id"],
				Time:       s.Attrs["time"],
				Topics:     s.Attrs["topics"],
				Message:    s.Attrs["message"],
				Buffer:     s.Attrs["buffer"],
				ReceivedAt: a.now(),
			}, a.spec, a.now())
			entries = append(entries, e)
		case "!done":
			entries = trimRecentEntries(entries, a.spec.RecentEntries, limit)
			entries = filterWindowEntries(entries, f)
			a.recordEntryBounds(entries)
			return entries, nil, nil
		case "!trap", "!fatal":
			return nil, []SourceDiagnostic{{Time: a.now(), Kind: "source", File: a.spec.Name, Message: s.Attrs["message"]}}, nil
		}
	}
}

func (a *routerOSAPIInput) Watch(ctx context.Context, startAtEnd bool, out chan<- InputEvent) error {
	backoff := 500 * time.Millisecond
	const maxBackoff = 30 * time.Second
	var seenIDs []string
	seenSet := map[string]bool{}
	firstConnect := true

	rememberID := func(id string) {
		if id == "" || seenSet[id] {
			return
		}
		seenSet[id] = true
		seenIDs = append(seenIDs, id)
		if len(seenIDs) > 4096 {
			evict := seenIDs[0]
			seenIDs = seenIDs[1:]
			delete(seenSet, evict)
		}
	}

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		conn, err := a.connect(ctx)
		if err != nil {
			if errors.Is(err, ErrAuthFailed) {
				emitInputDiag(ctx, out, SourceDiagnostic{Time: a.now(), Kind: "auth", File: a.spec.Name, Message: err.Error()})
				return err
			}
			if isTLSVerifyError(err) {
				a.setHealth(func(h *InputHealth) { h.State = "tls-error"; h.LastError = err.Error() })
				emitInputDiag(ctx, out, SourceDiagnostic{Time: a.now(), Kind: "tls", File: a.spec.Name, Message: err.Error()})
				if !sleepWithJitter(ctx, backoff) {
					return ctx.Err()
				}
				backoff = min(backoff*2, maxBackoff)
				continue
			}
			if a.restFall != nil {
				emitInputDiag(ctx, out, SourceDiagnostic{Time: a.now(), Kind: "source", File: a.spec.Name, Message: fmt.Sprintf("API-SSL unavailable (%v), falling back to HTTPS REST", err)})
				return a.restFall.Watch(ctx, startAtEnd, out)
			}
			a.setHealth(func(h *InputHealth) { h.State = "reconnecting"; h.LastError = err.Error() })
			emitInputDiag(ctx, out, SourceDiagnostic{Time: a.now(), Kind: "source", File: a.spec.Name, Message: fmt.Sprintf("reconnecting to %s: %v", a.spec.Name, err)})
			if !sleepWithJitter(ctx, backoff) {
				return ctx.Err()
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}

		backoff = 500 * time.Millisecond
		cmdWords := []string{"/log/print", ".tag=follow"}
		if firstConnect && startAtEnd {
			cmdWords = append(cmdWords, "=follow-only=")
		} else {
			cmdWords = append(cmdWords, "=follow=")
		}

		stopCancel := make(chan struct{})
		go func(c *routerOSConn) {
			select {
			case <-ctx.Done():
				_ = c.writeSentence("/cancel", "=tag=follow")
				_ = c.conn.SetDeadline(time.Now())
			case <-stopCancel:
			}
		}(conn)

		err = conn.writeSentence(cmdWords...)
		if err == nil {
			firstConnect = false
			var snapBuf []Entry
			streaming := startAtEnd
			for {
				s, rerr := conn.readSentence()
				if rerr != nil {
					err = rerr
					break
				}
				switch s.Word {
				case "!re":
					if isIgnorableLogSentence(s) {
						if recID := s.Attrs[".id"]; recID != "" {
							delete(seenSet, recID)
						}
						continue
					}
					recID := s.Attrs[".id"]
					if recID != "" && seenSet[recID] {
						continue
					}
					rememberID(recID)
					e := a.cfg.BuildStructuredEntry(RawLogRecord{
						RecordID:   recID,
						Time:       s.Attrs["time"],
						Topics:     s.Attrs["topics"],
						Message:    s.Attrs["message"],
						Buffer:     s.Attrs["buffer"],
						ReceivedAt: a.now(),
					}, a.spec, a.now())
					a.recordSingleEntry(e)
					if !streaming && a.spec.RecentEntries > 0 {
						snapBuf = append(snapBuf, e)
						// Emit immediately once recent entries window is met or live arrives.
						if len(snapBuf) > a.spec.RecentEntries {
							snapBuf = snapBuf[len(snapBuf)-a.spec.RecentEntries:]
						}
						streaming = true
						for _, buffered := range snapBuf {
							if !sendInputEvent(ctx, out, InputEvent{Entry: &buffered}) {
								close(stopCancel)
								_ = conn.Close()
								return ctx.Err()
							}
						}
						snapBuf = nil
						continue
					}
					if !sendInputEvent(ctx, out, InputEvent{Entry: &e}) {
						close(stopCancel)
						_ = conn.Close()
						return ctx.Err()
					}
				case "!trap":
					err = fmt.Errorf("routeros follow trap: %s", s.Attrs["message"])
				case "!done", "!fatal":
					if s.Word == "!fatal" {
						err = fmt.Errorf("routeros fatal: %s", s.Attrs["message"])
					}
				}
				if err != nil || s.Word == "!done" || s.Word == "!fatal" {
					break
				}
			}
		}
		close(stopCancel)
		_ = conn.Close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		a.setHealth(func(h *InputHealth) {
			h.State = "reconnecting"
			h.GapCount++
			if err != nil {
				h.LastError = err.Error()
			}
		})
		emitInputDiag(ctx, out, SourceDiagnostic{
			Time:    a.now(),
			Kind:    "reconnect",
			File:    a.spec.Name,
			Message: fmt.Sprintf("router %s connection closed (%v); reconnecting", a.spec.Router, err),
		})
		if !sleepWithJitter(ctx, backoff) {
			return ctx.Err()
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (a *routerOSAPIInput) recordEntryBounds(entries []Entry) {
	if len(entries) == 0 {
		return
	}
	a.setHealth(func(h *InputHealth) {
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

func (a *routerOSAPIInput) recordSingleEntry(e Entry) {
	if e.Timestamp.IsZero() {
		return
	}
	a.setHealth(func(h *InputHealth) {
		if h.EarliestEvent.IsZero() || e.Timestamp.Before(h.EarliestEvent) {
			h.EarliestEvent = e.Timestamp
		}
		if e.Timestamp.After(h.LastEvent) {
			h.LastEvent = e.Timestamp
		}
	})
}

func trimRecentEntries(entries []Entry, recent, maxBuf int) []Entry {
	if recent > 0 && len(entries) > recent {
		entries = entries[len(entries)-recent:]
	}
	if maxBuf > 0 && len(entries) > maxBuf {
		entries = entries[len(entries)-maxBuf:]
	}
	return entries
}

func filterWindowEntries(entries []Entry, f Filter) []Entry {
	if f.Since == nil && f.Until == nil {
		return entries
	}
	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if !e.Timestamp.IsZero() {
			if f.Since != nil && e.Timestamp.Before(*f.Since) {
				continue
			}
			if f.Until != nil && e.Timestamp.After(*f.Until) {
				continue
			}
		}
		out = append(out, e)
	}
	return out
}

func sleepWithJitter(ctx context.Context, d time.Duration) bool {
	// Deterministic small jitter based on wall nanoseconds without math/rand global lock.
	jitter := time.Duration(time.Now().UnixNano()%250) * time.Millisecond
	t := time.NewTimer(d + jitter)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ParseRouterOSHexID parses RouterOS ".id" strings like "*1A" for ordering/generation tests.
func ParseRouterOSHexID(id string) (uint64, bool) {
	if !strings.HasPrefix(id, "*") {
		return 0, false
	}
	v, err := strconv.ParseUint(strings.TrimPrefix(id, "*"), 16, 64)
	return v, err == nil
}
