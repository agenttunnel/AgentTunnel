package scm

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// scripted answers by command prefix, for calls whose argument list is long (a
// GraphQL query), and remembers what ran.
func scripted(origin string, replies map[string]reply) (Client, *[]string) {
	var calls []string
	return Client{
		LookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		Run: func(_ context.Context, _, name string, args ...string) ([]byte, string, error) {
			line := strings.Join(append([]string{name}, args...), " ")
			if line == gitOrigin {
				return []byte(origin + "\n"), "", nil
			}
			calls = append(calls, line)
			// The longest matching prefix wins.
			best := ""
			for prefix := range replies {
				if strings.HasPrefix(line, prefix) && len(prefix) > len(best) {
					best = prefix
				}
			}
			if best == "" {
				return nil, "unscripted: " + line, errors.New("exit 1")
			}
			r := replies[best]
			return []byte(r.stdout), r.stderr, r.err
		},
	}, &calls
}

func ghRow(number int, updated string) string {
	return `{"number":` + strconv.Itoa(number) + `,"title":"t","url":"https://github.com/o/r/pull/` + strconv.Itoa(number) +
		`","state":"OPEN","updatedAt":"` + updated + `","author":{"login":"ann"},"additions":3,"deletions":1,` +
		`"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE"}}}]},"reviewDecision":"APPROVED"}`
}

// The viewer's own and review-requested requests are listed even when they are
// too old for the recent page, once each.
func TestListRequestsMergesOwnAndReviewRequested(t *testing.T) {
	body := `{"data":{"viewer":{"login":"me"},"repository":{"pullRequests":{"totalCount":3000,"nodes":[` +
		ghRow(12, "2026-12-10T10:00:00Z") + `,` + ghRow(11, "2026-12-09T10:00:00Z") + `]}},` +
		`"mine":{"nodes":[` + ghRow(10, "2026-11-01T10:00:00Z") + `,` + ghRow(12, "2026-12-10T10:00:00Z") + `]},` +
		`"asked":{"nodes":[` + ghRow(11, "2026-12-09T10:00:00Z") + `]}}}`
	c, calls := scripted("git@github.com:O/R.git", map[string]reply{"gh api graphql": {stdout: body}})

	got := c.ListRequests(context.Background(), "/repo", ListOpen)

	if got.Status != StatusReady || got.Viewer != "me" || got.Total != 3000 || got.Repo != "github.com/o/r" {
		t.Fatalf("listing = %+v", got)
	}
	var numbers []int
	for _, r := range got.Requests {
		numbers = append(numbers, r.Number)
	}
	if !slices.Equal(numbers, []int{12, 11, 10}) {
		t.Fatalf("numbers = %v, want newest first without repeats", numbers)
	}
	first := got.Requests[0]
	if first.Checks != "failing" || first.Review != "approved" || first.Author != "ann" || first.ReviewRequested {
		t.Fatalf("row = %+v", first)
	}
	if !got.Requests[1].ReviewRequested {
		t.Fatalf("#11 was not marked as asking for the viewer's review")
	}
	if len(*calls) != 1 || !strings.Contains((*calls)[0], "--hostname github.com") || !strings.Contains((*calls)[0], "states:[OPEN]") {
		t.Fatalf("calls = %v, want one query for open requests", *calls)
	}
}

// Closed means closed without merging, in the list and in the searches.
func TestListRequestsClosedExcludesMerged(t *testing.T) {
	c, calls := scripted("https://github.com/o/r", map[string]reply{
		"gh api graphql": {stdout: `{"data":{"repository":{"pullRequests":{"nodes":[]}}}}`},
	})
	got := c.ListRequests(context.Background(), "/repo", ListClosed)
	if got.Status != StatusReady || got.Requests == nil {
		t.Fatalf("listing = %+v, want ready with an empty list", got)
	}
	if !strings.Contains((*calls)[0], "states:[CLOSED]") || !strings.Contains((*calls)[0], "is:closed is:unmerged author:@me") {
		t.Fatalf("query = %s", (*calls)[0])
	}
}

func TestListRequestsSaysWhenNotLoggedIn(t *testing.T) {
	c, _ := scripted("git@github.com:o/r.git", map[string]reply{
		"gh api graphql": {stderr: "To get started with GitHub CLI, please run:  gh auth login", err: errors.New("exit 4")},
	})
	got := c.ListRequests(context.Background(), "/repo", ListOpen)
	if got.Status != StatusUnauthenticated || got.Requests == nil {
		t.Fatalf("listing = %+v", got)
	}
}

func TestListRequestsRefusesOtherForges(t *testing.T) {
	c, calls := scripted("git@example.org:o/r.git", nil)
	got := c.ListRequests(context.Background(), "/repo", ListOpen)
	if got.Status != StatusUnsupported || len(*calls) != 0 {
		t.Fatalf("listing = %+v, calls = %v", got, *calls)
	}
}

func TestListRequestsGitLab(t *testing.T) {
	mr := `[{"iid":4,"title":"t","web_url":"https://gitlab.example.com/g/s/p/-/merge_requests/4","state":"opened",` +
		`"author":{"username":"me"},"source_branch":"feat","target_branch":"main","labels":["bug"],"updated_at":"2026-12-01T00:00:00Z"}]`
	c, _ := scripted("git@gitlab.example.com:g/s/p.git", map[string]reply{
		"glab mr list": {stdout: mr},
		"glab api user --hostname gitlab.example.com": {stdout: `{"username":"me"}`},
	})
	got := c.ListRequests(context.Background(), "/repo", ListOpen)
	if got.Status != StatusReady || got.Viewer != "me" || len(got.Requests) != 1 {
		t.Fatalf("listing = %+v", got)
	}
	r := got.Requests[0]
	if r.Number != 4 || r.State != "open" || r.Head != "feat" || r.Base != "main" || !r.ReviewRequested || r.Labels[0].Name != "bug" {
		t.Fatalf("row = %+v", r)
	}
}

func TestViewRequestBuildsReviewersAndTimeline(t *testing.T) {
	view := `{"number":7,"title":"t","state":"OPEN","headRefOid":"abc","mergeable":"CONFLICTING",
	"reviewRequests":[{"login":"cy"}],
	"reviews":[
		{"author":{"login":"bob"},"state":"CHANGES_REQUESTED","body":"fix","submittedAt":"2026-12-02T00:00:00Z"},
		{"author":{"login":"bob"},"state":"COMMENTED","body":"","submittedAt":"2026-12-03T00:00:00Z"}],
	"comments":[{"author":{"login":"ann"},"body":"hi","createdAt":"2026-12-04T00:00:00Z"}],
	"commits":[{"oid":"abc","messageHeadline":"first","committedDate":"2026-12-01T00:00:00Z","authors":[{"name":"Ann A"}]}],
	"statusCheckRollup":[{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"SUCCESS","detailsUrl":"https://ci/1"}]}`
	c, calls := scripted("git@github.com:o/r.git", map[string]reply{"gh pr view 7 -R github.com/o/r": {stdout: view}})

	got, err := c.ViewRequest(context.Background(), "/repo", 7)
	if err != nil {
		t.Fatalf("ViewRequest: %v (calls %v)", err, *calls)
	}
	want := []Person{{Name: "bob", State: "changes_requested"}, {Name: "cy", State: "requested"}}
	if !slices.Equal(got.Reviewers, want) {
		t.Fatalf("reviewers = %+v, want %+v", got.Reviewers, want)
	}
	var kinds []string
	for _, e := range got.Events {
		kinds = append(kinds, e.Kind+":"+e.Author)
	}
	if !slices.Equal(kinds, []string{"commit:Ann A", "review:bob", "comment:ann"}) {
		t.Fatalf("events = %v", kinds)
	}
	if got.HeadSHA != "abc" || !got.Conflicting || got.Checks != "passing" || got.CheckRuns[0].URL != "https://ci/1" {
		t.Fatalf("detail = %+v", got)
	}
}

func TestRequestPatchIsClippedAtALine(t *testing.T) {
	line := "+" + strings.Repeat("x", 99) + "\n"
	c, _ := scripted("git@github.com:o/r.git", map[string]reply{
		"gh pr diff 3": {stdout: strings.Repeat(line, maxRequestDiffBytes/len(line)+10)},
	})
	patch, clipped, err := c.RequestPatch(context.Background(), "/repo", 3)
	if err != nil || !clipped || len(patch) > maxRequestDiffBytes || !strings.HasSuffix(patch, "\n") {
		t.Fatalf("len = %d, clipped = %v, err = %v", len(patch), clipped, err)
	}
}

// A merge names the head the user saw, and takes its repository from origin.
func TestMergeRequestMatchesTheSeenHead(t *testing.T) {
	c, calls := scripted("git@github.com:o/r.git", map[string]reply{"gh pr merge": {}})
	if err := c.MergeRequest(context.Background(), "/repo", 7, MergeSquash, "abc"); err != nil {
		t.Fatalf("MergeRequest: %v", err)
	}
	if want := "gh pr merge 7 -R github.com/o/r --squash --match-head-commit abc"; !slices.Equal(*calls, []string{want}) {
		t.Fatalf("calls = %v, want %q", *calls, want)
	}
}

func TestMergeRequestRefusesBadInputWithoutRunning(t *testing.T) {
	c, calls := scripted("git@github.com:o/r.git", nil)
	for name, err := range map[string]error{
		"method": c.MergeRequest(context.Background(), "/repo", 7, "force", "abc"),
		"head":   c.MergeRequest(context.Background(), "/repo", 7, MergeSquash, " "),
		"number": c.MergeRequest(context.Background(), "/repo", 0, MergeSquash, "abc"),
	} {
		if err == nil {
			t.Errorf("bad %s was accepted", name)
		}
	}
	if len(*calls) != 0 {
		t.Fatalf("calls = %v, want none", *calls)
	}
}

func TestListRequestsCarriesAssignees(t *testing.T) {
	row := `{"number":1,"state":"OPEN","assignees":{"nodes":[{"login":"ann"},{"login":"bob"}]}}`
	gh, calls := scripted("git@github.com:o/r.git", map[string]reply{
		"gh api graphql": {stdout: `{"data":{"repository":{"pullRequests":{"nodes":[` + row + `]}}}}`},
	})
	got := gh.ListRequests(context.Background(), "/repo", ListOpen)
	if len(got.Requests) != 1 || !slices.Equal(got.Requests[0].Assignees, []string{"ann", "bob"}) {
		t.Fatalf("github rows = %+v", got.Requests)
	}
	if !strings.Contains((*calls)[0], "assignees(first:10){nodes{login}}") {
		t.Fatalf("query = %s", (*calls)[0])
	}

	gl, _ := scripted("git@gitlab.com:g/p.git", map[string]reply{
		"glab mr list": {stdout: `[{"iid":2,"state":"opened","assignees":[{"username":"ann"},{"username":"bob"}]}]`},
	})
	got = gl.ListRequests(context.Background(), "/repo", ListOpen)
	if len(got.Requests) != 1 || !slices.Equal(got.Requests[0].Assignees, []string{"ann", "bob"}) {
		t.Fatalf("gitlab rows = %+v", got.Requests)
	}
}

const ghThreadsPrefix = "gh api graphql --hostname github.com"

func TestViewRequestReadsGitHubThreads(t *testing.T) {
	view := `{"number":7,"assignees":[{"login":"ann"}],"comments":[{"author":{"login":"ann"},"body":"general","createdAt":"2026-12-04T00:00:00Z"}]}`
	long := strings.Repeat("x", maxBodyRunes+5)
	threads := `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[
	{"path":"b.go","line":9,"originalLine":8,"comments":{"nodes":[{"author":{"login":"cy"},"body":"` + long + `","url":"u2","createdAt":"2026-12-03T00:00:00Z"}]}},
	{"path":"a.go","line":null,"originalLine":4,"isResolved":true,"isOutdated":true,"comments":{"nodes":[
		{"author":{"login":"bob"},"body":"why","url":"u1","createdAt":"2026-12-02T00:00:00Z"},
		{"author":{"login":"ann"},"body":"because","url":"u1b","createdAt":"2026-12-05T00:00:00Z"},
		{"author":{"login":"me"},"body":"draft","state":"PENDING","createdAt":"2026-12-06T00:00:00Z"}]}}]}}}}}`
	c, calls := scripted("git@github.com:o/r.git", map[string]reply{
		"gh pr view 7":  {stdout: view},
		ghThreadsPrefix: {stdout: threads},
	})

	got, err := c.ViewRequest(context.Background(), "/repo", 7)
	if err != nil {
		t.Fatalf("ViewRequest: %v", err)
	}
	if !slices.Equal(got.Assignees, []string{"ann"}) {
		t.Fatalf("assignees = %v", got.Assignees)
	}
	if len(got.Threads) != 2 || len(got.Events) != 1 || got.Events[0].Body != "general" {
		t.Fatalf("threads = %+v, events = %+v", got.Threads, got.Events)
	}
	first, second := got.Threads[0], got.Threads[1]
	if first.Path != "a.go" || first.Line != 4 || !first.Resolved || !first.Outdated || first.URL != "u1" ||
		len(first.Comments) != 2 || first.Comments[1].Author != "ann" {
		t.Fatalf("first thread = %+v", first)
	}
	if second.Path != "b.go" || second.Line != 9 || len([]rune(second.Comments[0].Body)) != maxBodyRunes+1 {
		t.Fatalf("second thread = %+v", second)
	}
	if want := "-f owner=o -f name=r -F number=7"; !strings.HasSuffix((*calls)[1], want) {
		t.Fatalf("threads call = %s, want variables %q", (*calls)[1], want)
	}
}

func TestViewRequestSurvivesFailedThreads(t *testing.T) {
	c, _ := scripted("git@github.com:o/r.git", map[string]reply{
		"gh pr view 7":  {stdout: `{"number":7,"title":"t"}`},
		ghThreadsPrefix: {stderr: "HTTP 502", err: errors.New("exit 1")},
	})
	got, err := c.ViewRequest(context.Background(), "/repo", 7)
	if err != nil || got.Title != "t" || got.Threads != nil {
		t.Fatalf("detail = %+v, err = %v", got, err)
	}

	gl, _ := scripted("git@gitlab.com:g/p.git", map[string]reply{
		"glab mr view 7": {stdout: `{"iid":7,"title":"t","assignees":[{"username":"ann"}]}`},
	})
	got, err = gl.ViewRequest(context.Background(), "/repo", 7)
	if err != nil || got.Title != "t" || got.Threads != nil || !slices.Equal(got.Assignees, []string{"ann"}) {
		t.Fatalf("detail = %+v, err = %v", got, err)
	}
}

func TestViewRequestSplitsGitLabDiscussions(t *testing.T) {
	page := []string{
		`{"notes":[{"id":1,"body":"added 1 commit","system":true}]}`,
		`{"notes":[{"id":2,"body":"general","author":{"username":"ann"},"created_at":"2026-12-01T00:00:00Z"}]}`,
		`{"notes":[{"id":3,"body":"why","author":{"username":"bob"},"created_at":"2026-12-02T00:00:00Z","resolved":true,` +
			`"position":{"new_path":"a.go","old_path":"old.go","new_line":null,"old_line":12}},` +
			`{"id":4,"body":"because","author":{"username":"ann"},"created_at":"2026-12-03T00:00:00Z","resolved":true}]}`,
	}
	for len(page) < 100 {
		page = append(page, `{"notes":[{"id":1,"system":true}]}`)
	}
	base := "glab api projects/g%2Fp/merge_requests/7/discussions?per_page=100&page="
	c, _ := scripted("git@gitlab.com:g/p.git", map[string]reply{
		"glab mr view 7": {stdout: `{"iid":7,"web_url":"https://gitlab.com/g/p/-/merge_requests/7"}`},
		base + "1":       {stdout: "[" + strings.Join(page, ",") + "]"},
		base + "2": {stdout: `[{"notes":[{"id":5,"body":"newest","author":{"username":"cy"},"created_at":"2026-12-09T00:00:00Z",` +
			`"position":{"new_path":"b.go","new_line":3}}]}]`},
	})

	got, err := c.ViewRequest(context.Background(), "/repo", 7)
	if err != nil {
		t.Fatalf("ViewRequest: %v", err)
	}
	if len(got.Events) != 1 || got.Events[0].Body != "general" || !strings.HasSuffix(got.Events[0].URL, "/7#note_2") {
		t.Fatalf("events = %+v", got.Events)
	}
	if len(got.Threads) != 2 {
		t.Fatalf("threads = %+v", got.Threads)
	}
	first := got.Threads[0]
	if first.Path != "a.go" || first.Line != 12 || !first.Resolved || !strings.HasSuffix(first.URL, "#note_3") ||
		len(first.Comments) != 2 || first.Comments[1].Body != "because" {
		t.Fatalf("first thread = %+v", first)
	}
	if got.Threads[1].Path != "b.go" || got.Threads[1].Resolved {
		t.Fatalf("second thread = %+v", got.Threads[1])
	}
}

// The cap counts comments across threads and keeps the newest.
func TestReviewThreadsAreCapped(t *testing.T) {
	thread := func(path string, day, n int) ReviewThread {
		out := ReviewThread{Path: path}
		for range n {
			out.Comments = append(out.Comments, ReviewComment{At: time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC)})
		}
		return out
	}
	got := reviewThreads([]ReviewThread{thread("new", 3, maxEvents-1), thread("old", 1, 2), thread("mid", 2, 2), thread("empty", 4, 0)})
	if len(got) != 2 || got[0].Path != "mid" || len(got[0].Comments) != 1 || got[1].Path != "new" {
		t.Fatalf("threads = %d, first = %+v", len(got), got[0].Path)
	}
}
