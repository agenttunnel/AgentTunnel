---
layout: default
title: Orchestrator
description: The orchestrator plans a turn, dispatches subagents, and reports what happened.
---

The orchestrator is the team lead. A thread can have more than one lead (set
the count in the **Models** panel or with `thread.setLeads`); leads run their
passes concurrently and coordinate through notes and peer messages. The rest of
this page describes one lead's job.

## What a lead does

On each pass it:

1. reads the task, the earlier conversation, inherited context, the thread's
   shared notebook, its peer messages, and the roster of agents and their
   statuses;
2. dispatches jobs to subagents, with `--depends-on` naming the jobs a job waits
   for;
3. runs jobs in waves as their dependencies finish, up to the concurrency limit
   (`atd --concurrency`, default 4);
4. records the plan with the task tools, then reads the results and decides the
   next pass.

A turn runs at most `atd --max-passes` lead passes (default 3), with two
exceptions:

- A **steer** that arrives while the turn runs earns another pass, so a busy
  turn can go past the budget. Each extra pass needs a new steer.
- When the last budgeted pass dispatched work, or a review re-check just ran, a
  **closing pass** follows.

## The closing pass

The closing pass is the lead's read-only final pass. It receives the results of
everything it dispatched, including failures, and a prompt that asks it to
verify each requirement against the user request and write the final report:
which requirements are met and the evidence for each, and which are not met or
unverified.

It has no dispatching tools. `tool dispatch`, `tool message`, `tool steer`,
`tool revive`, and `tool subthread` are not available, and anything it prints
that looks like a tool call is not applied. Nothing new starts after the
closing pass begins.

The closing pass also runs when no work was dispatched but review re-checks
were. If the last pass dispatched nothing, there is no closing pass.

## Dispatching work

A lead dispatches with:

```sh
"$AT_TOOL" tool dispatch --role executor --name fix-login --task "..." --depends-on investigate
```

- A job runs only after every job named in `--depends-on` has **succeeded**.
  A failed dependency cancels its dependents with `unsatisfied dependencies`; an
  unknown name cancels them with `unknown dependency <name>`.
- Ready jobs run in parallel up to the concurrency limit. Each job is a provider
  process with one of the roles in [Roles and harnesses](roles-and-harnesses.html).
- Task statuses carry across passes by name, so a lead can re-check or revive a
  finished agent without starting a duplicate.
- The lead is told to put a **concrete acceptance check** in every task (what
  must be true, or which command must pass) and to dispatch a tester against
  code changes before it finishes. This is prompt guidance, not a schema field.

Each subagent prompt carries the task, the **user request** it serves (clipped
to 2 KB), the inherited context, the shared notebook, open review
threads, messages from teammates, and any steering the lead sent while it was
not running. Executors and testers are asked to end with `CHECKS:`, `CHANGED:`,
and `STATUS:` lines, so their results are easy to judge.

## The plan

Leads keep a task list with:

```sh
"$AT_TOOL" tool task-create --name <short-name> --task "<task title>" [--depends-on <name>]
"$AT_TOOL" tool task-update --name <short-name> --status todo|doing|done
"$AT_TOOL" tool task-list
```

A thread holds at most 100 tasks. The list shows as a **Plan** checklist on the
**Board** tab and as `plan n/m` in the thread header. It updates live as the
lead works.

## Results and failures

Failed and cancelled work does not disappear:

- The lead's roster shows each agent's status and, for a failure, the reason.
- The shared notebook stores a failed agent's error and any partial output under
  `result_<task>`, clipped with a pointer to `tool agent-logs`.
- The final report ends with a note listing failed or cancelled tasks and any
  spawn requests the lead never decided.

Agents send progress with `tool progress` and finish with `tool done`; both,
like `tool note`, write to the notebook's `notes` key. The full output stays in
the agent's log.

## Peer messaging, spawns, and questions

- **Peer messaging** is on for new threads. An agent sends a message to the lead
  or a peer with `tool message`. Messages are durable and show as arrows in the
  Graph tab. Turn it off per thread with `thread.setPeerMailbox`.
- **Sub-spawns** are gated. A subagent proposes a helper with `tool spawn`. The
  proposal waits until the lead runs `tool approve` or `tool reject`. An
  approved helper runs under the agent that proposed it.
- **Questions.** An agent that needs a decision only you can make runs `tool
  ask`. The app shows the question. Your answer goes back to the agent, and the
  turn continues.
- **Subthreads.** A lead, or a solo agent, can start a subthread for unrelated
  work with `tool subthread`. A thread starts at most four, and a subthread
  cannot start another. See [Threads](threads.html#subthreads).
- **Revive.** A lead can re-dispatch a finished agent under its own name and
  role with `tool revive`, which is useful after a fix or a new instruction.

## Council

A council runs a set of roles through parallel debate rounds and then
synthesizes an outcome. Start one from the **Council** panel or with
`thread.council.start`:

```json
{
  "threadId": "th_...",
  "topic": "Should authentication move to sessions?",
  "rounds": 2,
  "members": [
    { "name": "security", "role": "reviewer", "harness": "claude", "perspective": "threat model and blast radius" },
    { "name": "delivery", "role": "planner", "harness": "codex", "perspective": "migration cost" }
  ]
}
```

- **Rounds** default to 2 and are capped at 4. Every member answers in parallel,
  then sees the other positions and challenges them in the next round.
- **Members** default to a planner, an executor, and a reviewer. A council takes
  at least 2 and at most 6. Each seat chooses its own role, harness, model, and
  perspective.
- A member that fails in a round keeps its earlier position, marked
  `(stale: from round N; this member failed in round M)`.
- After the last round, the **Facilitator** role runs a neutral synthesis: where
  members agree, where they split, one recommendation, and the dissent. The
  outcome is posted as a message authored `council`.
- Each round is written to the shared notebook as `council_round_<n>`; the
  synthesis is `council_consensus`.
- A council is a turn: it occupies the thread's turn slot and cannot run beside
  a normal turn. Stopping the turn returns `stopped` without a consensus.

## Final report and status reports

The turn ends with one final `orchestrator` message. With several leads, their
reports are joined under each lead's name. Late peer messages and the failure
note are appended. After every turn the daemon reviews the thread's title from
that turn's request and summary, keeping it when it still fits.

While a turn runs, the daemon posts periodic status reports from the
orchestrator (default every 60 seconds; configurable per thread in the **Models**
panel or with `thread.setStatusPeriod`). They are ordinary transcript messages,
so you can catch up without opening an agent's log.

## Knowledge graph

The environment keeps one knowledge graph shared by every project. It outlives any thread, so a later turn in any project can build on what an earlier one found. Agents search it with `tool kg-search`, file requirements, findings, decisions, context and notes with `tool kg-add`, and join them with named links (`derived_from`, `supports`, `contradicts`, `answers`) through `--link` or `tool kg-link`. Each node records the thread, project and agent that filed it.

The **Knowledge** page in the desktop app lists the graph by kind and project and opens a node with its links. The graph is stored in `<state>/knowledge/graph.jsonl`, and the `knowledge.graph` and `knowledge.node` RPCs read it.

## Meeting notes to requirements

On the Knowledge page, **Meeting notes…** takes a meeting's minutes and the project to run in, and calls `notes.start`. The raw minutes are filed in the graph as a `notes` node, then a notes thread's lead turns them into engineering requirements: it files each requirement linked `derived_from` the notes, sends planners (in its own project) and subthreads (in other projects, with `tool subthread --project <id>`) to explore the code each requirement depends on, and those agents file their findings linked to the requirements. A subthread in another project gets its own worktree there and never touches that project's checkout. The turn changes no code; its final report lists the requirements by project with their acceptance criteria, findings and open questions.

The `tool` commands run inside agent sessions. You don't need to run them
yourself.
