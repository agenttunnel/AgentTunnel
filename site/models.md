---
layout: default
title: Models
description: Pick the model each harness runs, approve models for auto mode, and check usage and cost.
---

Each harness reports the models it can use. OpenCode, Pi, and Command Code list
their models through their own CLIs. Claude and Codex have no usable listing
command, so add their models yourself:

```sh
agenttunnel models ls                   # every known model, with its variants and role defaults
agenttunnel models ls --harness claude
```

Add a model in the app's **Models** panel, or through `models.add`. Refresh
discovered lists with `models.refresh`.

## Choosing a runtime

A runtime is a harness, a model, and optionally a variant (such as a reasoning
or thinking level). Pick one per role in the **Models** panel. Threads can
override each role with `thread.setRoleRuntime`; leads have their own runtime
through `thread.setLeadRuntime`, and the master orchestrator has one in
Settings (`masterRuntime`).

A **solo** thread picks its own harness, model, and thinking level in the
thread's **Models** panel, or with `thread.setSolo`.

**Auto mode** lets the orchestrator choose each task's model. It only picks from
models you have approved for that harness (`approvedByHarness` in settings).
Turn it on per thread with the **Auto mode** toggle, `/auto`, or
`thread.setAutoMode`. Approvals are scoped per harness, so enabling a model for
one harness does not enable it for another.

Variants are chosen per role, per lead, or per job, where the harness supports
them. A model a harness cannot route is not offered in the picker.

## Usage and cost

The **Token usage** panel shows tokens and cost for the thread, split between
the orchestrator and subagents, with per-turn and per-agent tables. `agenttunnel
usage` prints the same figures from a terminal. Add `--limits` to show your
subscription limits where the provider exposes them (Claude and Command Code).

The **Stats** page aggregates the same data across all projects: harness usage,
a model leaderboard, time per task, and team effectiveness. The **Harness
stats** aside panel does the same for the current thread, project, or all
projects.
