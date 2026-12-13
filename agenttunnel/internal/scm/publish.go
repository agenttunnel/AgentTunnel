package scm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"unicode"
)

// ReviewFinding is one reviewer finding to post on its request. File is empty
// and Line zero when the finding is not about one line.
type ReviewFinding struct {
	Severity string `json:"severity"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
}

// errPosition marks a forge refusing the line an inline comment points at,
// which is usual for a line outside the request's diff.
var errPosition = errors.New("the forge refused the comment's position")

// unanswered is a forge call that failed without the forge refusing it, such as
// a timeout or a server error: what it sent may have arrived.
type unanswered struct{ error }

// PublishFinding posts f as a comment on the request at link and returns the
// comment's web URL. It is an inline comment when f names a file and line the
// forge accepts and dir holds that file as the request's head has it, so the
// line number means the same there; otherwise it is a comment on the request.
// Any other failure is returned and nothing is posted in its place.
func (c Client) PublishFinding(ctx context.Context, dir, link string, f ReviewFinding) (string, error) {
	ref, err := ParseRequestURL(link)
	if err != nil {
		return "", err
	}
	if _, err := c.LookPath(ref.cli()); err != nil {
		return "", fmt.Errorf("%s is not installed. Install it and run %s auth login --hostname %s.", ref.cli(), ref.cli(), ref.Host)
	}
	ctx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	if ref.Provider == "gitlab" {
		return c.publishGitLab(ctx, dir, link, ref, f)
	}
	return c.publishGitHub(ctx, dir, link, ref, f)
}

func (c Client) publishGitHub(ctx context.Context, dir, link string, ref RequestURL, f ReviewFinding) (string, error) {
	// posted reads the new comment's link. The comment exists by now, so an
	// unreadable reply must not look like a failure that is safe to retry.
	posted := func(out []byte) string {
		var reply struct {
			URL string `json:"html_url"`
		}
		if json.Unmarshal(out, &reply) != nil || reply.URL == "" {
			return link
		}
		return reply.URL
	}
	// head is set when the comment can be inline.
	var head string
	if f.File != "" && f.Line > 0 {
		out, err := c.api(ctx, dir, ref, fmt.Sprintf("repos/%s/pulls/%d", ref.Repo, ref.Number))
		if err != nil {
			return "", err
		}
		var pr struct {
			Head struct {
				SHA string `json:"sha"`
			} `json:"head"`
		}
		if json.Unmarshal(out, &pr) != nil || pr.Head.SHA == "" {
			return "", fmt.Errorf("could not read the head commit of #%d from gh", ref.Number)
		}
		if c.atHead(ctx, dir, pr.Head.SHA, f.File) {
			head = pr.Head.SHA
		}
	}
	if head != "" {
		// -F is only for the line number, which must be sent as one: it reads
		// "@path" values from disk, so no finding text goes through it.
		out, err := c.post(ctx, dir, link, ref, fmt.Sprintf("repos/%s/pulls/%d/comments", ref.Repo, ref.Number),
			"-f", "body="+f.body(false), "-f", "commit_id="+head, "-f", "path="+f.File,
			"-F", fmt.Sprintf("line=%d", f.Line), "-f", "side=RIGHT")
		if err == nil {
			return posted(out), nil
		}
		if !errors.Is(err, errPosition) {
			return "", err
		}
	}
	out, err := c.post(ctx, dir, link, ref, fmt.Sprintf("repos/%s/issues/%d/comments", ref.Repo, ref.Number), "-f", "body="+f.body(true))
	if err != nil {
		return "", err
	}
	return posted(out), nil
}

func (c Client) publishGitLab(ctx context.Context, dir, link string, ref RequestURL, f ReviewFinding) (string, error) {
	mrPath := fmt.Sprintf("projects/%s/merge_requests/%d", url.PathEscape(ref.Repo), ref.Number)
	out, err := c.api(ctx, dir, ref, mrPath)
	if err != nil {
		return "", err
	}
	var mr struct {
		WebURL   string `json:"web_url"`
		DiffRefs struct {
			Base  string `json:"base_sha"`
			Start string `json:"start_sha"`
			Head  string `json:"head_sha"`
		} `json:"diff_refs"`
	}
	if err := json.Unmarshal(out, &mr); err != nil {
		return "", fmt.Errorf("could not read merge request !%d from glab: %w", ref.Number, err)
	}
	note := func(id int64) string {
		if mr.WebURL == "" || id == 0 {
			return link
		}
		return fmt.Sprintf("%s#note_%d", mr.WebURL, id)
	}

	if f.File != "" && f.Line > 0 && c.atHead(ctx, dir, mr.DiffRefs.Head, f.File) {
		// The position is a nested object, which glab's field flags cannot
		// express, so the request goes as a JSON file.
		body, err := json.Marshal(map[string]any{
			"body": gitlabText(f.body(false)),
			"position": map[string]any{
				"position_type": "text",
				"base_sha":      mr.DiffRefs.Base,
				"start_sha":     mr.DiffRefs.Start,
				"head_sha":      mr.DiffRefs.Head,
				"new_path":      f.File,
				"old_path":      f.File,
				"new_line":      f.Line,
			},
		})
		if err != nil {
			return "", err
		}
		out, err := c.postJSON(ctx, dir, link, ref, mrPath+"/discussions", body)
		if err == nil {
			var discussion struct {
				Notes []struct {
					ID int64 `json:"id"`
				} `json:"notes"`
			}
			if json.Unmarshal(out, &discussion) != nil || len(discussion.Notes) == 0 {
				return link, nil
			}
			return note(discussion.Notes[0].ID), nil
		}
		if !errors.Is(err, errPosition) {
			return "", err
		}
	}
	out, err = c.post(ctx, dir, link, ref, mrPath+"/notes", "-f", "body="+gitlabText(f.body(true)))
	if err != nil {
		return "", err
	}
	var reply struct {
		ID int64 `json:"id"`
	}
	if json.Unmarshal(out, &reply) != nil {
		return link, nil
	}
	return note(reply.ID), nil
}

// body is the comment's text. located names the file and line in it, for a
// comment that is not attached to them.
func (f ReviewFinding) body(located bool) string {
	title := strings.TrimSpace(f.Title)
	if severity := strings.TrimSpace(f.Severity); severity != "" {
		title = "[" + severity + "] " + title
	}
	parts := []string{"**" + title + "**"}
	if located && f.File != "" {
		at := f.File
		if f.Line > 0 {
			at = fmt.Sprintf("%s:%d", f.File, f.Line)
		}
		parts = append(parts, "`"+at+"`")
	}
	if detail := strings.TrimSpace(f.Detail); detail != "" {
		parts = append(parts, detail)
	}
	return strings.Join(parts, "\n\n")
}

// gitlabText escapes lines GitLab would run as quick actions ("/merge",
// "/approve"): the text is an agent's, read from code it did not write. Code
// blocks are escaped too, at the cost of a visible backslash: telling what
// GitLab takes for code is where a command slips through. GitLab drops carriage
// returns, so they go first.
func gitlabText(body string) string {
	lines := strings.Split(strings.ReplaceAll(body, "\r", ""), "\n")
	for i, line := range lines {
		trimmed := strings.TrimLeftFunc(line, unicode.IsSpace)
		if strings.HasPrefix(trimmed, "/") {
			lines[i] = line[:len(line)-len(trimmed)] + `\` + trimmed
		}
	}
	return strings.Join(lines, "\n")
}

// atHead reports whether dir's copy of file is the one in commit. It is false
// when dir does not have that commit, such as after a push it has not fetched.
func (c Client) atHead(ctx context.Context, dir, commit, file string) bool {
	_, _, err := c.Run(ctx, dir, "git", "diff", "--quiet", "--no-ext-diff", "--no-textconv", commit, "--", ":(top,literal)"+file)
	return err == nil
}

// cli is the command line tool of the request's forge.
func (r RequestURL) cli() string {
	if r.Provider == "gitlab" {
		return "glab"
	}
	return "gh"
}

// postJSON posts body to a forge API path through a temporary file.
func (c Client) postJSON(ctx context.Context, dir, link string, ref RequestURL, path string, body []byte) ([]byte, error) {
	file, err := os.CreateTemp("", "agenttunnel-comment-*.json")
	if err != nil {
		return nil, err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(body)
	if err := errors.Join(err, file.Close()); err != nil {
		return nil, err
	}
	return c.post(ctx, dir, link, ref, path, "--method", "POST", "--input", file.Name(), "-H", "Content-Type: application/json")
}

// post is api for a call that creates a comment. When the forge did not answer,
// the error says the comment may exist, so a retry is not made blind.
func (c Client) post(ctx context.Context, dir, link string, ref RequestURL, args ...string) ([]byte, error) {
	out, err := c.api(ctx, dir, ref, args...)
	if errors.As(err, &unanswered{}) {
		err = fmt.Errorf("%w. The comment may have been posted anyway: check %s before publishing again", err, link)
	}
	return out, err
}

// api runs one forge API call against the request's host.
func (c Client) api(ctx context.Context, dir string, ref RequestURL, args ...string) ([]byte, error) {
	cli := ref.cli()
	out, stderr, err := c.Run(ctx, dir, cli, append([]string{"api", "--hostname", ref.Host}, args...)...)
	if err == nil {
		return out, nil
	}
	reason := firstLine(stderr, err.Error())
	lower := strings.ToLower(stderr)
	// The CLIs have no stable exit codes, so the match is on their wording.
	// GitLab's reason can be in the response body, which is on stdout.
	body := strings.ToLower(string(out))
	reply := lower + body
	switch {
	// GitHub also answers 422 for other things, such as a pending review of the
	// user's, so the body has to name the line or the path.
	case ref.Provider == "github" && strings.Contains(lower, "http 422") &&
		(strings.Contains(body, "review_thread.line") || strings.Contains(body, "review_thread.path") || strings.Contains(body, "review_thread.diff_hunk")),
		ref.Provider == "gitlab" && (strings.Contains(lower, "http 400") || strings.Contains(reply, "400 bad request")) &&
			(strings.Contains(reply, "line_code") || strings.Contains(reply, "position")):
		return nil, fmt.Errorf("%w: %s", errPosition, reason)
	case strings.Contains(lower, "auth login") || strings.Contains(lower, "not logged in") ||
		strings.Contains(lower, "http 401") || strings.Contains(lower, "401 unauthorized"):
		return nil, fmt.Errorf("%s is not logged in to %s. Run %s auth login --hostname %s.", cli, ref.Host, cli, ref.Host)
	}
	err = fmt.Errorf("%s api: %s", cli, reason)
	if !strings.Contains(lower, "http 4") {
		err = unanswered{err}
	}
	return nil, err
}
