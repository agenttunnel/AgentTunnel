package scm

import (
	"context"
	"errors"
	"fmt"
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
	if got.ThreadsClipped || got.ThreadsError != "" {
		t.Fatalf("clipped = %v, error = %q, want neither", got.ThreadsClipped, got.ThreadsError)
	}
	// Threads are ranked by their newest comment: a.go's reply on the 5th
	// outranks b.go's lone comment on the 3rd.
	first, second := got.Threads[0], got.Threads[1]
	if first.Path != "b.go" || first.Line != 9 || len([]rune(first.Comments[0].Body)) != maxBodyRunes+1 {
		t.Fatalf("older thread = %+v", first)
	}
	if second.Path != "a.go" || second.Line != 4 || !second.Resolved || !second.Outdated || second.URL != "u1" ||
		len(second.Comments) != 2 || second.Comments[1].Author != "ann" {
		t.Fatalf("newest thread = %+v", second)
	}
	if want := "-f owner=o -f name=r -F number=7"; !strings.HasSuffix((*calls)[1], want) {
		t.Fatalf("threads call = %s, want variables %q", (*calls)[1], want)
	}
	if q := (*calls)[1]; !strings.Contains(q, "reviewThreads(last:100)") || !strings.Contains(q, "comments(last:50)") {
		t.Fatalf("threads call = %s, want the newest window (last:)", q)
	}
}

func TestViewRequestSurvivesFailedThreads(t *testing.T) {
	c, _ := scripted("git@github.com:o/r.git", map[string]reply{
		"gh pr view 7":  {stdout: `{"number":7,"title":"t"}`},
		ghThreadsPrefix: {stderr: "HTTP 502", err: errors.New("exit 1")},
	})
	got, err := c.ViewRequest(context.Background(), "/repo", 7)
	if err != nil || got.Title != "t" || got.Threads != nil || got.ThreadsError == "" || got.ThreadsClipped {
		t.Fatalf("detail = %+v, err %v, want the failed read reported without clipping", got, err)
	}

	gl, _ := scripted("git@gitlab.com:g/p.git", map[string]reply{
		"glab mr view 7": {stdout: `{"iid":7,"title":"t","assignees":[{"username":"ann"}]}`},
	})
	got, err = gl.ViewRequest(context.Background(), "/repo", 7)
	if err != nil || got.Title != "t" || got.Threads != nil || got.ThreadsError == "" || got.ThreadsClipped ||
		!slices.Equal(got.Assignees, []string{"ann"}) {
		t.Fatalf("detail = %+v, err %v, want the failed read reported without clipping", got, err)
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
	if got.ThreadsClipped || got.ThreadsError != "" {
		t.Fatalf("clipped = %v, error = %q, want neither", got.ThreadsClipped, got.ThreadsError)
	}
}

// The newest window is what the thread read asks for, and a busy request whose
// threads or per-thread comments run past it says it clipped.
func TestViewRequestReportsClippedGitHubThreads(t *testing.T) {
	view := `{"number":7,"title":"t"}`
	threads := `{"data":{"repository":{"pullRequest":{"reviewThreads":{"totalCount":120,"nodes":[` +
		`{"path":"a.go","line":1,"comments":{"totalCount":3,"nodes":[` +
		`{"author":{"login":"ann"},"body":"kept","createdAt":"2026-12-02T00:00:00Z"}]}}]}}}}}`
	c, _ := scripted("git@github.com:o/r.git", map[string]reply{
		"gh pr view 7":  {stdout: view},
		ghThreadsPrefix: {stdout: threads},
	})

	got, err := c.ViewRequest(context.Background(), "/repo", 7)
	if err != nil {
		t.Fatalf("ViewRequest: %v", err)
	}
	if len(got.Threads) != 1 || got.Threads[0].Comments[0].Body != "kept" {
		t.Fatalf("threads = %+v", got.Threads)
	}
	if !got.ThreadsClipped || got.ThreadsError != "" {
		t.Fatalf("clipped = %v, error = %q, want the unread threads reported", got.ThreadsClipped, got.ThreadsError)
	}
}

// The discussion walk keeps going until a page runs dry, so the newest comments
// of a busy request are read; at the page cap it stops and says it clipped.
func TestViewRequestGitLabWalksToTheNewestDiscussions(t *testing.T) {
	base := "glab api projects/g%2Fp/merge_requests/7/discussions?per_page=100&page="
	replies := map[string]reply{
		"glab mr view 7": {stdout: `{"iid":7,"web_url":"https://gitlab.com/g/p/-/merge_requests/7"}`},
	}
	page := make([]string, 100)
	for i := range page {
		page[i] = `{"notes":[{"id":90000,"system":true}]}`
	}
	for p := 1; p < maxDiscussionPages; p++ {
		replies[fmt.Sprintf("%s%d", base, p)] = reply{stdout: "[" + strings.Join(page, ",") + "]"}
	}
	// The last page the walk reads is full, and its newest entry is the
	// request's newest discussion.
	newest := `{"notes":[{"id":5,"body":"newest","author":{"username":"cy"},"created_at":"2026-12-09T00:00:00Z",` +
		`"position":{"new_path":"b.go","new_line":3}}]}`
	last := append(slices.Clone(page[:99]), newest)
	replies[base+fmt.Sprint(maxDiscussionPages)] = reply{stdout: "[" + strings.Join(last, ",") + "]"}
	c, calls := scripted("git@gitlab.com:g/p.git", replies)

	got, err := c.ViewRequest(context.Background(), "/repo", 7)
	if err != nil {
		t.Fatalf("ViewRequest: %v", err)
	}
	if !got.ThreadsClipped || got.ThreadsError != "" {
		t.Fatalf("clipped = %v, error = %q, want the page cap reported without an error", got.ThreadsClipped, got.ThreadsError)
	}
	if len(got.Threads) != 1 || got.Threads[0].Path != "b.go" || got.Threads[0].Comments[0].Body != "newest" {
		t.Fatalf("threads = %+v, want the newest discussion kept", got.Threads)
	}
	var pages []string
	for _, line := range *calls {
		if strings.Contains(line, "discussions?") {
			pages = append(pages, line)
		}
	}
	if len(pages) != maxDiscussionPages {
		t.Fatalf("read %d discussion pages, want the walk capped at %d", len(pages), maxDiscussionPages)
	}
}

// A failed discussion page reports an error while the view keeps what was read;
// it is never shown as an empty comment list.
func TestViewRequestGitLabReportsAFailedDiscussionPage(t *testing.T) {
	base := "glab api projects/g%2Fp/merge_requests/7/discussions?per_page=100&page="
	thread := `{"notes":[{"id":3,"body":"why","author":{"username":"bob"},"created_at":"2026-12-02T00:00:00Z",` +
		`"position":{"new_path":"a.go","old_path":"old.go","new_line":null,"old_line":12}}]}`
	page := make([]string, 100)
	for i := range page {
		page[i] = `{"notes":[{"id":90000,"system":true}]}`
	}
	page[0] = thread
	c, _ := scripted("git@gitlab.com:g/p.git", map[string]reply{
		"glab mr view 7": {stdout: `{"iid":7,"web_url":"https://gitlab.com/g/p/-/merge_requests/7"}`},
		base + "1":       {stdout: "[" + strings.Join(page, ",") + "]"},
		base + "2":       {stderr: "HTTP 502", err: errors.New("exit 1")},
	})

	got, err := c.ViewRequest(context.Background(), "/repo", 7)
	if err != nil {
		t.Fatalf("ViewRequest: %v", err)
	}
	if len(got.Threads) != 1 || got.Threads[0].Path != "a.go" {
		t.Fatalf("threads = %+v, want what the first page read", got.Threads)
	}
	if got.ThreadsClipped || !strings.Contains(got.ThreadsError, "page 2") || !strings.Contains(got.ThreadsError, "HTTP 502") {
		t.Fatalf("clipped = %v, error = %q, want the failed page reported", got.ThreadsClipped, got.ThreadsError)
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
	got, clipped := reviewThreads([]ReviewThread{thread("new", 3, maxEvents-1), thread("old", 1, 2), thread("mid", 2, 2), thread("empty", 4, 0)})
	if len(got) != 2 || got[0].Path != "mid" || len(got[0].Comments) != 1 || got[1].Path != "new" || !clipped {
		t.Fatalf("threads = %+v, clipped = %v, want the newest kept and the rest reported", got, clipped)
	}
}

// The cap ranks threads by their newest comment, so an old thread with a fresh
// reply survives over a later thread whose comments are all older.
func TestReviewThreadsRankByNewestReply(t *testing.T) {
	at := func(day int) time.Time { return time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC) }
	thread := func(path string, day, n int, lastDay int) ReviewThread {
		t := ReviewThread{Path: path}
		for range n - 1 {
			t.Comments = append(t.Comments, ReviewComment{At: at(day)})
		}
		t.Comments = append(t.Comments, ReviewComment{At: at(lastDay)})
		return t
	}
	// "old" opened first but its newest reply is the most recent of all, so it
	// survives; "mid" carries the oldest activity, so it is what gets dropped.
	got, clipped := reviewThreads([]ReviewThread{
		thread("mid", 3, 3, 3),
		thread("newer", 4, maxEvents-2, 5),
		thread("old", 1, 2, 9),
	})
	if len(got) != 2 || got[0].Path != "newer" || got[1].Path != "old" || !clipped {
		t.Fatalf("threads = %+v, clipped = %v, want mid dropped and the rest newest-first", got, clipped)
	}
	if len(got[1].Comments) != 2 || !got[1].Comments[1].At.Equal(at(9)) {
		t.Fatalf("old thread = %+v, want its fresh reply kept", got[1])
	}
}
