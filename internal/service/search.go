package service

// Search and filter escaping shared by the task commands. Milestone 7 extends
// this file with EscapeTaskQuery; this milestone adds the single-value block
// reason filter escape.

import (
	"fmt"
	"strings"
)

const (
	// MaxBlockReasonBytes is the maximum block reason length in bytes
	// (SPEC 8.8).
	MaxBlockReasonBytes = 500
	// MaxBlockReasons is the maximum number of reasons a task may hold
	// (SPEC 6.2). The database layer enforces the same cap defensively.
	MaxBlockReasons = 32
	// MaxTaskQueryBytes is the maximum raw list query length in bytes
	// (SPEC 8.12).
	MaxTaskQueryBytes = 256
	// MaxTaskQueryTerms is the maximum number of whitespace-split query terms
	// (SPEC 8.12).
	MaxTaskQueryTerms = 8
)

// escapeLike escapes '%', '_', and '\' with a backslash so SQLite's
// `LIKE ... ESCAPE '\'` treats them literally.
func escapeLike(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '%', '_', '\\':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// EscapeTaskQuery trims a raw list query, splits it on whitespace, and returns
// the escaped terms for the bounded search. It rejects an empty-after-trim
// query, a raw query over MaxTaskQueryBytes, more than MaxTaskQueryTerms
// terms, and any term with no letter or digit.
func EscapeTaskQuery(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, invalidParamError("query", raw,
			"The 'query' parameter must not be empty.")
	}
	if len(raw) > MaxTaskQueryBytes {
		return nil, invalidParamError("query", raw,
			fmt.Sprintf("The 'query' parameter must be at most %d bytes.", MaxTaskQueryBytes))
	}

	fields := strings.Fields(trimmed)
	if len(fields) > MaxTaskQueryTerms {
		return nil, invalidParamError("query", raw,
			fmt.Sprintf("The 'query' parameter must contain at most %d terms.", MaxTaskQueryTerms))
	}

	terms := make([]string, 0, len(fields))
	for _, field := range fields {
		if !hasLetterOrDigit(field) {
			return nil, invalidParamError("query", raw,
				"Each query term must contain at least one letter or digit.")
		}
		terms = append(terms, escapeLike(field))
	}
	return terms, nil
}

// EscapeBlockReason trims a raw block_reason list filter and escapes '%', '_',
// and '\' with a backslash so SQLite's `LIKE ... ESCAPE '\'` treats them
// literally. It rejects an empty-after-trim value and a value longer than
// MaxBlockReasonBytes with an INVALID_ARGUMENT error whose invalid_parameters
// payload carries the raw value.
func EscapeBlockReason(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", invalidParamError("block_reason", raw,
			"The 'block_reason' parameter must not be empty.")
	}
	if len(trimmed) > MaxBlockReasonBytes {
		return "", invalidParamError("block_reason", raw,
			fmt.Sprintf("The 'block_reason' parameter must be at most %d bytes.", MaxBlockReasonBytes))
	}

	return escapeLike(trimmed), nil
}
