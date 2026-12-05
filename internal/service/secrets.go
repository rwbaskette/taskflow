package service

// This file holds the advisory secret scan for the append-only project log
// (SPEC 8.20). The scan is a heuristic: it never blocks a write, it never
// returns the matched text, and it reports affected field names only. The
// warning document lives here, in the service layer, so `log add` and, later,
// batch mode share one implementation.

import (
	"encoding/json"
	"io"
	"regexp"
)

const (
	// SecretWarningCode is the stable warning_code value for a possible
	// credential in a log entry.
	SecretWarningCode = "POSSIBLE_SECRET"
	// SecretWarningMessage is the fixed advisory text. It names only "content"
	// in prose because the document wording is normative (SPEC 8.20); the
	// `fields` array carries the affected names exactly. It never echoes any
	// part of the matched text.
	SecretWarningMessage = "content looks like it contains a credential; the entry was written"
)

// secretPatterns holds the eight token-like patterns from SPEC 8.20,
// compiled once at package load so a scan never compiles a regexp. The order
// is not significant; the scan reports field names, never pattern identity.
var secretPatterns = []*regexp.Regexp{
	// API-key style prefixes.
	regexp.MustCompile(`sk-[A-Za-z0-9]{16,}`),
	// GitHub personal access tokens.
	regexp.MustCompile(`ghp_[A-Za-z0-9]{20,}`),
	// GitHub fine-grained personal access tokens.
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
	// AWS access key IDs.
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	// Slack tokens.
	regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`),
	// PEM private-key headers.
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	// JSON Web Tokens: two base64url segments that each start with eyJ.
	regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}`),
	// Assignment-style credentials. This is the only case-insensitive pattern
	// (SPEC 8.20).
	regexp.MustCompile(`(?i)(password|passwd|secret|token|api[_-]?key)\s*[:=]\s*\S{8,}`),
}

// secretWarningDoc is the exact warning document from SPEC 8.20. Field order is
// the document order, and encoding/json writes it compactly with no spaces.
type secretWarningDoc struct {
	Status      string   `json:"status"`
	WarningCode string   `json:"warning_code"`
	Message     string   `json:"message"`
	Fields      []string `json:"fields"`
}

// ScanForSecrets reports which of content and metadata look like they contain
// a credential. It returns "content", "metadata", or both, in that order, and
// nil when nothing matches. It never returns, logs, or exposes the matched
// text, and it only looks at the two field names it names.
//
// metadata is the compact metadata JSON string that is stored with the entry;
// an empty string means "no metadata" and is skipped. content and metadata are
// scanned separately so a pattern never matches across the field boundary.
func ScanForSecrets(content, metadata string) []string {
	var fields []string
	if matchesSecretPattern(content) {
		fields = append(fields, "content")
	}
	if metadata != "" && matchesSecretPattern(metadata) {
		fields = append(fields, "metadata")
	}
	return fields
}

// matchesSecretPattern reports whether s matches any of the eight patterns.
// The Go regexp engine is linear in the input, so eight patterns over a 16 KiB
// benign text stay cheap (SPEC 16.2 and the Milestone 13 acceptance).
func matchesSecretPattern(s string) bool {
	if s == "" {
		return false
	}
	for _, pattern := range secretPatterns {
		if pattern.MatchString(s) {
			return true
		}
	}
	return false
}

// SecretWarning returns the one-line warning document for the affected fields,
// or nil when fields is empty. The bytes carry no trailing newline and contain
// no part of the matched text. Batch mode reuses this to build its merged
// `warnings` array; `log add` writes it to stderr.
func SecretWarning(fields []string) []byte {
	if len(fields) == 0 {
		return nil
	}
	out, err := json.Marshal(secretWarningDoc{
		Status:      "warning",
		WarningCode: SecretWarningCode,
		Message:     SecretWarningMessage,
		Fields:      fields,
	})
	if err != nil {
		// The struct has only strings and a string slice, so Marshal cannot
		// fail; a nil result keeps the advisory path a no-op if it ever does.
		return nil
	}
	return out
}

// WriteSecretWarning writes the warning document to w as exactly one compact
// JSON line. It writes nothing when fields is empty and ignores write errors:
// the warning is advisory and must never change the command result or the exit
// code (SPEC 8.20 and 16.4).
func WriteSecretWarning(w io.Writer, fields []string) {
	line := SecretWarning(fields)
	if len(line) == 0 {
		return
	}
	_, _ = w.Write(line)
	_, _ = w.Write([]byte{'\n'})
}
