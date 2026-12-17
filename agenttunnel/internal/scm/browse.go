package scm

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
)

// The reads and the one write behind the Pull requests page. Unlike Fetch and
// Discover, which start from a checked-out branch, these list every request of
// the repository behind a project's origin. The repository always comes from
// origin and a request is only ever named by number, so a client cannot point
// the CLI at another repository.

const (
	// maxBrowse is how many requests one listing asks for, newest update first.
	// The viewer's own and review-requested ones are asked for on top, so they
	// are listed however old they are.
	maxBrowse = 100
	maxMine   = 50

	maxDescriptionRunes = 20000
	maxEvents           = 200
	// maxDiscussionPages bounds how many pages of 100 GitLab discussions one
	// view reads. They come oldest first, so the walk only stops at a short
	// page; at the cap the rest is left unread and the threads are clipped.
	maxDiscussionPages = 10
	// maxRequestDiffBytes caps the patch read for one request: it is parsed and
	// sent to the client in one frame.
	maxRequestDiffBytes = 1_500_000
)

// ListState is which requests a listing holds.
type ListState string

const (
	ListOpen   ListState = "open"
	ListMerged ListState = "merged"
	ListClosed ListState = "closed"
)

// Label is a forge label. Color is six hex digits, empty when unknown.
type Label struct {
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// Summary is one row of the Pull requests page.
type Summary struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	State     string    `json:"state"` // open | merged | closed
	Draft     bool      `json:"draft,omitempty"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	// Additions and Deletions are zero on GitLab, whose listing has no size.
	Additions int      `json:"additions,omitempty"`
	Deletions int      `json:"deletions,omitempty"`
	Head      string   `json:"head"`
	Base      string   `json:"base"`
	Labels    []Label  `json:"labels,omitempty"`
	Assignees []string `json:"assignees,omitempty"`
	Review    string   `json:"review,omitempty"` // approved | changes_requested | review_required
	Checks    string   `json:"checks,omitempty"` // passing | failing | pending
	// ReviewRequested says the signed-in user has been asked to review it.
	ReviewRequested bool `json:"reviewRequested,omitempty"`
}

// RepoRequests is one repository's listing.
type RepoRequests struct {
	Status   Status `json:"status"`
	Message  string `json:"message,omitempty"`
	Provider string `json:"provider,omitempty"`
	Repo     string `json:"repo,omitempty"` // host/owner/name
	// Viewer is the signed-in forge account, used to group authored requests.
	Viewer string `json:"viewer,omitempty"`
	// Total is how many requests the forge holds in this state; above the
	// listed count, the listing is clipped. Zero when the forge does not say.
	Total    int       `json:"total,omitempty"`
	Requests []Summary `json:"requests"`
}

// Person is someone asked to review a request, or who has.
type Person struct {
	Name  string `json:"name"`
	State string `json:"state"` // requested | approved | changes_requested | commented
}

// Event is one step of a request's timeline.
type Event struct {
	Kind   string    `json:"kind"` // commit | comment | review
	Author string    `json:"author"`
	Body   string    `json:"body,omitempty"` // a commit's headline
	URL    string    `json:"url,omitempty"`
	State  string    `json:"state,omitempty"` // a review's verdict
	SHA    string    `json:"sha,omitempty"`
	At     time.Time `json:"at"`
}

// ReviewThread is one inline discussion on the request's diff.
type ReviewThread struct {
	Path string `json:"path"`
	// Line is where the thread sits, or where it was written once the diff has
	// moved on. Zero for a comment on a whole file.
	Line     int             `json:"line,omitempty"`
	Resolved bool            `json:"resolved,omitempty"`
	Outdated bool            `json:"outdated,omitempty"` // GitHub only
	URL      string          `json:"url,omitempty"`
	Comments []ReviewComment `json:"comments"` // oldest first
}

// ReviewComment is one comment of a ReviewThread.
type ReviewComment struct {
	Author string    `json:"author"`
	Body   string    `json:"body"`
	URL    string    `json:"url,omitempty"`
	At     time.Time `json:"at"`
}

// Detail is everything the page shows about one request except its diff.
type Detail struct {
	Summary
	Body         string     `json:"body,omitempty"`
	MergedAt     *time.Time `json:"mergedAt,omitempty"`
	ClosedAt     *time.Time `json:"closedAt,omitempty"`
	MergedBy     string     `json:"mergedBy,omitempty"`
	HeadSHA      string     `json:"headSha"`
	ChangedFiles int        `json:"changedFiles,omitempty"`
	Commits      int        `json:"commits"`
	Reviewers    []Person   `json:"reviewers,omitempty"`
	CheckRuns    []Check    `json:"checkRuns,omitempty"`
	Events       []Event    `json:"events,omitempty"`      // oldest first
	Conflicting  bool       `json:"conflicting,omitempty"` // the forge reports merge conflicts
	// Threads are the inline diff comments, oldest thread first; none of them
	// are repeated in Events.
	Threads []ReviewThread `json:"threads,omitempty"`
	// ThreadsClipped says the forge holds review-thread comments this reply
	// does not carry: a page or per-thread comment limit was reached.
	ThreadsClipped bool `json:"threadsClipped,omitempty"`
	// ThreadsError says why the review threads could not be read, fully or
	// partway; the view still holds whatever was read.
	ThreadsError string `json:"threadsError,omitempty"`
}

// forgeRepo is the repository behind a project's origin.
type forgeRepo struct {
	provider string
	host     string
	path     string
}

// cliArg names the repository to gh's and glab's -R flag.
func (r forgeRepo) cliArg() string {
	if r.provider == "gitlab" {
		return "https://" + r.host + "/" + r.path
	}
	return r.host + "/" + r.path
}

func (r forgeRepo) String() string { return r.host + "/" + r.path }

// repoAt resolves dir's origin and checks the forge CLI is installed. When
// either fails it returns ok=false with the status that says why.
func (c Client) repoAt(ctx context.Context, dir string) (repo forgeRepo, blocked RepoRequests, ok bool) {
	remote, found := c.origin(ctx, dir)
	if !found {
		return repo, RepoRequests{Status: StatusUnsupported, Message: "No origin remote"}, false
	}
	provider := providerFor(remote)
	if provider == "" {
		return repo, RepoRequests{Status: StatusUnsupported, Message: "origin is not GitHub or GitLab"}, false
	}
	host, path := remoteRepo(remote)
	// An ssh host alias (git@github-work:o/r) or GitHub's port-443 ssh host
	// names no API the CLI knows.
	if !strings.Contains(host, ".") || host == "ssh.github.com" {
		host = provider + ".com"
	}
	repo = forgeRepo{provider: provider, host: host, path: path}
	cli := forgeCLI(provider)
	if _, err := c.LookPath(cli); err != nil {
		return repo, RepoRequests{Status: StatusUnavailable, Provider: provider, Repo: repo.String(), Message: cli + " is not installed"}, false
	}
	return repo, RepoRequests{}, true
}

func forgeCLI(provider string) string {
	if provider == "gitlab" {
		return "glab"
	}
	return "gh"
}

// ListRequests lists the repository's pull or merge requests in one state,
// most recently updated first.
func (c Client) ListRequests(ctx context.Context, dir string, state ListState) RepoRequests {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()

	repo, blocked, ok := c.repoAt(ctx, dir)
	if !ok {
		blocked.Requests = []Summary{}
		return blocked
	}
	var out RepoRequests
	if repo.provider == "gitlab" {
		out = c.listGitLab(ctx, dir, repo, state)
	} else {
		out = c.listGitHub(ctx, dir, repo, state)
	}
	out.Provider, out.Repo = repo.provider, repo.String()
	if out.Requests == nil {
		out.Requests = []Summary{}
	}
	sort.SliceStable(out.Requests, func(i, j int) bool { return out.Requests[i].UpdatedAt.After(out.Requests[j].UpdatedAt) })
	return out
}

// listFailure maps a failed listing call onto a status.
func listFailure(stderr string, err error, cli string) RepoRequests {
	s := classify(stderr, err, "", "no pull requests found", cli+" auth login")
	return RepoRequests{Status: s.Status, Message: s.Message}
}

// ghRequestFields is the GraphQL selection for one row. A single query keeps a
// repository to one round trip; `gh pr list` with check states times out on
// large repositories.
const ghRequestFields = `fragment F on PullRequest{number title url state isDraft createdAt updatedAt additions deletions headRefName baseRefName reviewDecision author{login} labels(first:8){nodes{name color}} assignees(first:10){nodes{login}} commits(last:1){nodes{commit{statusCheckRollup{state}}}}}`

type ghNode struct {
	Number         int       `json:"number"`
	Title          string    `json:"title"`
	URL            string    `json:"url"`
	State          string    `json:"state"`
	IsDraft        bool      `json:"isDraft"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
	Additions      int       `json:"additions"`
	Deletions      int       `json:"deletions"`
	HeadRefName    string    `json:"headRefName"`
	BaseRefName    string    `json:"baseRefName"`
	ReviewDecision string    `json:"reviewDecision"`
	Author         ghActor   `json:"author"`
	Labels         struct {
		Nodes []Label `json:"nodes"`
	} `json:"labels"`
	Assignees struct {
		Nodes []ghActor `json:"nodes"`
	} `json:"assignees"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					State string `json:"state"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

func (n ghNode) summary() Summary {
	s := Summary{
		Number: n.Number, Title: n.Title, URL: n.URL, State: strings.ToLower(n.State), Draft: n.IsDraft,
		Author: n.Author.Login, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt,
		Additions: n.Additions, Deletions: n.Deletions, Head: n.HeadRefName, Base: n.BaseRefName,
		Labels: n.Labels.Nodes, Review: ghDecision(n.ReviewDecision),
		Assignees: ghLogins(n.Assignees.Nodes),
	}
	if len(n.Commits.Nodes) > 0 {
		if r := n.Commits.Nodes[0].Commit.StatusCheckRollup; r != nil {
			s.Checks = statusContextState(r.State)
		}
	}
	return s
}

func ghLogins(actors []ghActor) []string {
	var out []string
	for _, a := range actors {
		out = append(out, a.Login)
	}
	return out
}

func ghDecision(d string) string {
	switch d {
	case "APPROVED", "CHANGES_REQUESTED", "REVIEW_REQUIRED":
		return strings.ToLower(d)
	}
	return ""
}

func (c Client) listGitHub(ctx context.Context, dir string, repo forgeRepo, state ListState) RepoRequests {
	owner, name, ok := strings.Cut(repo.path, "/")
	if !ok || strings.ContainsAny(repo.path, "\" ") {
		return RepoRequests{Status: StatusUnsupported, Message: "origin does not name an owner/repository"}
	}
	states, qualifier := "OPEN", "is:open"
	switch state {
	case ListMerged:
		states, qualifier = "MERGED", "is:merged"
	case ListClosed:
		states, qualifier = "CLOSED", "is:closed is:unmerged"
	}
	search := func(alias, who string) string {
		return fmt.Sprintf(` %s:search(type:ISSUE,first:%d,query:"repo:%s is:pr %s %s:@me sort:updated"){nodes{...F}}`,
			alias, maxMine, repo.path, qualifier, who)
	}
	query := ghRequestFields + fmt.Sprintf(` query($owner:String!,$name:String!){viewer{login}`+
		` repository(owner:$owner,name:$name){pullRequests(first:%d,states:[%s],orderBy:{field:UPDATED_AT,direction:DESC}){totalCount nodes{...F}}}`,
		maxBrowse, states) + search("mine", "author") + search("asked", "review-requested") + "}"

	out, stderr, err := c.Run(ctx, dir, "gh", "api", "graphql", "--hostname", repo.host,
		"-f", "query="+query, "-f", "owner="+owner, "-f", "name="+name)
	if err != nil {
		return listFailure(stderr, err, "gh")
	}
	type nodes struct {
		Nodes []ghNode `json:"nodes"`
	}
	var reply struct {
		Data struct {
			Viewer     ghActor `json:"viewer"`
			Repository *struct {
				PullRequests struct {
					TotalCount int      `json:"totalCount"`
					Nodes      []ghNode `json:"nodes"`
				} `json:"pullRequests"`
			} `json:"repository"`
			Mine  nodes `json:"mine"`
			Asked nodes `json:"asked"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &reply); err != nil {
		return RepoRequests{Status: StatusError, Message: "could not read gh output: " + err.Error()}
	}
	d := reply.Data
	if d.Repository == nil {
		return RepoRequests{Status: StatusError, Message: "repository not found, or gh has no access to it"}
	}
	list := RepoRequests{Status: StatusReady, Viewer: d.Viewer.Login, Total: d.Repository.PullRequests.TotalCount}
	at := map[int]int{}
	add := func(n ghNode) int {
		if i, seen := at[n.Number]; seen {
			return i
		}
		at[n.Number] = len(list.Requests)
		list.Requests = append(list.Requests, n.summary())
		return at[n.Number]
	}
	for _, group := range [][]ghNode{d.Repository.PullRequests.Nodes, d.Mine.Nodes} {
		for _, n := range group {
			add(n)
		}
	}
	for _, n := range d.Asked.Nodes {
		i := add(n)
		list.Requests[i].ReviewRequested = true
	}
	return list
}

type glListed struct {
	glRequestDetail
	Author       glUser    `json:"author"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	SourceBranch string    `json:"source_branch"`
	TargetBranch string    `json:"target_branch"`
	Labels       []string  `json:"labels"`
	SHA          string    `json:"sha"`
}

func (m glListed) summary() Summary {
	s := Summary{
		Number: m.IID, Title: m.Title, URL: m.WebURL, State: gitlabRequestState(m.State),
		Draft: m.Draft || m.WorkInProgress, Author: m.Author.Username,
		CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt, Head: m.SourceBranch, Base: m.TargetBranch,
		Review: gitlabReview(m.DetailedMergeStatus),
	}
	for _, u := range m.Assignees {
		if u.Username != "" {
			s.Assignees = append(s.Assignees, u.Username)
		}
	}
	for _, l := range m.Labels {
		s.Labels = append(s.Labels, Label{Name: l})
	}
	if m.HeadPipeline != nil {
		if state := pipelineState(m.HeadPipeline.Status); state != "none" {
			s.Checks = state
		}
	}
	return s
}

func (c Client) listGitLab(ctx context.Context, dir string, repo forgeRepo, state ListState) RepoRequests {
	read := func(extra ...string) ([]glListed, RepoRequests, bool) {
		args := []string{"mr", "list", "-R", repo.cliArg(), "--output", "json", "--per-page", fmt.Sprint(maxBrowse)}
		switch state {
		case ListMerged:
			args = append(args, "--merged")
		case ListClosed:
			args = append(args, "--closed")
		}
		out, stderr, err := c.Run(ctx, dir, "glab", append(args, extra...)...)
		if err != nil {
			return nil, listFailure(stderr, err, "glab"), false
		}
		var found []glListed
		// An empty listing can print a sentence instead of an empty array.
		if trimmed := strings.TrimSpace(string(out)); strings.HasPrefix(trimmed, "[") {
			if err := json.Unmarshal(out, &found); err != nil {
				return nil, RepoRequests{Status: StatusError, Message: "could not read glab output: " + err.Error()}, false
			}
		}
		return found, RepoRequests{}, true
	}

	recent, failed, ok := read()
	if !ok {
		return failed
	}
	list := RepoRequests{Status: StatusReady}
	at := map[int]int{}
	add := func(m glListed) int {
		if i, seen := at[m.IID]; seen {
			return i
		}
		at[m.IID] = len(list.Requests)
		list.Requests = append(list.Requests, m.summary())
		return at[m.IID]
	}
	for _, m := range recent {
		add(m)
	}

	// Who is signed in, and their own requests, are extras: without them the
	// listing is still right, only ungrouped.
	out, _, err := c.Run(ctx, dir, "glab", "api", "user", "--hostname", repo.host)
	var me glUser
	if err != nil || json.Unmarshal(out, &me) != nil || me.Username == "" {
		return list
	}
	list.Viewer = me.Username
	if mine, _, ok := read("--author", me.Username); ok {
		for _, m := range mine {
			add(m)
		}
	}
	if asked, _, ok := read("--reviewer", me.Username); ok {
		for _, m := range asked {
			i := add(m)
			list.Requests[i].ReviewRequested = true
		}
	}
	return list
}

// ViewRequest reads one request of the repository behind dir's origin.
func (c Client) ViewRequest(ctx context.Context, dir string, number int) (Detail, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	repo, err := c.requestRepo(ctx, dir, number)
	if err != nil {
		return Detail{}, err
	}
	if repo.provider == "gitlab" {
		return c.viewGitLab(ctx, dir, repo, number)
	}
	return c.viewGitHub(ctx, dir, repo, number)
}

func (c Client) requestRepo(ctx context.Context, dir string, number int) (forgeRepo, error) {
	if number <= 0 {
		return forgeRepo{}, errors.New("a request number is required")
	}
	repo, blocked, ok := c.repoAt(ctx, dir)
	if !ok {
		return repo, errors.New(blocked.Message)
	}
	return repo, nil
}

type ghAuthored struct {
	Login string `json:"login"`
	Name  string `json:"name"`
}

type ghViewed struct {
	Number         int           `json:"number"`
	Title          string        `json:"title"`
	URL            string        `json:"url"`
	State          string        `json:"state"`
	IsDraft        bool          `json:"isDraft"`
	Body           string        `json:"body"`
	Author         ghActor       `json:"author"`
	CreatedAt      time.Time     `json:"createdAt"`
	UpdatedAt      time.Time     `json:"updatedAt"`
	MergedAt       *time.Time    `json:"mergedAt"`
	ClosedAt       *time.Time    `json:"closedAt"`
	MergedBy       *ghActor      `json:"mergedBy"`
	HeadRefName    string        `json:"headRefName"`
	HeadRefOid     string        `json:"headRefOid"`
	BaseRefName    string        `json:"baseRefName"`
	Additions      int           `json:"additions"`
	Deletions      int           `json:"deletions"`
	ChangedFiles   int           `json:"changedFiles"`
	ReviewDecision string        `json:"reviewDecision"`
	Mergeable      string        `json:"mergeable"`
	Labels         []Label       `json:"labels"`
	Assignees      []ghActor     `json:"assignees"`
	ReviewRequests []ghRequested `json:"reviewRequests"`
	Reviews        []ghReview    `json:"reviews"`
	Comments       []ghComment   `json:"comments"`
	Commits        []struct {
		Oid             string       `json:"oid"`
		MessageHeadline string       `json:"messageHeadline"`
		CommittedDate   time.Time    `json:"committedDate"`
		Authors         []ghAuthored `json:"authors"`
	} `json:"commits"`
	StatusCheckRollup []ghCheck `json:"statusCheckRollup"`
}

const ghViewFields = "number,title,url,state,isDraft,body,author,createdAt,updatedAt,mergedAt,closedAt,mergedBy," +
	"headRefName,headRefOid,baseRefName,additions,deletions,changedFiles,reviewDecision,mergeable,labels," +
	"assignees,reviewRequests,reviews,comments,commits,statusCheckRollup"

func (c Client) viewGitHub(ctx context.Context, dir string, repo forgeRepo, number int) (Detail, error) {
	out, stderr, err := c.Run(ctx, dir, "gh", "pr", "view", fmt.Sprint(number), "-R", repo.cliArg(), "--json", ghViewFields)
	if err != nil {
		return Detail{}, errors.New(firstLine(stderr, err.Error()))
	}
	var v ghViewed
	if err := json.Unmarshal(out, &v); err != nil {
		return Detail{}, fmt.Errorf("could not read gh output: %w", err)
	}
	d := Detail{
		Summary: Summary{
			Number: v.Number, Title: v.Title, URL: v.URL, State: strings.ToLower(v.State), Draft: v.IsDraft,
			Author: v.Author.Login, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
			Additions: v.Additions, Deletions: v.Deletions, Head: v.HeadRefName, Base: v.BaseRefName,
			Labels: v.Labels, Review: ghDecision(v.ReviewDecision),
			Assignees: ghLogins(v.Assignees),
		},
		Body: capRunes(v.Body, maxDescriptionRunes), MergedAt: v.MergedAt, ClosedAt: v.ClosedAt,
		HeadSHA: v.HeadRefOid, ChangedFiles: v.ChangedFiles, Commits: len(v.Commits),
		Conflicting: v.Mergeable == "CONFLICTING",
	}
	if v.MergedBy != nil {
		d.MergedBy = v.MergedBy.Login
	}

	states := make([]string, 0, len(v.StatusCheckRollup))
	for _, k := range v.StatusCheckRollup {
		run := Check{Name: k.Name, State: checkRunState(k.Status, k.Conclusion), URL: k.DetailsURL}
		if k.TypeName == "StatusContext" || k.Context != "" {
			run = Check{Name: k.Context, State: statusContextState(k.State), URL: k.TargetURL}
		}
		d.CheckRuns = append(d.CheckRuns, run)
		states = append(states, run.State)
	}
	if len(states) > 0 {
		d.Checks = aggregate(states)
	}

	// A reviewer's latest verdict wins; a later plain comment does not undo one.
	people := newPeople()
	for _, r := range v.Reviews {
		people.saw(r.Author.Login, strings.ToLower(r.State))
	}
	for _, r := range v.ReviewRequests {
		name := r.Login
		if name == "" {
			name = r.Name
		}
		people.asked(name)
	}
	d.Reviewers = people.list()

	for _, k := range v.Commits {
		author := ""
		if len(k.Authors) > 0 {
			if author = k.Authors[0].Login; author == "" {
				author = k.Authors[0].Name
			}
		}
		d.Events = append(d.Events, Event{Kind: "commit", Author: author, Body: k.MessageHeadline, SHA: k.Oid, At: k.CommittedDate})
	}
	for _, m := range v.Comments {
		d.Events = append(d.Events, Event{Kind: "comment", Author: m.Author.Login, Body: m.Body, URL: m.URL, At: m.CreatedAt})
	}
	for _, r := range v.Reviews {
		state := strings.ToLower(r.State)
		if state == "pending" || (state == "commented" && strings.TrimSpace(r.Body) == "") {
			continue // unsubmitted, or only inline replies
		}
		d.Events = append(d.Events, Event{Kind: "review", Author: r.Author.Login, Body: r.Body, URL: r.URL, State: state, At: r.SubmittedAt})
	}
	d.Events = timeline(d.Events)
	d.Threads, d.ThreadsClipped, d.ThreadsError = c.threadsGitHub(ctx, dir, repo, number)
	return d, nil
}

// ghThreadsQuery reads the inline comments, which `gh pr view --json` has no
// field for. last: asks for the newest threads and replies, so a busy request
// does not lose them to older ones.
const ghThreadsQuery = `query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){pullRequest(number:$number){` +
	`reviewThreads(last:100){totalCount nodes{isResolved isOutdated path line originalLine comments(last:50){totalCount nodes{author{login} body url createdAt state}}}}}}}`

// threadsGitHub is best effort: a failed read leaves the threads out and
// says why, so a failed read is never shown as an empty comment list.
func (c Client) threadsGitHub(ctx context.Context, dir string, repo forgeRepo, number int) ([]ReviewThread, bool, string) {
	owner, name, _ := strings.Cut(repo.path, "/")
	out, stderr, err := c.Run(ctx, dir, "gh", "api", "graphql", "--hostname", repo.host,
		"-f", "query="+ghThreadsQuery, "-f", "owner="+owner, "-f", "name="+name, "-F", "number="+fmt.Sprint(number))
	if err != nil {
		return nil, false, "could not read review comments: " + firstLine(stderr, err.Error())
	}
	var reply struct {
		Data struct {
			Repository struct {
				PullRequest struct {
					ReviewThreads struct {
						TotalCount int `json:"totalCount"`
						Nodes      []struct {
							IsResolved   bool   `json:"isResolved"`
							IsOutdated   bool   `json:"isOutdated"`
							Path         string `json:"path"`
							Line         int    `json:"line"` // null once outdated
							OriginalLine int    `json:"originalLine"`
							Comments     struct {
								TotalCount int `json:"totalCount"`
								Nodes      []struct {
									ghComment
									State string `json:"state"`
								} `json:"nodes"`
							} `json:"comments"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &reply); err != nil {
		return nil, false, "could not read review comments: " + err.Error()
	}
	list := reply.Data.Repository.PullRequest.ReviewThreads
	clipped := list.TotalCount > len(list.Nodes)
	var threads []ReviewThread
	for _, n := range list.Nodes {
		t := ReviewThread{Path: n.Path, Line: cmp.Or(n.Line, n.OriginalLine), Resolved: n.IsResolved, Outdated: n.IsOutdated}
		if n.Comments.TotalCount > len(n.Comments.Nodes) {
			clipped = true
		}
		for _, m := range n.Comments.Nodes {
			if m.State == "PENDING" {
				continue // the viewer's unsubmitted draft
			}
			t.Comments = append(t.Comments, ReviewComment{Author: m.Author.Login, Body: m.Body, URL: m.URL, At: m.CreatedAt})
		}
		threads = append(threads, t)
	}
	var capped bool
	threads, capped = reviewThreads(threads)
	return threads, clipped || capped, ""
}

// reviewThreads orders threads oldest first by their newest comment, keeps
// the newest maxEvents comments across them and caps each body. A thread that
// only partly fits keeps its opening comments. The second result says a
// comment was left out to stay under that cap.
func reviewThreads(in []ReviewThread) ([]ReviewThread, bool) {
	in = slices.DeleteFunc(in, func(t ReviewThread) bool { return len(t.Comments) == 0 })
	slices.SortStableFunc(in, func(a, b ReviewThread) int {
		return a.Comments[len(a.Comments)-1].At.Compare(b.Comments[len(b.Comments)-1].At)
	})
	room := maxEvents
	for i := len(in) - 1; i >= 0; i-- {
		t := &in[i]
		kept := min(room, len(t.Comments))
		clipped := kept < len(t.Comments) || i > 0 // a comment, or a whole older thread, is dropped
		t.Comments = t.Comments[:kept]
		room -= kept
		t.URL = t.Comments[0].URL
		for j := range t.Comments {
			t.Comments[j].Body = capRunes(t.Comments[j].Body, maxBodyRunes)
		}
		if room == 0 {
			return in[i:], clipped
		}
	}
	return in, false
}

// people keeps reviewers in the order they appear, one entry each.
type people struct {
	order []string
	state map[string]string
}

func newPeople() *people { return &people{state: map[string]string{}} }

func (p *people) put(name, state string) {
	if _, ok := p.state[name]; !ok {
		p.order = append(p.order, name)
	}
	p.state[name] = state
}

func (p *people) saw(name, state string) {
	if name == "" || state == "pending" {
		return
	}
	switch state {
	case "approved", "changes_requested":
		p.put(name, state)
	default:
		if _, ok := p.state[name]; !ok {
			p.put(name, "commented")
		}
	}
}

// asked marks someone whose review is outstanding, again after an earlier one.
func (p *people) asked(name string) {
	if name != "" {
		p.put(name, "requested")
	}
}

func (p *people) list() []Person {
	out := make([]Person, 0, len(p.order))
	for _, name := range p.order {
		out = append(out, Person{Name: name, State: p.state[name]})
	}
	return out
}

// timeline orders events oldest first, keeps the newest maxEvents and caps each
// body so one long thread cannot bloat the reply.
func timeline(in []Event) []Event {
	sort.SliceStable(in, func(i, j int) bool { return in[i].At.Before(in[j].At) })
	if len(in) > maxEvents {
		in = in[len(in)-maxEvents:]
	}
	for i := range in {
		in[i].Body = capRunes(in[i].Body, maxBodyRunes)
	}
	return in
}

type glViewed struct {
	glListed
	Description  string     `json:"description"`
	MergedAt     *time.Time `json:"merged_at"`
	ClosedAt     *time.Time `json:"closed_at"`
	MergedBy     *glUser    `json:"merged_by"`
	ChangesCount string     `json:"changes_count"`
	HasConflicts bool       `json:"has_conflicts"`
}

type glNote struct {
	ID        int       `json:"id"`
	Body      string    `json:"body"`
	System    bool      `json:"system"`
	Resolved  bool      `json:"resolved"`
	Author    glUser    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
	// Position places a note on the diff; general comments have none.
	Position *struct {
		NewPath string `json:"new_path"`
		OldPath string `json:"old_path"`
		NewLine int    `json:"new_line"`
		OldLine int    `json:"old_line"`
	} `json:"position"`
}

type glDiscussion struct {
	Notes []glNote `json:"notes"`
}

// splitDiscussions turns diff discussions into threads and every other comment
// into a timeline event. The API gives notes no link, so it is built from the
// request's. The third result says the comment cap left a comment out.
func splitDiscussions(in []glDiscussion, requestURL string) (events []Event, threads []ReviewThread, clipped bool) {
	for _, discussion := range in {
		notes := slices.DeleteFunc(discussion.Notes, func(n glNote) bool { return n.System })
		if len(notes) == 0 {
			continue
		}
		link := func(n glNote) string {
			if requestURL == "" || n.ID == 0 {
				return ""
			}
			return fmt.Sprintf("%s#note_%d", requestURL, n.ID)
		}
		at := notes[0].Position
		if at == nil {
			for _, n := range notes {
				events = append(events, Event{Kind: "comment", Author: n.Author.Username, Body: n.Body, URL: link(n), At: n.CreatedAt})
			}
			continue
		}
		t := ReviewThread{Path: cmp.Or(at.NewPath, at.OldPath), Line: cmp.Or(at.NewLine, at.OldLine), Resolved: notes[0].Resolved}
		for _, n := range notes {
			t.Comments = append(t.Comments, ReviewComment{Author: n.Author.Username, Body: n.Body, URL: link(n), At: n.CreatedAt})
		}
		threads = append(threads, t)
	}
	threads, clipped = reviewThreads(threads)
	return events, threads, clipped
}

func (c Client) viewGitLab(ctx context.Context, dir string, repo forgeRepo, number int) (Detail, error) {
	out, stderr, err := c.Run(ctx, dir, "glab", "mr", "view", fmt.Sprint(number), "-R", repo.cliArg(), "--output", "json")
	if err != nil {
		return Detail{}, errors.New(firstLine(stderr, err.Error()))
	}
	var v glViewed
	if err := json.Unmarshal(out, &v); err != nil {
		return Detail{}, fmt.Errorf("could not read glab output: %w", err)
	}
	d := Detail{
		Summary: v.summary(), Body: capRunes(v.Description, maxDescriptionRunes),
		MergedAt: v.MergedAt, ClosedAt: v.ClosedAt, HeadSHA: v.SHA, Conflicting: v.HasConflicts,
	}
	// "1000+" on very large requests; the count is then left out.
	_, _ = fmt.Sscanf(v.ChangesCount, "%d", &d.ChangedFiles)
	if v.MergedBy != nil {
		d.MergedBy = v.MergedBy.Username
	}
	for _, u := range v.Reviewers {
		d.Reviewers = append(d.Reviewers, Person{Name: u.Username, State: "requested"})
	}
	if d.Checks != "" {
		d.CheckRuns = []Check{{Name: "pipeline", State: d.Checks}}
	}

	// Discussions and commits are best effort: the request itself has been read.
	base := fmt.Sprintf("projects/%s/merge_requests/%d/", url.PathEscape(repo.path), number)
	// A failed call reports why, so a missing thread read is never mistaken
	// for an empty one.
	api := func(path string, into any) (string, bool) {
		out, stderr, err := c.Run(ctx, dir, "glab", "api", base+path, "--hostname", repo.host)
		if err != nil {
			return firstLine(stderr, err.Error()), false
		}
		if err := json.Unmarshal(out, into); err != nil {
			return err.Error(), false
		}
		return "", true
	}
	// Discussions come oldest first, so the walk keeps going until a page runs
	// dry; stopping early would lose the newest comments of a busy request.
	// The page cap leaves the rest unread and says the threads are clipped; a
	// failed page leaves an error instead.
	var discussions []glDiscussion
	for page := 1; page <= maxDiscussionPages; page++ {
		var found []glDiscussion
		if why, ok := api(fmt.Sprintf("discussions?per_page=100&page=%d", page), &found); !ok {
			d.ThreadsError = fmt.Sprintf("could not read discussions (page %d): %s", page, why)
			break
		}
		discussions = append(discussions, found...)
		if len(found) < 100 {
			break
		}
		if page == maxDiscussionPages {
			d.ThreadsClipped = true // a busier request may hold more discussions
		}
	}
	var clipped bool
	d.Events, d.Threads, clipped = splitDiscussions(discussions, v.WebURL)
	d.ThreadsClipped = d.ThreadsClipped || clipped
	var commits []struct {
		ID            string    `json:"id"`
		Title         string    `json:"title"`
		AuthorName    string    `json:"author_name"`
		CommittedDate time.Time `json:"committed_date"`
	}
	if _, ok := api("commits?per_page=100", &commits); ok {
		d.Commits = len(commits)
		for _, k := range commits {
			d.Events = append(d.Events, Event{Kind: "commit", Author: k.AuthorName, Body: k.Title, SHA: k.ID, At: k.CommittedDate})
		}
	}
	d.Events = timeline(d.Events)
	return d, nil
}

// RequestPatch returns the request's unified diff, cut at a line boundary when
// it is over the cap; clipped says it was.
func (c Client) RequestPatch(ctx context.Context, dir string, number int) (patch string, clipped bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	repo, err := c.requestRepo(ctx, dir, number)
	if err != nil {
		return "", false, err
	}
	args := []string{"pr", "diff", fmt.Sprint(number), "-R", repo.cliArg(), "--color", "never"}
	if repo.provider == "gitlab" {
		args = []string{"mr", "diff", fmt.Sprint(number), "-R", repo.cliArg(), "--raw", "--color", "never"}
	}
	out, stderr, err := c.Run(ctx, dir, forgeCLI(repo.provider), args...)
	if err != nil {
		return "", false, errors.New(firstLine(stderr, err.Error()))
	}
	patch = string(out)
	if len(patch) > maxRequestDiffBytes {
		patch = patch[:strings.LastIndexByte(patch[:maxRequestDiffBytes], '\n')+1]
		clipped = true
	}
	return patch, clipped, nil
}

// MergeMethod is how a request's commits land on its base.
type MergeMethod string

const (
	MergeSquash MergeMethod = "squash"
	MergeCommit MergeMethod = "merge"
	MergeRebase MergeMethod = "rebase"
)

// MergeRequest merges one request. headSHA is the head the user was looking at:
// the forge refuses the merge when the branch has moved since, so nothing lands
// unseen. It never deletes a branch or bypasses the forge's merge rules.
func (c Client) MergeRequest(ctx context.Context, dir string, number int, method MergeMethod, headSHA string) error {
	ctx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	switch method {
	case MergeSquash, MergeCommit, MergeRebase:
	default:
		return fmt.Errorf("unknown merge method %q", method)
	}
	if strings.TrimSpace(headSHA) == "" {
		return errors.New("the head commit being merged is required")
	}
	repo, err := c.requestRepo(ctx, dir, number)
	if err != nil {
		return err
	}
	args := []string{"pr", "merge", fmt.Sprint(number), "-R", repo.cliArg(), "--" + string(method), "--match-head-commit", headSHA}
	if repo.provider == "gitlab" {
		// Without --auto-merge=false glab schedules the merge for when the
		// pipeline passes instead of merging now or saying why not.
		args = []string{"mr", "merge", fmt.Sprint(number), "-R", repo.cliArg(), "--yes", "--auto-merge=false", "--sha", headSHA}
		if method != MergeCommit {
			args = append(args, "--"+string(method))
		}
	}
	_, err = c.step(ctx, dir, forgeCLI(repo.provider), args...)
	return err
}
