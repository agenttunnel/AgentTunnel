package contextstore

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const guideSeed = `# Inherited context

Guidance shared by every project in this environment. Treat it as binding unless
the current task overrides it.

## Auto-mode model selection

In auto mode, pick the harness and model for each task from the runtime choices
you are given, not from this guide. Model lineups change; this list does not.

- Quick lookups and small edits: the fastest, cheapest capable model.
- Multi-file implementation: a capable general coding model.
- Deep debugging or review: the strongest reasoning model offered.
- Long-running refactors: a model and harness that keep a steady session.
- Cheap bulk or read-only exploration: the lowest-cost model that can read and summarize.

Where a harness offers model families (for example Haiku, Sonnet, Opus), choose
the family that fits the row above. When a pick is confirmed to work well, or
goes badly, record it in LOG.md with the task kind, harness, model, and outcome.
`

// improvementsSeed starts the harness-improvement ledger. The orchestrators
// that run AgentTunnel all day are its source of feedback, so the section is
// written for them to append to.
const improvementsSeed = `# Suggested improvements to the AgentTunnel harness

Ideas from the orchestrators that run on this harness. Each entry names the
friction and the change that would remove it, so a maintainer can act on it
without re-deriving the context.

Append one with:

  "$AT_TOOL" tool improve --text "<what to change and why>"

`

// InheritedContext is the global, cross-project memory. It lives outside any
// repository so learnings carry between projects.
type InheritedContext struct {
	dir   string
	mu    sync.Mutex
	clock func() time.Time
}

// NewInheritedContext points at a context directory (created by Ensure).
func NewInheritedContext(dir string) *InheritedContext {
	return &InheritedContext{dir: dir, clock: time.Now}
}

// Dir returns the context directory.
func (c *InheritedContext) Dir() string { return c.dir }

// Ensure creates the context folder and its seed files if missing.
func (c *InheritedContext) Ensure() error {
	if err := os.MkdirAll(filepath.Join(c.dir, "rules"), 0o755); err != nil {
		return err
	}
	for name, seed := range map[string]string{
		"GUIDE.md":        guideSeed,
		"LOG.md":          "# Learnings log\n",
		"IMPROVEMENTS.md": improvementsSeed,
	} {
		path := filepath.Join(c.dir, name)
		if _, err := os.Stat(path); os.IsNotExist(err) {
			if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

// Render returns the guide, all rule files, and the log, concatenated for prompt
// injection.
func (c *InheritedContext) Render() (string, error) {
	var b strings.Builder
	if guide, err := os.ReadFile(filepath.Join(c.dir, "GUIDE.md")); err == nil {
		b.Write(guide)
		b.WriteString("\n")
	}
	rules, _ := filepath.Glob(filepath.Join(c.dir, "rules", "*.md"))
	sort.Strings(rules)
	for _, rule := range rules {
		data, err := os.ReadFile(rule)
		if err != nil {
			continue
		}
		b.WriteString("\n<!-- " + filepath.Base(rule) + " -->\n")
		b.Write(data)
		b.WriteString("\n")
	}
	if log, err := os.ReadFile(filepath.Join(c.dir, "LOG.md")); err == nil {
		b.WriteString("\n")
		b.WriteString(tailLog(string(log)))
	}
	return b.String(), nil
}

// Bounds on the agent-written learnings log. The guide and rules are written by
// the user and stay whole; the log grows with every learning, so a prompt
// carries only its newest part.
const (
	logRenderBudget = 8000
	learningBytes   = 500
)

// tailLog keeps the log's newest lines within the budget, saying how many older
// lines were left out. Lines that open the file (its heading) always stay.
func tailLog(log string) string {
	if len(log) <= logRenderBudget {
		return log
	}
	lines := strings.SplitAfter(log, "\n")
	head := 0
	for head < len(lines) && (strings.TrimSpace(lines[head]) == "" || strings.HasPrefix(lines[head], "#")) {
		head++
	}
	start, used := len(lines), 0
	for start > head && used+len(lines[start-1]) <= logRenderBudget {
		start--
		used += len(lines[start])
	}
	var b strings.Builder
	for _, l := range lines[:head] {
		b.WriteString(l)
	}
	if omitted := start - head; omitted > 0 {
		fmt.Fprintf(&b, "\n%d older lines omitted; the full log is LOG.md in the context folder.\n\n", omitted)
	}
	for _, l := range lines[start:] {
		b.WriteString(l)
	}
	return b.String()
}

// Record appends a learning to LOG.md as one line, clipped so a single
// learning cannot take over the log's prompt budget.
func (c *InheritedContext) Record(learning string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.Ensure(); err != nil {
		return err
	}
	learning = strings.Join(strings.Fields(learning), " ")
	if len(learning) > learningBytes {
		n := learningBytes
		for n > 0 && !utf8.RuneStart(learning[n]) {
			n--
		}
		learning = learning[:n] + "…"
	}
	line := "- " + learning + " (" + c.clock().UTC().Format(time.RFC3339) + ")\n"
	f, err := os.OpenFile(filepath.Join(c.dir, "LOG.md"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(line)
	return err
}

// SuggestImprovement appends one harness suggestion to IMPROVEMENTS.md. The
// orchestrators run the harness all day, so their friction reports are the
// ledger's source; the file stays out of Render, since it is a backlog for the
// maintainer rather than guidance every agent must carry.
func (c *InheritedContext) SuggestImprovement(text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.Ensure(); err != nil {
		return err
	}
	line := "- " + strings.TrimSpace(text) + " (" + c.clock().UTC().Format(time.RFC3339) + ")\n"
	f, err := os.OpenFile(filepath.Join(c.dir, "IMPROVEMENTS.md"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(line)
	return err
}

// Rule is one rules/*.md file, by file base name.
type Rule struct {
	Name string `json:"name"`
	Body string `json:"body"`
}

// Guide returns GUIDE.md.
func (c *InheritedContext) Guide() (string, error) {
	data, err := os.ReadFile(filepath.Join(c.dir, "GUIDE.md"))
	if os.IsNotExist(err) {
		return "", nil
	}
	return string(data), err
}

// Log returns LOG.md.
func (c *InheritedContext) Log() (string, error) {
	data, err := os.ReadFile(filepath.Join(c.dir, "LOG.md"))
	if os.IsNotExist(err) {
		return "", nil
	}
	return string(data), err
}

// Improvements returns IMPROVEMENTS.md.
func (c *InheritedContext) Improvements() (string, error) {
	data, err := os.ReadFile(filepath.Join(c.dir, "IMPROVEMENTS.md"))
	if os.IsNotExist(err) {
		return "", nil
	}
	return string(data), err
}

// Rules returns the rules/*.md files sorted by name.
func (c *InheritedContext) Rules() ([]Rule, error) {
	paths, _ := filepath.Glob(filepath.Join(c.dir, "rules", "*.md"))
	sort.Strings(paths)
	out := make([]Rule, 0, len(paths))
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		out = append(out, Rule{Name: strings.TrimSuffix(filepath.Base(p), ".md"), Body: string(data)})
	}
	return out, nil
}

// SetGuide overwrites GUIDE.md.
func (c *InheritedContext) SetGuide(body string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.Ensure(); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(c.dir, "GUIDE.md"), []byte(body), 0o644)
}

// SetLog overwrites LOG.md.
func (c *InheritedContext) SetLog(body string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.Ensure(); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(c.dir, "LOG.md"), []byte(body), 0o644)
}

// SetImprovements overwrites IMPROVEMENTS.md.
func (c *InheritedContext) SetImprovements(body string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.Ensure(); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(c.dir, "IMPROVEMENTS.md"), []byte(body), 0o644)
}

// ruleName keeps a rule's file name safe: letters, digits, dashes, underscores.
func ruleName(name string) (string, error) {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "", os.ErrInvalid
	}
	return out, nil
}

// SetRule writes one rules/<name>.md file.
func (c *InheritedContext) SetRule(name, body string) error {
	safe, err := ruleName(name)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.Ensure(); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(c.dir, "rules", safe+".md"), []byte(body), 0o644)
}

// DeleteRule removes one rules/<name>.md file.
func (c *InheritedContext) DeleteRule(name string) error {
	safe, err := ruleName(name)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return os.Remove(filepath.Join(c.dir, "rules", safe+".md"))
}
