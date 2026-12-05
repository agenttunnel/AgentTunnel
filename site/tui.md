---
layout: default
title: Terminal UI
description: The full-screen terminal interface, on the same daemon as the desktop app.
---

`agenttunnel tui` opens a full-screen terminal interface on the same daemon.
`agenttunnel tui <thread>` opens straight into a thread.

## Keys

| Key | Does |
| --- | --- |
| `enter` | send the prompt, steer a running turn, or answer a question |
| `alt+enter` (`ctrl+j`) | new line |
| `↑` `↓` | prompt history, or the options of a question an agent asked |
| `ctrl+g` | edit the prompt in `$VISUAL` or `$EDITOR` |
| `@` | search the thread's files, then `tab` to attach a path to the turn |
| `←` `→` | move between tabs (Files, Review, PR, and so on) while the prompt is empty; with a draft they move the cursor |
| `tab` `shift+tab` | the same, from anywhere (`tab` completes a `/command` or `@` path first) |
| `pgup` `pgdn`, mouse wheel | scroll the transcript; at the top it loads older output |
| `end` on an empty prompt | follow the newest output again |
| `ctrl+k` | command palette |
| `ctrl+b` | show or hide the sidebar |
| `esc` | back to the thread list |
| `q` | quit from the thread list |

On the thread list, `/` filters, `n` starts a new thread, `s` starts a solo thread, and `r` refreshes. `←` `→` move between tabs, and `ctrl+b` shows or hides the preview of the selected thread.

### Solo threads

A solo thread runs one agent on one harness, with no orchestrator team. Solo threads wear a `◇ solo` mark in the list, the thread's title bar, and the sidebar.

- `s` on the list asks for a project, then a harness and model, and opens the new thread ready to type.
- `/solo` in a thread turns solo mode on, using the orchestrator's harness, or off if it is already on. `/solo off` turns it off, and `/solo <harness> [model]` turns it on with that runtime.
- `/solo-runtime` (or the palette's "choose the solo harness and model") walks the harness and model menus.

## Slash commands

Type `/` in the composer for the list, or `/help` for it in the transcript.

| Command | Does |
| --- | --- |
| `/new`, `/new-project` | Start a thread, or register a project. |
| `/rename <title>`, `/archive`, `/delete`, `/fork` | Manage the thread. |
| `/stop`, `/detach` | Stop the turn, or leave the thread while the turn keeps running. |
| `/btw <question>` | Ask a side question; it is not recorded and does not steer the turn. |
| `/shell <command>` | Run a shell command in the thread's project. |
| `/council <topic>` | Start a council on this thread. |
| `/solo`, `/lead`, `/role` | Set the solo runtime, a lead's runtime, or a role's runtime. |
| `/auto`, `/peer` | Toggle auto mode or the peer mailbox. |
| `/schedule`, `/unschedule` | Schedule the thread after other threads, or cancel it. |
| `/tasks`, `/mail`, `/agent` | Show the task list, peer mailbox, or an agent's logs. |
| `/dismiss`, `/read` | Dismiss the open question, or mark the thread read. |
| `/copy` | Copy the last reply to the clipboard. |
| `/edit` | Write the prompt in `$VISUAL` or `$EDITOR`. |
| `/help` | Show the command list and keys. |

A terminal that reports focus gets a notification and a bell when a turn ends,
or an agent asks a question, while you are in another window. URLs in replies
and on the PR and issue tabs are clickable in terminals that support OSC 8
links. A light terminal gets a light palette, and the desktop app's theme lends
its accent color.
