---
layout: default
title: Worktrees
description: Each top-level thread in a git project runs in its own worktree, so agents never edit your checkout.
---

Each top-level thread in a git project gets its own **git worktree**: a separate
checkout on a new branch, cut from the repository's default branch. Agents work
there, so your own checkout is never switched or edited by an agent.

## Naming and location

- The directory is a sibling of the repository: `<repo>.worktrees/<slug>-<id8>`.
- The branch is `agenttunnel/<slug>-<id8>`.
- `<slug>` is the thread title, lowercased, with non-alphanumerics collapsed to
  dashes and capped at 40 characters. `<id8>` is the first eight characters of
  the thread id after its `th_` prefix. A collision gets `-2`, `-3`, and so on.
- The base is `origin/HEAD` when it resolves, otherwise `main`, then `master`.
  The base name is recorded on the worktree.
- Only the repository root gets a worktree. Running from a subdirectory of a
  repository, or from a non-git project, keeps agents in the project directory.

A worktree is created on the thread's first turn. A client can also cut one
eagerly with `worktree.create { threadId }`, or `thread.create { worktree: true }`.

Files that git ignores (`node_modules`, `.env`, build output) are not in a new
worktree. Run your project's setup step in it before agents need those files.

## Subthreads

A subthread does not get its own worktree. It inherits the parent's path and
branch, and writes alongside the parent. It cannot cut or detach a worktree of
its own.

## If a worktree disappears

The turn-start check repairs the common cases before an agent runs:

- A top-level thread whose directory was deleted gets a fresh worktree cut from
  the recorded base, and its recorded ref is replaced in one step. If that
  fails, the old ref stays and the next turn retries.
- A subthread whose shared directory was deleted re-attaches to the parent's
  live worktree. If the parent has none, the subthread's turn fails and names
  the parent.

A turn in a git project does not run without a live worktree.

## Managing worktrees

The **Worktrees** page lists every project's checkouts with live git facts:
whether the directory is missing, dirty, ahead, or behind, and the state of its
pull request when there is one. Filters narrow the list to **Ready to prune**,
**With changes**, or **Missing**.

| RPC | Does |
| --- | --- |
| `worktree.list { projectId }` | List a project's worktrees with their git and PR state. |
| `worktree.create { threadId }` | Cut a thread's worktree now. Refuses a thread that already has one, and refuses a subthread. |
| `worktree.remove { projectId, path, force }` | Remove a checkout. Refused while a thread that works there is running; refused when dirty unless `force`. |
| `worktree.prune { projectId }` | Run `git worktree prune` to drop admin records for directories deleted by hand. It does not touch branches or files. |

A scheduled merge cleanup marks a worktree **Merged · ready to prune** when its
pull request merged and the checkout is clean. The app offers a daily prompt to
prune those. Pruning removes the checkout only: the branch and the pull request
stay on the forge.

Removing a worktree detaches every thread that owned it. The branch is deleted
with `git branch -d`, which refuses unmerged work, so unmerged commits are kept.
`thread.delete { removeWorktree: true }` goes through the same checks and also
drops the thread's checkpoint refs. Deleting a thread without removing its
worktree leaves the checkout and the checkpoint refs in place.

A dirty worktree needs force, whether you remove it directly or by deleting its
thread. Worktree removal never deletes your own checkout; paths AgentTunnel did
not create are refused.
