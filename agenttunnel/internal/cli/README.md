# `agenttunnel` CLI core

The `agenttunnel` binary is a thin client over the daemon's JSON-RPC WebSocket. This
package owns the command tree, global flags, the daemon discovery/autostart
path, and the RPC client. Command implementations live in their own files in
this package and register from `init()`, so the core never names them.

## Adding a command

```go
package cli

func init() {
    Register(Command{
        Name:    "ps",
        Summary: "List running turns",
        Usage:   "agenttunnel ps",
        Run:     runPs,
    })
}

func runPs(ctx context.Context, env *Env, args []string) error {
    c, info, err := env.Connect(ctx) // autostarts a daemon when none answers
    if err != nil {
        return err
    }
    defer c.Close()

    var threads []struct {
        ID    string `json:"id"`
        Title string `json:"title"`
    }
    if err := c.Call(ctx, "thread.list", nil, &threads); err != nil {
        return err
    }
    if env.JSON {
        return env.PrintJSON(threads)
    }
    for _, t := range threads {
        fmt.Fprintf(env.Out, "%s\t%s\n", t.ID, t.Title)
    }
    return nil
}
```

Groups are the same type with `Subcommands` and no `Run`:

```go
Register(Command{
    Name: "projects", Summary: "Manage projects",
    Subcommands: []Command{
        {Name: "add", Summary: "Add a project", Usage: "agenttunnel projects add <path>", Run: runProjectsAdd},
        {Name: "ls", Summary: "List projects", Usage: "agenttunnel projects ls", Run: runProjectsLs},
    },
})
```

Rules:

- `Register` panics on a duplicate top-level name.
- `env.Out` / `env.Err` are the streams to write to; `env.JSON` is the global
  `--json` flag.
- Return an error for exit code 1; use `usageError(...)` for exit code 2.
  Commands that already printed their own message return `failure()`.
- Global flags (`--json`, `--daemon`, `--home-dir`, `-h/--help`) are stripped
  before the command sees its arguments.
- Never put the token in a URL. `Env.Connect` sends it as
  `Authorization: Bearer`.

## Thread and agent references

Every thread and subthread has a stable id (`th_` plus 16 hex). Listings show
its 12-character short form, the docker-style id prefix. Any command that takes
a thread accepts, in order:

1. the exact id;
2. the exact title;
3. a unique id prefix (the short form, or a prefix of the hex body);
4. a unique title substring.

Ambiguity is an error that lists the candidates. Agents resolve the same way
within one thread: the exact id (or the id without its `agent-` prefix), then the
exact name, then a unique id prefix. Resolution lives in `refs.go`.

Subthreads are threads with a parent. `ps` nests them under the parent and
shows a PARENT column; `attach` names the parent in its header.

## Thread and agent commands

- `ps [-a]`: threads with their status and agent count. Stale threads are
  hidden; `-a` includes them. Subthreads nest under their parent.
- `agents <thread> [--json]`: a thread's agents with ID, NAME, ROLE, STATUS, HARNESS.
- `logs <thread> [agent] [-f] [--tail N]`: a thread's output, or one agent's
  when given. `--agent <ref>` and `-n` work too.
- `describe thread <thread> [-o json|yaml]`: a kubectl-style definition: name,
  id, parent, project, worktree and branch, harness and model, status, turns,
  spend, roles, the agents table (with parent and pipeline), tasks, peer mailbox,
  subthreads, and the newest events. `--json` is the same as `-o json`.
- `describe agent <thread> <agent> [-o json|yaml]`: one agent's definition
  (parent, pipeline, task, dependencies, status and reason, spend).
- `inspect` is a docker-style alias of `describe`, with the same subcommands.
- `attach <thread>`: replays recent output, streams live output, and takes
  steering text (`/stop`, `/detach`, `/help`). It leaves when the turn it
  watches ends, or on Ctrl-C (which detaches and leaves the turn running).
- `advance <thread> [note] [--mode plan|implement]`: hand a thread's output to
  the next pipeline stage. A design thread hands off to a plan by default —
  the daemon's own rule — unless `--mode implement` names the build; the
  reply prints the stage the work landed on.
- `return <thread> <text>`: send text back to the pipeline stage before a
  thread — a review's findings to its build, a build's question to its plan.
- `ralph <thread> <on|off>`, `leads <thread> <n>`,
  `statusperiod <thread> <seconds|off>`,
  `automodels <thread> [--set <harness>=<model,…>] [--clear]`: the per-thread
  knobs the desktop's thread panel drives. `automodels` with no flag prints
  the thread's allowlist; each `--set` replaces one harness's entry, reading
  the current list first so the other harnesses survive the whole-map replace.
- `design set <thread> [off|<harness> [model]]`, `plan set <thread> …`: set or
  clear the designer and the plan panel; bare calls print the current runtime.
- `design save <thread> [<file>]`, `plan save <thread> [<file>]`: write an
  edited design or plan into the thread, from a file or stdin. The daemon
  refuses the save while a design or plan turn runs, so a hand edit is never
  overwritten mid-turn.
- `review open <thread> <url>… [--prompt <text>] [--reviewers <n>] [--no-start]`:
  turn a thread into a PR interview and open one or more pull/merge requests.
  The order is load-bearing — solo, interview, open, then the named thread's
  own first turn — because an open refuses a thread with a message. The
  daemon starts a batch's sibling threads with the prompt; `--no-start`
  leaves only the named thread idle.
- `review branch <thread>`: the branch the review reads, against its base,
  with the link it was opened on (`--json` adds the diff).
- `review fix <thread> --task <text> --title <text> [--kind subthread|thread|build]
  --finding <key>=<title>…`: hand findings to one piece of work and record
  which went where.
- `context <thread> [key]`: a thread's shared context, or one key's entries.
  `context set <thread> <key> <value>` appends an entry;
  `context rm <thread> <key> <index>` removes one by index;
  `context inherited [--json]` prints the environment's guide, log,
  improvements and rules.
- `knowledge [query]`: the knowledge graph's nodes, filtered by a substring
  over id, kind and title. `knowledge node <id>` prints one node's body and
  the links touching it.
- `deliverables [--project <id>]`: the markdown files agents filed as
  deliverables, grouped by project.
- `notes [<file>] [--project <id>] [--title <text>]`: turn meeting minutes
  (from a file or stdin) into a thread that files requirements.
- `deps [--json]`: probe the forge CLIs the daemon relies on — each one's
  status and version against its minimum.
- `harness updates [--refresh] [--json]`: each installed harness's version
  state, from the provider cache unless `--refresh` asks for a live read.
- `tui [thread]`: full-screen UI over the same daemon. The list screen moves
  with ↑/↓ or j/k and opens with Enter (n starts a thread, s a solo thread, r
  refreshes, q quits; ←/→ walk the tabs from anywhere the keys are not text).
  Solo threads (one agent, no team) carry a ◇ solo mark and are toggled with
  `/solo`. On wide terminals the selected thread's preview sits beside the
  list (ctrl+b hides it). The thread
  screen shows the log tail (live output follows; PgUp/PgDn scrolls back), the
  roster, and an input line: submitting text steers a running turn, starts a
  detached one on an idle thread (`/stop` stops it), and an open question owns
  the next line. `/help` lists commands; Esc or a bare q returns to the list,
  Ctrl-C leaves. The terminal (alternate screen, raw mode) is restored on
  every exit path. Like `attach` it connects read-only — it never starts a
  daemon — so it can drive any daemon that is already running, including the
  desktop's.

### TUI tabs

Every tab is thread-scoped unless noted: it follows the open thread, or the
list cursor's row. Esc returns to the thread list; ctrl+k opens the command
palette anywhere.

- **Master**, **Files**, **PR**: the master chat, the worktree's files, the
  pull request surface.
- **Design** (order 25): the focused thread's design or plan, read from its
  shared context as cards — one per mermaid fence, an accent heading over
  the diagram source, prose dimmed between. Ctrl+G opens the whole text in
  $EDITOR; what is saved goes back through `design.save` / `plan.save`.
- **Review** (order 30): the diff and comments of the focused thread, and on
  a PR interview the full review desk: `o` opens one or more pull requests
  with a reviewer count and an opener turn, findings file as cards sorted by
  severity, `f` hands them (individually or space-marked as a group) to a fix,
  and `review.changed` pushes from the watch beat refresh it live.
- **Context** (order 32): the thread's shared context — cards marked ◆ — over
  the environment's inherited guide, log, improvements and rules, dimmed.
  Enter edits an entry in $EDITOR, `d`/`u` delete and restore one, `a`
  appends, `g`/`l`/`i` edit the inherited documents, `n`/`x` manage rules.
- **Graph** (order 35): the thread's agents as the spawn tree they form —
  name and status with the runtime and task, dependency waits in the accent,
  peer mailbox arcs below. Enter opens one agent's mailbox.
- **Checkpoints** (order 37): the focused thread's per-turn snapshots; Enter
  reads one turn's changes, `R` rewinds the conversation to it, `F` also
  restores that turn's files (both behind a confirming press).
- **Usage** (order 50, environment-wide): spend, subscription windows, the
  per-harness, per-model and per-team rollups; `r` refreshes the limits.
- **Settings** (order 60, environment-wide): the switches, roles and
  harnesses, plus the dependency probe and available harness updates; `U`
  updates every outdated harness after a confirming press. The Autopilot
  section at the bottom shows the decision-model setup: `A` cycles
  off/shadow/on, `S` toggles serving it, `g` edits the rules in $EDITOR,
  `+`/`e`/`x` add, annotate and remove the models it may pick.
- **Workflows** (order 65, environment-wide): the saved workflow graphs, their
  runs and their cron schedules in one walkable list. `n` starts a run from a
  task prompt, Enter edits a definition's JSON in $EDITOR, `d`/`D` copy and
  delete one; on a run, `a` approves its gate, `v` revises it in the editor,
  `R` retries a failed stage, `p` picks a compare winner, `x` stops the run;
  `s` schedules the selected workflow, `u` removes a schedule.
- **Knowledge / Deliverables** (orders 105/110, environment-wide): the
  knowledge graph grouped by kind (Enter expands a node, `n` starts a notes
  thread from minutes in $EDITOR) and every thread's markdown deliverables
  (Enter reads one through `markdown.read`).

### TUI slash commands on a thread

- `/advance [note]`: hand the thread to the next pipeline stage — a design is
  asked whether it hands off to a plan or an implement.
- `/return <text>`: send text back to the pipeline's previous stage.
- `/design [off|<harness> [model]]` and `/plan [off|<harness> [model]]`: the
  designer and the plan panel.
- `/ralph`, `/leads [n]`, `/statusperiod <seconds|off>`,
  `/automodels [off|<harness> <model…>]`: the per-thread knobs.
## Workflow commands

The workflow commands manage the graphs the desktop's workflow builder saves,
so a saved workflow is also a headless command. The canvas editor stays
desktop-only; a definition round-trips here as JSON:

- `workflow list`: the saved workflows with their inputs (a `name=default`
  column fills from the definition's defaults) and when each was updated.
- `workflow get <name-or-id>`: one definition as JSON — the form `save`
  accepts back.
- `workflow save [file]`: create or replace a workflow from a JSON file (or
  stdin). The daemon-side graph rules still apply.
- `workflow duplicate <name-or-id> [--name <text>]`: copy a workflow.
- `workflow delete <name-or-id>`: delete one (its runs keep their copy of the
  definition and stay inspectable).
- `workflow run <name-or-id> [--task <text>] [--input name=value]...
  [--project <id|path|name>]`: start a run and follow it. The task comes from
  `--task` or, on a terminal, from a prompt that reads stdin until Ctrl-D;
  without either the command refuses to start. Inputs fill the workflow's
  declared inputs; `--project` places the run (the working directory's project
  by default, like `run`). The follow is level-triggered on `workflow.runGet`
  and streams each stage's thread like `run --follow` does, moving to the next
  stage as the run advances. Only a run that finishes exits 0: a failed stage,
  a gate waiting for a decision, or a stopped run exits 1 and names where to
  decide it. The `workflow.run` RPC is gated behind the experimental workflows
  setting, so a daemon with it off answers with the settings hint.
- `workflow runs [workflow]`: every stored run, newest first, or the runs of one
  workflow by id, name (case-insensitive), or a unique id prefix. Status is
  derived: an active run reads running, failed, waiting, or starting by what its
  stages are doing.
- `workflow run-get <run-id>`: one run with its stage statuses, threads and
  gate notes.
- `workflow decide <run-id> <approve|revise|retry|pick> [--node <key>]
  [--text <text>]`: answer a paused run. Without `--node` the run's halted
  stage is the target; `revise` takes its note from `--text`, `pick` takes the
  winning candidate's key.
- `workflow ask <run-id> <question>`: put a question to the run's orchestrator,
  the monitor agent that answers from the live run — where each stage stands,
  what the finished ones reported, what the running ones' agents are doing —
  while it keeps moving. The question costs no turn and disturbs nothing: it is
  answered from a snapshot and recorded nowhere, and follow-ups on the same run
  remember the earlier questions while it stays active.
- `workflow stop <run-id>`: end a run where it stands (id or unique prefix). A
  finished run reports its real status rather than claiming a stop.
- `workflow schedule <name-or-id> --cron <expr> --task <text>
  [--input name=value]... [--project <id|path|name> | --general]`: save a cron
  schedule that starts runs (the task template may read `{{input.name}}`).
- `workflow schedules`: the saved schedules with their next fire and last run.
- `workflow unschedule <schedule-id>`: remove one (id or unique prefix).

Name and id resolution follows the CLI's tiered convention: exact id, then exact
name, then a unique prefix; ambiguity lists the candidates. Because runs of a
deleted workflow keep their own copy of the definition, `runs` and `stop` match
against the runs themselves, not the saved list. The commands share the client's
JSON-RPC connection but lift its frame cap: `workflow.runs` replies with every
run's definition and reports, which grows past the 4 MiB default as history
accumulates.

## Autopilot commands

Autopilot is the experimental decision model that picks flows and models; its
setup lives in settings, so these commands read and patch it whole:

- `autopilot status`: the mode, serving state, decision server and models, the
  rules, and the models it may pick (`--json` for machines).
- `autopilot set [--mode off|shadow|on] [--serve|--no-serve]
  [--runtime local|docker|podman] [--endpoint <url>] [--decision-model <name>]
  [--serve-model <spec>] [--rules <text>|--rules-file <path>]`: change only the
  named fields; the rest survives. `--runtime` picks local `llama-server` or
  the `llama.cpp:server` image under Docker or Podman, and `--serve-model`
  picks the model it serves (`LiquidAI/d1-2B-GGUF:Q4_K_M` by default;
  `LiquidAI/d1-2B-GGUF:Q8_0`, `LiquidAI/d1-Omni-2B-GGUF:Q8_0` and
  `LiquidAI/d1-omni-600M-GGUF:Q8_0` are the other choices).
- `autopilot models`: the pick list.
- `autopilot model add <harness> [model] [--note <text>]` /
  `autopilot model rm <harness> [model]`: edit the pick list.

The same setup is in the TUI's Settings tab (bottom section: `A` cycles the
mode, `S` toggles serving, `g` edits the rules, `+`/`e`/`x` manage picks).

## Checkpoint commands

The desktop's per-turn rewind, headless:

- `checkpoint list <thread>`: a thread's snapshots, by turn.
- `checkpoint diff <thread> <turn>`: one turn's changes, as a unified diff.
- `checkpoint rewind <thread> <turn> [--files]`: rewind the conversation to
  that turn (its prompt comes back in `--json`); `--files` also restores the
  worktree, keeping the pre-rewind files at the safety ref the receipt names.

The TUI's Checkpoints tab does the same against the focused thread.

## WhatsApp

- `whatsapp connect`: pair WhatsApp as a linked device. The QR code is drawn in
  the terminal; scan it with WhatsApp > Linked devices. The command returns once
  the device is linked, pairing fails, or you press Ctrl-C (pairing keeps going
  in the daemon). On a terminal the code redraws in place as WhatsApp rotates it.

## Pairing

- `pair [--relay <url>]`: print the relay address and a one-time code that pair
  another computer's desktop app, or a phone, with this daemon. `--relay` turns the
  relay on at that address first and the setting persists. The command waits up to
  20 s for the daemon to reach the relay. When the saved address is loopback it
  prints this machine's LAN address instead. `--json` prints `relay`, `code` and
  `expires`.
- `devices list`: print the paired laptops and phones (client id, name, date paired).
- `devices unpair <clientId>|--all`: revoke one paired device, or all of them.

## Desktop

- `desktop [dir]`: start the desktop app. With a directory, it opens that
  project: a registered project (matched by its symlink-resolved path) is reused,
  and an unknown directory is registered first. A running app is focused over the
  daemon; a closed one boots onto the project. Relative paths resolve, and a
  non-directory is an error. Like `open`, it needs `agenttunnel-desktop` on PATH
  and reports how to install it if missing.
- `open <thread>`: show a thread in the desktop app, the same way.
- `web [dir]`: serve the web UI on localhost and open it in the browser. It
  attaches to a daemon that is already running, or starts one it owns. It takes
  no `--daemon`. `--web` and `--desktop` are retired; the error names the
  command to use.

## Client

`Env.Connect` resolves the daemon in this order:

1. `--profile <name>`: a saved remote (`remote add`), URL and token together — it
   never autostarts;
2. `--daemon <ws-url>` (token from `AT_TOKEN`, or a matching `daemon.json`);
3. `<state>/daemon.json` when it answers a `project.list` ping;
4. a detached `atd --port 0 --home-dir <state>` autostart, unless
   `AT_AGENT_ID` is set (then it refuses with an explanation).

`Client.Call` correlates replies by id on one shared read loop. Pushed frames
arrive on `Client.Events()`; commands that need them (attach, logs) consume that
channel, and a slow consumer drops frames rather than stalling replies.

`env.StateDir()` is `--home-dir`, else `~/.agenttunnel`. Discovery lives in
`internal/discovery` (`daemon.json`).

## Remote profiles

The `remote` group saves named (URL, token) pairs for daemons on other
machines — an always-on box driven from the terminal. The token is the
remote's stable `<state>/daemon.token`, so the profile survives the remote
rebooting.

- `remote add <name> <ws-url> [--token <t>]`: save a remote. `--token`'s value
  (or one line piped on stdin, so scripts keep the secret off their command
  lines) is the remote's `<state>/daemon.token`. Adding an existing name
  replaces it.
- `remote ls`: the saved remotes with their URLs and add dates.
- `remote rm <name>`: remove one. `remote ping <name>`: dial it and report
  reachable (with latency), token rejected, or unreachable — a setup script
  can gate on it.

Every other command takes `--profile <name>` to drive that remote instead of
the local daemon: `agenttunnel --profile pi ps`, `… attach`, `… tui`. A
profile never autostarts a daemon. The site's Remote access page walks the
server side, including a Raspberry Pi setup.
