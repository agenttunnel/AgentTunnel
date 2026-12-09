package orchestrator

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/settings"
)

// generalListBudget bounds the thread listing in a General prompt. The listing
// is resent on every pass, so it stays small however many threads exist.
const generalListBudget = 12 << 10

// Budgets for thread-read, the tool a General thread's agent uses to read
// another thread's transcript. Larger than the home screen's master read: an
// agent on a General thread reads one thread at a time, on purpose.
const (
	generalReadBytes = 32 << 10
	generalReadClip  = 4000
)

// GeneralWorkdir is the working directory of a General thread: the user's home
// folder, so its agents can reach any project and file. fallback is used when
// the home directory is unknown (a service started without HOME).
func GeneralWorkdir(fallback string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return fallback
	}
	return home
}

// generalPrompt returns the rules and the environment listing a General thread's
// agent is given. Both are empty for a project thread. isLead is true for the
// orchestrator and for a solo agent, the two that may start a subthread.
//
// The rules are static for the thread, so they go in the cached part of a
// lead's prompt; the listing changes with every pass and goes in the dynamic part.
func (r *Runner) generalPrompt(ctx context.Context, threadID contracts.ThreadID, isLead bool) (rules, listing string) {
	st, err := r.engine.State(ctx, threadID)
	if err != nil || !st.General {
		return "", ""
	}
	return generalRules(isLead && subthreadsOffered(st)), r.generalListing(ctx, threadID)
}

// generalAppendix is generalPrompt as one block, for a prompt that takes a
// single string. It is empty for a project thread.
func (r *Runner) generalAppendix(ctx context.Context, threadID contracts.ThreadID, isLead bool) string {
	rules, listing := r.generalPrompt(ctx, threadID, isLead)
	if rules == "" {
		return ""
	}
	return "\n\n" + rules + "\n" + listing
}

// generalRules is the General thread's standing instructions. subthreads says
// whether this agent may start a subthread in a project.
func generalRules(subthreads bool) string {
	var b strings.Builder
	b.WriteString("## General thread\n")
	b.WriteString("This thread belongs to no project. It has no worktree, and its working directory is the user's home folder, from which any file on this machine is reachable.\n")
	b.WriteString("- The rules in this section override anything elsewhere in this prompt about worktrees or git.\n")
	b.WriteString("- Use the shell for paths outside the working directory: read-file and write-file are rooted at the home folder.\n")
	b.WriteString("- Do not stage, commit, branch or push in any repository, and do not edit a project checkout in place.\n")
	b.WriteString("- To read another thread's transcript, run \"$AT_TOOL\" tool thread-read --id <thread id>. The threads are listed below.\n")
	if subthreads {
		b.WriteString("- To change a project, start a subthread on it: \"$AT_TOOL\" tool subthread --project <project id> --task \"<self-contained brief>\". The subthread gets its own worktree there. The project ids are listed below.\n")
	} else {
		b.WriteString("- To change a project, report the change you need to your lead or to the user.\n")
	}
	return b.String()
}

// generalListing lists the environment's projects and the user's other threads,
// so a General thread knows what exists before it reads or changes anything.
// Running threads come first, then the newest. Self, deleted, provisional and
// master-owned threads are skipped.
func (r *Runner) generalListing(ctx context.Context, self contracts.ThreadID) string {
	var projects []settings.Project
	if r.settings != nil {
		projects = r.settings.Projects()
	}
	names := make(map[string]string, len(projects))
	var b strings.Builder
	b.WriteString("## Projects\n")
	if len(projects) == 0 {
		b.WriteString("(none configured)\n")
	}
	for _, p := range projects {
		names[p.ID] = p.Name
		fmt.Fprintf(&b, "- %s | %s | %s\n", p.ID, p.Name, p.Path)
	}

	type row struct {
		masterThread
		archived bool
	}
	var rows []row
	ids, err := r.engine.Threads(ctx)
	if err == nil {
		for _, id := range ids {
			if id == self {
				continue
			}
			st, err := r.engine.State(ctx, id)
			if err != nil || st == nil || !st.Exists || st.Deleted || st.Provisional || st.Owner.Normalized() == contracts.ThreadOwnerMaster {
				continue
			}
			rows = append(rows, row{
				masterThread: masterThread{
					ID: id, ProjectID: st.ProjectID, Title: st.Title,
					Status: masterThreadStatus(st), UpdatedAt: st.UpdatedAt,
				},
				archived: st.Archived,
			})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		ri, rj := rows[i].Status == "running", rows[j].Status == "running"
		if ri != rj {
			return ri
		}
		return newerThread(rows[i].masterThread, rows[j].masterThread)
	})

	b.WriteString("\n## Threads\n")
	var list strings.Builder
	omitted := 0
	for _, t := range rows {
		project := "General"
		if t.ProjectID != "" {
			project = names[t.ProjectID]
			if project == "" {
				project = t.ProjectID
			}
		}
		line := fmt.Sprintf("- %s | %s | %s | %s", t.ID, clipTitle(t.Title, masterThreadTitleClip), project, t.Status)
		if t.archived {
			line += " | archived"
		}
		line += "\n"
		if list.Len()+len(line) > generalListBudget {
			omitted++
			continue
		}
		list.WriteString(line)
	}
	if list.Len() == 0 {
		b.WriteString("(none)\n")
	}
	b.WriteString(list.String())
	b.WriteString(omittedNote(omitted))
	return b.String()
}

// ThreadRead renders a thread's recent messages for the thread-read tool, with
// the project and worktree it runs in. projectName is empty for a General
// thread. It keeps the newest messages within the read budget.
func ThreadRead(id contracts.ThreadID, st *domain.ThreadState, projectName string) string {
	project := "none (General thread)"
	if st.ProjectID != "" {
		project = fmt.Sprintf("%s (%s)", projectName, st.ProjectID)
	}
	worktree := "none (home folder)"
	if st.Worktree != nil {
		worktree = fmt.Sprintf("branch %s at %s", st.Worktree.Branch, st.Worktree.Path)
	} else if st.ProjectID != "" {
		worktree = "none (project checkout)"
	}
	header, rest, _ := strings.Cut(masterThreadRead(id, st, generalReadBytes, generalReadClip), "\n")
	return header + "\nproject: " + project + "\nworktree: " + worktree + "\n" + rest
}
