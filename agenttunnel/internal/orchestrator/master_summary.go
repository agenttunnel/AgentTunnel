package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// The home-screen summary is one read-only model call over the current business
// week: every running thread, plus every thread updated since Monday 00:00 local
// time. It goes through the master's own ask path, so the orchestrator role and
// the master runtime answer it. The reply is prose and proposes no actions.

// masterSummaryThreads caps the threads the summary prompt lists. Running threads
// sort first, so a busy week drops its oldest finished threads.
const masterSummaryThreads = 30

// MasterSummary is the home-screen digest. WeekStart is Monday 00:00 local time.
// GeneratedAt is the snapshot time the summary describes, not when the model
// finished, so a client can show how current it is.
type MasterSummary struct {
	Summary     string    `json:"summary"`
	WeekStart   time.Time `json:"weekStart"`
	GeneratedAt time.Time `json:"generatedAt"`
	Threads     int       `json:"threads"`
}

// businessWeekStart is Monday 00:00 in now's local time.
func businessWeekStart(now time.Time) time.Time {
	local := now.Local()
	back := (int(local.Weekday()) + 6) % 7
	y, mo, d := local.Date()
	return time.Date(y, mo, d-back, 0, 0, 0, 0, local.Location())
}

// Summarize writes the business-week summary as of now. When no thread is
// running or was updated this week, it says so without a model call.
func (m *Master) Summarize(ctx context.Context, now time.Time) (MasterSummary, error) {
	weekStart := businessWeekStart(now)
	threads, omitted := m.weekThreads(ctx, weekStart)
	out := MasterSummary{WeekStart: weekStart, GeneratedAt: now, Threads: len(threads) + omitted}
	if len(threads) == 0 {
		out.Summary = "No threads were active this business week."
		return out, nil
	}
	raw, err := m.ask(ctx, m.summaryPrompt(threads, omitted, weekStart, now))
	if err != nil {
		return MasterSummary{}, err
	}
	out.Summary = strings.TrimSpace(raw)
	return out, nil
}

// weekThreads returns the running threads and those updated since weekStart,
// running first and then newest. The first masterDetailThreads get a detail
// block. omitted counts the threads the cap dropped.
func (m *Master) weekThreads(ctx context.Context, weekStart time.Time) ([]masterThread, int) {
	var week []masterThread
	for _, t := range m.liveThreads(ctx) {
		if t.Status != "running" && t.UpdatedAt.Before(weekStart) {
			continue
		}
		week = append(week, t)
	}
	sortThreads(week)
	omitted := 0
	if len(week) > masterSummaryThreads {
		omitted = len(week) - masterSummaryThreads
		week = week[:masterSummaryThreads]
	}
	for i := range week {
		if i < masterDetailThreads {
			week[i].detail = masterThreadDetail(week[i].state)
		}
		week[i].state = nil
	}
	return week, omitted
}

// summaryPrompt lists the week's threads grouped by project, then asks for prose.
func (m *Master) summaryPrompt(threads []masterThread, omitted int, weekStart, now time.Time) string {
	var b strings.Builder
	b.WriteString("You are the AgentTunnel orchestrator. Write the home-screen summary of the user's threads: what is running now, and what ran or finished this business week. Answer only from the snapshot below. Do not invent threads, outcomes, or numbers.\n\n")
	fmt.Fprintf(&b, "Business week starts %s. Snapshot taken %s.\n\n",
		weekStart.Format("Monday 2 January 2006 15:04"), now.Local().Format("Monday 2 January 2006 15:04"))

	names := map[string]string{}
	for _, p := range m.projects() {
		names[p.ID] = p.Name
	}
	var order []string
	groups := map[string][]masterThread{}
	for _, t := range threads {
		if _, seen := groups[t.ProjectID]; !seen {
			order = append(order, t.ProjectID)
		}
		groups[t.ProjectID] = append(groups[t.ProjectID], t)
	}
	b.WriteString("## Threads\n")
	for _, pid := range order {
		name := names[pid]
		if name == "" {
			name = pid
		}
		fmt.Fprintf(&b, "### %s (%s)\n", name, pid)
		for _, t := range groups[pid] {
			b.WriteString(t.line())
			b.WriteString("\n")
			b.WriteString(t.detail)
		}
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "(%d more threads omitted to keep the summary small)\n", omitted)
	}

	b.WriteString("\n## Reply\n")
	b.WriteString("Write plain prose: no JSON, no code blocks, no action proposals. Open with one sentence on the week. Then give one short bullet per project with activity, naming each thread by its title, saying what it did or is doing, and whether it waits on the user. Keep it under 150 words.\n")
	return b.String()
}
