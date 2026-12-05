---
layout: default
title: Integrations
description: Web client, pull requests and issues, and WhatsApp updates.
---

## Web client

`agenttunnel web [dir]` serves the web UI on `127.0.0.1`, and opens it in your browser. It prefers port 7878 and uses another free port if that one is taken. If a daemon is already running, the web UI attaches to it. Otherwise it starts one for the session. The web UI listens on loopback only. It ships a PWA manifest, so a supported browser can install it as an app.

A daemon on loopback serves the same page at its own address, so `atd`'s pairing URL opens the app directly and the launcher's **Open in the browser** needs no extra process. The page's connection handoff carries the daemon token, so it is answered on loopback only.

The web client supports deep links (`/threads/<id>?tab=chat`), Back and Forward, and browser notifications. It reaches the daemon through the same WebSocket API as the desktop app.

## Pull requests and issues

The **Pull request** panel and the `pr.*` and `issues.list` RPCs use your installed `gh` (GitHub) or `glab` (GitLab) CLI. They are not available unless that CLI is installed and signed in. The panel is read-only: it shows the PR or MR, its checks, review, and comments. The `pr.*` RPCs also expose commit, push, pull, create, ready, and merge for clients that drive them.

## WhatsApp

AgentTunnel can post workflow updates to WhatsApp. Link it with:

```sh
agenttunnel whatsapp connect
```

This shows a QR code in the terminal to scan from WhatsApp. Without configuration, the daemon links as a companion device and keeps its session in the state directory. To use the WhatsApp Cloud API instead, set `AT_WHATSAPP_TOKEN`, `AT_WHATSAPP_PHONE_NUMBER_ID`, and `AT_WHATSAPP_TO`. See [Configuration](configuration.html#environment-variables).

