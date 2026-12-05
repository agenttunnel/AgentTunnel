# AgentTunnel

AgentTunnel is a minimal GUI for coding agents: a multi-agent coding workflow
where a planning **orchestrator** breaks a task into jobs and dispatches them to
**planner / executor / tester / reviewer** subagents, each of which can run on
any provider CLI (Codex, Claude, OpenCode, Pi, Command Code).

The app is a daemon plus a native desktop client, both in Go. This directory is
the whole product; the repository root holds only CI, issue templates, and repo
docs. (The earlier TypeScript implementation was removed when this one became
the main app — git history retains it.)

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
  internal/
    contracts/        wire types: roles, harnesses, commands, events, usage, logs
    domain/           event-sourced core: Decider (pure) + Projector + Engine
    providers/        provider abstraction: Driver + ProcessAdapter + registry
    orchestrator/     roles, dispatch protocol, auto mode, dependency scheduler,
                      spawn gating, peer mailbox, council
    contextstore/     shared notebook, per-thread context, inherited context, mailbox
    usage/            collective token/cost ledger (orchestrator vs subagents)
    logstore/         per-agent log buffer + JSONL file sink
    gitdiff/          working-tree diff parser for the review view
    transport/        JSON-RPC over WebSocket; streamed thread events
  pkg/daemon/         public assembly (engine + orchestrator + HTTP surface)
  desktop/            Wails v3 desktop client (embeds the daemon)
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

**Linux / Windows** — the installer writes `atd` (the daemon), `agenttunnel` (the CLI),
and `agenttunnel-desktop` (the desktop client) to `~/.local/bin`. Add that directory to `PATH` if it is
not there already.

The installer also adds a login item that starts the desktop app hidden, so the
**⌥T launcher** (`Alt+T` off macOS) opens from any app. It is a LaunchAgent on
macOS, started right away, and an XDG autostart entry on Linux, effective from
the next login. Skip it with `AGENTTUNNEL_NO_LAUNCHER=1`.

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

`agenttunnel-desktop --background` starts with the window hidden: the process
answers ⌥T and serves the daemon until you quit it. That is what the installer's
login item runs.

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
- **Plan threads** — `thread.setPlan` turns a thread into a planning thread:
  its turns draft a plan and change nothing. One planner is a solo plan; two to
  four planners on different models draft independently, each from its own
  angle, and the first merges the drafts into one plan that records where they
  differed. The plan (goal, findings, approach, numbered steps with
  verification, risks, open questions with recommended answers, out of scope)
  is kept in shared context as `plan`, and the next turn revises it instead of
  starting over. Planners are confined to read-only git; turn plan mode off and
  ask for the build in the same thread, and the plan comes along in the history.
  Each plan carries an Architecture section of mermaid diagrams (components,
  flows, data, states); the desktop's Design tab redraws them by hand
  (`plan.save`) or hands a change to the planner.
- **Pipeline** — plan → build → review as linked threads (`pipelineFrom`).
  `pipeline.advance` hands a stage's output forward: a plan starts a build
  thread that implements it, a build starts a review that reads the build's own
  checkout (committed or not). Once the next stage exists it gets a new turn
  instead: a revised plan updates the build, a changed build earns another
  review pass. `pipeline.return` sends text back a stage, such as a review
  finding to the build that made the branch.

## Where features live

| Feature                                                       | Where                                                                      |
| ------------------------------------------------------------- | -------------------------------------------------------------------------- |
| Roles: orchestrator, planner, executor, tester (QA), reviewer | `contracts/role.go` — a **registry**, so custom roles can be added         |
| Run any agent                                                 | `providers/` — 7 built-in drivers behind one interface                     |
| Auto mode (orchestrator picks each task's model)              | `orchestrator/runner.go` `resolveModel`                                    |
| Collective usage incl. the orchestrator                       | `usage/ledger.go`, `domain/thread.go` (orchestrator vs subagent split)     |
| Logs for every agent/subagent                                 | `logstore/`, exposed as `agents.logs`                                      |
| Shared context between agents                                 | `contextstore/notebook.go`                                                 |
| Global inherited context                                      | `contextstore/inherited.go` (`.orchestrator-context/`)                     |
| Peer agent-to-agent messaging                                 | `contextstore/mailbox.go` — **on by default**, toggled per thread          |
| Subagent sub-spawns gated by the lead                         | `orchestrator/spawns.go` — proposals pend until approved                   |
| Council (parallel debate to a synthesized outcome)            | `orchestrator/council.go`                                                  |
| Agent graph (spawn tree, dependencies, message arcs)          | `desktop/frontend/src/lib/graph.ts`                                        |
| Steering a running turn                                       | `thread.steer`; consumed by the lead's next pass, or between tool calls on a solo Claude or Pi thread (`steering` hook / extension) |
| Review diff with line comments back to agents                 | `gitdiff/`, `review.*` RPC, Review tab; submitted comments start a review turn |
| Stoppable turns and agents                                    | `thread.turn.stop`, `agents.stop` — real process-group teardown            |
| GitHub/GitLab awareness                                       | **not yet** — next up                                                      |

## RPC surface

Threads: `thread.create`, `thread.list`, `thread.get`, `thread.rename`,
`thread.delete`, `thread.subscribe`, `thread.turn.start`, `thread.turn.stop`,
`thread.steer`, `thread.btw` (side question: answered from a snapshot, never recorded or steering; follow-ups on the same thread carry the previous exchanges in memory, reset when the thread advances to the next turn),
`thread.setAutoMode`, `thread.setPeerMailbox`, `thread.setLeads`, `thread.setLeadRuntime`,
`thread.setSolo`, `thread.setPlan`, `thread.council.start`.

Agents and usage: `agents.list`, `agents.logs`, `agents.stop`, `usage.get`.

Review: `review.diff`, `review.comment`, `review.submit` (sends pending comments as a turn).
Review mode (a PR interview thread): `review.open` (fetch a pull or merge request link into a worktree), `review.branch` (the branch's diff against its base), `review.fix` (hand an issue to a subthread, or to a new thread cut from the reviewed branch).
Pipeline: `pipeline.advance`, `pipeline.return`, `plan.save`.

Context: `context.save`, `context.inherited.get`, `context.inherited.save`,
`context.inherited.rule.save`, `context.inherited.rule.delete`. A thread's shared
notebook (what its orchestrator reads on each dispatch): `thread.context.get`,
`thread.context.entry.save`, `thread.context.entry.delete`. Agents save small
titled cards into it with `tool context --name <title> --text <text>`; the
desktop Context tab graphs them by owner and composes grouped cards into the
next turn.

Desktop handoff: `thread.open` (open a thread for a directory, creating the
project when unknown), `app.open` (broadcast an open-thread/focus request to
every connected client — how `agenttunnel-desktop <dir>` reaches a running app).

Files: `files.tree`, `files.read`.

Registry and settings: `roles.list`, `harness.list`, `harness.updates`,
`harness.update` (checks published CLI versions, upgrades only affected
harnesses), `models.refresh`, `models.add`, `project.create`, `project.list`,
`project.delete`, `settings.get`, `settings.set`. A `lead` patch
(`{harness, model, variant}`) pins the master orchestrator's runtime; empty
fields inherit the Orchestrator role, and `thread.setLeadRuntime` still
overrides it per lead.

## Where state lives

Everything the daemon persists sits under `<home>/.agenttunnel` (override with
`--home-dir`), so a restart does not lose work:

```
~/.agenttunnel/
  settings.json           configuration (projects, roles, harnesses, models)
  threads/<threadId>.jsonl  the append-only event log per thread
  logs/agent-output/      per-agent log files
  .orchestrator-context/  the global inherited context
```

Threads are event-sourced, so the file is the source of truth: the read model is
rebuilt by replaying it on start. A torn final line from an interrupted write is
skipped rather than failing the whole thread.

## Next

- A SQLite-backed event store in place of the JSONL log, for larger histories and
  indexed queries.
- GitHub / GitLab connection + PR awareness as a `sourceControl` layer.
- Streaming token deltas from adapters into the thread timeline.
- Per-role harness/model configuration from the UI.
