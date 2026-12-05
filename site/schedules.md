---
layout: default
title: Schedules
description: Start a thread automatically once the threads it depends on have finished.
---

A thread can be scheduled to start after other threads finish. Pick the threads
it depends on and write its prompt. When every dependency has finished a turn,
the scheduled thread starts.

- Create a schedule in the new-thread wizard, in the thread's **Models** panel,
  or with `thread.schedule` (`threadId`, `dependsOn`, `prompt`). The TUI has
  `/schedule`.
- Remove it with `thread.unschedule` or `/unschedule`.
- A thread has at most one schedule, waits on at least one other thread, and
  cannot depend on itself, directly or through a chain. Duplicate dependencies
  and unknown thread ids are refused.
- A subthread, an archived thread, or a thread with a running agent cannot be
  scheduled.
- A dependency counts as finished when its current turn has ended and all of its
  agents are terminal. A deleted dependency counts as finished. A thread that
  never ran does not.
- A schedule survives a daemon restart. If a dependency finished while the
  daemon was down, the schedule fires once the daemon is back.

## When a schedule fires

The scheduled thread starts a normal turn with your prompt plus a **results**
block: for each dependency, its title, id, worktree path, and the messages after
its last user message. The results are also written to the transcript as a
message authored **scheduler**, so you can see what the turn started with.

The trigger is one-shot: after it fires, the thread carries a `triggeredFrom`
link and the schedule is discharged. The daemon retitles the thread as usual.

The triggered thread's lead can read a dependency in full with `tool
thread-results --thread <id>`, and ask it to continue with `tool thread-relaunch
--thread <id> --text "..."`. The second tool starts a new turn on the other
thread, so the two threads can hand work back and forth.

Scheduling has no top-level `agenttunnel` command. Use the app, the TUI, or the
RPC.
