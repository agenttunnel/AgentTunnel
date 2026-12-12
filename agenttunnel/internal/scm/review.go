package scm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// RequestURL names one pull or merge request: where it lives and its number.
type RequestURL struct {
	Provider string // github | gitlab
	Host     string
	Repo     string // owner/name, or group/subgroup/project on GitLab
	Number   int
}

// RequestNumber is the number of the pull or merge request a link names, or 0
// when it names none.
func RequestNumber(link string) int {
	req, err := ParseRequestURL(link)
	if err != nil {
		return 0
	}
	return req.Number
}

// ParseRequestURL reads a pull request link (github.com/o/r/pull/12) or a
// merge request link (gitlab.com/g/p/-/merge_requests/12), with or without a
// trailing /files or /diffs.
func ParseRequestURL(raw string) (RequestURL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return RequestURL{}, errors.New("not a pull request link: expected https://<host>/<owner>/<repo>/pull/<number>")
	}
	provider := providerFor(u.Host)
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	kind := map[string]string{"github": "pull", "gitlab": "merge_requests"}[provider]
	if kind == "" {
		return RequestURL{}, fmt.Errorf("%s is neither GitHub nor GitLab", u.Host)
	}
	for i := 2; i+1 < len(segs); i++ {
		if segs[i] != kind {
			continue
		}
		n, err := strconv.Atoi(segs[i+1])
		if err != nil || n <= 0 {
			break
		}
		repo := strings.Join(segs[:i], "/")
		repo = strings.TrimSuffix(strings.TrimSuffix(repo, "/-"), "/")
		return RequestURL{Provider: provider, Host: strings.ToLower(u.Host), Repo: strings.ToLower(repo), Number: n}, nil
	}
	return RequestURL{}, errors.New("not a pull request link: expected https://<host>/<owner>/<repo>/pull/<number>")
}

// head is the ref the forge keeps for a request's head, fork or not.
func (r RequestURL) head() string {
	if r.Provider == "gitlab" {
		return fmt.Sprintf("refs/merge-requests/%d/head", r.Number)
	}
	return fmt.Sprintf("refs/pull/%d/head", r.Number)
}

// remoteRepo reduces a remote URL (https, ssh://, or scp-style) to host and repo path.
func remoteRepo(remote string) (host, repo string) {
	remote = strings.TrimSpace(remote)
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		host, repo = u.Hostname(), u.Path
	} else {
		remote = remote[strings.LastIndex(remote, "@")+1:]
		host, repo, _ = strings.Cut(remote, ":")
	}
	repo = strings.TrimSuffix(strings.Trim(repo, "/"), ".git")
	return strings.ToLower(host), strings.ToLower(repo)
}

// RequestHead is a request's head, fetched into the clone and ready to branch from.
type RequestHead struct {
	RequestURL
	// Commit is the head commit now present in the clone.
	Commit string
	// Title and Base come from the forge CLI when it is installed and signed in:
	// the request's title and the branch it targets. Both are empty otherwise,
	// and the caller falls back to the default branch.
	Title string
	Base  string
}

// FetchRequest brings the head of the request at link into the clone at repo
// and reports it. The link must point at the clone's own origin, so a link to
// some other repository never fetches foreign refs into this one. The target
// branch is fetched too, best effort, so the diff against it is current.
func (c Client) FetchRequest(ctx context.Context, repo, link string) (RequestHead, error) {
	ref, err := ParseRequestURL(link)
	if err != nil {
		return RequestHead{}, err
	}
	remote, ok := c.origin(ctx, repo)
	if !ok {
		return RequestHead{}, errors.New("the project has no origin remote to fetch from")
	}
	if host, path := remoteRepo(remote); host != ref.Host || path != ref.Repo {
		return RequestHead{}, fmt.Errorf("this link is for %s/%s, but the project's origin is %s/%s", ref.Host, ref.Repo, host, path)
	}

	ctx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	out := RequestHead{RequestURL: ref}
	out.Title, out.Base = c.requestMeta(ctx, repo, ref, link)
	if _, stderr, err := c.Run(ctx, repo, "git", "fetch", "--quiet", "origin", ref.head()); err != nil {
		return out, fmt.Errorf("could not fetch #%d from origin: %s", ref.Number, firstLine(stderr, err.Error()))
	}
	sha, _, err := c.Run(ctx, repo, "git", "rev-parse", "--verify", "FETCH_HEAD")
	if err != nil || strings.TrimSpace(string(sha)) == "" {
		return out, fmt.Errorf("could not read the head of #%d after fetching it", ref.Number)
	}
	out.Commit = strings.TrimSpace(string(sha))
	if out.Base != "" {
		_, _, _ = c.Run(ctx, repo, "git", "fetch", "--quiet", "origin", out.Base)
	}
	return out, nil
}

// requestMeta asks the forge CLI for a request's title and target branch.
// Failure is not an error: the review falls back to the default branch.
func (c Client) requestMeta(ctx context.Context, repo string, ref RequestURL, link string) (title, base string) {
	if ref.Provider == "gitlab" {
		out, _, err := c.Run(ctx, repo, "glab", "mr", "view", fmt.Sprint(ref.Number), "--output", "json")
		var mr struct {
			Title        string `json:"title"`
			TargetBranch string `json:"target_branch"`
		}
		if err != nil || json.Unmarshal(out, &mr) != nil {
			return "", ""
		}
		return mr.Title, mr.TargetBranch
	}
	out, _, err := c.Run(ctx, repo, "gh", "pr", "view", link, "--json", "title,baseRefName")
	var pr struct {
		Title   string `json:"title"`
		BaseRef string `json:"baseRefName"`
	}
	if err != nil || json.Unmarshal(out, &pr) != nil {
		return "", ""
	}
	return pr.Title, pr.BaseRef
}
