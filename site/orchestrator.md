---
layout: default
title: Orchestrator
description: The orchestrator plans a turn and dispatches subagents to carry it out.
---


The orchestrator is the team lead. On each pass it:

1. reads the task and the thread's shared notebook,
2. dispatches jobs to subagents, with `--depends-on` naming the jobs a job waits for,
3. runs jobs in waves as their dependencies finish, up to the concurrency limit (`atd --concurrency`, default 4), and
4. feeds the results into the next pass.

It runs at most `atd --max-passes` passes per turn (default 3), then writes a final summary.

Subagents can talk back while they run. A subagent sends a message to the lead or a peer with the agent tool command `tool message`. Messages are stored in the thread and shown as arrows in the Graph tab.

- **Peer messaging** is on for new threads. Turn it off per thread in the thread's setup, or with `thread.setPeerMailbox`.
- **Sub-spawns** are gated. A subagent proposes a helper with `tool spawn`. The proposal waits until the lead runs `tool approve` or `tool reject`. An approved helper runs under the agent that proposed it.
- **Questions.** An agent that needs a decision only you can make runs `tool ask`. The app shows the question. Your answer goes back to the agent, and the turn continues.
- **Council.** `thread.council.start` runs a set of roles through parallel rounds of debate and then synthesizes an outcome. Its results show in the Council panel.

The `tool` commands run inside agent sessions. You don't need to run them yourself.


## Knowledge graph

The environment keeps one knowledge graph shared by every project. It outlives any thread, so a later turn in any project can build on what an earlier one found. Agents search it with `tool kg-search`, file requirements, findings, decisions, context and notes with `tool kg-add`, and join them with named links (`derived_from`, `supports`, `contradicts`, `answers`) through `--link` or `tool kg-link`. Each node records the thread, project and agent that filed it.

The **Knowledge** page in the desktop app lists the graph by kind and project and opens a node with its links. The graph is stored in `<state>/knowledge/graph.jsonl`, and the `knowledge.graph` and `knowledge.node` RPCs read it.

## Meeting notes to requirements

On the Knowledge page, **Meeting notes…** takes a meeting's minutes and the project to run in, and calls `notes.start`. The raw minutes are filed in the graph as a `notes` node, then a notes thread's lead turns them into engineering requirements: it files each requirement linked `derived_from` the notes, sends planners (in its own project) and subthreads (in other projects, with `tool subthread --project <id>`) to explore the code each requirement depends on, and those agents file their findings linked to the requirements. A subthread in another project gets its own worktree there and never touches that project's checkout. The turn changes no code; its final report lists the requirements by project with their acceptance criteria, findings and open questions.
