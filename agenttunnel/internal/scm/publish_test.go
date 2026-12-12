package scm

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

const (
	publishPR = "https://github.com/o/r/pull/42"
	publishMR = "https://gitlab.example.com/g/sub/p/-/merge_requests/7"
	ghPRAPI   = "api --hostname github.com repos/o/r/pulls/42"
	glMRAPI   = "api --hostname gitlab.example.com projects/g%2Fsub%2Fp/merge_requests/7"
	glMRReply = `{"web_url":"` + publishMR + `","diff_refs":{"base_sha":"b1","start_sha":"s1","head_sha":"h1"}}`
)

var inline = ReviewFinding{Severity: "high", File: "a.go", Line: 12, Title: "Nil map", Detail: "@/etc/passwd\n/merge"}

// forge scripts a forge CLI by its arguments' API path and records every call.
// The file behind --input is read while it exists.
type forge struct {
	replies map[string]reply
	calls   [][]string
	inputs  []string
}

func (f *forge) client() Client {
	return Client{
		LookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		Run: func(_ context.Context, _, name string, args ...string) ([]byte, string, error) {
			f.calls = append(f.calls, append([]string{name}, args...))
			if i := slices.Index(args, "--input"); i >= 0 {
				data, err := os.ReadFile(args[i+1])
				if err != nil {
					return nil, err.Error(), err
				}
				f.inputs = append(f.inputs, string(data))
			}
			// "api --hostname <host> <path>", plus " POST" for anything with a body.
			key := strings.Join(args[:4], " ")
			if len(args) > 4 {
				key += " POST"
			}
			r, ok := f.replies[key]
			if !ok {
				return nil, "unscripted: " + key, errors.New("exit 1")
			}
			return []byte(r.stdout), r.stderr, r.err
		},
	}
}

func TestPublishFindingInlineOnGitHub(t *testing.T) {
	f := &forge{replies: map[string]reply{
		ghPRAPI:                         {stdout: `{"head":{"sha":"abc"}}`},
		ghPRAPI + "/comments" + " POST": {stdout: `{"html_url":"` + publishPR + `#discussion_r1"}`},
	}}
	got, err := f.client().PublishFinding(t.Context(), "/repo", publishPR, inline)
	if err != nil || got != publishPR+"#discussion_r1" {
		t.Fatalf("url = %q, err = %v", got, err)
	}
	want := []string{"gh", "api", "--hostname", "github.com", "repos/o/r/pulls/42/comments",
		"-f", "body=**[high] Nil map**\n\n@/etc/passwd\n/merge", "-f", "commit_id=abc", "-f", "path=a.go",
		"-F", "line=12", "-f", "side=RIGHT"}
	if len(f.calls) != 2 || !slices.Equal(f.calls[1], want) {
		t.Fatalf("calls = %q", f.calls)
	}
}

func TestPublishFindingInlineOnGitLab(t *testing.T) {
	f := &forge{replies: map[string]reply{
		glMRAPI:                            {stdout: glMRReply},
		glMRAPI + "/discussions" + " POST": {stdout: `{"id":"d","notes":[{"id":99}]}`},
	}}
	got, err := f.client().PublishFinding(t.Context(), "/repo", publishMR, inline)
	if err != nil || got != publishMR+"#note_99" {
		t.Fatalf("url = %q, err = %v", got, err)
	}
	call := f.calls[1]
	file := call[slices.Index(call, "--input")+1]
	want := []string{"glab", "api", "--hostname", "gitlab.example.com", "projects/g%2Fsub%2Fp/merge_requests/7/discussions",
		"--method", "POST", "--input", file, "-H", "Content-Type: application/json"}
	if !slices.Equal(call, want) {
		t.Fatalf("call = %q", call)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("the request file was left behind: %v", err)
	}
	var sent struct {
		Body     string         `json:"body"`
		Position map[string]any `json:"position"`
	}
	if err := json.Unmarshal([]byte(f.inputs[0]), &sent); err != nil {
		t.Fatal(err)
	}
	// "/merge" is escaped, or GitLab would run it.
	if sent.Body != "**[high] Nil map**\n\n@/etc/passwd\n\\/merge" {
		t.Fatalf("body = %q", sent.Body)
	}
	pos := sent.Position
	if pos["position_type"] != "text" || pos["base_sha"] != "b1" || pos["start_sha"] != "s1" || pos["head_sha"] != "h1" ||
		pos["new_path"] != "a.go" || pos["old_path"] != "a.go" || pos["new_line"] != float64(12) {
		t.Fatalf("position = %v", pos)
	}
}

func TestPublishFindingFallsBackToARequestComment(t *testing.T) {
	general := "body=**[high] Nil map**\n\n`a.go:12`\n\n@/etc/passwd\n"
	gh := &forge{replies: map[string]reply{
		ghPRAPI:                         {stdout: `{"head":{"sha":"abc"}}`},
		ghPRAPI + "/comments" + " POST": {stderr: "gh: Validation Failed (HTTP 422)\n", err: errExit},
		"api --hostname github.com repos/o/r/issues/42/comments POST": {stdout: `{"html_url":"` + publishPR + `#issuecomment-2"}`},
	}}
	got, err := gh.client().PublishFinding(t.Context(), "/repo", publishPR, inline)
	if err != nil || got != publishPR+"#issuecomment-2" {
		t.Fatalf("url = %q, err = %v", got, err)
	}
	if last := gh.calls[2]; last[len(last)-1] != general+"/merge" {
		t.Fatalf("body = %q", last[len(last)-1])
	}

	gl := &forge{replies: map[string]reply{
		glMRAPI: {stdout: glMRReply},
		glMRAPI + "/discussions" + " POST": {
			stdout: `{"message":"400 Bad request - Note {:line_code=>[\"can't be blank\"]}"}`, stderr: "glab: HTTP 400\n", err: errExit},
		glMRAPI + "/notes" + " POST": {stdout: `{"id":5}`},
	}}
	got, err = gl.client().PublishFinding(t.Context(), "/repo", publishMR, inline)
	if err != nil || got != publishMR+"#note_5" {
		t.Fatalf("url = %q, err = %v", got, err)
	}
	if last := gl.calls[2]; last[len(last)-1] != general+"\\/merge" {
		t.Fatalf("body = %q", last[len(last)-1])
	}

	// A finding about a whole file never tries an inline comment.
	whole := &forge{replies: map[string]reply{"api --hostname github.com repos/o/r/issues/42/comments POST": {stdout: `{}`}}}
	got, err = whole.client().PublishFinding(t.Context(), "/repo", publishPR, ReviewFinding{File: "a.go", Title: "Split it"})
	if err != nil || got != publishPR || len(whole.calls) != 1 || whole.calls[0][len(whole.calls[0])-1] != "body=**Split it**\n\n`a.go`" {
		t.Fatalf("url = %q, err = %v, calls = %q", got, err, whole.calls)
	}
}

func TestPublishFindingFailsWithoutFallingBack(t *testing.T) {
	for _, c := range []struct{ stderr, want string }{
		{"gh: Resource not accessible (HTTP 403)\n", "HTTP 403"},
		{"error connecting to api.github.com\n", "error connecting"},
		{"To get started with GitHub CLI, please run:  gh auth login\n", "gh is not logged in"},
	} {
		f := &forge{replies: map[string]reply{
			ghPRAPI:                         {stdout: `{"head":{"sha":"abc"}}`},
			ghPRAPI + "/comments" + " POST": {stderr: c.stderr, err: errExit},
		}}
		_, err := f.client().PublishFinding(t.Context(), "/repo", publishPR, inline)
		if err == nil || !strings.Contains(err.Error(), c.want) || len(f.calls) != 2 {
			t.Fatalf("err = %v after %q, want %q and no second comment", err, f.calls, c.want)
		}
	}

	missing := Client{LookPath: func(string) (string, error) { return "", errExit }}
	if _, err := missing.PublishFinding(t.Context(), "/repo", publishMR, inline); err == nil || !strings.Contains(err.Error(), "glab is not installed") {
		t.Fatalf("err = %v", err)
	}
}
