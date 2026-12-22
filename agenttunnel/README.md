# AgentTunnel

AgentTunnel is a minimal GUI for coding agents: a multi-agent coding workflow
where a planning **orchestrator** breaks a task into jobs and dispatches them to
**planner / executor / tester / reviewer** subagents, each of which can run on
any provider CLI (Codex, Claude, OpenCode, Pi, Command Code).

The app is a daemon plus a native desktop client, both in Go. This directory is
the whole product; the repository root holds only CI, issue templates, and repo
docs. (The earlier TypeScript implementation was removed when this one became
the main app — git history retains it.)

The user docs live in [`../site`](../site), including
[Architecture](../site/architecture.md) with diagrams of the turn loop, the
event core, and the provider boundary.

## Why Go

The daemon supervises N concurrent provider subprocesses and fans their streams
out over WebSocket. Goroutines plus first-class process control are a natural fit,
builds are fast, and the result ships as a single static binary. The desktop
client is Wails v3 (Go + system webview), so the whole app is one language and
stays light.

## Layout

```
agenttunnel/
  cmd/atd/            the daemon entrypoint (HTTP + WebSocket server)
  cmd/agenttunnel/    the CLI, TUI, and service commands
  cmd/atrelay/        the self-hosted relay for phones and remote desktops
  internal/
    contracts/        wire types: roles, harnesses, commands, events, usage, logs
    domain/           event-sourced core: Decider (pure) + Projector + Engine
    providers/        provider abstraction: Driver + ProcessAdapter + registry
    orchestrator/     roles, dispatch protocol, auto mode, dependency scheduler,
                      solo turns, closing pass, spawn gating, peer mailbox, council
    contextstore/     shared notebook, inherited context, mailbox
    checkpoint/       per-turn worktree snapshots and restore
    worktree/         git worktree cut, remove, and prune
    scm/              GitHub/GitLab pull requests and issues via gh/glab
    usage/            collective token/cost ledger (orchestrator vs subagents)
    logstore/         per-thread log buffer + JSONL file sink
    gitdiff/          working-tree diff parser for the review view
    transport/        JSON-RPC over WebSocket; streamed thread events
    cli/              CLI and TUI
    webui/            the embedded web client
    relay/            daemon side of the relay connection
    remotelink/       desktop side: drives a paired daemon on another machine
  pkg/daemon/         public assembly (engine + orchestrator + HTTP surface)
  pkg/relay/          relay server
  desktop/            Wails v3 desktop client (embeds or attaches to the daemon)
  mobile/             Expo phone client (built from source)
```

## Install from a release

The [AgentTunnel Release workflow](../.github/workflows/agenttunnel-release.yml)
builds the desktop app and daemon for macOS (arm64 and amd64), Linux (amd64),
and Windows (amd64), and attaches them to every GitHub release.

**macOS** — download `AgentTunnel-darwin-arm64.dmg` (Apple Silicon) or
`AgentTunnel-darwin-amd64.dmg` (Intel), open it, and drag AgentTunnel into
Applications. The builds are unsigned, so Gatekeeper may quarantine the app; the
installer clears that for you.

The installer puts `AgentTunnel.app` in `~/Applications`, links `agenttunnel-desktop`
into `~/.local/bin`, and copies `atd` and `agenttunnel` there too:

```bash
curl -fsSL https://github.com/agenttunnel/AgentTunnel/releases/latest/download/install-agenttunnel-go.sh | sh
```

Run from a terminal, it is a guided setup: it checks for agent CLIs, git, and `gh`, asks what to set up (app, always-on service, `PATH`), and confirms before changing anything. Pass `--yes` (`| sh -s -- --yes`) to accept the defaults without prompts. Without a terminal, under CI, or in an agent session it asks nothing and leaves your shell config alone.

**Linux / Windows** — the installer writes `atd` (the daemon), `agenttunnel` (the CLI),
and `agenttunnel-desktop` (the desktop client) to `~/.local/bin`. The guided setup offers to add that
directory to `PATH`.

The installer registers `atd` as an always-on service, and that daemon owns the
**⌥T launcher** (`Alt+T` off macOS): it opens from any app, even with the
desktop app closed. On macOS the daemon registers the shortcut with Carbon and
keeps a hidden launcher panel ready (about 100 MB, no Dock icon), so a press
shows it at once; on Linux and Windows the desktop app answers it while it runs. Skip the service
with `AGENTTUNNEL_NO_SERVICE=1` (then ⌥T works only while the app is open).

Install somewhere else, pin a release, or choose where the macOS app lands:

```bash
curl -fsSL https://github.com/agenttunnel/AgentTunnel/releases/latest/download/install-agenttunnel-go.sh \
  | AGENTTUNNEL_INSTALL_DIR=/usr/local/bin sh

curl -fsSL https://github.com/agenttunnel/AgentTunnel/releases/latest/download/install-agenttunnel-go.sh \
  | AGENTTUNNEL_APP_DIR="$HOME/Applications" sh

curl -fsSL https://github.com/agenttunnel/AgentTunnel/releases/latest/download/install-agenttunnel-go.sh \
  | AGENTTUNNEL_VERSION=v0.10.0 sh
```

Update by re-running the installer, or with `atd update` (or the desktop app's
Update button). Uninstall by adding `--uninstall` to the same script; it removes
the app and commands and keeps `~/.agenttunnel`. Full steps are in the
[root README](../README.md#update).

The Linux desktop build needs GTK 4 and WebKitGTK 6.0 at runtime
(`libgtk-4-1` and `libwebkitgtk-6.0-4` on Debian/Ubuntu). `atd` has no GUI
dependencies.

## Run it

Daemon (the server any client connects to):

```bash
go run ./cmd/atd --port 7331 --workdir /path/to/a/repo
# prints: pairing URL: http://127.0.0.1:7331/?token=...
```

Desktop app (embeds the daemon and opens a native window):

```bash
cd desktop
./build.sh                       # builds the UI, then links bin/agenttunnel-desktop
./bin/agenttunnel-desktop
```

`build.sh` builds the frontend and then always relinks the binary. Plain
`wails3 build` caches its native link step and does not watch the parent module
(`../internal`, `../pkg`), so a server-side Go change can leave a stale binary.

macOS app bundle and DMG:

```bash
cd desktop
./build-app.sh --dmg             # dist/AgentTunnel-darwin-<arch>.dmg
./build-app.sh --install         # ~/Applications (or /Applications) + `agenttunnel-desktop` on PATH
```

Then `agenttunnel-desktop` starts the app from anywhere. Opening a project:

```bash
agenttunnel-desktop ~/code/my-project    # new thread in that project
```

`agenttunnel-desktop --background` starts with the window hidden and serves the
daemon until you quit it. `agenttunnel-desktop --launcher` is the hidden
launcher panel the daemon keeps running and shows on each ⌥T press; it quits
when the daemon does. `agenttunnel-desktop --overlay` shows only the launcher
panel and quits when it closes.

An unknown directory becomes a new project (named after the directory); a known
one (including through a symlink) reuses its existing project. If the app is
already running, the request is forwarded to it and the window focuses instead
of booting a second instance.

Threads are only saved once something happens in them: creating one — from the
UI or `agenttunnel-desktop <dir>` — is in-memory until the first message, rename, or
setting change. A thread you create and never use leaves nothing behind.

Terminal UI (attaches to the running daemon, or starts one):

```bash
agenttunnel tui                  # the thread list
agenttunnel tui <thread>         # straight into a thread
```

A thread reads as a conversation: your messages, each agent's reply under its
name, tool calls and errors marked in the gutter. The keys that are not
obvious:

| Key | Does |
| --- | --- |
| `enter` / `alt+enter` (or `ctrl+j`) | send / start a new line |
| `↑` `↓` | prompt history, or the options of a question an agent asked |
| `ctrl+g` | write the prompt in `$VISUAL` / `$EDITOR` |
| `@` in the prompt | search the thread's files; `↑` `↓` pick, `tab` attaches the path to the turn, `esc` dismisses |
| `tab` / `shift+tab` | Files, Review, PR and the other tabs, over the open thread; `esc` comes back |
| `pgup` `pgdn`, mouse wheel | scroll the transcript (past the top it loads older output); `end` on an empty prompt follows the newest output again |
| `ctrl+k` | command palette (fuzzy); `/` in the composer lists the same thread commands |
| `/` on the thread list | filter threads |

The wheel needs the mouse captured, so selecting text takes the terminal's
modifier (Shift, or Option in iTerm2 and Terminal.app); `/copy` puts the last
reply on the clipboard without it. A terminal that reports focus gets a
notification and a bell when a turn ends, or an agent asks a question, while
you are in another window. A light terminal gets a light palette, and the
theme picked in the desktop app lends its accent color. URLs in replies and on
the PR and issue tabs are clickable in terminals that support OSC 8 links.
Started inside a registered project, `agenttunnel tui` opens a new thread
there; one you never type in is discarded when you leave. Started in a git
repository that is not a project yet, it asks whether to add it (never in your
home directory, and never without asking).

Tests:

```bash
go test ./...                    # daemon + core (root module)
```

## Architecture

The server is event-sourced:

1. A client sends a typed **command** over WebSocket.
2. A single worker goroutine drains commands in order, so application is totally
   ordered.
3. The pure **decider** turns a command plus current state into **events**.
4. The **store** appends them and the **projector** folds them into the read model.
5. Committed events are pushed to subscribers (`thread.event` frames).

The orchestrator drives a turn: it runs the team-lead agent, parses
`__AGENTTUNNEL_TOOL__` actions off its output, dispatches tasks, runs them with a
wave-based dependency scheduler, and feeds results back into shared context
before the next pass.

Providers are behind an adapter boundary: a `Driver` describes a harness (binary,
argv, line translator) and a `ProcessAdapter` runs it, streaming normalized
events. Adding a provider means implementing one interface.

Agents coordinate beyond the turn loop:

- **Peer messages** — a running subagent messages the lead or a peer with
  `"$AT_TOOL" tool message --to <agent name or 'orchestrator'> --text "..."`.
  Messages are durable (`mailbox.posted` events, visible in `thread.get`) and
  show up as arrows between agents in the desktop's graph tab.
- **Gated sub-spawns** — a subagent that wants help proposes it with
  `"$AT_TOOL" tool spawn --role executor --name <short-name> --task "..."`.
  The proposal pends until the lead runs `tool approve`/`tool reject`; an
  approved child runs parented on its proposer (visible in the graph).
- **Asking the human** — an agent blocked on a decision only the user can make
  runs `"$AT_TOOL" tool ask --kind choice|multi|text --question "..."`. The
  command holds until the user answers (`question.answer` over the socket, or
  `question.dismiss`) and prints the answer. A question is pending only while
  that command waits; a turn that ends or a daemon that restarts closes it.
- **Council** — `thread.council.start` runs a set of roles through parallel
  rounds of debate and synthesizes an outcome.
- **Modes — design, plan, implement, review.** A thread runs in one mode.
  *Design* (`thread.setDesign`) has a read-only designer answer with mermaid
  diagrams, kept as the thread's shared design. The desktop's Design tab shows
  one card per diagram. A diagram can be redrawn on an Excalidraw canvas
  (`design.save`, `plan.save` for plans). Mermaid is the source of truth: the
  canvas is converted back to mermaid on save, and the save preview shows the
  regenerated mermaid and how many elements the converter dropped. *Plan*
  (`thread.setPlan`) drafts a plan and changes nothing; one planner is a solo
  plan, and two to four planners on different models draft independently and
  merge into one plan that records where they differed. Plans are kept in
  shared context as `plan` and revised turn by turn, with read-only git only.
  *Implement* is the build, and *review* checks a branch or PR. A review thread
  has the normal thread view with a Chat tab for discussing the PR and its
  findings with the reviewer, and a Review tab for the diff, findings and fixes;
  the Review tab also shows the AutoPilot log. Findings can be copied to the
  clipboard, and several can be published as comments in one batch. A design
  hands off to a plan or an implement thread with `pipeline.advance` (`mode`
  `plan` or `implement`); if the design already has a child in the other mode,
  the advance is refused.
- **Pipeline** — plan → build → review as linked threads (`pipelineFrom`).
  `pipeline.advance` hands a stage's output forward: a plan starts a build
  thread that implements it, a build starts a review that reads the build's own
  checkout (committed or not). Once the next stage exists it gets a new turn
  instead: a revised plan updates the build, a changed build earns another
  review pass. `pipeline.return` sends text back a stage, such as a review
  finding to the build that made the branch.

## Autopilot (experimental)

Off by default; turn it on under Settings → Autopilot (`settings.set` with
`autopilot` for a headless daemon). A new thread follows that setting; its
setup page can turn Autopilot off for that thread alone (`thread.setAutopilot`).
A decision model picks, from your rules, quota and the request:

- solo, team or plan-first on a thread's first turn, and the model to use. Work
  with independent parts that can run in parallel goes to a team, whatever its size;
  on a review thread it picks only the reviewer's model, keeping the review solo;
- whether that request should be split into subthreads: if so, the lead or solo
  agent is told to start them, and if not, it is not offered them for that turn;
- whether one of your saved workflows should take that request instead, when
  workflows are on. Only workflows with a default for every input are offered,
  not to a request with images or on a loop thread. A run that cannot start is
  stopped and the thread works the request;
- the model of each task a lead dispatches;
- whether to resume, switch harness or model, or stop when a run fails or is
  rate limited (at most two retries per run).

When an implementation turn finishes, it also decides whether the change gets a
review. If so, it opens the thread's review thread under it, the same one the
Review stage opens, or asks an existing one for another pass. Sensitive paths, 8 or
more files and 300 or more lines count towards a review, and decide it when the
model cannot be reached. A turn that failed, was stopped or changed only Markdown
is not reviewed. In a subthread or a workflow stage it only recommends one.

Each decision is a note in the thread, shown in its Chat tab and in a review
thread's AutoPilot log. *Shadow* records them and changes nothing; *On* applies
them. A model you change on a thread afterwards is kept.

The models it may pick are a multi-select in Settings → Autopilot; switching
one off keeps it with its note. A thread can also carry its own list
(`thread.setAutopilotModels`, the Models panel in a thread): the environment's
setup stays as it is, and an empty list goes back to it. Mode, rules and the
decision server are the environment's either way.

The daemon runs no model itself. Point it at any server that answers
`POST /v1/systemone`. That server receives your request text and a failed run's
error output, so keep it local unless you trust it:

```bash
# vLLM >= 0.32 (needs more than 8 GB of RAM for this model)
vllm serve LiquidAI/d1-3B
# or llama.cpp >= b13377, which runs the 2B model on a laptop;
# set the server to http://127.0.0.1:8080 and the model to LiquidAI/d1-2B
llama-server -hf LiquidAI/d1-2B-GGUF:Q8_0 -b 8192 -ub 8192 --port 8080
```

Settings → Autopilot can run a model for you. The model selector offers four
open-weight LiquidAI d1 models that fit comfortably on a 24 GB Mac: the default
`d1 2B · Q4_K_M` (about 1.3 GB), `d1 2B · Q8_0` (about 2.05 GB, higher
precision), `d1 Omni 2B · Q8_0` (about 2.17 GB, text, images, audio and video)
and `d1 Omni 600M · Q8_0` (about 670 MB, the fastest). The sizes include the
projector llama-server downloads with the weights. All answer
`/v1/systemone` through llama.cpp. **Deploy with Docker** and **Deploy with
Podman** start llama.cpp's server image as the container
`agenttunnel-autopilot-<port>`, published on `127.0.0.1:8080`, with the selected
model cached in the `llama-cache` volume. **Use local llama-server instead**
runs `llama-server` from PATH (on macOS, `brew install llama.cpp`). Either way
the daemon stops only what it started: Stop, or the daemon shutting down, removes
that container. The card shows the state and tails the model's output, which
`autopilot.logs` serves to a headless client; `settings.set` with
`autopilot.serve`, `autopilot.runtime` (`"docker"`, `"podman"` or `"local"`) and
`autopilot.serveModel` (the Hugging Face spec) deploys without the desktop app.
The CLI does the same with `agenttunnel autopilot set --serve --runtime podman
--serve-model LiquidAI/d1-2B-GGUF:Q4_K_M`. Changing the model while it runs
restarts it with the new one. The model downloads on the first start, so the
status reads "starting" until it is ready.

To run the container yourself instead, keep serving off and use the endpoint's
default, `http://127.0.0.1:8080`:

```bash
# Docker
docker run -d --name agenttunnel-decision --restart unless-stopped \
  -p 127.0.0.1:8080:8080 -v llama-cache:/root/.cache/huggingface \
  ghcr.io/ggml-org/llama.cpp:server -hf LiquidAI/d1-2B-GGUF:Q4_K_M -b 8192 -ub 8192
# Podman, with the same arguments
podman run -d --name agenttunnel-decision --restart unless-stopped \
  -p 127.0.0.1:8080:8080 -v llama-cache:/root/.cache/huggingface \
  ghcr.io/ggml-org/llama.cpp:server -hf LiquidAI/d1-2B-GGUF:Q4_K_M -b 8192 -ub 8192
```

The `-p` mapping keeps the port on loopback, even though the image listens on
0.0.0.0 inside the container. Swap the `-hf` spec for another model from the
selector to serve that one. The first start downloads the model (about 1.3 GB
for the default) into the volume; later starts are ready in a few seconds. It
runs on CPU only, with no Metal GPU, so it is slower than a native install.
Measured on Docker Desktop (Apple silicon) for the default model: about 1.4 GiB
of RAM with one decision request.

d1 is under Liquid's LFM Open License, which does not cover commercial use by
companies with $10M or more in annual revenue.

## Where features live

| Feature                                                       | Where                                                                      |
| ------------------------------------------------------------- | -------------------------------------------------------------------------- |
| Autopilot (experimental): flow, model and recovery decisions  | `internal/autopilot/`, `orchestrator/autopilot.go`                         |
| Roles: orchestrator, planner, executor, tester, reviewer, facilitator, plus experimental context manager and wildcard | `contracts/role.go` — a **registry**, so custom roles can be added |
| Run any agent                                                 | `providers/` — 5 built-in drivers behind one interface                     |
| Auto mode (orchestrator picks each task's model)              | `orchestrator/runner.go` `resolveModel`                                    |
| Collective usage incl. the orchestrator                       | `usage/ledger.go`, `domain/thread.go` (orchestrator vs subagent split)     |
| Logs for every agent/subagent                                 | `logstore/`, exposed as `agents.logs`                                      |
| Shared context between agents                                 | `contextstore/notebook.go`                                                 |
| Global inherited context                                      | `contextstore/inherited.go` (`.orchestrator-context/`)                     |
| Suggested harness improvements (orchestrator feedback)        | `IMPROVEMENTS.md` in the inherited context; `tool improve`; Inherited page  |
| Peer agent-to-agent messaging                                 | `contextstore/mailbox.go` — **on by default**, toggled per thread          |
| Subagent sub-spawns gated by the lead                         | `orchestrator/spawns.go` — proposals pend until approved                   |
| Council (parallel debate to a synthesized outcome)            | `orchestrator/council.go`                                                  |
| Agent graph (spawn tree, dependencies, message arcs)          | `desktop/frontend/src/lib/graph.ts`                                        |
| Steering a running turn                                      | `thread.steer`; consumed by the lead's next pass, or between tool calls on any solo harness (`steering` hook / extension) |
| Solo threads                                                  | `orchestrator/solo.go`; `thread.setSolo`; one agent, no dispatch          |
| Subthreads                                                    | `transport/subthread.go`; at most 4 per thread, shared worktree, report to parent |
| Turn checkpoints and rewind                                   | `checkpoint/`, `transport/checkpoints.go`; `thread.checkpoints`, `thread.rewind` |
| Closing pass and final report                                 | `orchestrator/orchestrator.go`; verify results, dispatch nothing          |
| Shared notebook and inherited context                         | `contextstore/`; `notebooks/<thread>.jsonl`, `.orchestrator-context/`     |
| Review diff with line comments back to agents                 | `gitdiff/`, `review.*` RPC, Review tab; submitted comments start a review turn |
| Stoppable turns and agents                                    | `thread.turn.stop`, `agents.stop` — real process-group teardown            |
| GitHub/GitLab awareness                                       | `scm/`; `pr.*` and `issues.list` over `gh` / `glab`                        |

## RPC surface

The dispatcher has over a hundred methods; the grouped list below is the map,
not the full inventory. `internal/transport/rpc.go` is authoritative.

- **Threads**: `thread.create`, `thread.open`, `thread.fork`, `thread.switchHarness`, `thread.list`,
  `thread.get`, `thread.describe`, `thread.rename`, `thread.delete`,
  `thread.setArchived`, `thread.markSeen`, `thread.subscribe`.
- **Turns**: `thread.turn.start`, `thread.turn.stop`, `thread.steer`,
  `thread.btw` (a side question answered from a snapshot; never recorded or
  steering, and follow-ups reset when the thread advances),
  `thread.runCommand`, `thread.council.start`.
- **Thread runtime**: `thread.setAutoMode`, `thread.setAutoApprovedModels`,
  `thread.setAutopilotModels`, `thread.setPeerMailbox`, `thread.setLeads`,
  `thread.setLeadRuntime`, `thread.setSolo`, `thread.setPlan`,
  `thread.setRoleRuntime`, `thread.setStatusPeriod`.
- **Scheduling**: `thread.schedule`, `thread.unschedule`.
- **Checkpoints**: `thread.checkpoints`, `thread.checkpoint.diff`,
  `thread.rewind`.
- **Agents and usage**: `agents.list`, `agents.logs`, `agents.stop`, `usage.get`,
  `usage.limits`, `stats.harnesses`, `stats.teams`, `stats.models`.
- **Review**: `review.diff`, `review.comment`, `review.submit` (sends pending
  comments as a turn), plus review mode (`review.open` fetches a pull or merge
  request link into a worktree, `review.branch` diffs the branch against its
  base, `review.fix` hands an issue to a subthread or a new thread cut from the
  reviewed branch), and `review.publish` posts one finding as a comment on the
  request, inline when the forge accepts the line; `review.publishMany` posts
  several findings in one call, each on its own request, and reports a result
  per finding. `review.openMany` opens up to 8 requests on one review
  thread, which reads them together: the first is its worktree, the rest its
  `checkouts`, and `review.branch` takes an `index` to diff each. `thread.setInterview` takes `agents`
  (1–4) for reviewers that read the change in parallel before the solo reviewer
  merges their notes. **Questions**: `question.answer`, `question.dismiss`.
- **Pipeline**: `pipeline.advance`, `pipeline.return`, `plan.save`.
- **Context**: `context.save`, `context.inherited.get`, `context.inherited.save`,
  `context.inherited.rule.save`, `context.inherited.rule.delete`. A thread's
  shared notebook: `thread.context.get`, `thread.context.entry.save`,
  `thread.context.entry.delete`; agents save titled cards with
  `tool context --name <title> --text <text>`.
- **Files**: `files.tree`, `files.search`, `files.read`, `markdown.read`,
  `fs.list`, `fs.read`, `fs.write`, `fs.browse`.
- **Projects and worktrees**: `project.list`, `project.create`,
  `project.delete`, `worktree.list`, `worktree.create`, `worktree.remove`,
  `worktree.prune`.
- **SCM**: `pr.status`, `pr.list`, `pr.states`, `pr.commit`, `pr.push`,
  `pr.pull`, `pr.create`, `pr.ready`, `pr.merge`, `issues.list`, `deps.check`.
- **Master chat**: `master.send`, `master.runtime.get`, `master.runtime.set`,
  `master.reporter.get`, `master.reporter.set`, `master.history.*`.
- **Relay and remote**: `relay.*` (status, enable, pair, devices, tunnel) and
  `remote.whatsapp.*`.
- **Registry and settings**: `roles.list`, `harness.list`, `harness.updates`,
  `harness.update`, `models.refresh`, `models.add`, `settings.get`,
  `settings.set`, `app.info`, `update.check`, `update.apply`.
- **Desktop handoff**: `thread.open`, `app.open` (how `agenttunnel-desktop
  <dir>` reaches a running window).

Pushed frames are `thread.event`, `thread.changed`, `app.open`, and
`remote.status.changed`.

A `lead` patch in `settings.set` (`{harness, model, variant}`) pins the master
orchestrator's runtime; empty fields inherit the Orchestrator role, and
`thread.setLeadRuntime` still overrides it per lead.

The inherited context is `context.inherited.get` and `context.inherited.save`,
plus `context.inherited.rule.save` and `context.inherited.rule.delete` for its
rules. It also carries `IMPROVEMENTS.md`, a ledger of suggested harness changes
that orchestrators append to with `"$AT_TOOL" tool improve --text "..."`. The
desktop's **Inherited** page reads and edits it, and it stays out of the prompt
render so it remains a backlog rather than guidance.

## Where state lives

Everything the daemon persists sits under `<home>/.agenttunnel` (override with
`--home-dir`), so a restart does not lose work:

```
~/.agenttunnel/
  settings.json             configuration (projects, roles, harnesses, models)
  prefs.json                per-viewer preferences
  threads/<threadId>.jsonl  the append-only event log per thread
  notebooks/<threadId>.jsonl  the thread's shared context notebook
  logs/thread-output/       one log file per thread
  logs/actions.jsonl        the action log
  attachments/              images attached to prompts
  checkpoints/              temporary git indexes for checkpoint capture
  .orchestrator-context/    the global inherited context
  daemon.json               address, token, and pid of the running daemon
  desktop.json              handoff record for a running desktop window
```

Threads are event-sourced, so the file is the source of truth: the read model is
rebuilt by replaying it on start. A torn final line from an interrupted write is
skipped rather than failing the whole thread. Checkpoint trees live in the
project repo under `refs/agenttunnel/checkpoints`; only the temporary indexes
live here.

## Next

- A SQLite-backed event store in place of the JSONL log, for indexed queries
  across threads — fold-point snapshots already keep a large thread's replay
  bounded by one fold window.
- A checkpoints and rewind UI (the RPCs and storage exist; no client uses them yet).
