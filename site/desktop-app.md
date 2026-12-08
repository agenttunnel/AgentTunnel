---
layout: default
title: Desktop app
description: The desktop app embeds the daemon and is the main way to use AgentTunnel.
---

The desktop app embeds the daemon, or attaches to one that is already running.
Its window has three areas:

- **Sidebar**: projects and their threads. `/` focuses the thread filter.
- **Center**: the open thread, or a project-level page.
- **Aside** (right): pinned **Agents** and **Token usage**, plus optional panels
  you add with `+`. Each panel has a single-letter shortcut.

Panels resize by dragging their edge. `Ctrl+S` (`Cmd+S` on macOS) toggles compact
mode on a thread; `/compact` hides the side panes and top bar too.

## Launcher

Press **⌥T** (`Alt+T` off macOS) from any app to open a Raycast-style launcher
over whatever you are doing. It is a floating panel, so it opens over the
current app and closes when it loses focus.

- Type a prompt to start a thread in the project you used last; other projects
  are listed below it. Or type to find an existing thread.
- With nothing typed, threads are ordered by urgency: **needs you**, then
  **done**, then **working**. A row shows the thread's status, its project, and
  how long it has been quiet.
- The preview beside the list shows the highlighted thread at a glance: its
  branch and age, how many agents are running, done and failed, the plan
  checklist, the team roster, and the newest reply. Narrow the window and the
  preview steps aside for the list.
- Inside a thread you can read the latest reply, answer an agent's questions,
  reply, steer a running turn, stop it (`Cmd+.`), open the thread in the main
  window (`Cmd+O`), or open it in the browser (`Shift+Cmd+O`).

The launcher is a normal client, so it shows the same threads as the window,
whether the app runs its own daemon or attaches to one (for example a headless
`atd`).

The always-on `atd` owns ⌥T, so the shortcut works with the desktop app closed:
a press asks a running app to show its panel, or starts the app for that one
press and quits it when the panel closes. Only one process holds the key — the
daemon when it runs, otherwise an app hosting its own daemon. See
[Install](install.html).

**Open in the browser** goes to the daemon's own address, which serves the same
web UI a browser gets from `agenttunnel web`. It is available whenever the
daemon hosts a page: a desktop-owned daemon, or an `atd` on loopback.

## Thread tabs

Switch tabs with `Alt`+digit (`Option`+digit on macOS):

| Key | Tab | Shows |
| --- | --- | --- |
| `Alt+1` | Chat | The transcript and composer. |
| `Alt+2` | Review | The worktree diff and review comments. |
| `Alt+3` | Files | The thread's worktree files, with an editor. |
| `Alt+4` | Graph | Agents, spawn links, message arcs, and replay controls. |
| `Alt+5` | P2P | The agents' message conversation. |
| `Alt+6` | Board | The thread's task board and plan checklist. |

A Markdown link in chat opens a **document** tab beside these, with the file's
name as its label. Close it with `×`.

## Project and app pages

| Page | What it is |
| --- | --- |
| Projects | The project grid. Add a folder, remove a project, open a project. |
| Inherited | The context every agent receives, editable beside the rendered form, plus the **suggested improvements to the AgentTunnel harness** orchestrators append to. |
| Project screen | A project's threads in **List** or **Board** view, with search, `New draft`, `New thread`, and **Clean up**. |
| Orchestrator | The master chat: work across projects in one conversation. |
| Worktrees | Every project's checkouts, with filters and pruning. See [Worktrees](worktrees.html). |
| Deliverables | Each thread's per-turn markdown output, grouped by the thread that issued it, newest first. Select one to read it; **Open thread** returns you to the thread. |
| Stats | Harness usage, model leaderboard, time per task, and team effectiveness. |
| All threads | An overlay of every thread, grouped by **Needs you**, **Running**, **Finished, not seen yet**, and **Quiet**. `Alt+Tab` opens it and cycles rows. |

The project **Board** view groups threads into **Draft**, **Scheduled**,
**Running**, **Uncommitted**, **Ready to merge**, **In review**, **Idle**, and
**Archived**, plus a GitLab **Issues** column when `glab` is available. Select
cards with `Cmd`/`Ctrl` or `Shift` to archive or delete them together.

## The composer

- **`@`** searches the thread's files and folders and attaches a path to the
  turn. The menu shows up to 50 matches; a turn takes up to 20 attachments.
- **`/`** lists thread commands. Type `/help` for the full reference.
- **Images** paste or drop into the composer. PNG, JPEG, WebP, and GIF are
  accepted, up to 8 images per turn, 8 MiB each, 32 MiB total.
- **Long pastes** collapse to a `[Pasted text #N +M lines]` token instead of
  filling the composer.
- **Hold `Cmd+T`** (`Ctrl+T` on Windows/Linux) to dictate. Releasing inserts the
  transcript. The app asks the operating system for speech recognition, so this
  may not be available on every setup.
- **`!command`** runs a shell command in the thread's project instead of
  sending a prompt. It is refused while a turn is running.
- **`↑`** on the first line recalls the previous prompt; **`↓`** moves forward
  and restores your draft.

While a turn runs, the send button has two modes. **Steer running turn** sends
the message into the turn and the lead reads it on its next pass. **Queue next**
holds it and starts a new turn when this one ends. Both are available from the
composer's mode switch.

`/btw <question>` opens a side question beside the chat. The exchange is not
recorded and does not steer the turn.

### Slash commands

| Command | Does |
| --- | --- |
| `/chat` `/review` `/files` `/graph` `/p2p` `/board` | Open a center tab. |
| `/agents` `/usage` `/context` `/inherited` `/diff` `/pr` `/stats` `/models` `/council` | Open an aside panel. |
| `/btw <question>` | Ask a side question. |
| `/auto` | Toggle auto mode for the thread. |
| `/peers` | Toggle agent-to-agent messages. |
| `/stop` | Stop the running turn. |
| `/new` | Start a new thread in the project. |
| `/compact` | Hide the side panes and top bar. |
| `/vim` | Toggle Vimium-style keys: `f` hints, `j`/`k` scroll, `g`/`G`, `Ctrl+D`/`Ctrl+U`. |
| `/defaults` | Save this view as the default for new threads. |
| `/settings` | Open settings. |
| `/help` | Show every key, command, and panel. |

## Review and pull requests

The **Review** tab shows the worktree diff with additions and deletions per
file. Click a file to jump to it; large diffs stay folded until you ask for
them. Drag across lines, or `Shift`-click, to select a range on one side of a
file and leave a comment. Pending comments are listed in the Review comments
panel and sent together with **Submit review**, which starts a review turn.
Submission is refused while a turn is running, and refused in solo mode.

Reviewers can also open their own threads on a line range with `tool
review-comment`; executors answer in place and can resolve or reopen them.
Resolved threads collapse.

The **Pull request** panel shows the PR or MR opened from the thread's branch:
state, checks or pipeline, review, comments, and reviewers. It is read-only;
the `pr.*` RPCs expose commit, push, pull, create, ready, and merge for clients
that want to act. The panel needs `gh` or `glab` installed and signed in.

## Files and the task board

The **Files** tab is a lazy file tree and editor scoped to the thread's
worktree. `Cmd`/`Ctrl+S` saves, **Revert** discards unsaved edits, and the
header shows `● unsaved`. The tree, open file, and scroll position are
remembered per thread.

The thread's **Board** tab shows the lead's **Plan** checklist and the task
cards in **To do**, **In progress**, **Done**, and **Failed**. It updates live
as agents report progress.

## Graph and replay

The **Graph** tab draws the spawn tree, dependency edges, and peer-message arcs.
Nodes are tinted by harness, show their model, and show their token count.
Selecting a node lights its links; the Agents panel shows its details. Drag
nodes apart; drop one onto another to group them and send the group a question.

Playback can replay any turn: **Live**, play/pause, a turn selector, previous and
next markers, a scrubber with typed markers (`Turn start`, `Steering queued`,
`Steering injected`, `Spawn`, `Message A → B`, status changes), and 1×, 2×, and
4× speeds. **Fit** and **Reset layout** manage the view.

## Keyboard reference

| Key | Does |
| --- | --- |
| `Cmd/Ctrl+K`, `Cmd/Ctrl+P` | Command palette. `>` shows commands, `@` shows places. |
| `Alt/Option+1…6` | Switch center tabs. |
| `Alt/Option+Tab` | Open All threads; press again to cycle. |
| `Cmd/Ctrl+S` | Compact mode on a thread; saves in the file editor. |
| `Cmd/Ctrl+Z`, `Cmd/Ctrl+Shift+Z` | Undo, redo. |
| `Cmd/Ctrl+T` (hold) | Dictate. |
| `A` `U` `C` `M` `D` `P` `H` `L` `O` | Toggle an aside panel when not typing. |
| `F` | Open the Files tab (off while `/vim` is on). |
| `/` | Focus the thread filter, or open slash commands in the composer. |
| `1`–`9`, `Enter` | Pick and send an answer to an agent's question. |
| `Esc` | Close the open overlay, sheet, drawer, or side question. |

**Undo/redo** covers renaming, archiving and restoring, and toggling auto mode
and peer messaging. It does not cover deleting a thread, sending prompts,
changing settings, or worktree actions. The history holds 50 steps and is
cleared when the window reloads.

## Appearance and notifications

Settings → **Appearance** offers ten themes: **Warp** (the default), **Matte
Black**, **T3 Chat**, **Nord**, **Rosé Pine**, **Tokyo Night**, **Gruvbox
Dark**, **Dracula**, **Solarized Light**, and **Catppuccin Latte**. The theme
applies to the whole app and is saved per viewer.

Solo threads take an identity color derived from their id, so the same thread
keeps its color across restarts and clients. Graph nodes and agent avatars use
the harness tint.

When a turn finishes or an agent asks a question while you are elsewhere, the
app updates the tab title and dock badge, and can raise a desktop notification.
The web client can use browser notifications instead. Click a notification to
open its thread.

## Master orchestrator

The **Orchestrator** page is a chat that works across projects. It has a history
rail, a runtime picker (`Runs on`), and a **Reporter** toggle that sends its
status summary to WhatsApp whenever the connection is established.

The master can start a thread in a project, send a message to a thread, stop,
rename, or delete a thread, and read a thread's state. Started threads open in
the app and show an **Orchestrator** badge. Set its default harness and model in
Settings → **Master orchestrator**; a thread's own leads can still override
their runtime.

## Settings

The settings sheet covers **Appearance**, **New thread defaults**, **Desktop**
(keep the daemon running after the window closes), **Notifications** (web),
**Environment** (fallback working directory, auto mode, approved models, stale
timeout), **Harnesses**, **Master orchestrator**, **Dependencies** (the `gh` and
`glab` CLI versions), **Roles** (per-role runtime and experimental roles), and
**About**.

The sidebar footer has **Usage** (subscription limits) and **Remote** (relay
URL, phone pairing, WhatsApp). See [Remote access](remote-access.html).
