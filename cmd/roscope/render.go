package roscopecmd

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/naterator/roscope/pkg/roscope"
)

var validFields = map[string]bool{
	"id":            true,
	"timestamp":     true,
	"site":          true,
	"stream":        true,
	"router":        true,
	"source_ip":     true,
	"reported_host": true,
	"level":         true,
	"topic":         true,
	"topics":        true,
	"count":         true,
	"rule_id":       true,
	"disposition":   true,
	"summary":       true,
	"message":       true,
	"raw_line":      true,
	"account":       true,
	"client_ip":     true,
	"transport":     true,
	"interface":     true,
	"mac":           true,
	"wg_peer":       true,
}

func validateFields(spec string) ([]string, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	parts := strings.Split(spec, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		name := strings.ToLower(strings.TrimSpace(p))
		if !validFields[name] {
			return nil, &roscope.Error{
				Op:      "validate_fields",
				Code:    "unknown_field",
				Message: fmt.Sprintf("unknown field %q", name),
				Cause:   roscope.ErrInvalidOption,
			}
		}
		out = append(out, name)
	}
	return out, nil
}

func fieldValue(r roscope.DisplayRow, field string) string {
	e := r.Entry
	switch field {
	case "id":
		return r.ID
	case "timestamp":
		if r.LastSeen.IsZero() {
			return ""
		}
		return r.LastSeen.UTC().Format("2006-01-02T15:04:05.000Z")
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
	case "level":
		return string(e.Level)
	case "topic":
		return e.PrimaryTopic
	case "topics":
		return strings.Join(e.Topics, ",")
	case "count":
		return fmt.Sprintf("%d", r.Count)
	case "rule_id":
		return e.RuleID
	case "disposition":
		return string(e.Disposition)
	case "summary":
		return escapeTSV(r.Summary)
	case "message":
		return escapeTSV(e.MaskedMessage)
	case "raw_line":
		return escapeTSV(e.Display(e.RawLine, false))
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
	case "wg_peer":
		return e.WGPeer
	default:
		return ""
	}
}

func escapeTSV(s string) string {
	s = strings.ReplaceAll(s, "\t", "\\t")
	s = strings.ReplaceAll(s, "\n", "\\n")
	s = strings.ReplaceAll(s, "\r", "")
	return s
}

func writeRowsHuman(w io.Writer, rows []roscope.DisplayRow, useColor bool, styler cliStyler) error {
	if len(rows) == 0 {
		return nil
	}
	hdr := fmt.Sprintf("%-20s %-7s %-5s %-10s %s", "Time UTC", "Router", "Level", "Topic", "Event")
	if useColor && styler.outColor {
		hdr = styler.outHeading(hdr)
	}
	if _, err := fmt.Fprintln(w, hdr); err != nil {
		return err
	}
	for _, r := range rows {
		if err := writeSingleRowHuman(w, r, useColor, styler); err != nil {
			return err
		}
	}
	return nil
}

func writeSingleRowHuman(w io.Writer, r roscope.DisplayRow, useColor bool, styler cliStyler) error {
	ts := "---- -- -- --:--:-- "
	if !r.LastSeen.IsZero() {
		ts = r.LastSeen.UTC().Format("2006-01-02 15:04:05")
	}
	lvlStr := fmt.Sprintf("%-5s", r.Entry.Level)
	if useColor {
		lvlStr = styler.level(r.Entry.Level, lvlStr, true)
	}
	rtr := truncCell(r.Entry.Router, 7)
	topic := truncCell(r.Entry.PrimaryTopic, 10)
	tsFormatted := fmt.Sprintf("%-20s", ts)
	topicFormatted := fmt.Sprintf("%-10s", topic)
	if useColor && styler.outColor {
		tsFormatted = styler.outMuted(tsFormatted)
		topicFormatted = styler.outMuted(topicFormatted)
	}
	_, err := fmt.Fprintf(w, "%s %-7s %s %s %s\n", tsFormatted, rtr, lvlStr, topicFormatted, roscope.SanitizeDisplay(r.Summary))
	return err
}

func truncCell(s string, maxW int) string {
	s = roscope.SanitizeDisplay(s)
	if ansi.StringWidth(s) <= maxW {
		return s
	}
	return ansi.Truncate(s, maxW, "…")
}

func writeRowsJSON(w io.Writer, rows []roscope.DisplayRow) error {
	if rows == nil {
		rows = []roscope.DisplayRow{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(rows)
}

func writeRowsJSONL(w io.Writer, rows []roscope.DisplayRow) error {
	enc := json.NewEncoder(w)
	for _, r := range rows {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	return nil
}

func writeRowsFields(w io.Writer, rows []roscope.DisplayRow, fields []string, noHeader bool) error {
	if !noHeader {
		if _, err := fmt.Fprintln(w, strings.Join(fields, "\t")); err != nil {
			return err
		}
	}
	for _, r := range rows {
		vals := make([]string, len(fields))
		for i, f := range fields {
			vals[i] = fieldValue(r, f)
		}
		if _, err := fmt.Fprintln(w, strings.Join(vals, "\t")); err != nil {
			return err
		}
	}
	return nil
}

func writeStatsHuman(w io.Writer, res roscope.StatsResult, styler cliStyler) error {
	summary := fmt.Sprintf("Parsed: %d  Visible: %d  Hidden: %d  Grouped: %d -> %d  Reduction: %.1f%%",
		res.TotalParsed, res.VisibleRows, res.HiddenRows, res.GroupedRawRows, res.GroupedDisplayRows, res.ReductionPercent)
	if styler.outColor {
		summary = styler.outHeading(summary)
	}
	fmt.Fprintf(w, "%s\n\n", summary)

	var headers []string
	for _, d := range res.GroupBy {
		headers = append(headers, strings.ToUpper(d[:1])+d[1:])
	}
	headers = append(headers, "Count")
	var hdrLine strings.Builder
	for _, h := range headers {
		fmt.Fprintf(&hdrLine, "%-28s ", h)
	}
	if styler.outColor {
		fmt.Fprintln(w, styler.outKey(hdrLine.String()))
	} else {
		fmt.Fprintln(w, hdrLine.String())
	}

	for _, row := range res.Rows {
		for _, d := range res.GroupBy {
			var v string
			switch d {
			case "router":
				v = row.Router
			case "site":
				v = string(row.Site)
			case "rule":
				v = row.RuleID
			case "disposition":
				v = string(row.Disposition)
			case "topic":
				v = row.Topic
			case "level":
				v = string(row.Level)
			}
			fmt.Fprintf(w, "%-28s ", v)
		}
		fmt.Fprintf(w, "%d\n", row.Count)
	}

	for _, t := range orderedTrackers(res.LegacyTracker, res.Trackers) {
		if t.DisconnectCount > 0 || t.ReconnectCount > 0 {
			fmt.Fprintf(w, "\n%s: %d disconnects, %d reconnects, avg offline %s, max offline %s\n", roscope.SanitizeDisplay(t.Label), t.DisconnectCount, t.ReconnectCount, t.AverageOffline, t.MaxOffline)
		}
	}

	if len(res.TopRemaining) > 0 {
		h := "Top remaining visible patterns:"
		if styler.outColor {
			h = styler.outHeading(h)
		}
		fmt.Fprintf(w, "\n%s\n", h)
		for _, p := range res.TopRemaining {
			fmt.Fprintf(w, "  %5d  %-7s %-10s %s\n", p.Count, p.Router, p.Topic, p.Pattern)
		}
	}
	return nil
}

func writeReplayReportHuman(w io.Writer, rep roscope.ReplayReport, styler cliStyler) error {
	title := "# ROScope Dry Replay Report"
	if styler.outColor {
		title = styler.outHeading(title)
	}
	fmt.Fprintf(w, "%s\n\n", title)
	fmt.Fprintf(w, "- Directory: `%s`\n", rep.LogDir)
	fmt.Fprintf(w, "- Files scanned: %d (%s)\n", len(rep.FilesScanned), strings.Join(rep.FilesScanned, ", "))
	fmt.Fprintf(w, "- Total lines: %d (%s)\n", rep.TotalLines, strings.Join(rep.StreamSummary, ", "))
	fmt.Fprintf(w, "- Default visible rows (including %d grouped): %d\n", rep.GroupedDisplayRows, rep.VisibleRows)
	fmt.Fprintf(w, "- Hidden lines: %d | Grouped raw lines: %d\n", rep.HiddenLines, rep.GroupedLines)
	fmt.Fprintf(w, "- Default reduction: %.1f%%\n", rep.ReductionPercent)
	fmt.Fprintf(w, "- %s: %d | %s: %d\n", roscope.SanitizeDisplay(rep.FlaggedLabel), rep.FlaggedCount, roscope.SanitizeDisplay(rep.CriticalLabel), rep.CriticalCount)
	for _, t := range orderedTrackers(rep.LegacyTracker, rep.Trackers) {
		if t.DisconnectCount > 0 {
			fmt.Fprintf(w, "- %s: %d disconnects, %d reconnects, avg %s, max %s\n", roscope.SanitizeDisplay(t.ReplayLabel), t.DisconnectCount, t.ReconnectCount, t.AverageOffline, t.MaxOffline)
		}
	}
	sub1 := "## Rule breakdown by site"
	if styler.outColor {
		sub1 = styler.outHeading(sub1)
	}
	fmt.Fprintf(w, "\n%s\n", sub1)
	colHdr := fmt.Sprintf("%-10s %-32s %-10s %s", "Site", "Rule", "Action", "Count")
	if styler.outColor {
		colHdr = styler.outKey(colHdr)
	}
	fmt.Fprintln(w, colHdr)
	for _, r := range rep.ByRuleAndSite {
		fmt.Fprintf(w, "%-10s %-32s %-10s %d\n", r.Site, r.RuleID, r.Disposition, r.Count)
	}
	if len(rep.TopRemaining) > 0 {
		sub2 := "## Top remaining visible patterns"
		if styler.outColor {
			sub2 = styler.outHeading(sub2)
		}
		fmt.Fprintf(w, "\n%s\n", sub2)
		for _, p := range rep.TopRemaining {
			fmt.Fprintf(w, "  %5d  %-7s %-10s %s\n", p.Count, p.Router, p.Topic, p.Pattern)
		}
	}
	return nil
}

func writeDiagnostics(errOut io.Writer, diags []roscope.SourceDiagnostic, styler cliStyler) {
	for _, d := range diags {
		prefix := fmt.Sprintf("warning [%s]:", d.Kind)
		if styler.errColor {
			prefix = styler.errWarn(prefix)
		}
		fmt.Fprintf(errOut, "%s %s\n", prefix, roscope.SanitizeDisplay(d.Message))
	}
}

func orderedTrackers(legacy *roscope.TrackerStats, trackers map[string]roscope.TrackerStats) []roscope.TrackerStats {
	var result []roscope.TrackerStats
	if legacy != nil {
		result = append(result, *legacy)
	}
	for _, k := range slices.Sorted(maps.Keys(trackers)) {
		result = append(result, trackers[k])
	}
	return result
}
