package doctor

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
)

type marker struct {
	found *regexp.Regexp
	kind  string
}

func says(text, kind string) marker {
	return marker{regexp.MustCompile(regexp.QuoteMeta(text)), kind}
}

var markers = []marker{
	says(": not found (status ", "not_found"),
	says(": access refused (status ", "access_refused"),
	{regexp.MustCompile(`: unexpected status ([1-5][0-9]{2}) `), "status_$1"},
	says(": unexpected content type ", "content_type"),
	says(": response larger than the ", "response_too_large"),
	says(": server asked to wait ", "asked_to_wait"),
	says(": gave up after ", "gave_up"),
	says(": the server ignored the range from byte ", "range_ignored"),
	says(": the source replaced the file (", "replaced_at_the_source"),
	says(": the server redirected it from https to plain http", "insecure_redirect"),
	says(", which is not a host that its source declares", "foreign_host"),
	says(": only http and https endpoints are supported", "unsupported_address"),
	says(": progress journal ", "journal"),
	{regexp.MustCompile(`transition \S+ → \S+ (?:with groups|is not in)`), "transition"},
	{regexp.MustCompile(`: cannot (?:fsync|lock|mkdir|open|read|remove|rename|stat|sync|take a download|truncate|write)\b`), "disk"},
	says(" needed for what is still to download with a ", "low_space"),
	says(": the disk is full", "disk_full"),
	{regexp.MustCompile(`: expected \S+, the source sent `), "another_format"},
	says(": a file is already at the final path", "final_exists"),
	says(": a partial file colligo did not write is already there", "part_exists"),
	says(": the body ended at byte ", "body_cut"),
	says(": the source did not declare the size of the file", "size_unknown"),
	{regexp.MustCompile(`: the source declares [0-9]+ bytes and serves `), "size_served"},
	{regexp.MustCompile(`: (?:MD5|SHA-256|BSD sum) [0-9a-f ]+, the source declares `), "checksum"},
	says(": the content does not match the groups verified while it arrived", "root"),
	says(": abandoned", "abandoned"),
	says(": an earlier read found that it no longer matches ", "stale"),
	says(": recorded as done, but ", "changed_after_done"),
	{regexp.MustCompile(`: (?:[a-z]+ is not a state a download resumes from|(?:downloading|verifying|validating|done|invalid) )`), "journal_state"},
	says("no such host", "no_such_host"),
	says("connection refused", "connection_refused"),
	says("connection reset", "connection_reset"),
	says("network is unreachable", "network_unreachable"),
	says("no route to host", "network_unreachable"),
	says("cannot assign requested address", "network_unreachable"),
	{regexp.MustCompile(`(?i)deadline exceeded|timeout|no data for`), "timeout"},
	{regexp.MustCompile(`tls: |x509: `), "tls"},
	{regexp.MustCompile(`\bEOF\b`), "connection_cut"},
	says("read-only file system", "read_only"),
	says("permission denied", "permission"),
	says("input/output error", "input_output"),
}

// Kind names what the message of an error says went wrong, from the outer error
// to its cause, in words of colligo alone: nothing of the message is in it.
func Kind(message string) string {
	type match struct {
		at   int
		kind string
	}
	var found []match
	for _, m := range markers {
		if at := m.found.FindStringSubmatchIndex(message); at != nil {
			found = append(found, match{at[0], string(m.found.ExpandString(nil, m.kind, message, at))})
		}
	}
	if len(found) == 0 {
		return "other"
	}
	slices.SortStableFunc(found, func(a, b match) int { return cmp.Compare(a.at, b.at) })
	var kinds []string
	for _, m := range found {
		if !slices.Contains(kinds, m.kind) {
			kinds = append(kinds, m.kind)
		}
	}
	return strings.Join(kinds, ", ")
}
