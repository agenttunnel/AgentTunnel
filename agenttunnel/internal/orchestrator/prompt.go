package orchestrator

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/files"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// Bounds on the earlier conversation the lead sees. A single long message is
// clipped; when the whole history exceeds the budget the oldest lines drop.
const (
	historyMessageClip = 2000
	historyBudget      = 24000
	// userRequestClip bounds the user's request carried into a subagent prompt.
	userRequestClip = 2000
)

// askHelp documents the ask tool for every agent. Asking is not gated on the peer
// mailbox: a blocked agent needs the human whatever the team's messaging is set to.
const askHelp = "Ask the human only when you are blocked on a decision only they can make, and use it sparingly:\n\n" +
	"  \"$AT_TOOL\" tool ask --kind choice|multi|text --question \"<question>\" [--option \"<answer>\" ...] [--notify <agent>]\n\n" +
	"choice takes one option, multi takes several, text takes a free answer. The command blocks until the human answers and prints the answer, so run it as a normal foreground command. If it reports no answer, carry on on a stated assumption."

// knowledgeHelp documents the knowledge graph tools for every agent. The graph
// spans every project in the environment and outlives the thread, so it is for
// what a later thread should be able to build on, not for working notes.
const knowledgeHelp = "The environment keeps a knowledge graph shared by every project and thread. Search it before you dig into something another thread may already have found, and file what a later thread should build on:\n\n" +
	"  \"$AT_TOOL\" tool kg-search --text \"<words>\"\n" +
	"  \"$AT_TOOL\" tool kg-add --kind requirement|finding|decision|context|notes --title \"<one line>\" --text \"<detail>\" [--link <rel>:<node id> ...]\n" +
	"  \"$AT_TOOL\" tool kg-link --node <node id> --link <rel>:<node id>\n\n" +
	"kg-add prints the new node's id. Name links as verbs read from the new node: derived_from, supports, contradicts, answers, relates_to. Keep working notes in the shared notebook; the graph is for durable facts."

// BuildSubagentPrompt assembles a subagent's prompt from its role prompt, its
// task, the user's request the task serves (omitted when empty, clipped when
// long, so the agent can judge its slice against what was asked), the inherited context, the shared notebook and the open review threads,
// so every subagent starts informed by what the others have done. The peer message
// tool is documented only when the thread has the peer mailbox enabled, and
// messages teammates sent while this agent was waiting are carried in their own
// section. Steers the team lead sent while the agent was not running come in a
// steering section.
func BuildSubagentPrompt(role contracts.Role, task, userRequest, inherited, shared, reviews string, peerMailbox bool, teammates []contracts.MailboxPosted, steering []string) string {
	var b strings.Builder
	b.WriteString(role.SystemPrompt)
	b.WriteString("\n\n## Task\n")
	b.WriteString(task)
	if req := strings.TrimSpace(userRequest); req != "" {
		b.WriteString("\n\n## User request\n")
		b.WriteString(clipHead(req, userRequestClip))
		if len(req) > userRequestClip {
			fmt.Fprintf(&b, "[clipped, %d bytes total]", len(req))
		}
	}
	if strings.TrimSpace(inherited) != "" {
		b.WriteString("\n\n## Inherited context\n")
		b.WriteString(inherited)
	}
	if strings.TrimSpace(shared) != "" {
		b.WriteString("\n\n")
		b.WriteString(shared)
	}
	if strings.TrimSpace(reviews) != "" {
		b.WriteString("\n\n")
		b.WriteString(reviews)
	}
	if len(teammates) > 0 {
		b.WriteString("\n\n## Messages from teammates\n")
		b.WriteString("These arrived while you were waiting. Weigh them alongside your task:\n\n")
		for _, m := range teammates {
			fmt.Fprintf(&b, "- from %s: %s\n", m.From, m.Body)
		}
	}
	if len(steering) > 0 {
		b.WriteString("\n\n## Steering from the team lead\n")
		b.WriteString("These arrived while your previous run was in progress, so they did not change it. Weigh them now and adjust your work:\n\n")
		for _, s := range steering {
			b.WriteString("- ")
			b.WriteString(s)
			b.WriteString("\n")
		}
	}
	b.WriteString("\n\nGit is the team lead's. Do not run state-changing git (add, commit, push, branch, checkout, switch, reset, restore, rebase, merge, stash, worktree, tag, fetch, pull, clean); the lead commits your work. Read-only git (status, diff, log, show) is fine, and a guard refuses the rest.\n")
	b.WriteString("\nIf your task splits into smaller pieces you may propose your own subagents with:\n")
	b.WriteString("  \"$AT_TOOL\" tool spawn --role executor --name <short-name> --task \"<what it should do>\"\n")
	b.WriteString("A proposal only runs after the team lead approves it; keep working on your own task while you wait. Report progress and findings with ")
	b.WriteString(ToolPrefix)
	b.WriteString(" lines. Record durable, project-agnostic learnings (conventions, gotchas worth keeping) with: \"$AT_TOOL\" tool learn --text \"...\"\n")
	b.WriteString("\n")
	b.WriteString(askHelp)
	b.WriteString("\n\n")
	b.WriteString(knowledgeHelp)
	b.WriteString("\n")
	if peerMailbox {
		b.WriteString("\nYou can also message another agent (or the team lead) while work is running:\n\n")
		b.WriteString("  \"$AT_TOOL\" tool message --to <agent name or 'orchestrator'> --text \"<what to tell them>\"\n")
	}
	return b.String()
}

// imagesNote renders attached images for a harness that cannot take them
// natively. The files stay in the attachment store and are readable, so the
// model decides itself what to do with them. "" when there are none.
func imagesNote(images []providers.ImageInput) string {
	if len(images) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n## Attached images\n")
	b.WriteString("The user attached these images. This harness may not be able to view them directly;\n")
	b.WriteString("you may be able to read the file yourself, so decide what to do:\n")
	for _, img := range images {
		name := img.Name
		if name == "" {
			name = filepath.Base(img.Path)
		}
		fmt.Fprintf(&b, "- %s (%s) %s\n", name, img.Mime, img.Path)
	}
	return b.String()
}

// OrchestratorPrompt is everything the lead's pass prompt can carry. It exists
// so BuildOrchestratorPrompt's signature stays readable as sections are added;
// zero values render no section.
type OrchestratorPrompt struct {
	Role        contracts.Role
	UserMessage string
	// History is the thread's earlier conversation, oldest first, rendered by
	// renderHistory. Empty renders no section.
	History       string
	Inherited     string
	Shared        string
	Roster        string
	PendingSpawns string
	PeerMessages  string
	PeerMailbox   bool
	// Subthreads offers the subthread tool: the thread may start one.
	Subthreads bool
	// Projects lists the environment's projects a subthread may run in, one
	// "- id: name (path)" line each. Empty renders no list.
	Projects string
	// DependencyThreads lists the threads this one was triggered by, rendered
	// for the scheduling tool offer. Empty renders no section.
	DependencyThreads string
	Team              string
	Pass              int
	Steering          []string
	// Steer offers the steer tool: the thread has subagents to steer.
	Steer bool
	// AgentLogs offers the agent-logs tool: the thread has subagents whose
	// output the lead can read.
	AgentLogs bool
	// Revive offers the revive tool: the thread has finished subagents the
	// lead can bring back with a follow-up question.
	Revive         bool
	RuntimeChoices string
	// RoleChoices lists the roles the lead may dispatch, joined with "|" for the
	// --role flag. Empty falls back to executor, which is required and so always
	// dispatchable.
	RoleChoices string
	// DisabledRoles lists the non-required roles that are off for this thread,
	// joined with ", ". Empty renders no line.
	DisabledRoles string
	// Wildcard offers the experimental wildcard role: the lead defines the
	// agent in a brief. Set only when experimental roles are on.
	Wildcard bool
	// Final makes this the closing pass: every dispatched task has finished, so
	// the lead gets no dispatching tools and is asked to verify the results
	// against the request and write the final report.
	Final bool
}

// BuildOrchestratorPrompt assembles the orchestrator's pass prompt, including
// the agents already dispatched so a later pass does not repeat work, any pending
// spawn requests awaiting the lead's decision, any peer messages that arrived
// since the last pass, and any steering the user sent mid-run. The peer message
// tool is documented only when the thread has the peer mailbox enabled.
func BuildOrchestratorPrompt(in OrchestratorPrompt) string {
	role, userMessage, inherited, shared, roster, pass := in.Role, in.UserMessage, in.Inherited, in.Shared, in.Roster, in.Pass
	steering, pending, peerMessages, peerMailbox, runtimeChoices := in.Steering, in.PendingSpawns, in.PeerMessages, in.PeerMailbox, in.RuntimeChoices
	var b strings.Builder
	b.WriteString(role.SystemPrompt)
	if strings.TrimSpace(inherited) != "" {
		b.WriteString("\n\n## Inherited context\n")
		b.WriteString(inherited)
	}
	if strings.TrimSpace(shared) != "" {
		b.WriteString("\n\n")
		b.WriteString(shared)
	}
	if strings.TrimSpace(roster) != "" {
		b.WriteString("\n\n## Agents already dispatched\n")
		b.WriteString(roster)
	}
	if strings.TrimSpace(pending) != "" {
		b.WriteString("\n\n")
		b.WriteString(pending)
	}
	if strings.TrimSpace(in.History) != "" {
		b.WriteString("\n\n## Conversation so far\n")
		b.WriteString(in.History)
		b.WriteString("\nThis is the thread's earlier conversation, oldest first. Use it to resolve references like 'that', 'the steering', or 'the last result'. Act on the request below.")
	}
	b.WriteString("\n\n## User request\n")
	b.WriteString(userMessage)
	if len(steering) > 0 {
		b.WriteString("\n\n## Steering (sent by the user while this run was in progress)\n")
		for _, s := range steering {
			b.WriteString("- ")
			b.WriteString(s)
			b.WriteString("\n")
		}
		b.WriteString("\nWeigh this now and adjust what you dispatch. If a change must land after work that is already running, dispatch a task with --depends-on <name>. Do not repeat work that is already done.")
	}
	if strings.TrimSpace(peerMessages) != "" {
		b.WriteString("\n\n## Peer messages\n")
		b.WriteString(peerMessages)
		b.WriteString("\nWeigh these now. Messages to you are yours to act on; relay the ones marked for a subagent when you dispatch or reply to it.")
	}
	if strings.TrimSpace(in.Team) != "" {
		b.WriteString("\n\n## Your team\n")
		b.WriteString(in.Team)
	}
	if !in.Final {
		b.WriteString("\n\n## Dispatching work\n")
		b.WriteString("You have a real command for delegating. Run it from your shell:\n\n")
		b.WriteString("  \"$AT_TOOL\" tool dispatch --role executor --name <short-name> --task \"<what to do>\"\n\n")
		b.WriteString("The task runs as its own agent in this project, and its result comes back to you. ")
		roleChoices := in.RoleChoices
		if roleChoices == "" {
			roleChoices = string(contracts.RoleExecutor)
		}
		b.WriteString("Use --depends-on <name> to order tasks, --role " + roleChoices + " to pick the role, ")
		b.WriteString("--model <id> to override the model, and --harness <id> to override the harness. ")
		b.WriteString("Model and harness overrides apply when auto mode is on for the thread.")
		if in.DisabledRoles != "" {
			b.WriteString("\n\nDisabled roles (do not dispatch): " + in.DisabledRoles + ".")
		}
		b.WriteString(" Report findings with:\n\n")
		b.WriteString("  \"$AT_TOOL\" tool note --text \"<finding>\"\n\n")
		b.WriteString("and progress with `tool progress --text \"<update>\"`.")
		b.WriteString("\n\nPut a concrete acceptance check in each --task (what must be true, or which command must pass), and dispatch a tester against code changes before you finish.")
		if in.Wildcard {
			b.WriteString("\n\nYou can also define a custom agent when no builtin role fits. Pass --role wildcard with --brief; the brief becomes that agent's instructions:\n\n")
			b.WriteString("  \"$AT_TOOL\" tool dispatch --role wildcard --name <short-name> --brief \"<agent definition>\" --task \"<what to do>\"")
		}
		if peerMailbox {
			b.WriteString("\n\nYou can also send a direct message to an agent you have dispatched — including one still waiting on its dependencies — or reply to one that wrote to you:\n\n")
			b.WriteString("  \"$AT_TOOL\" tool message --to <agent name> --text \"<what to tell them>\"\n\n")
			b.WriteString("A message to a waiting agent is delivered when its work starts, so dispatch first, then message. Messages from your agents arrive under \"## Peer messages\" in a later pass of this run.")
		}
		if in.Steer {
			b.WriteString("\n\n## Steering a subagent\n")
			b.WriteString("Send a course correction to an agent you dispatched. A steer does not interrupt a run in progress: the agent reads it when its next run starts, so use it for work still waiting on its dependencies or for a later run. To change running work, dispatch a follow-up with --depends-on instead:\n\n")
			b.WriteString("  \"$AT_TOOL\" tool steer --to <agent name> --text \"<adjustment>\"\n\n")
			b.WriteString("The reply says whether the steer was queued for that agent's next run.")
		}
	}
	if in.AgentLogs {
		b.WriteString("\n\n## Subagent logs\n")
		b.WriteString("A result summary can be missing detail the full run had. Read a dispatched agent's whole output log — its text, tool lines and errors — capped at the newest ")
		b.WriteString(strconv.Itoa(files.MaxReadBytes / 1024))
		b.WriteString(" KB:\n\n")
		b.WriteString("  \"$AT_TOOL\" tool agent-logs --to <agent name or id>\n")
	}
	if in.Revive && !in.Final {
		b.WriteString("\n\n## Reviving subagents\n")
		b.WriteString("A finished subagent's result can be missing something you needed, and its next run knows nothing of the last one. Revive it: a follow-up question re-dispatches the subagent under its own name and role, with its prior output log and your question:\n\n")
		b.WriteString("  \"$AT_TOOL\" tool revive --to <agent name or id> --text \"<question>\"\n\n")
		b.WriteString("The revived run sees its original task, its previous log, and your question, so ask as if continuing the same conversation. Only finished agents can be revived; a running one reads a message instead.")
	}
	b.WriteString("\n\n## Tracking the plan\n")
	b.WriteString("Keep the thread's task list in step with the plan you agreed. Add each task once, then move it as it progresses:\n\n")
	b.WriteString("  \"$AT_TOOL\" tool task-create --name <short-name> --task \"<task title>\"\n")
	b.WriteString("  \"$AT_TOOL\" tool task-update --name <short-name> --status todo|doing|done\n")
	b.WriteString("  \"$AT_TOOL\" tool task-list\n")
	b.WriteString("\n\n## Other threads\n")
	b.WriteString("You can see the other threads in this environment and delete one. Delete only when the user asks you to clean up:\n\n")
	b.WriteString("  \"$AT_TOOL\" tool thread-list\n")
	b.WriteString("  \"$AT_TOOL\" tool thread-delete --id <thread id> [--remove-worktree]\n\n")
	b.WriteString("You cannot delete this thread, and a thread with work still running cannot be deleted. --remove-worktree also removes that thread's worktree, and is refused if it has uncommitted changes.")
	if strings.TrimSpace(in.DependencyThreads) != "" {
		b.WriteString("\n\n## Threads you were triggered by\n")
		b.WriteString("These threads triggered this thread, and you may also drive any you already relaunched:\n")
		b.WriteString(in.DependencyThreads)
		b.WriteString("\nRead one's state and its final messages with:\n\n")
		b.WriteString("  \"$AT_TOOL\" tool thread-results --thread <thread id>\n\n")
		b.WriteString("When a dependency's result is not enough or it did not reach its goal, relaunch it with a new prompt instead of redoing its work yourself:\n\n")
		b.WriteString("  \"$AT_TOOL\" tool thread-relaunch --thread <thread id> --text \"<what to do next>\"\n\n")
		b.WriteString("A relaunch marks the thread controlled by this one and starts your prompt as its next turn, so say exactly what you need from it. A busy thread refuses the relaunch until its current turn ends.")
	}
	b.WriteString("\n\n## Files and shell\n")
	b.WriteString("You can read and write files in this thread's worktree, and run a shell command there. Relative paths resolve against the worktree, and a file path cannot leave it:\n\n")
	b.WriteString("  \"$AT_TOOL\" tool read-file --path <path>\n")
	b.WriteString("  \"$AT_TOOL\" tool write-file --path <path> --text \"<content>\"   (or --stdin to pipe the content in)\n")
	b.WriteString("  \"$AT_TOOL\" tool shell --command \"<command>\" [--cwd <dir>] [--timeout <seconds>]\n\n")
	b.WriteString("A file read returns up to about 256 KB. A command runs for 120 seconds unless you pass --timeout (at most 600), and its output is capped at about 64 KB. Its last line is the exit code. Use these for quick inspection and checks; dispatch an executor for changes that need their own review.")
	b.WriteString("\n\n## Asking the human\n")
	b.WriteString(askHelp)
	b.WriteString("\n\n## Knowledge graph\n")
	b.WriteString(knowledgeHelp)
	if in.Subthreads && !in.Final {
		b.WriteString("\n\n## Subthreads\n")
		b.WriteString("Start a subthread only for work that is genuinely unrelated to this thread's plan and better kept in its own context. ")
		b.WriteString("It runs as a separate thread with its own orchestrator, and its final summary comes back to you as a peer message. ")
		b.WriteString("Related work belongs in dispatched tasks, not a subthread. A thread starts at most " + strconv.Itoa(contracts.MaxSubthreads) + " subthreads, and a subthread cannot start its own:\n\n")
		b.WriteString("  \"$AT_TOOL\" tool subthread --task \"<self-contained brief for the unrelated work>\" [--project <project id>]\n")
		if strings.TrimSpace(in.Projects) != "" {
			b.WriteString("\nWork that belongs to another project of this environment runs there with --project: the subthread gets its own worktree in that project. The projects:\n")
			b.WriteString(in.Projects)
		}
	}
	if strings.TrimSpace(runtimeChoices) != "" && !in.Final {
		b.WriteString("\n\n## Runtime choices\n")
		b.WriteString("Auto mode is ON for this thread. ")
		b.WriteString("You may pick each task's harness and model. Available runtimes:\n")
		b.WriteString(runtimeChoices)
		b.WriteString("\nOmit --model/--harness to use the role's default. Only dispatch harnesses from this list.")
	}
	if in.Final {
		b.WriteString("\n\n## Final report\n")
		b.WriteString("Every task you dispatched has finished; the agents above carry their results. Do not dispatch more work. ")
		b.WriteString("Verify the results against the user request, then write the final report: which requirements are met and the evidence for each, and which are not met or unverified.")
		return b.String()
	}
	b.WriteString("\n\nDispatch the work first, then summarise the outcome.")
	if pass > 0 {
		b.WriteString("\n\nThis is pass ")
		b.WriteString(strconv.Itoa(pass + 1))
		b.WriteString(". The agents above have already run or are running — do not dispatch the same work again. ")
		b.WriteString("Only dispatch what is still missing, then summarise the outcome.")
	}
	return b.String()
}

// BuildTitlePrompt asks the model for a short name for the session.
func BuildTitlePrompt(userMessage, summary string) string {
	var b strings.Builder
	b.WriteString("Name this coding session.\n\nThe user asked:\n")
	b.WriteString(clip(userMessage, 500))
	if strings.TrimSpace(summary) != "" {
		b.WriteString("\n\nWhat the team did:\n")
		b.WriteString(clip(summary, 800))
	}
	b.WriteString("\n\nReply with only the title: 3 to 6 words, no quotes, no trailing punctuation, no label such as \"Title:\".")
	return b.String()
}

// renderHistory writes messages as "- author: text" lines, oldest first. It keeps
// the newest messages that fit historyBudget and drops the rest.
func renderHistory(messages []domain.Message) string {
	var lines []string
	total := 0
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		line := "- " + m.Author + ": " + clip(m.Text, historyMessageClip)
		if total+len(line)+1 > historyBudget {
			break
		}
		total += len(line) + 1
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	for i := len(lines) - 1; i >= 0; i-- {
		b.WriteString(lines[i])
		if i > 0 {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func clip(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
