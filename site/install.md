---
layout: default
title: Install
description: Install AgentTunnel on macOS, Linux, or Windows, or build it from source.
---

## macOS

Download `AgentTunnel-darwin-arm64.dmg` (Apple Silicon) or `AgentTunnel-darwin-amd64.dmg` (Intel) from the [releases page](https://github.com/agenttunnel/AgentTunnel/releases), open it, and drag AgentTunnel into Applications.

The builds are unsigned, so the installer below is the easier route. It clears Gatekeeper quarantine for you.

## Installer

On macOS, Linux, and Windows, run:

```sh
curl -fsSL https://github.com/agenttunnel/AgentTunnel/releases/latest/download/install-agenttunnel-go.sh | sh
```

Run from a terminal, it is a guided setup: it checks for agent CLIs, git, and `gh`, asks what to set up (app, always-on service, `PATH`), and confirms before changing anything. Pass `--yes` (`| sh -s -- --yes`) to accept the defaults without prompts. Without a terminal, under CI, or in an agent session it asks nothing and leaves your shell config alone.

The installer:

- puts `AgentTunnel.app` in `~/Applications` (macOS),
- puts `atd`, `agenttunnel`, and `agenttunnel-desktop` in `~/.local/bin`,
- registers `atd` as an always-on service (launchd, `systemd --user`, or Task Scheduler) so the daemon runs from login. That daemon owns the [⌥T launcher](desktop-app.html): on macOS it holds the shortcut itself, so ⌥T opens the launcher from any app even with the desktop app closed. An older install's launcher login item is removed.

If `~/.local/bin` is not on your `PATH`, the guided setup offers to add it to your shell config. Otherwise add it yourself.

### Installer options

| Variable | Effect |
| --- | --- |
| `AGENTTUNNEL_NO_SERVICE=1` | skip the always-on service |
| `AGENTTUNNEL_NONINTERACTIVE=1` | never prompt |
| `AGENTTUNNEL_INSTALL_DIR` | install the binaries somewhere other than `~/.local/bin` |
| `AGENTTUNNEL_APP_DIR` | install the app somewhere other than `~/Applications` |
| `AGENTTUNNEL_VERSION=vX.Y.Z` | pin a release. Use `main-<sha>` for a prerelease. |

Re-running the installer restarts the service on the new `atd`. Quitting the desktop app with ⌘Q leaves the daemon — and ⌥T — running. Without the service (on Linux and Windows, where `atd` does not hold the key), ⌥T works only while the app is open.

## Linux desktop dependencies

The desktop app needs GTK 4 and WebKitGTK 6.0 at runtime. On Debian or Ubuntu, install `libgtk-4-1` and `libwebkitgtk-6.0-4`. `atd` has no GUI dependencies.

## Build from source

Build from source with Go (see `agenttunnel/go.mod`) and Node for the desktop frontend.

```sh
git clone https://github.com/agenttunnel/AgentTunnel.git
cd AgentTunnel/agenttunnel
go build ./...
./desktop/build.sh          # desktop app: frontend, then the linked binary in desktop/bin/
```

## Updates

- Tagged releases (`vX.Y.Z`) are the stable builds. The installer and `releases/latest` use them.
- Every merge to `main` publishes a prerelease named `main-<short sha>`.
- The desktop app shows an **Update** button in the titlebar when a newer release exists. Restart after updating.
- `atd update --check` reports whether a newer daemon build is available. `atd update` installs it after a prompt. A daemon that is already running keeps its old build until it restarts.
- Re-running the installer also updates everything to the latest tagged release.

## Uninstall

Run the installer with `--uninstall`. It stops and removes the always-on service and the login item, then removes the app and commands. Your threads and settings in `~/.agenttunnel` are kept. See [Configuration](configuration.html) for what that directory holds.
