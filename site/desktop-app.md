---
layout: default
title: Desktop app
description: The desktop app embeds the daemon and is the main way to use AgentTunnel.
---


The desktop app embeds the daemon. Its window has three areas:

- **Sidebar**: projects and their threads. `/` jumps to the thread filter.
- **Center**: the open thread. Switch tabs with `Alt`+digit (`Option`+digit on macOS):

  | Key | Tab | Shows |
  | --- | --- | --- |
  | `Alt+1` | Chat | the transcript and composer |
  | `Alt+2` | Review | the worktree diff and review comments |
  | `Alt+3` | Files | the thread's worktree files |
  | `Alt+4` | Graph | agents, spawn links, and messages between them |
  | `Alt+5` | P2P | messages between agents ("Agent messages") |
  | `Alt+6` | Board | the project's threads, in columns |

- **Aside** (right side): pinned **Agents** and **Token usage**, plus optional panels for Context, Inherited context, Diff, Pull request, Harness stats, Models, and Council.

Project-level pages sit above the threads: **Projects**, **Orchestrator** (the master chat), **Worktrees**, and **Stats**. `Ctrl+K` (`Cmd+K` on macOS) or `Ctrl+P` opens the command palette. `Ctrl+S` (`Cmd+S`) toggles compact mode on the thread screen.

## Launcher

Press **⌥T** (`Alt+T` off macOS) from any app to open a Raycast-style launcher over whatever you are doing. It is a floating panel, so it opens over the current app and closes when it loses focus.

- Type a prompt to start a thread in the project you used last; other projects are listed below it. Or type to find an existing thread.
- With nothing typed, threads are ordered by urgency: **needs you**, then **done**, then **working**.
- Inside a thread you can read the latest reply, answer an agent's questions, reply, steer a running turn, stop it (`Cmd+.`), or open the thread in the main window (`Cmd+O` / `Cmd+Enter`).

The launcher is a normal client, so it shows the same threads as the window, whether the app runs its own daemon or attaches to one (for example a headless `atd`). The installer adds a login item that starts the app hidden so ⌥T works without the window; see [Install](install.html).

