---
layout: default
title: Context and memory
description: What agents remember within a thread, what they remember across projects, and how they talk to each other.
---

Agents start every run cold. AgentTunnel gives them three kinds of memory: a
per-thread notebook, global inherited context, and a durable peer mailbox.

## Shared notebook

Every thread has a **shared notebook**: an ordered set of keys, each with
attributed entries. It is injected into the lead's prompt and into every
subagent's prompt as `## Shared context`, so an agent starts knowing what the
others have found.

Agents write to it as they work:

| Key | Written by | Holds |
| --- | --- | --- |
| `notes` | `tool note`, `tool progress`, `tool done` | Progress and findings, in order. |
| `result_<task>` | Each finished subagent | Its result, clipped to 4 KB. A failed task keeps the error and any partial output. |
| `context` | The Context Manager role | A current summary of the thread, when experimental roles are on. |
| `council_round_<n>`, `council_consensus` | Council rounds and the facilitator | Each round's positions and the final synthesis. |

A subagent's full output is always in its log; the notebook keeps a clipped
version with a pointer to `tool agent-logs`.

The notebook is **per thread**. It survives a daemon restart, is deleted with
the thread, and lives at `notebooks/<thread>.jsonl` in the state directory. It
is append-only on disk and compacted when it is loaded. The **Context** panel
shows the current entries.

## Inherited context

**Inherited context** is global, shared by every project on the machine. It is
injected into every agent prompt before the shared notebook, and has three
parts:

| File | Meaning |
| --- | --- |
| `.orchestrator-context/GUIDE.md` | Standing guidance: conventions and preferences that should always apply. |
| `.orchestrator-context/LOG.md` | Learnings appended by `tool learn`. |
| `.orchestrator-context/rules/*.md` | Individual named rules, one per file. |

Edit the guide and the log, add or delete rules, in the **Inherited** panel.
Agents append learnings themselves with `tool learn --text "..."`; they cannot
edit the guide or the rules.

Use inherited context for things that outlive a project: how you like commits
written, a test command that is always right, a tool that is always available.
Use the shared notebook for what is true only in this thread.

## Peer mailbox

The **peer mailbox** carries messages between agents in a thread. It is on by
default and can be turned off per thread with the **Peer chat** toggle, `/peers`,
or `thread.setPeerMailbox`.

- A running agent sends a message with `tool message --to <agent or orchestrator>
  --text "..."`.
- Messages are durable: they are posted as events and appear in `thread.get`.
  A lead reads its inbox at the start of its next pass; a pending agent receives
  its messages in its first prompt.
- The **P2P** tab shows the conversation, and the **Graph** tab draws messages
  as arrows between agents.
- A **subthread** reports its final summary to its parent through the mailbox.
  A solo parent has no lead to read a mailbox, so the report goes to the
  transcript only.

A message to an agent whose one-shot run has already ended waits for that
agent's next run, if it gets one. It is not injected into a process that has
exited.

## Questions

`tool ask` is separate from memory and messaging: it blocks the asking agent
until you answer. Questions can be a single choice, several choices, or free
text. The app surfaces them in the transcript and the Agents panel; answering
resumes the agent, and dismissing closes the question. A question is pending
only while the agent is waiting; a stopped turn or a daemon restart closes it.

## Where each piece lives

| Thing | Scope | Stored in |
| --- | --- | --- |
| Shared notebook | One thread | `notebooks/<thread>.jsonl` |
| Inherited context | Machine | `.orchestrator-context/` |
| Peer messages | One thread | The thread's event log, plus a runtime inbox |
| Questions | One thread | Runtime; closed on restart |
| Agent output | One thread | `logs/thread-output/<thread>.log` |

See [Configuration](configuration.html) for the full state directory, and
[Architecture](architecture.html) for how these are wired into a turn.
