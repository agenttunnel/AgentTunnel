---
layout: default
title: Roles and harnesses
description: Roles are the jobs in a team. Harnesses are the provider CLIs that run them.
---

## Roles

A role is a job in the team: its name, its system prompt, and the harness and
model it runs on by default. The built-in roles are:

| Role | ID | Notes |
| --- | --- | --- |
| Orchestrator | `orchestrator` | The team lead. Required. |
| Planner | `planner` | Researches a sub-problem and returns an ordered plan. Does not edit files. |
| Executor | `executor` | Implements the assigned task, runs checks, and reports `CHECKS`, `CHANGED`, and `STATUS`. Required. |
| QA Tester | `tester` | Runs tests and edge cases and reports failures. Does not fix code. |
| Reviewer | `reviewer` | Reviews the diff, posts findings as review threads, and gives an approve/request-changes verdict. Required. |
| Facilitator | `facilitator` | Runs council synthesis: agreement, dissent, and one recommendation. |
| Context Manager | `context-manager` | Writes a short summary of the subagent results so far. Experimental. |
| Wildcard | `wildcard` | A custom agent the lead defines from a brief. Experimental. |

The orchestrator, executor, and reviewer are required and cannot be disabled;
the rest can be turned off with `disabledRoles`. The Context Manager and
Wildcard are usable only when `experimentalRoles` is on.

Roles are independent of harnesses: any harness can run any role. In a solo
thread no role is used; the thread's single agent runs on the harness and model
you pick for it.

## Harnesses

A **harness** is a provider CLI that runs an agent. The five built-in harnesses
are:

| Harness | Binary | Images |
| --- | --- | --- |
| OpenCode | `opencode` | yes |
| Claude | `claude` | yes |
| Codex | `codex` | yes |
| Pi | `pi` | yes |
| Command Code | `commandcode` | no |

Each harness is started in its non-interactive mode, with the prompt passed as
an argument. Agents therefore edit files and run commands in the worktree
without asking first. Use worktrees, and review the diff before you merge it.

Set a harness and model per role in the app, per thread with
`thread.setRoleRuntime`, or per job in a job template
([job templates](job-templates.html)). Harnesses that the daemon can't find are
marked unavailable. Disable one with `disabledHarnesses`.

When a newer release of an installed harness is available, the titlebar shows
an update chip. Updating restarts only the harnesses that changed.

OpenCode, Pi, and Command Code list their models through their CLI. Claude and
Codex have no usable listing, so add their models yourself. See
[Models](models.html).

A solo turn's harness receives steering between tool calls. Every built-in
harness supports it: the daemon installs a hook or extension that asks for new
steering after each tool call.
