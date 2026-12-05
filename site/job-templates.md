---
layout: default
title: Job templates
description: A job template is a Markdown file that starts a thread with a task and per-role models.
---

A **job template** is a Markdown file. The body is the task. Optional YAML at
the top sets the thread name, the project, and model overrides per role:

```markdown
---
name: Fix flaky login test
project: my-project
modelConfig:
  executor:
    harness: codex
    model: gpt-5-codex
    variant: high
---

Find out why the login test fails intermittently and fix it.
```

The front matter is optional, but it must start on line 1 with `---` and close
on a line that is exactly `---`. The body is required and is used verbatim as
the first turn's text.

| Key | Meaning |
| --- | --- |
| `name` | The thread title. Defaults to the file name without its extension. |
| `project` | A project name, id, or path. Defaults to `.`, the current directory. |
| `modelConfig` | Runtime overrides per role: `{ harness, model, variant }`. Any field may be omitted. |

Only `orchestrator`, `planner`, `executor`, `tester`, and `reviewer` are accepted
in `modelConfig`. The experimental and council roles (`context-manager`,
`wildcard`, `facilitator`) are refused. Unknown top-level keys are an error, so
a typo does not pass silently.

```sh
agenttunnel template refactor-auth.md      # write a commented starter file
agenttunnel run refactor-auth.md           # start it as a background thread
agenttunnel run refactor-auth.md -f        # start it and follow the output
agenttunnel run refactor-auth.md --json --wait --timeout 1h
```

`run` accepts a name without the extension and looks in the current directory
for `<name>`, `<name>.md`, or `<name>.agenttunnel.md`. `--wait` blocks until the
turn ends and requires `--json`; `--timeout` (default 30m, `0` for no limit) is
valid only with `--wait`. `--json` and `--follow` cannot be combined.
