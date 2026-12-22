---
layout: default
title: Threads
description: A thread is one conversation about one project. It runs a team or a solo agent, one turn at a time.
---

A thread is one conversation about one project: the task, every agent's output,
and the work they produced. Each message you send is a **turn**.

A thread runs in one of two modes:

- **Team** (the default): an orchestrator plans the turn and dispatches
  planner, executor, tester, and reviewer subagents. See
  [Orchestrator](orchestrator.html).
- **Solo**: one agent runs the whole turn. There is no dispatch, no roster, and
  no delegation. See [Solo threads](#solo-threads).

## Create and manage

- **Create** from the app, or with `agenttunnel open <dir>` or
  `agenttunnel-desktop <dir>`. A new thread can start as a draft, or you can
  pick its mode, models, and schedule first.
- **Rename** in the thread menu. The daemon generates a title from the first
  request and reviews it after every turn, keeping it when it still fits.
- **Archive** hides a thread from the active board; restore it from the
  Archived column.
- **Fork** copies a thread. In the app, use **Branch from here** on a message to
  fork up to that point.
- **Delete** removes the thread. Its worktree stays unless you also remove it.
  Checkpoint refs are dropped when the worktree is removed.

A thread is saved only once something happens in it. Creating one and leaving
it alone leaves nothing behind.

The project board sorts threads into **Draft**, **Scheduled**, **Running**,
**Uncommitted**, **Ready to merge**, **In review**, **Idle**, and **Archived**.
Subthreads are nested under their parent.

## Steering a running turn

Send a message while a turn runs and the composer offers two behaviors:

- **Steer running turn** (`thread.steer`): the message is recorded in the
  transcript and queued for the orchestrator. It reads the steer at the start of
  its next pass and adjusts what it dispatches.
- **Queue next**: the message waits and starts a new turn when the current one
  ends.

A steer that arrives after the last budgeted pass earns one more pass, so a
turn can run past `--max-passes`. In the Graph tab, a queued steer is drawn as
queued and then injected.

A **solo** thread also receives steering between tool calls, without waiting
for a pass. This works on every built-in harness: the adapter installs a hook
or extension that asks the daemon for new steering after each tool call.

## Solo threads

A solo thread runs exactly one agent, on the harness and model you pick. It is
useful for a focused task where a team would be overhead, and for a harness
that works best as a single long-running session.

- Turn it on in the new-thread wizard (**Mode → Solo**), in the thread's
  **Models** panel, or with `thread.setSolo`. Clearing the harness turns solo
  mode off. The TUI has `/solo`.
- A solo turn is one agent loop. It has no pass budget: it keeps going while
  steering is queued, and ends when the agent does.
- A solo thread still gets a worktree, checkpoints, status reports, title
  generation, and subthreads.
- Review comments can be left, but **Submit review** is refused while solo mode
  is on: there is no reviewer or executor team to answer them. Turn solo mode
  off to submit.
- A solo thread's identity color tints its card, sidebar row, and the shell
  while it is open. The color is derived from the thread id, so it is stable
  across restarts and clients.

## Subthreads

A **subthread** is a separate thread for unrelated work that comes up during a
turn. It has its own orchestrator and team, shares the parent's worktree, and
reports its result back to the parent.

- Only a team lead, or a solo agent, starts one: `tool subthread --task
  "<self-contained brief>"`. It is an agent tool command, not a user command.
- A thread starts at most **4** subthreads, and a subthread cannot start its own.
- The subthread inherits the parent's worktree and runs on the same branch. It
  cannot cut or detach a worktree of its own.
- When it finishes, its final summary is posted to the parent's peer mailbox
  and to the parent's transcript, marked **Subthread**. A solo parent has no
  lead to read a mailbox, so only the transcript report is posted.
- Subthreads appear nested under their parent in the sidebar and are tagged in
  All threads. They cannot be scheduled.

## Side questions

`/btw <question>` (or `thread.btw`) asks a question answered from a snapshot of
the thread. The exchange is kept apart from the transcript, does not steer the
turn, and is not recorded as messages. Follow-ups in the same side conversation
carry the earlier exchanges until the thread advances to its next turn. In the
app, the side-question panel closes with `Esc`.

## Stopping and rewinding

- **Stop** a turn with the app's Stop button, `agenttunnel stop <thread>`, or
  `/stop` in the TUI. Add `--agents` to stop the subagents too. A stopped turn
  still captures its result checkpoint.
- **Rewind** a turn through `thread.rewind`: it truncates the conversation and,
  optionally, restores the worktree to that turn's baseline. See
  [Checkpoints and rewind](checkpoints.html).

Threads and their events are saved as they change, so they survive a restart of
the daemon. See [Configuration](configuration.html).
