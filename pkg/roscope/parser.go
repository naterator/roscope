package roscope

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ParseLine parses one rsyslog line from a RouterOS log file, preserving the original line
// and flagging sender/host/file mismatches, clock skew, or malformed structure.
func (c *Config) ParseLine(raw string, loc SourceLocation) Entry {
	return c.parseLine(raw, loc, nil)
}

func (c *Config) parseLine(raw string, loc SourceLocation, input *InputSpec) Entry {
	skewThreshold := c.spec.ClockSkew
	trimmedRight := strings.TrimRight(raw, "\r\n")
	file := c.files[rotation.ReplaceAllString(filepath.Base(loc.File), "")]
	stream, fileSite := file.Stream, file.Site
	if file.Name == "" {
		stream, fileSite = c.spec.DefaultStream, SiteUnknown
	}
	if input != nil {
		if input.Stream != "" {
			stream = input.Stream
		}
		if input.Site != "" {
			fileSite = input.Site
		}
	}
	entry := Entry{
		config:   c,
		Site:     fileSite,
		Stream:   stream,
		Router:   "unknown",
		RawLine:  trimmedRight,
		Location: loc,
	}
	if input != nil {
		applyInputMetadata(&entry, *input)
	}

	m := c.header.FindStringSubmatch(trimmedRight)
	if m == nil {
		entry.Malformed = true
		entry.ParseError = "unrecognized rsyslog line format"
		entry.PrimaryTopic = "parse"
		entry.Message = strings.TrimSpace(trimmedRight)
		entry.MaskedMessage = entry.Display(entry.Message, false)
		entry.IdentityFlags = append(entry.IdentityFlags, "unknown-format")
		c.setLevel(&entry)
		return entry
	}

	get := func(name string) string {
		if i := c.header.SubexpIndex(name); i >= 0 {
			return m[i]
		}
		return ""
	}
	ts, err := time.Parse(time.RFC3339Nano, get("timestamp"))
	if err != nil {
		entry.Malformed = true
		entry.ParseError = fmt.Sprintf("invalid reported timestamp %q", get("timestamp"))
		entry.IdentityFlags = append(entry.IdentityFlags, "invalid-timestamp")
	} else {
		entry.Timestamp = ts.UTC()
	}

	if get("received") != "" {
		recv, rerr := time.Parse(time.RFC3339Nano, get("received"))
		if rerr != nil {
			entry.Malformed = true
			entry.ParseError = fmt.Sprintf("invalid received timestamp %q", get("received"))
			entry.IdentityFlags = append(entry.IdentityFlags, "invalid-received-timestamp")
		} else {
			recvUTC := recv.UTC()
			entry.ReceivedAt = &recvUTC
			if !entry.Timestamp.IsZero() {
				skew := recvUTC.Sub(entry.Timestamp)
				entry.ClockSkew = &skew
				if skew > skewThreshold || skew < -skewThreshold {
					entry.HasClockSkew = true
					entry.IdentityFlags = append(entry.IdentityFlags, fmt.Sprintf("clock-skew:%s", skew.Round(time.Millisecond)))
				}
			}
		}
	}

	entry.SourceIP = get("source_ip")
	entry.ReportedHost = get("reported_host")
	tagRaw := get("topics")
	msg := strings.TrimSpace(get("message"))
	entry.Message = msg
	entry.MaskedMessage = entry.Display(msg, false)

	// Parse comma-separated topics.
	for _, part := range strings.Split(tagRaw, ",") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p != "" {
			entry.Topics = append(entry.Topics, p)
		}
	}
	if len(entry.Topics) == 0 {
		entry.Malformed = true
		entry.ParseError = "empty topics tag"
		entry.IdentityFlags = append(entry.IdentityFlags, "empty-topics")
	}

	// Map sender IP and reported host to expected router and verify file alignment.
	ipSpec, ipOK := c.byIP[entry.SourceIP]
	hostSpec, hostOK := c.lookupHost(entry.ReportedHost)

	switch {
	case ipOK && hostOK && ipSpec.Name == hostSpec.Name:
		entry.Router = ipSpec.Name
		if ipSpec.Site != "" && ipSpec.Site != SiteUnknown {
			entry.Site = ipSpec.Site
		}
	case ipOK && hostOK && ipSpec.Name != hostSpec.Name:
		entry.Router = ipSpec.Name
		if ipSpec.Site != "" && ipSpec.Site != SiteUnknown {
			entry.Site = ipSpec.Site
		}
		entry.HasMismatch = true
		entry.IdentityFlags = append(entry.IdentityFlags, fmt.Sprintf("host-ip-mismatch:%s!=%s", entry.SourceIP, entry.ReportedHost))
	case ipOK && !hostOK:
		entry.Router = ipSpec.Name
		if ipSpec.Site != "" && ipSpec.Site != SiteUnknown {
			entry.Site = ipSpec.Site
		}
		if ipSpec.Hostname != "" {
			entry.HasMismatch = true
			entry.IdentityFlags = append(entry.IdentityFlags, fmt.Sprintf("unexpected-host:%s", entry.ReportedHost))
		}
	case !ipOK && hostOK:
		entry.Router = hostSpec.Name
		if hostSpec.Site != "" && hostSpec.Site != SiteUnknown {
			entry.Site = hostSpec.Site
		}
		if hostSpec.SourceIP != "" {
			entry.HasMismatch = true
			entry.IdentityFlags = append(entry.IdentityFlags, fmt.Sprintf("unexpected-source-ip:%s", entry.SourceIP))
		}
	default:
		if input != nil && input.Router != "" {
			entry.Router = input.Router
			if r, ok := c.byName[input.Router]; ok && r.Site != "" && r.Site != SiteUnknown {
				entry.Site = r.Site
			}
		} else {
			entry.Router = entry.ReportedHost
			if entry.Router == "" {
				entry.Router = "unknown"
			}
			if c.strictRouters {
				entry.HasMismatch = true
				entry.IdentityFlags = append(entry.IdentityFlags, fmt.Sprintf("unknown-sender:%s/%s", entry.SourceIP, entry.ReportedHost))
			}
		}
	}

	if fileSite != SiteUnknown && entry.Site != SiteUnknown && fileSite != entry.Site {
		entry.HasMismatch = true
		entry.IdentityFlags = append(entry.IdentityFlags, fmt.Sprintf("file-site-mismatch:%s-in-%s", entry.Site, fileSite))
	}

	entry.PrimaryTopic = "unknown"
	for i, t := range entry.Topics {
		if i == 0 {
			entry.PrimaryTopic = t
		}
		if !slices.Contains(c.spec.SkipTopics, t) {
			entry.PrimaryTopic = t
			break
		}
	}
	c.extract(&entry)
	c.setLevel(&entry)
	return entry
}

func (c *Config) setLevel(e *Entry) {
	for i := range c.spec.Levels {
		l := &c.spec.Levels[i]
		if c.matches(&l.When, e, Filter{}) {
			e.Level = l.Level
			e.parsedLevel = l.Level
			return
		}
	}
}

func (c *Config) extract(e *Entry) {
	for i := range c.spec.Extractors {
		x := &c.spec.Extractors[i]
		if !c.matches(&x.When, e, Filter{}) {
			continue
		}
		indices := x.re.FindStringSubmatchIndex(e.Message)
		if indices == nil {
			continue
		}
		for j, name := range x.re.SubexpNames() {
			if name == "" || indices[2*j] < 0 {
				continue
			}
			v := e.Message[indices[2*j]:indices[2*j+1]]
			switch name {
			case "account":
				e.Account = v
			case "client_ip":
				e.ClientIP = v
			case "transport":
				e.Transport = norm(v)
			case "interface":
				e.Interface = v
			case "mac":
				e.MAC = strings.ToUpper(v)
			case "wg_interface":
				e.WGInterface = v
			case "wg_peer":
				e.WGPeer = v
			case "script_name":
				e.ScriptName = v
			default:
				if e.captures == nil {
					e.captures = map[string]string{}
				}
				e.captures[name] = v
			}
		}
		e.Action = string(x.re.ExpandString(nil, x.Action, e.Message, indices))
		return
	}
}

func (e *Entry) field(name string) string {
	switch name {
	case "site":
		return string(e.Site)
	case "stream":
		return string(e.Stream)
	case "router":
		return e.Router
	case "source_ip":
		return e.SourceIP
	case "reported_host":
		return e.ReportedHost
	case "primary_topic":
		return e.PrimaryTopic
	case "topics":
		return strings.Join(e.Topics, ",")
	case "message":
		return e.Message
	case "malformed":
		return strconv.FormatBool(e.Malformed)
	case "mismatch":
		return strconv.FormatBool(e.HasMismatch)
	case "clock_skew":
		return strconv.FormatBool(e.HasClockSkew)
	case "parse_error":
		return e.ParseError
	case "identity_flags":
		return strings.Join(e.IdentityFlags, ", ")
	case "level":
		return string(e.Level)
	case "action":
		return e.Action
	case "account":
		return e.Account
	case "client_ip":
		return e.ClientIP
	case "transport":
		return e.Transport
	case "interface":
		return e.Interface
	case "mac":
		return e.MAC
	case "wg_interface":
		return e.WGInterface
	case "wg_peer":
		return e.WGPeer
	case "input":
		return e.InputName
	case "source_kind":
		return string(e.SourceKind)
	case "script_name":
		return e.ScriptName
	case "file":
		return filepath.Base(e.Location.File)
	}
	return e.captures[name]
}

func (c *Config) matches(m *condition, e *Entry, f Filter) bool {
	if m.Enabled != "" && !c.Enabled(f, m.Enabled) {
		return false
	}
	for _, t := range m.Topics {
		if !slices.Contains(e.Topics, t) {
			return false
		}
	}
	for _, t := range m.ExcludeTopics {
		if slices.Contains(e.Topics, t) {
			return false
		}
	}
	if len(m.AnyTopic) > 0 && !slices.ContainsFunc(m.AnyTopic, func(t string) bool { return slices.Contains(e.Topics, t) }) {
		return false
	}
	for k, v := range m.Is {
		if e.field(k) != v {
			return false
		}
	}
	for k, re := range m.regex {
		if !re.MatchString(e.field(k)) {
			return false
		}
	}
	for k, set := range m.InSet {
		v := e.field(k)
		if !slices.ContainsFunc(c.spec.Sets[set], func(s string) bool { return strings.EqualFold(v, s) }) {
			return false
		}
	}
	for i := range m.Any {
		if c.matches(&m.Any[i], e, f) {
			return true
		}
	}
	return len(m.Any) == 0
}
