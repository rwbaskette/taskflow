package service

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/rwbaskette/taskflow/internal/clierr"
)

func TestEscapeTaskQuery(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    []string
		wantErr bool
	}{
		{
			name: "whitespace collapse",
			raw:  "  anchor \t  resolve  ",
			want: []string{"anchor", "resolve"},
		},
		{
			name: "256-byte cap succeeds",
			raw:  strings.Repeat("a", MaxTaskQueryBytes),
			want: []string{strings.Repeat("a", MaxTaskQueryBytes)},
		},
		{
			name:    "over 256 bytes errors",
			raw:     strings.Repeat("a", MaxTaskQueryBytes+1),
			wantErr: true,
		},
		{
			name: "8-term cap succeeds",
			raw:  "a b c d e f g h",
			want: []string{"a", "b", "c", "d", "e", "f", "g", "h"},
		},
		{
			name:    "9 terms error",
			raw:     "a b c d e f g h i",
			wantErr: true,
		},
		{
			name: "escape percent",
			raw:  "100%",
			want: []string{`100\%`},
		},
		{
			name: "escape underscore",
			raw:  "a_b",
			want: []string{`a\_b`},
		},
		{
			name: "escape backslash",
			raw:  `a\b`,
			want: []string{`a\\b`},
		},
		{
			name:    "punctuation only rejects",
			raw:     "...",
			wantErr: true,
		},
		{
			name:    "mixed punctuation rejects",
			raw:     "!!! ???",
			wantErr: true,
		},
		{
			name:    "empty string rejects",
			raw:     "",
			wantErr: true,
		},
		{
			name:    "whitespace only rejects",
			raw:     "   ",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := EscapeTaskQuery(tt.raw)
			if tt.wantErr {
				var cliErr *clierr.CLIError
				if !errors.As(err, &cliErr) {
					t.Fatalf("error = %v (%T), want *clierr.CLIError", err, err)
				}
				if cliErr.Code != clierr.ErrInvalidArgument {
					t.Errorf("code = %q, want %q", cliErr.Code, clierr.ErrInvalidArgument)
				}
				if gotParam, ok := cliErr.InvalidParams["query"]; !ok || gotParam != tt.raw {
					t.Errorf("invalid_parameters query = %v (present=%v), want raw %q", gotParam, ok, tt.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %#v, want %#v", got, tt.want)
			}
		})
	}
}
