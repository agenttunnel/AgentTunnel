---
layout: default
title: Remote access
description: Run AgentTunnel on an always-on machine such as a Raspberry Pi, and drive it from a laptop or phone.
---


By default `atd` listens on `127.0.0.1` only, and its pairing URL carries the token. There are two ways to reach a daemon from elsewhere: bind it to the network, or relay through `atrelay`. Bound to the network, a terminal drives it with saved remote profiles; the relay adds the desktop app and a phone.

## Bind to the network

`atd --host 0.0.0.0` (or a specific interface's address) listens on the network instead of loopback. When the daemon is not on loopback, it serves no web UI and does not print the token in its log: clients send it as an `Authorization: Bearer` header.

The token lives in `<state>/daemon.token` on the machine running the daemon — `~/.agenttunnel/daemon.token` by default, readable only by that user. It is generated once and reused on every restart, so clients that saved it keep working across reboots. Delete the file to rotate the token, then re-add your remote profiles. A `--token` you pass yourself is per-run instead and never touches the file.

The connection is plaintext WebSocket, so treat it like any other LAN service: keep it on a network you trust, use [Tailscale](https://tailscale.com) or a VPN for remote access, or put atd behind a TLS reverse proxy and save the profile with the `wss://` URL.

## Drive a daemon from the terminal

A saved remote profile remembers a daemon's address and token, so from any terminal you can drive a daemon that runs on another machine — a home server, a box at the office — exactly like the local one. Projects, worktrees, agents, and provider logins stay on that machine.

On your machine:

```sh
# once: save the daemon. The token is the remote's daemon.token file.
ssh pi 'cat ~/.agenttunnel/daemon.token' | agenttunnel remote add pi ws://pi.local:7331/ws

agenttunnel remote ping pi          # reachable, and the token is accepted
agenttunnel --profile pi ps         # every command works against the remote
agenttunnel --profile pi tui       # the full terminal UI, too
```

The token is piped on stdin so it never lands on your shell history; `--token <t>` works as well. Profiles live in `~/.agenttunnel/remotes.json`, readable only by you, and a profile never auto-starts a daemon: when the remote is down, commands say so (`remote ping` makes a good setup-script gate). Replace a changed token with `remote add` under the same name, and drop a machine with `remote rm`.

On a trusted network this is all you need — no relay. For the desktop app, or to reach the daemon from anywhere without opening a port, read on.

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

A Pi is a good always-on home for a daemon: agents keep running with your laptop closed, and the terminal profiles above drive it from anywhere on your LAN.

Use a 64-bit Raspberry Pi OS (Pi 4 or 5; agents are light on the Pi itself since the provider CLIs call out to their APIs, but a Pi 3 struggles with the worktrees). Releases do not include a Linux arm64 build yet, so build the binaries with Go on the Pi or cross-compile them from another machine:

```sh
cd agenttunnel
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o pi/ ./cmd/atd ./cmd/agenttunnel
```

Copy both to `~/.local/bin` on the Pi, then:

```sh
# on the Pi
agenttunnel daemon install          # run atd as a systemd service, from login
sudo loginctl enable-linger $USER   # start it at boot, before any login
```

Install and sign in to your provider CLIs on the Pi — they run there, so their logins stay there.

Next, decide how the daemon listens:

- **Terminal from your LAN** — the simple path. The service binds loopback on a random port by default, so override it to listen on the network at a fixed port:

  ```sh
  mkdir -p ~/.config/systemd/user/agenttunnel-atd.service.d
  printf '%s\n' \
    '[Service]' \
    'ExecStart=' \
    'ExecStart=%h/.local/bin/atd --host 0.0.0.0 --port 7331 --home-dir %h/.agenttunnel --log-file %h/.agenttunnel/atd.log' \
    > ~/.config/systemd/user/agenttunnel-atd.service.d/bind.conf
  systemctl --user daemon-reload
  systemctl --user restart agenttunnel-atd
  ```

  (`%h` expands to your home; adjust the atd path if it lives elsewhere. Allow port 7331 through if you run a firewall.) Then on your machine:

  ```sh
  ssh pi 'cat ~/.agenttunnel/daemon.token' | agenttunnel remote add pi ws://pi.local:7331/ws
  agenttunnel remote ping pi && agenttunnel --profile pi tui
  ```

  Reboot the Pi any time: the token is stable, so the profile keeps working.
- **Desktop app, or off-LAN access** — pair through a relay instead. Run `atrelay` on a host both machines can reach, then on the Pi:

  ```sh
  agenttunnel pair --relay wss://your-relay.example
  ```

  Pair the laptop as described above. Use this from outside your LAN, or when you want the desktop app rather than a terminal; the two can coexist on the same daemon.

Whichever you pick, keep the Pi's OS and the agenttunnel binaries updated (`atd update` on the Pi).

## Phone app

The phone app lives in `agenttunnel/mobile`. It is an Expo app that you build from source. There are no published store builds yet.

See [`docs/relay-protocol.md`](https://github.com/agenttunnel/AgentTunnel/blob/main/agenttunnel/docs/relay-protocol.md) for the wire protocol.
