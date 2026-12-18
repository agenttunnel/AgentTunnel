---
layout: default
title: Remote access
description: Run AgentTunnel on an always-on machine such as a Raspberry Pi, and drive it from a laptop or phone.
---


By default `atd` listens on `127.0.0.1` only, and its pairing URL carries the token. There are two ways to reach a daemon from elsewhere.

## Bind to the network

`atd --host 0.0.0.0 --token <secret>` listens on the network. When the daemon is not on loopback, it doesn't print the token in its log. Clients send the token as an `Authorization: Bearer` header. Use this only on a network you trust, or behind TLS.

## Relay

The relay lets a phone or another computer reach a daemon that has no inbound port:

- `atrelay` is a self-hosted relay. Run it on a host you control. The relay operator can read the traffic it routes, so don't use someone else's relay.
- The daemon only dials out, and the relay is **off by default**. In the desktop app, open **Remote** in the sidebar footer and enter your relay's URL. Or start `atd` with `--relay wss://your-relay.example`.
- Plain `ws://` is accepted only for loopback and private addresses. For the internet, put `atrelay` behind a TLS proxy and use `wss://`.

```sh
atrelay --listen 127.0.0.1:7777                # loopback, for testing
atrelay --listen 0.0.0.0:7777                  # the LAN; prints the URL to use
```

## Use a daemon on another computer

The desktop app can drive a daemon that runs elsewhere, such as a Raspberry Pi in the office. Projects, worktrees, agents, and provider logins stay on that machine. Your laptop only shows them, so agents keep working when you close it.

1. Run `atrelay` on a host both machines can reach, behind TLS.
2. On the machine with the daemon, run `agenttunnel pair --relay wss://your-relay.example`. It prints the relay URL and a code that works once, for five minutes.
3. On the laptop, open **Remote** in the sidebar footer, choose **Another computer**, and enter both.

The app switches to the remote daemon and returns to it on every start. If the remote daemon goes offline, the window says so and reconnects when it is back.

- **Unpair** from the laptop with **Unpair this computer**. To revoke a laptop or phone you no longer have, run `agenttunnel devices list` and then `agenttunnel devices unpair <clientId>` (or `--all`) on the daemon's machine.
- **Add project** browses the remote machine's folders. `agenttunnel-desktop <dir>` is refused while paired, because the folder is on the wrong machine.
- Pairing other devices and linking WhatsApp are only possible on the daemon's own machine.
- The pairing token is stored in `~/.agenttunnel/remote.json`, readable only by you.
- A remote window reads replies up to 64 MiB, such as a very long thread history. Larger replies show an error.

### Raspberry Pi

Use a 64-bit Raspberry Pi OS. Releases do not include a Linux arm64 build yet, so build the binaries with Go on the Pi or cross-compile them:

```sh
cd agenttunnel
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o pi/ ./cmd/atd ./cmd/agenttunnel
```

Copy both to `~/.local/bin` on the Pi, install and sign in to your provider CLIs there, then:

```sh
agenttunnel daemon install          # run atd as a service
sudo loginctl enable-linger $USER   # start it at boot, without a login
agenttunnel pair --relay wss://your-relay.example
```

## Phone app

The phone app lives in `agenttunnel/mobile`. It is an Expo app that you build from source. There are no published store builds yet.

See [`docs/relay-protocol.md`](https://github.com/agenttunnel/AgentTunnel/blob/main/agenttunnel/docs/relay-protocol.md) for the wire protocol.
