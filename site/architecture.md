---
layout: default
title: Architecture
description: How the daemon, the event-sourced core, the provider CLIs, and the clients fit together.
mermaid: true
---

AgentTunnel is one Go daemon (`atd`) and a set of clients. The desktop app is the
main client; it can embed the daemon in its own process or attach to one that is
already running. All behavior lives in the daemon, so the CLI, the web UI, and a
phone see the same threads.

## Processes and connections

| Program | Role |
| --- | --- |
| `atd` | The daemon. Owns threads, runs agents, and serves the API over HTTP and WebSocket. |
| `agenttunnel-desktop` | The Wails desktop app. Embeds a daemon in-process, or attaches to a live one found through `daemon.json`. |
| `agenttunnel` | The CLI and terminal UI. Starts a daemon when it needs one. |
| `atrelay` | An optional, self-hosted relay for phones that have no inbound route to the daemon. |
| Mobile app | An Expo client. It reaches a daemon only through a relay. |

```mermaid
flowchart LR
  subgraph clients[Clients]
    DESK["agenttunnel-desktop<br/>embeds or attaches"]
    CLI["agenttunnel CLI / TUI"]
    WEB["Browser UI<br/>agenttunnel web"]
    PHONE["Mobile app"]
  end

  subgraph daemon["atd"]
    API["HTTP + WebSocket API<br/>/ws · /tool/call · /attachments"]
    CORE["Event-sourced core"]
    ORCH["Orchestrator"]
  end

  subgraph providers[Provider CLIs]
    OC[opencode]
    CL[claude]
    CX[codex]
    PI[pi]
    CC[commandcode]
  end

  DESK -->|WebSocket| API
  CLI -->|WebSocket| API
  WEB -->|WebSocket| API
  PHONE -->|WebSocket| RELAY["atrelay"]
  RELAY -->|outbound connection| API

  API --> CORE
  CORE --> ORCH
  ORCH -->|one subprocess per agent| OC
  ORCH --> CL
  ORCH --> CX
  ORCH --> PI
  ORCH --> CC

  OC -.->|tool callbacks| API
  CL -.-> API
  CX -.-> API
  PI -.-> API
  CC -.-> API
```

The daemon writes `daemon.json` with its address, token, and pid. Clients read
that file to find a running daemon; `--daemon <ws-url>` overrides it and is never
auto-started. The desktop app publishes `desktop.json` so `agenttunnel open` can
hand a project or thread to an already-running window.

## The event-sourced core

Every change is a command that the daemon turns into events. Events are appended
to a per-thread JSONL file, then folded into a read model. The event log is the
source of truth; the read model is rebuilt by replaying it on boot.

```mermaid
flowchart LR
  REQ["Client request<br/>thread.turn.start"] --> DISP["transport.Dispatcher"]
  DISP --> CMD["contracts.Command"]
  CMD --> ENG["domain.Engine.Dispatch"]
  ENG --> QUEUE["one command queue"]
  QUEUE --> DEC["Decider (pure)<br/>command + ThreadState"]
  DEC --> EV["events"]
  EV --> STORE["FileStore<br/>threads/thread-id.jsonl"]
  EV --> PROJ["Projector"]
  PROJ --> STATE["ThreadState<br/>read model"]
  STORE --> PUB["subscribers"]
  PROJ --> PUB
  PUB -->|thread.event frames| REQ

  ENG -.->|ephemeral agent output| PUB
```

- **Transport** (`internal/transport`) validates a JSON-RPC method and builds a
  typed command. One dispatcher handles both requests and subscriptions.
- **Engine** (`internal/domain/engine.go`) drains commands on a single worker
  goroutine, so application is totally ordered across every client.
- **Decider** (`internal/domain/decider.go`) is pure: it validates a command
  against the current `ThreadState` and returns events, or an error.
- **Store** (`internal/domain/filestore.go`) appends events to the thread's
  JSONL file and fsyncs each append. A torn final line is skipped on load.
- **Projector** (`internal/domain/projector.go`) folds events into
  `ThreadState`: messages, agents, tasks, turns, usage, review threads,
  checkpoints, mailbox, and shared context.
- **Subscribers** receive committed events as `thread.event` frames. Streaming
  output (`agent.output`) is published the same way but is not persisted.

A thread created with no activity stays provisional in memory and leaves no
file. The first durable command materializes it.

## A turn, step by step

A turn starts with `thread.turn.start`. The daemon claims that thread's turn
slot, ensures the thread's worktree exists, dispatches `TurnStart` (the user
message plus a checkpoint baseline), and hands the turn to the orchestrator.

```mermaid
sequenceDiagram
  autonumber
  participant UI as Client
  participant D as atd
  participant E as Engine
  participant O as Orchestrator
  participant P as Provider CLI

  UI->>D: thread.turn.start
  D->>E: TurnStart command
  E-->>UI: MessageSent + checkpoint baseline
  D->>O: RunTurn

  loop Each pass, up to --max-passes (default 3), plus extra rounds while steering is queued
    O->>O: Build lead prompt with task, notebook, mail, history
    O->>P: Run the lead agent
    P-->>O: Text and tool actions
    O->>E: Dispatch tasks, update the plan, send messages
    O->>P: Run ready tasks in dependency waves, up to --concurrency (default 4)
    P-->>O: Results and done reports
  end

  opt The last round dispatched work
    O->>P: Closing pass, read the results and write the report
    P-->>O: Final report, no new work
  end

  O->>E: Append the final report
  E-->>UI: thread.event frames
```

The orchestrator runs one **lead pass** per round for each lead (threads can
have more than one). A round also runs every task the lead dispatched. Tasks
wait for the tasks named in `--depends-on`; ready tasks run in parallel up to
the concurrency limit.

A steer that arrives after the last budgeted pass earns another round, so a turn
can run past `--max-passes`. When the last budgeted round (or a re-check)
dispatched work, one **closing pass** follows: it receives the results but no
dispatching tools, and writes the final report. See
[Orchestrator](orchestrator.html) for the behavior in detail.

A **solo** thread skips all of this. It runs one agent, with no dispatch or
delegation, and the turn ends when that agent does. Solo threads still get
worktrees, checkpoints, status reports, and subthreads.

## The provider boundary

A **harness** is a provider CLI. A **role** is a job in the team; the two are
independent, and any harness can run any role.

```mermaid
flowchart LR
  SPEC["providers.SessionSpec<br/>role · harness · model · prompt · workdir"] --> DRV["Driver<br/>BuildInvocation"]
  DRV --> INV["CommandSpec + Translator"]
  INV --> ADAPTER["ProcessAdapter"]
  ADAPTER --> PROC["Provider process group"]
  PROC -->|stdout / stderr lines| TR["Translator"]
  TR --> EVENT["Normalized Event<br/>text · reasoning · tool · usage"]
  EVENT --> RUN["orchestrator.Runner"]
  RUN -->|engine.Publish| UI["Clients"]
```

- A `Driver` describes a harness: its binary, how to build the invocation, and
  how to translate its output lines. A `ProcessAdapter` starts it, owns its
  process group, streams normalized events, and tears the group down on stop.
- The registry probes `PATH` for each harness and reports which are available.
  The built-ins are OpenCode, Claude, Codex, Pi, and Command Code.
- Model discovery is per harness. OpenCode, Pi, and Command Code list models
  through their CLIs; Claude and Codex models are added by the user.
- Images reach harnesses that accept them. Command Code does not take images.
- A solo turn can receive steering between tool calls on every built-in
  harness: the adapter injects a hook or extension that calls back into the
  daemon. Team leads read steering at the start of their next pass instead.

Agents act on the daemon through `atd tool <command>` in their shell, or through
printed tool lines that the runner parses. Both paths land in the same tool
queue. The commands include `dispatch`, `message`, `spawn`, `ask`, `subthread`,
`task-create`, `review-comment`, and `learn`; the full list is in the CLI
reference.

## Coordination and isolation

```mermaid
flowchart TB
  REPO["Your checkout"] --> BASE["origin/HEAD, or main / master"]
  BASE --> WT["repo.worktrees/slug-id8<br/>branch agenttunnel/slug-id8"]
  WT --> T["Top-level thread"]
  T --> SUB1["Subthread<br/>inherits the worktree"]
  T --> SUB2["Subthread<br/>inherits the worktree"]
  T -.-> NOTE["Shared notebook<br/>per thread"]
  T -.-> INH["Inherited context<br/>GLOBAL"]
  T -.-> MAIL["Peer mailbox<br/>durable messages"]
```

- **Worktrees** isolate each top-level thread. A git project's thread gets a
  checkout in a sibling directory on its own branch; agents never edit your
  checkout. Subthreads share their parent's worktree, and a subthread cannot
  start another subthread.
- **Shared notebook** is per-thread memory: notes, each subagent's result, the
  context manager's summary, and council rounds. It is injected into prompts
  and survives a daemon restart.
- **Inherited context** is global: `GUIDE.md`, `LOG.md`, and rules under the
  state directory, written by `tool learn` and editable in the Inherited panel.
- **Peer mailbox** carries durable messages between agents. A subthread reports
  its final summary back to its parent through the mailbox (and the parent's
  transcript).
- **Questions** block only the asking agent until you answer or dismiss them.
- **Council** runs a set of roles through parallel debate rounds and a
  facilitator synthesis. It occupies the thread's turn slot.

## State and durability

Everything the daemon owns is under `~/.agenttunnel` unless `--home-dir` says
otherwise. Thread state is event-sourced, so the JSONL file is what matters for
backups and recovery.

| Path | Holds |
| --- | --- |
| `threads/<thread>.jsonl` | The append-only event log of each thread. Replayed on boot. |
| `notebooks/<thread>.jsonl` | Each thread's shared notebook. Appended and compacted on load. |
| `logs/thread-output/<thread>.log` | Agent output, one file per thread. |
| `logs/actions.jsonl` | The action log: commands, events, RPCs, tool calls, checkpoint failures. |
| `attachments/` | Images attached to prompts. |
| `.orchestrator-context/` | The global inherited context: `GUIDE.md`, `LOG.md`, `rules/`. |
| `settings.json`, `prefs.json` | Daemon settings and per-viewer preferences. |
| `daemon.json`, `daemon.lock` | How to reach the running daemon, and the start lock. |
| `checkpoints/` | Temporary git indexes used while capturing checkpoints. |

Turn checkpoints are stored as unreachable commits in the **project repo**
under `refs/agenttunnel/checkpoints`, not in the state directory. They never
appear in `git log`, and the worktree's `.git` and ignored files are untouched.
See [Checkpoints and rewind](checkpoints.html).

When the daemon starts, it replays every thread, re-arms schedules, and marks
agents that were running as cancelled with `daemon restarted`. Pending
questions close for the same reason. Settings and preferences are read from
disk; runtime-only queues (steering, spawn proposals, the peer inbox) start
empty.

## Where to change things

| To add | Change |
| --- | --- |
| A harness | Implement `providers.Driver` (and a translator), register it in `providers/drivers.go`, declare image support. |
| A role | Add it to `contracts.BuiltinRoles`, or register a custom role with the role registry. |
| A state-changing RPC | Add a `case` in `transport.Dispatcher.handle`, a command in `contracts`, a branch in `domain.Decide`, and an event plus projector handling. |
| A UI surface | Read from the existing RPCs; the server has no UI knowledge. |

The package layout and the developer-facing notes are in
[`agenttunnel/README.md`](https://github.com/agenttunnel/AgentTunnel/blob/main/agenttunnel/README.md).
