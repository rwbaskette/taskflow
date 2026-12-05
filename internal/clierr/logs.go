package clierr

import (
	"slices"
	"strings"

	"github.com/rwbaskette/taskflow/internal/db"
)

// ValidateLogCategory reports whether category is one of the fixed log
// categories. The input is trimmed and lowercased before the comparison; an
// empty value is valid and means "use the default / apply no filter". This
// helper lives in clierr so that cmd/ never imports database constants
// directly (SPEC 9.3); it delegates to db.ValidCategories so the allowed list
// cannot drift.
func ValidateLogCategory(category string) error {
	normalized := strings.ToLower(strings.TrimSpace(category))
	if normalized == "" {
		return nil
	}
	if slices.Contains(db.ValidCategories, normalized) {
		return nil
	}
	return &CLIError{
		Code:    ErrInvalidArgument,
		Message: "Invalid value for category: allowed values are " + strings.Join(db.ValidCategories, ", "),
		InvalidParams: map[string]interface{}{
			"category": category,
		},
	}
}
