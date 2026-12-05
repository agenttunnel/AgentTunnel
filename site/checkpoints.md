---
layout: default
title: Checkpoints and rewind
description: Every turn snapshots the worktree, so you can read the diff or rewind the conversation and files.
---

AgentTunnel captures a **checkpoint** around every turn in a thread that has a
worktree. A checkpoint is a snapshot of the worktree's files stored as an
unreachable commit in the project repository. It never appears in `git log`,
never moves a branch, and never touches your index or working tree while it is
being taken.

There is no checkpoint UI in the desktop app yet. Checkpoints and rewind are
available through the daemon RPCs below.

## What is captured

Each turn records two snapshots:

| Phase | When | What it represents |
| --- | --- | --- |
| Baseline | Before the turn's message is appended | The worktree as it was when the turn started. |
| Result | After the turn ends, including a stop or failure | The worktree as the turn left it. |

The result snapshot is taken even when a turn is cancelled. A failed snapshot
does not fail the turn: the checkpoint carries the error and the turn carries
on. Each snapshot has a 30-second budget; a slow capture is skipped.

Only tracked and untracked, non-ignored files are captured. `.git` and ignored
files (`node_modules`, `.env`, build output) are not. A thread on a project
path rather than a worktree has no file checkpoints, so it can only rewind its
conversation.

Snapshots live under `refs/agenttunnel/checkpoints/<thread>/<checkpoint>/` in
the project repo. The read model keeps the newest 200 checkpoints per thread;
the event log and the git refs keep every capture.

## RPCs

### `thread.checkpoints { threadId }`

Returns the thread's checkpoints, oldest first:

```json
[
  {
    "id": "ck_...",
    "turn": 3,
    "anchorMessageId": "msg_...",
    "files": 4,
    "additions": 120,
    "deletions": 8,
    "ready": true,
    "capturedAt": "2026-12-05T10:00:00Z"
  }
]
```

`ready` is false when the snapshot failed; `error` says why.

### `thread.checkpoint.diff { threadId, checkpointId }`

Returns the diff between the turn's baseline and result, as the same structure
the Review tab uses. It refuses with `This turn did not finish; no diff to show.`
when the result snapshot is not ready.

### `thread.rewind { threadId, toMessageId, restoreFiles }`

Rewinds the thread to a turn-opening message. The response includes the turn
index, the checkpoint it used, the safety ref, the removed prompt's text and
images (so a client can put them back in the composer), and the file restore
report:

```json
{
  "ok": true,
  "turn": 3,
  "checkpointId": "ck_...",
  "safetyRef": "refs/agenttunnel/rewind-safety/<thread>/<id>",
  "prompt": { "text": "Fix the failing test", "images": [] },
  "restoredFiles": {
    "restored": ["src/login.ts"],
    "deleted": ["src/debug.ts"],
    "truncated": false
  }
}
```

## How rewind behaves

1. **Checks first.** The daemon dry-runs the rewind through the decider before
   touching any file, so a refusal leaves everything intact. A rewind is
   refused while a turn is running, and the turn slot stays held until it ends.
2. **Targets a turn opener.** `toMessageId` must be the message that opened a
   turn: one you sent, or one the controller sent to relaunch the thread.
3. **Takes a safety snapshot.** Before restoring anything, the current tree is
   saved under `refs/agenttunnel/rewind-safety`. If the rewind then fails, the
   safety tree is put back.
4. **Restores files.** With `restoreFiles`, every tracked and untracked,
   non-ignored file is made equal to the turn's baseline: missing or different
   files are written, files added after that turn are deleted, and `.git` and
   ignored files are left alone. The report caps at 500 paths per list and sets
   `truncated`.
5. **Truncates the conversation.** Messages, turns, and checkpoints at or after
   the target turn are dropped. Usage and cost are deliberately kept: money
   already spent stays spent.

File restore needs a baseline for that turn and refuses when the worktree is
shared with another live thread. A parent with subthreads counts as sharing,
because the subthreads are still writing there. In that case rewind the
conversation only (`restoreFiles: false`), or remove the subthreads first.

## Retention

Checkpoint refs are kept until the thread is deleted with its worktree:
`thread.delete { removeWorktree: true }` drops them. Deleting a thread without
removing its worktree leaves the refs in place, so the worktree can still be
inspected. `git gc` cannot collect them while the refs exist.
