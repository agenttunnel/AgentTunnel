package orchestrator

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/agenttunnel/agenttunnel-go/internal/clusters"
	"github.com/agenttunnel/agenttunnel-go/internal/contextstore"
	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/domain"
	"github.com/agenttunnel/agenttunnel-go/internal/files"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

// Bounds on the earlier conversation the lead sees. A single long message is
// clipped to its head and tail (a report ends with its conclusion); when the whole history exceeds the budget the oldest lines drop.
const (
	historyMessageClip = 2000
	historyBudget      = 24000
	// Messages the budget leaves out are outlined, one short line each, within
	// a budget of their own; only what is older still is dropped.
	outlineMessageClip = 240
	outlineBudget      = 8000
	// userRequestClip bounds the user's request carried into a subagent prompt.
	// Requests fit whole; the bound is for a pasted log or document.
	userRequestClip = 16000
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

// orchestratorDecisionHelp asks the orchestrator to file the architecture
// decisions a later thread must honor, not only findings. A decision that
// replaces an earlier one links to it with contradicts.
const orchestratorDecisionHelp = "Record each architecture decision in the graph as soon as you settle it, when a later thread would need to honor it: one decision per node, titled with the decision itself, and the body holding the reasons and the alternatives you rejected. " +
	"When a decision replaces an earlier one, link the new node to the old with contradicts. Link it to the findings it rests on with derived_from:\n\n" +
	"  \"$AT_TOOL\" tool kg-add --kind decision --title \"<the decision>\" --text \"<reasons and rejected alternatives>\" [--link derived_from:<node id>]"

// planStageHelp documents the plan stage for every thread shape. The task list
// it builds is what the user watches beside the composer, so it is the plan's
// single record: tasks are created before work starts and moved as it goes.
const planStageHelp = "Before any other work, write the plan as the thread's task list, which the user watches update live: " +
	"one task per concrete step, in order, with --depends-on naming the earlier tasks that must finish first " +
	"(tasks that do not depend on each other can run in parallel). A dependency must already be on the list, so create it first. " +
	"Then move each task to doing when it starts and to done once it is verified. " +
	"Skip the list only when the request is a single step.\n\n" +
	"  \"$AT_TOOL\" tool task-create --name <short-name> --task \"<task title>\" [--depends-on <name>,<name>]\n" +
	"  \"$AT_TOOL\" tool task-update --name <short-name> --status todo|doing|done\n" +
	"  \"$AT_TOOL\" tool task-list\n\n" +
	"Keep the list current: add a task when new work turns up, and end the turn with every task done."

// subthreadRule says what a subthread is for, to the lead and the solo agent
// alike: decomposable work that ships as its own pull or merge request.
const subthreadRule = "Decompose the request into parts that could each ship as their own pull or merge request: a change that is reviewed, tested and merged on its own, without waiting on the rest. " +
	"Start each such part as a subthread instead of doing it in this thread. " +
	"Keep work in this thread when it must land in the same pull request, or needs another part's results, files or ordering: a subthread's summary comes back as a message, and you cannot --depends-on it. " +
	"A subthread in this project gets its own worktree, on a branch cut from this thread's branch as committed when it starts, and its pull request targets this thread's branch: commit what it builds on first. "

// subthreadSplit follows the subthread section when Autopilot decided the
// request should be split.
const subthreadSplit = "Autopilot decided this request should be split into subthreads. Before starting work, start each part that can ship as its own pull or merge request as a subthread. If on inspection there is only one such part, keep it in this thread."

// prBaseHelp tells a subthread where its pull or merge request lands: on its
// parent's branch, which its own branch was cut from.
func prBaseHelp(base string) string {
	return "This thread is a subthread: its branch was cut from its parent thread's branch " + base +
		", so open its pull or merge request against " + base + ", not the default branch. " +
		"gh pr create targets it already; with another tool, name it (glab mr create --target-branch " + base + ")."
}

// subthreadPlanHelp follows the plan stage on a thread that may start
// subthreads: the plan is where a part is split out, so it is said there.
const subthreadPlanHelp = "\n\nWhile planning, ask of each part whether it could ship as its own pull or merge request. If it could, start it as a subthread (see Subthreads) rather than putting it on this list."

// contextCardHelp documents the context tool for leads and subagents. A card is
// how a finding reaches the user's context graph and every teammate's prompt.
const contextCardHelp = "Save a small, reusable piece of context as a card in the thread's shared hub. Teammates see it in their prompts, and the user can compose cards into their next turn. One card is one fact, decision or constraint, with a short title and at most 2000 characters; saving a card with the same title replaces it:\n\n" +
	"  \"$AT_TOOL\" tool context --name \"<short title>\" --text \"<the context>\"\n"

// improveHelp documents the improve tool for the orchestrators — a team lead or
// a solo agent. A suggestion about the harness itself goes to the inherited
// context's improvements ledger, separate from project learnings, so maintainers
// can audit what the orchestrators would change.
const improveHelp = "If something about this harness made the work harder — a missing tool, a confusing prompt, a slow path — say what to change and why with:\n\n" +
	"  \"$AT_TOOL\" tool improve --text \"<what to change and why>\"\n\n" +
	"Suggestions land in the inherited context's improvements ledger; keep them about AgentTunnel itself, not this project."

// clusterToolsHelp documents the Kubernetes cluster tool for every agent shape.
const clusterToolsHelp = clusters.AgentHelp

// fluidUIHelp documents the experimental fluid UI for every agent shape. The
// desktop renders a ```fluid fence as a sandboxed HTML page in the thread; the
// fence name keeps ```html free for showing HTML source as code.
const fluidUIHelp = "Fluid UI is on: the desktop renders a ```fluid fenced block as a live HTML page inside the thread. " +
	"Use one when a visual says more than markdown can: a status table with colour, a chart, a timeline, a dependency map, a before-and-after comparison, a small results dashboard. " +
	"Write each block as one self-contained HTML fragment with inline <style> and <script> only. External URLs, fonts, images and network requests are blocked, so draw with HTML, CSS, inline SVG or canvas. " +
	"The page inherits the app's colours as CSS variables (--bg, --text, --dim, --faint, --accent, --border, --ok, --warn, --err, --agent) on a transparent background; use them so it reads in every theme. " +
	"Keep a block compact (well under 30 KB) and keep the key facts in prose too. Use ```html only to show HTML source as code."

// fluidUILead and fluidUISubagent tell each side of a team where a block goes.
const (
	fluidUILead     = " A subagent's ```fluid blocks reach you in its result: carry the ones the user should see into your reply unchanged."
	fluidUISubagent = " Your result goes to the team lead, who can show your ```fluid blocks to the user."
	// fluidUIFinal makes the closing report show the outcome as a block. RunTurn
	// asks for one when the report comes back without it (fluidFixPrompt).
	fluidUIFinal = " The report must include at least one ```fluid block that shows the outcome."
)

// fluidFixPrompt asks for the ```fluid block a closing report owes when it
// came back without one. The reply is the block alone, appended to the report.
func fluidFixPrompt(report string) string {
	return fluidUIHelp + "\n\nThe final report below has no ```fluid block. Write one that shows its outcome: a status table with colour, a timeline, or a small chart. " +
		"Reply with that block only, nothing else.\n\nFinal report:\n" + report
}

// fluidBlockRe matches the opening line of a ```fluid fence.
var fluidBlockRe = regexp.MustCompile("(?m)^\\s*```fluid\\b")

// hasFluidBlock reports whether text opens a ```fluid fence.
func hasFluidBlock(text string) bool { return fluidBlockRe.MatchString(text) }

// SplitPrompt is a prompt cut in two. Static holds the role instructions, the
// tool documentation and the protocol rules: it is byte-identical across the
// passes and turns of one thread and role, so a provider can cache it as a
// prefix. Dynamic holds what changes between runs (notebook, roster, steering,
// peer messages, pass results, the user request and task) in order of
// increasing volatility. Static is meant for the session's system prompt and
// Dynamic for the prompt itself.
type SplitPrompt struct {
	Static  string
	Dynamic string
	// Resumed replaces Dynamic in a run that resumes a session which already
	// holds the conversation, so the conversation is not sent twice. Empty
	// means every run needs Dynamic.
	Resumed string
}

// add appends to the dynamic half, whichever form of it the run takes.
func (p *SplitPrompt) add(s string) {
	p.Dynamic += s
	if p.Resumed != "" {
		p.Resumed += s
	}
}

// String is the whole prompt: the static half, then the dynamic half.
func (p SplitPrompt) String() string {
	return p.Static + "\n\n" + p.Dynamic
}

// section starts a "## heading" block. Blocks are written with a leading blank
// line and the builder's result is trimmed of its first one.
func section(b *strings.Builder, heading string) {
	b.WriteString("\n\n## ")
	b.WriteString(heading)
	b.WriteString("\n")
}

// SplitSubagentPrompt cuts a subagent's prompt into its static half (role,
// protocol and tool documentation) and its dynamic half. The dynamic half holds
// the inherited context, the shared notebook, the open review threads, messages
// from teammates, steers the team lead sent while the agent was not running,
// then the task and the user's request (clipped when long, so the agent can
// judge its slice against what was asked). The peer message tool is documented
// only when the thread has the peer mailbox enabled.
func SplitSubagentPrompt(role contracts.Role, task, userRequest, inherited, shared, reviews string, peerMailbox bool, teammates []contracts.MailboxPosted, steering []string) SplitPrompt {
	var st strings.Builder
	st.WriteString(role.SystemPrompt)
	st.WriteString("\n\nGit is the team lead's. Do not run state-changing git (add, commit, push, branch, checkout, switch, reset, restore, rebase, merge, stash, worktree, tag, fetch, pull, clean); the lead commits your work. Read-only git (status, diff, log, show) is fine, and a guard refuses the rest.\n")
	st.WriteString("\nIf your task splits into smaller pieces you may propose your own subagents with:\n")
	st.WriteString("  \"$AT_TOOL\" tool spawn --role executor --name <short-name> --task \"<what it should do>\"\n")
	st.WriteString("A proposal only runs after the team lead approves it; keep working on your own task while you wait. Report progress and findings with ")
	st.WriteString(ToolPrefix)
	st.WriteString(" lines. Record durable, project-agnostic learnings (conventions, gotchas worth keeping) with: \"$AT_TOOL\" tool learn --text \"...\"\n")
	st.WriteString("\n")
	st.WriteString(contextCardHelp)
	st.WriteString("\nA teammate's result in the shared context may be clipped. Read its full output log, which can be long, with:\n\n")
	st.WriteString("  \"$AT_TOOL\" tool agent-logs --to <agent name>\n\n")
	st.WriteString(askHelp)
	st.WriteString("\n")
	st.WriteString(knowledgeHelp)
	st.WriteString("\n")
	st.WriteString(clusterToolsHelp)
	st.WriteString("\n")
	st.WriteString(improveHelp)
	st.WriteString("\n")
	if peerMailbox {
		// The mid-run inbox read is documented only in the babysitter
		// appendices, where a running pair actually needs it; every agent
		// in a mailbox thread does not need it in its static half.
		st.WriteString("\nYou can also message another agent (or the team lead) while work is running:\n\n")
		st.WriteString("  \"$AT_TOOL\" tool message --to <agent name or 'orchestrator'> --text \"<what to tell them>\"\n\n")
		st.WriteString("Messages land in the recipient's inbox at its next run.\n")
	}

	var dy strings.Builder
	if strings.TrimSpace(inherited) != "" {
		section(&dy, "Inherited context")
		dy.WriteString(inherited)
	}
	if strings.TrimSpace(shared) != "" {
		dy.WriteString("\n\n")
		dy.WriteString(shared)
	}
	if strings.TrimSpace(reviews) != "" {
		dy.WriteString("\n\n")
		dy.WriteString(reviews)
	}
	if len(teammates) > 0 {
		section(&dy, "Messages from teammates")
		dy.WriteString("These arrived while you were waiting. Weigh them alongside your task:\n\n")
		for _, m := range teammates {
			fmt.Fprintf(&dy, "- from %s: %s\n", m.From, m.Body)
		}
	}
	if len(steering) > 0 {
		section(&dy, "Steering from the team lead")
		dy.WriteString("These arrived while your previous run was in progress, so they did not change it. Weigh them now and adjust your work:\n\n")
		for _, s := range steering {
			dy.WriteString("- ")
			dy.WriteString(s)
			dy.WriteString("\n")
		}
	}
	section(&dy, "Task")
	dy.WriteString(task)
	if req := strings.TrimSpace(userRequest); req != "" {
		section(&dy, "User request")
		dy.WriteString(contextstore.ClipMiddle(req, userRequestClip))
	}
	return SplitPrompt{
		Static:  st.String(),
		Dynamic: strings.TrimPrefix(dy.String(), "\n\n"),
	}
}

// BuildSubagentPrompt is SplitSubagentPrompt joined into one prompt.
func BuildSubagentPrompt(role contracts.Role, task, userRequest, inherited, shared, reviews string, peerMailbox bool, teammates []contracts.MailboxPosted, steering []string) string {
	return SplitSubagentPrompt(role, task, userRequest, inherited, shared, reviews, peerMailbox, teammates, steering).String()
}

// babysitterAppendix renders the pairing section a babysittered run carries,
// on top of the generic prompt: a babysitter watches its paired executor
// live, an executor with a babysitter asks it decisions mid-task. Empty when
// the dispatch pairs nobody. Babysit is canonicalized at dispatch to the
// paired agent's final roster name, so both sides resolve by that name and
// the mirror section does not depend on dispatch order within a pass.
func babysitterAppendix(task contracts.DispatchTask, roster map[string]contracts.DispatchTask) string {
	if task.Role == contracts.RoleBabysitter && strings.TrimSpace(task.Babysit) != "" {
		var b strings.Builder
		b.WriteString("\n\n## Babysitter pair\n")
		fmt.Fprintf(&b, "You are babysitting agent %s, which runs concurrently with you in this thread and the same working tree. Watch it live:\n\n", task.Babysit)
		fmt.Fprintf(&b, "  \"$AT_TOOL\" tool agent-logs --to %s\n", task.Babysit)
		b.WriteString("and run read-only `git diff` (and `git status`, `git log`) in the shared worktree to see what it has changed so far.\n\n")
		b.WriteString("Check on changes, not on a timer: poll with --since <offset> (the reply's `next --since` line) so each poll returns only the lines since your last one, and only while its status is not terminal — the agent-logs reply carries the target's status. Once it is terminal, stop watching and finish with your own STATUS. If it is unknown or missing, say so in your report instead of looping.\n\n")
		b.WriteString("Its decision questions arrive the same way, in your inbox. Poll it while you watch:\n\n")
		b.WriteString("  \"$AT_TOOL\" tool inbox\n\n")
		b.WriteString("`tool inbox` returns only messages you have not read yet. Each read advances your per-agent read cursor, and messages you read here mid-run are not redelivered at your next run.\n\n")
		fmt.Fprintf(&b, "Send tips and answers to its questions with:\n\n  \"$AT_TOOL\" tool message --to %s --text \"<tip or answer>\"\n\n", task.Babysit)
		b.WriteString("Answer its questions so it never blocks. Stay read-mostly: watch and advise, and do not edit files or run state-changing git unless your task explicitly says so.\n")
		return b.String()
	}
	if name, ok := babysitterFor(task, roster); ok {
		var b strings.Builder
		b.WriteString("\n\n## Babysitter pair\n")
		fmt.Fprintf(&b, "Agent %s is your babysitter: a stronger model watching you live and coaching you. When a decision blocks you — an ambiguous requirement, a risky shortcut, a failing check you cannot explain — ask it instead of guessing:\n\n", name)
		fmt.Fprintf(&b, "  \"$AT_TOOL\" tool message --to %s --text \"<question>\"\n\n", name)
		b.WriteString("Then read its answer before coding on:\n\n  \"$AT_TOOL\" tool inbox\n\n")
		b.WriteString("Keep working on anything independent while you wait, and weigh its tips alongside your task. `tool inbox` returns only messages you have not read yet. Each read advances your per-agent read cursor, and messages you read here mid-run are not redelivered at your next run. This pairing turned peer messaging on for the thread; if the user turns peer messaging off mid-run, your posts are refused visibly.\n")
		return b.String()
	}
	return ""
}

// babysitterFor finds the babysitter paired with task, mirroring by the
// canonical roster name Babysit records: the paired executor's own dispatch
// names nobody, so the mirror is resolved from the batch that carries the
// pairing.
func babysitterFor(task contracts.DispatchTask, roster map[string]contracts.DispatchTask) (string, bool) {
	for _, other := range roster {
		if other.Role == contracts.RoleBabysitter && strings.TrimSpace(other.Babysit) != "" && other.Babysit == task.Name {
			return other.Name, true
		}
	}
	return "", false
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
	History   string
	Inherited string
	Shared    string
	// ProjectArtifacts renders the artifacts linked to the thread's project on
	// its first turn, as the body of the "## Project artifacts" section. Empty
	// renders no section.
	ProjectArtifacts string
	Roster           string
	// Tasks is the thread's agreed task list, rendered by renderTasks. Empty
	// renders no section.
	Tasks         string
	PendingSpawns string
	PeerMessages  string
	PeerMailbox   bool
	// BabysitterRoleUsable gates the babysitter paragraph in the lead's
	// static half: it is offered only when the role may run.
	BabysitterRoleUsable bool
	// Subthreads offers the subthread tool: the thread may start one.
	Subthreads bool
	// SplitDecided says Autopilot decided this request should be split into
	// subthreads. Meaningful only with Subthreads.
	SplitDecided bool
	// Projects lists the environment's projects a subthread may run in, one
	// "- id: name (path)" line each. Empty renders no list.
	Projects string
	// DependencyThreads lists the threads this one was triggered by, rendered
	// for the scheduling tool offer. Empty renders no section.
	DependencyThreads string
	Team              string
	Pass              int
	// Failed names the tasks the previous wave left failed or cancelled, for
	// the lead to retry. Rendered on later passes only.
	Failed   []string
	Steering []string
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
	// FluidUI documents ```fluid HTML blocks: the experimental fluid UI is on.
	FluidUI bool
	// PRBase is the branch a subthread's pull request targets: its parent's.
	// Empty renders no section.
	PRBase string
	// Final makes this the closing pass: every dispatched task has finished, so
	// the lead gets no dispatching tools and is asked to verify the results
	// against the request and write the final report.
	Final bool
}

// visualNote asks the lead to explain its work as a picture. The desktop app draws
// ```mermaid fences, so a small diagram often says what a paragraph cannot.
const visualNote = "Show what was done, not only tell it: when a diagram explains the work better than prose, " +
	"add a Mermaid diagram in a ```mermaid fenced block, such as a flowchart of the steps or the parts that changed, " +
	"a sequence of which agent did what, or a before-and-after state. Keep it simple: a few nodes, short plain labels, " +
	"no styling. Use one or two diagrams, and cut prose the diagram already says."

// SplitOrchestratorPrompt cuts the lead's pass prompt into its static half and
// its dynamic half. The static half carries the role, the protocol and the tool
// documentation, each tool offered only under the flags that enable it. The
// dynamic half follows in order of increasing volatility: inherited context,
// the shared notebook, the roster of dispatched agents, the team, the triggering
// threads, the runtimes, the conversation so far, pending spawns, steering, peer
// messages, the pass number, and last the user request.
func SplitOrchestratorPrompt(in OrchestratorPrompt) SplitPrompt {
	return SplitPrompt{
		Static:  orchestratorStatic(in),
		Dynamic: orchestratorDynamic(in),
	}
}

// orchestratorStatic renders the lead's static half: everything that is the same
// across the passes and turns of one thread and role.
func orchestratorStatic(in OrchestratorPrompt) string {
	var b strings.Builder
	b.WriteString(in.Role.SystemPrompt)
	if !in.Final {
		section(&b, "Dispatching work")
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
		b.WriteString("\n\nPut a concrete acceptance check in each --task (what must be true, or which command must pass), and dispatch a tester against code changes before you finish. ")
		b.WriteString("An executor or tester that ends with STATUS: blocked, partial or failed counts as a failed task, and tasks that depend on it are cancelled; dispatch the fix, then the check again.")
		if in.Wildcard {
			b.WriteString("\n\nYou can also define a custom agent when no builtin role fits. Pass --role wildcard with --brief; the brief becomes that agent's instructions:\n\n")
			b.WriteString("  \"$AT_TOOL\" tool dispatch --role wildcard --name <short-name> --brief \"<agent definition>\" --task \"<what to do>\"")
		}
		if in.PeerMailbox {
			b.WriteString("\n\nYou can also send a direct message to an agent you have dispatched — including one still waiting on its dependencies — or reply to one that wrote to you:\n\n")
			b.WriteString("  \"$AT_TOOL\" tool message --to <agent name> --text \"<what to tell them>\"\n\n")
			b.WriteString("A message to a waiting agent is delivered when its work starts, so dispatch first, then message. Messages from your agents arrive under \"## Peer messages\" in a later pass of this run.")
		}
		if in.BabysitterRoleUsable {
			b.WriteString("\n\nBabysitter mode pairs a cheap-model executor with a stronger-model babysitter for live supervision: dispatch a named executor (--name <executor-name>), then dispatch the babysitter alongside it with --role babysitter --babysit <executor-name> [--model <big>] (plain --babysit <executor-name> when the role's configured model is already the big one). A babysitter-role dispatch must carry --babysit, and the ref must name the executor in this batch or an agent already on the thread; otherwise the dispatch is refused in your log. If two tasks in one batch share a name, the later one is suffixed (-2, -3, …), so name that final suffixed name to pair with the later task. They run concurrently — the pairing is never a dependency. The pairing turns this thread's peer mailbox on and keeps it on for the thread's life. Use it when a task is well-scoped but error-prone enough that a cheap model needs watching; skip it when the executor can run unsupervised.")
			b.WriteString("\n\nThe babysitter watches its paired executor live: it polls `tool agent-logs --to <executor>` (allowed for a paired babysitter) and the shared worktree's diff, coaches the executor with tips via `tool message`, and answers the executor's decision questions the same way; the executor reads answers with `tool inbox`.")
		}
		if in.Steer {
			section(&b, "Steering a subagent")
			b.WriteString("Send a course correction to an agent you dispatched. A steer does not interrupt a run in progress: the agent reads it when its next run starts, so use it for work still waiting on its dependencies or for a later run. To change running work, dispatch a follow-up with --depends-on instead:\n\n")
			b.WriteString("  \"$AT_TOOL\" tool steer --to <agent name> --text \"<adjustment>\"\n\n")
			b.WriteString("The reply says whether the steer was queued for that agent's next run.")
		}
	}
	if in.AgentLogs {
		section(&b, "Subagent logs")
		b.WriteString("A result summary can be missing detail the full run had. Read a dispatched agent's whole output log — its text, tool lines and errors — capped at the newest ")
		b.WriteString(strconv.Itoa(files.MaxReadBytes / 1024))
		b.WriteString(" KB:\n\n")
		b.WriteString("  \"$AT_TOOL\" tool agent-logs --to <agent name or id>\n\n")
		b.WriteString("An agent that failed or was stopped leaves at most a partial result, and one cut off by a daemon restart leaves none; whatever it printed before then is in its log.\n")
	}
	if in.Revive && !in.Final {
		section(&b, "Reviving subagents")
		b.WriteString("A finished subagent's result can be missing something you needed, and its next run knows nothing of the last one. Revive it: a follow-up question re-dispatches the subagent under its own name and role, with its prior output log and your question:\n\n")
		b.WriteString("  \"$AT_TOOL\" tool revive --to <agent name or id> --text \"<question>\"\n\n")
		b.WriteString("The revived run sees its original task, its previous log, and your question, so ask as if continuing the same conversation. Only finished agents can be revived; a running one reads a message instead.")
	}
	section(&b, "Plan stage")
	b.WriteString(planStageHelp)
	if in.Subthreads && !in.Final {
		b.WriteString(subthreadPlanHelp)
	}
	section(&b, "Context cards")
	b.WriteString(contextCardHelp)
	section(&b, "Other threads")
	b.WriteString("You can see the other threads in this environment and delete one. Delete only when the user asks you to clean up:\n\n")
	b.WriteString("  \"$AT_TOOL\" tool thread-list\n")
	b.WriteString("  \"$AT_TOOL\" tool thread-delete --id <thread id> [--remove-worktree]\n\n")
	b.WriteString("You cannot delete this thread, and a thread with work still running cannot be deleted. --remove-worktree also removes that thread's worktree, and is refused if it has uncommitted changes.")
	if in.DependencyThreads != "" {
		section(&b, "Relaunching triggering threads")
		b.WriteString("The threads listed under \"Threads you were triggered by\" triggered this thread, and you may also drive any you already relaunched. Read one's state and its final messages with:\n\n")
		b.WriteString("  \"$AT_TOOL\" tool thread-results --thread <thread id>\n\n")
		b.WriteString("When a dependency's result is not enough or it did not reach its goal, relaunch it with a new prompt instead of redoing its work yourself:\n\n")
		b.WriteString("  \"$AT_TOOL\" tool thread-relaunch --thread <thread id> --text \"<what to do next>\"\n\n")
		b.WriteString("A relaunch marks the thread controlled by this one and starts your prompt as its next turn, so say exactly what you need from it. A busy thread refuses the relaunch until its current turn ends.")
	}
	section(&b, "Files and shell")
	b.WriteString("You can read and write files in this thread's worktree, and run a shell command there. Relative paths resolve against the worktree, and a file path cannot leave it:\n\n")
	b.WriteString("  \"$AT_TOOL\" tool read-file --path <path>\n")
	b.WriteString("  \"$AT_TOOL\" tool write-file --path <path> --text \"<content>\"   (or --stdin to pipe the content in)\n")
	b.WriteString("  \"$AT_TOOL\" tool shell --command \"<command>\" [--cwd <dir>] [--timeout <seconds>]\n\n")
	b.WriteString("A file read returns up to about 256 KB. A command runs for 120 seconds unless you pass --timeout (at most 600), and its output is capped at about 64 KB. Its last line is the exit code. Use these for quick inspection and checks; dispatch an executor for changes that need their own review.")
	section(&b, "Improvements to this harness")
	b.WriteString(improveHelp)
	section(&b, "Cluster tool")
	b.WriteString(clusterToolsHelp)
	section(&b, "Asking the human")
	b.WriteString(askHelp)
	section(&b, "Knowledge graph")
	b.WriteString(knowledgeHelp)
	b.WriteString("\n\n")
	b.WriteString(orchestratorDecisionHelp)
	if in.FluidUI {
		section(&b, "Fluid UI")
		b.WriteString(fluidUIHelp + fluidUILead)
	}
	if in.Subthreads && !in.Final {
		section(&b, "Subthreads")
		b.WriteString(subthreadRule)
		b.WriteString("Dispatched tasks are for the parts that share this thread's pull request. ")
		b.WriteString("A subthread runs as a separate thread with its own orchestrator, and its final summary comes back to you as a peer message. ")
		b.WriteString("A thread starts at most " + strconv.Itoa(contracts.MaxSubthreads) + " subthreads, and a subthread cannot start its own:\n\n")
		b.WriteString("  \"$AT_TOOL\" tool subthread --task \"<self-contained brief for the part>\" [--project <project id>]\n")
		if in.SplitDecided {
			b.WriteString("\n" + subthreadSplit + "\n")
		}
		if strings.TrimSpace(in.Projects) != "" {
			b.WriteString("\nWork that belongs to another project of this environment runs there with --project: the subthread gets its own worktree in that project. The projects:\n")
			b.WriteString(in.Projects)
		}
	}
	if in.PRBase != "" {
		section(&b, "Pull request base")
		b.WriteString(prBaseHelp(in.PRBase))
	}
	if strings.TrimSpace(in.RuntimeChoices) != "" && !in.Final {
		section(&b, "Runtime choices")
		b.WriteString("Auto mode is ON for this thread. ")
		b.WriteString("You may pick each task's harness and model from the runtimes listed under \"Available runtimes\" below. ")
		b.WriteString("Omit --model/--harness to use the role's default. Only dispatch harnesses from that list.")
	}
	if in.Final {
		section(&b, "Final report")
		b.WriteString("Every task you dispatched has finished; the agents listed under \"Agents already dispatched\" carry their results. Do not dispatch more work. ")
		b.WriteString("Verify the results against the user request, then write the final report: which requirements are met and the evidence for each, and which are not met or unverified. ")
		if in.FluidUI {
			b.WriteString(fluidUIFinal)
		}
		b.WriteString(visualNote)
		return strings.TrimPrefix(b.String(), "\n\n")
	}
	b.WriteString("\n\nDispatch the work first. If the request needs no dispatch, answer it directly. Until the results are in, say only what you dispatched and why: you read the results on a later pass, so do not report outcomes you have not read. ")
	b.WriteString(visualNote)
	return strings.TrimPrefix(b.String(), "\n\n")
}

// orchestratorDynamic renders the lead's dynamic half, least volatile first.
func orchestratorDynamic(in OrchestratorPrompt) string {
	var b strings.Builder
	if strings.TrimSpace(in.Inherited) != "" {
		section(&b, "Inherited context")
		b.WriteString(in.Inherited)
	}
	if strings.TrimSpace(in.Shared) != "" {
		b.WriteString("\n\n")
		b.WriteString(in.Shared)
	}
	if strings.TrimSpace(in.ProjectArtifacts) != "" {
		section(&b, "Project artifacts")
		b.WriteString(in.ProjectArtifacts)
	}
	if strings.TrimSpace(in.Roster) != "" {
		section(&b, "Agents already dispatched")
		b.WriteString(in.Roster)
	}
	if strings.TrimSpace(in.Tasks) != "" {
		section(&b, "Task list")
		b.WriteString(in.Tasks)
	}
	if strings.TrimSpace(in.Team) != "" {
		section(&b, "Your team")
		b.WriteString(in.Team)
	}
	if strings.TrimSpace(in.DependencyThreads) != "" {
		section(&b, "Threads you were triggered by")
		b.WriteString(in.DependencyThreads)
	}
	if in.PRBase != "" {
		section(&b, "Pull request base")
		b.WriteString(prBaseHelp(in.PRBase))
	}
	if strings.TrimSpace(in.RuntimeChoices) != "" && !in.Final {
		section(&b, "Available runtimes")
		b.WriteString(in.RuntimeChoices)
	}
	if strings.TrimSpace(in.History) != "" {
		section(&b, "Conversation so far")
		b.WriteString(in.History)
		b.WriteString("\nThis is the thread's earlier conversation, oldest first. Use it to resolve references like 'that', 'the steering', or 'the last result'. Act on the request below.")
	}
	if strings.TrimSpace(in.PendingSpawns) != "" {
		b.WriteString("\n\n")
		b.WriteString(in.PendingSpawns)
	}
	if len(in.Steering) > 0 {
		section(&b, "Steering (sent by the user while this run was in progress)")
		for _, s := range in.Steering {
			b.WriteString("- ")
			b.WriteString(s)
			b.WriteString("\n")
		}
		b.WriteString("\nWeigh this now and adjust what you dispatch. If a change must land after work that is already running, dispatch a task with --depends-on <name>. Do not repeat work that is already done.")
	}
	if strings.TrimSpace(in.PeerMessages) != "" {
		section(&b, "Peer messages")
		b.WriteString(in.PeerMessages)
		b.WriteString("\nWeigh these now. Messages to you are yours to act on; relay the ones marked for a subagent when you dispatch or reply to it.")
	}
	if in.PeerMailbox && in.BabysitterRoleUsable {
		b.WriteString("\n\nPeer messaging is on for this thread: babysitter pairs talk with `tool message` and read answers mid-run with `tool inbox`, and their messages also land in each other's next prompts and in your \"## Peer messages\" on later passes.")
	}
	if in.Pass > 0 && !in.Final {
		section(&b, "Pass")
		b.WriteString("This is pass ")
		b.WriteString(strconv.Itoa(in.Pass + 1))
		b.WriteString(". The agents above have already run or are running — do not dispatch work that succeeded again. ")
		b.WriteString("Only dispatch what is still missing, then summarise the outcome.")
		if len(in.Failed) > 0 {
			b.WriteString("\n\nThese tasks from the last wave failed or were cancelled: ")
			b.WriteString(strings.Join(in.Failed, ", "))
			b.WriteString(". Read the reason on the roster (and the agent's log if it is unclear), then retry each one: dispatch it again under the same name, with the task adjusted if the reason says why it failed. If a retry cannot work, route around it. Do not end the turn on a failure you can fix.")
		}
	}
	section(&b, "User request")
	b.WriteString(in.UserMessage)
	return strings.TrimPrefix(b.String(), "\n\n")
}

// BuildOrchestratorPrompt is SplitOrchestratorPrompt joined into one prompt.
func BuildOrchestratorPrompt(in OrchestratorPrompt) string {
	return SplitOrchestratorPrompt(in).String()
}

// titleInstructions closes every title prompt: a short, bare title line.
const titleInstructions = "\n\nReply with only the title: 3 to 6 words, no quotes, no trailing punctuation, no label such as \"Title:\"."

// BuildTitlePrompt asks the model for a short name for the session.
func BuildTitlePrompt(userMessage, summary string) string {
	var b strings.Builder
	b.WriteString("Name this coding session.\n\nThe user asked:\n")
	b.WriteString(clip(userMessage, 500))
	writeTitleSummary(&b, summary)
	b.WriteString(titleInstructions)
	return b.String()
}

// BuildTitleReviewPrompt asks the model to review the thread's current title
// after a completed turn, keeping it when it still fits. It carries the same
// opening as BuildTitlePrompt so off-turn title sessions stay recognizable.
func BuildTitleReviewPrompt(currentTitle, userMessage, summary string) string {
	var b strings.Builder
	b.WriteString("Name this coding session.\n\nCurrent title: ")
	b.WriteString(clip(currentTitle, 100))
	b.WriteString("\nReview the title after this turn. If it still describes the thread, reply with the current title unchanged. If this turn moved the thread to a different task, reply with a better title.\n\nThe user asked:\n")
	b.WriteString(clip(userMessage, 500))
	writeTitleSummary(&b, summary)
	b.WriteString(titleInstructions)
	return b.String()
}

func writeTitleSummary(b *strings.Builder, summary string) {
	if strings.TrimSpace(summary) != "" {
		b.WriteString("\n\nWhat the team did:\n")
		b.WriteString(clip(summary, 800))
	}
}

// renderHistory writes messages as "- author: text" lines, oldest first. It keeps
// the newest messages that fit historyBudget and outlines the ones before them.
func renderHistory(messages []domain.Message) string {
	var lines []string
	total, older := 0, 0
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		// Autopilot's notes are about the run, not part of the conversation.
		if m.Author == contracts.AuthorAutopilot {
			continue
		}
		// A posted plan or design is the one message a later turn needs whole.
		keep := historyMessageClip
		switch m.Author {
		case planAuthor:
			keep = planMessageClip
		case designAuthor:
			keep = designMessageClip
		}
		line := "- " + m.Author + ": " + contextstore.ClipMiddle(strings.TrimSpace(m.Text), keep)
		if total+len(line)+1 > historyBudget {
			older = i + 1
			break
		}
		total += len(line) + 1
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(outlineHistory(messages[:older]))
	for i := len(lines) - 1; i >= 0; i-- {
		b.WriteString(lines[i])
		if i > 0 {
			b.WriteString("\n")
		}
	}
	return b.String()
}

// outlineHistory is the part of a conversation too old for renderHistory to
// carry: each message's opening and, as a reply ends with its conclusion, its
// end. The oldest are counted rather than shown once outlineBudget is spent.
func outlineHistory(messages []domain.Message) string {
	messages = conversation(messages)
	if len(messages) == 0 {
		return ""
	}
	var lines []string
	total := 0
	for i := len(messages) - 1; i >= 0; i-- {
		text := strings.Join(strings.Fields(messages[i].Text), " ")
		if len(text) > outlineMessageClip {
			text = clipHead(text, outlineMessageClip/2) + " " + clipTail(text, outlineMessageClip/2)
		}
		line := "- " + messages[i].Author + ": " + text + "\n"
		if total+len(line) > outlineBudget {
			break
		}
		total += len(line)
		lines = append(lines, line)
	}
	var b strings.Builder
	b.WriteString("Earlier messages, shortened")
	if dropped := len(messages) - len(lines); dropped > 0 {
		fmt.Fprintf(&b, " (%d older ones left out)", dropped)
	}
	b.WriteString(":\n")
	for i := len(lines) - 1; i >= 0; i-- {
		b.WriteString(lines[i])
	}
	b.WriteString("\nRecent messages:\n")
	return b.String()
}

func clip(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
