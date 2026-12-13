package transport

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/agenttunnel/agenttunnel-go/internal/scm"
)

// The Pull requests RPCs run the CLI in the named project's checkout against its
// origin; the client names a project and a number, nothing else.
func TestPRBrowseReadsTheProjectsOrigin(t *testing.T) {
	f := newWorktreeFixture(t)
	var calls []string
	f.disp.forge = scm.Client{
		LookPath: func(name string) (string, error) { return name, nil },
		Run: func(_ context.Context, dir, name string, args ...string) ([]byte, string, error) {
			if dir != f.repo {
				t.Errorf("ran in %q, want the project checkout %q", dir, f.repo)
			}
			line := strings.Join(append([]string{name}, args...), " ")
			switch {
			case line == "git remote get-url origin":
				return []byte("git@github.com:o/r.git\n"), "", nil
			case strings.HasPrefix(line, "gh api graphql"):
				return []byte(`{"data":{"viewer":{"login":"me"},"repository":{"pullRequests":{"nodes":[{"number":7}]}}}}`), "", nil
			case strings.HasPrefix(line, "gh pr diff"):
				calls = append(calls, line)
				return []byte("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-x\n+y\n"), "", nil
			}
			calls = append(calls, line)
			return nil, "", nil
		},
	}

	list := f.mustCall("pr.browse", map[string]any{"projectId": "p1"}).(scm.RepoRequests)
	if list.Status != scm.StatusReady || list.Repo != "github.com/o/r" || len(list.Requests) != 1 {
		t.Fatalf("listing = %+v", list)
	}

	diff := f.mustCall("pr.diff", map[string]any{"projectId": "p1", "number": 7}).(map[string]any)
	if body := jsonString(t, diff); !strings.Contains(body, `"path":"a.go"`) || strings.Contains(body, `"raw"`) {
		t.Fatalf("diff = %s, want parsed files without the raw patch", body)
	}

	calls = nil
	f.mustCall("pr.mergeRequest", map[string]any{"projectId": "p1", "number": 7, "method": "rebase", "headSha": "abc"})
	want := []string{"gh pr merge 7 -R github.com/o/r --rebase --match-head-commit abc"}
	if !slices.Equal(calls, want) {
		t.Fatalf("merge ran %v, want %v", calls, want)
	}

	if _, err := f.call("pr.browse", map[string]any{"projectId": "nope"}); err == nil {
		t.Fatal("unknown project: want an error")
	}
	if _, err := f.call("pr.browse", map[string]any{"projectId": "p1", "state": "all"}); err == nil {
		t.Fatal("unknown state: want an error")
	}
}

func jsonString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
