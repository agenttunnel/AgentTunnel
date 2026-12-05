package scm

import (
	"strings"
	"testing"
)

func TestParseRequestURL(t *testing.T) {
	cases := []struct {
		link string
		want RequestURL
	}{
		{"https://github.com/Agenttunnel/AgentTunnel/pull/298", RequestURL{"github", "github.com", "agenttunnel/agenttunnel", 298}},
		{"https://github.com/o/r/pull/7/files", RequestURL{"github", "github.com", "o/r", 7}},
		{" https://gitlab.com/g/sub/p/-/merge_requests/45/diffs ", RequestURL{"gitlab", "gitlab.com", "g/sub/p", 45}},
		{"https://gitlab.example.com/g/p/merge_requests/3", RequestURL{"gitlab", "gitlab.example.com", "g/p", 3}},
	}
	for _, c := range cases {
		got, err := ParseRequestURL(c.link)
		if err != nil || got != c.want {
			t.Errorf("ParseRequestURL(%q) = %+v, %v; want %+v", c.link, got, err, c.want)
		}
	}
	for _, bad := range []string{"", "feature/x", "git@github.com:o/r.git", "https://github.com/o/r", "https://github.com/o/r/pull/x", "https://example.com/o/r/pull/1", "https://github.com/o/r/issues/1"} {
		if _, err := ParseRequestURL(bad); err == nil {
			t.Errorf("ParseRequestURL(%q) should fail", bad)
		}
	}
}

func TestRemoteRepoReadsEveryRemoteShape(t *testing.T) {
	for _, remote := range []string{
		"git@github.com:O/R.git", "ssh://git@github.com/O/R.git", "https://github.com/O/R", "https://user:tok@github.com:443/O/R.git/",
	} {
		if host, repo := remoteRepo(remote); host != "github.com" || repo != "o/r" {
			t.Errorf("remoteRepo(%q) = %q, %q", remote, host, repo)
		}
	}
}

const (
	gitFetchPR  = "git fetch --quiet origin refs/pull/42/head"
	gitFetchMR  = "git fetch --quiet origin refs/merge-requests/7/head"
	gitFetchRel = "git fetch --quiet origin release"
	gitHead     = "git rev-parse --verify FETCH_HEAD"
	ghMeta      = "gh pr view https://github.com/agenttunnel/agenttunnel/pull/42 --json title,baseRefName"
)

func TestFetchRequestBringsInTheHeadAndTarget(t *testing.T) {
	fake := githubRepo(map[string]reply{
		ghMeta:      {stdout: `{"title":"Add PR view","baseRefName":"release"}`},
		gitFetchPR:  {},
		gitHead:     {stdout: "abc123\n"},
		gitFetchRel: {},
	})
	got, err := fake.client().FetchRequest(t.Context(), "/repo", "https://github.com/agenttunnel/agenttunnel/pull/42")
	if err != nil {
		t.Fatal(err)
	}
	if got.Commit != "abc123" || got.Title != "Add PR view" || got.Base != "release" || got.Number != 42 {
		t.Fatalf("head = %+v", got)
	}
}

func TestFetchRequestWithoutAForgeCLIStillFetches(t *testing.T) {
	fake := gitlabRepo(map[string]reply{gitFetchMR: {}, gitHead: {stdout: "def456\n"}})
	fake.replies[gitOrigin] = reply{stdout: "git@gitlab.com:g/p.git\n"}
	got, err := fake.client().FetchRequest(t.Context(), "/repo", "https://gitlab.com/g/p/-/merge_requests/7")
	if err != nil {
		t.Fatal(err)
	}
	if got.Commit != "def456" || got.Title != "" || got.Base != "" {
		t.Fatalf("head = %+v, want a bare commit so the review falls back to the default branch", got)
	}
}

func TestFetchRequestRefusesAnotherRepository(t *testing.T) {
	fake := githubRepo(nil) // origin is agenttunnel/AgentTunnel
	_, err := fake.client().FetchRequest(t.Context(), "/repo", "https://github.com/someone/else/pull/1")
	if err == nil || !strings.Contains(err.Error(), "someone/else") || !strings.Contains(err.Error(), "agenttunnel/agenttunnel") {
		t.Fatalf("err = %v, want it to name both repositories", err)
	}
}

func TestFetchRequestReportsAFailedFetch(t *testing.T) {
	fake := githubRepo(map[string]reply{
		gitFetchPR: {stderr: "fatal: couldn't find remote ref refs/pull/42/head\n", err: errExit},
	})
	_, err := fake.client().FetchRequest(t.Context(), "/repo", "https://github.com/agenttunnel/agenttunnel/pull/42")
	if err == nil || !strings.Contains(err.Error(), "couldn't find remote ref") {
		t.Fatalf("err = %v", err)
	}
}
