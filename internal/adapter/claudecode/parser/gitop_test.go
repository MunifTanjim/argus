package parser

import (
	"encoding/json"
	"testing"
)

func TestParseGitOp(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		result string
		want   *GitOp
	}{
		{
			name: "pr created",
			raw:  `{"stdout":"x","gitOperation":{"pr":{"number":142,"url":"https://github.com/o/r/pull/142","action":"created"}}}`,
			want: &GitOp{Kind: "pr", Number: 142, URL: "https://github.com/o/r/pull/142", Action: "created"},
		},
		{
			name: "pr edited",
			raw:  `{"gitOperation":{"pr":{"number":139,"url":"u","action":"edited"}}}`,
			want: &GitOp{Kind: "pr", Number: 139, URL: "u", Action: "edited"},
		},
		{
			name:   "an existing pr is not created",
			raw:    `{"gitOperation":{"pr":{"number":143,"url":"u","action":"created"}}}`,
			result: "a pull request for branch \"x\" into branch \"main\" already exists:\nu",
			want:   &GitOp{Kind: "pr", Number: 143, URL: "u", Action: "existing"},
		},
		{
			name: "push",
			raw:  `{"gitOperation":{"push":{"branch":"fix/a"}}}`,
			want: &GitOp{Kind: "push", Branch: "fix/a"},
		},
		{name: "no git operation", raw: `{"stdout":"hi"}`},
		{name: "empty push branch", raw: `{"gitOperation":{"push":{"branch":""}}}`},
		{name: "mcp array result", raw: `[{"type":"text"}]`},
		{name: "absent", raw: ``},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseGitOp(json.RawMessage(tc.raw), tc.result)
			switch {
			case got == nil && tc.want == nil:
			case got == nil || tc.want == nil:
				t.Fatalf("got %+v, want %+v", got, tc.want)
			case *got != *tc.want:
				t.Fatalf("got %+v, want %+v", *got, *tc.want)
			}
		})
	}
}
