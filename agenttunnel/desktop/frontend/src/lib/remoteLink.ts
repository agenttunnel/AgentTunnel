// The desktop shell's link to a daemon on another machine (desktop/remote.go).
// The shell owns the pairing and the connection; a page asks for its state and
// sends the form. Outside the shell there is no link, and nothing here runs.

import { useEffect, useState } from "react";
import { Events } from "@wailsio/runtime";
import { inDesktopShell } from "./rpc";
import type { RemoteState } from "./remote";

export type LinkState = "attaching" | "live" | "offline" | "reconnecting" | "revoked";

export type RemoteLink = {
  paired: boolean;
  /** The daemon's label at the relay. */
  name?: string;
  relayUrl?: string;
  state?: LinkState;
  detail?: string;
  /** A pairing is being redeemed or forgotten. */
  busy?: boolean;
  error?: string;
  /** The app started remote, so it must be reopened to run on this computer. */
  restart?: boolean;
};

/** useRemoteLink follows the shell's link; null until it answers, and always
 * null outside the shell. */
export function useRemoteLink(): RemoteLink | null {
  const [link, setLink] = useState<RemoteLink | null>(null);
  useEffect(() => {
    if (!inDesktopShell()) return;
    const off = Events.On("at:remote-state", (event: { data: RemoteLink }) => setLink(event.data));
    void Events.Emit("at:remote-request", null);
    return () => off();
  }, []);
  return link;
}

export function pairRemote(relay: string, code: string): void {
  void Events.Emit("at:remote-pair", { relay, code });
}

export function forgetRemote(): void {
  void Events.Emit("at:remote-forget", null);
}

/** linkRow is the link as a row of the Remote section shows it. */
export function linkRow(link: RemoteLink): { label: string; state: RemoteState; text: string } {
  const label = link.name || "Remote daemon";
  switch (link.state) {
    case "live":
      return { label, state: "connected", text: "Connected" };
    case "offline":
      return { label, state: "connecting", text: "Daemon offline" };
    case "revoked":
      return { label, state: "error", text: "Unpaired" };
    case "reconnecting":
      return { label, state: "connecting", text: "Reconnecting…" };
    default:
      return { label, state: "connecting", text: "Connecting…" };
  }
}

/** linkDownText says why a window lost its daemon. */
export function linkDownText(link: RemoteLink | null): string {
  if (!link?.paired) return "Reconnecting to the daemon. Live output is paused until it returns.";
  const name = link.name || "The remote daemon";
  switch (link.state) {
    case "offline":
      return `${name} is not connected to the relay. Live output is paused until it returns.`;
    case "revoked":
      return "This computer was unpaired. Pair it again to continue.";
    default:
      return `Reconnecting to ${link.name || "the remote daemon"}. Live output is paused until it returns.`;
  }
}
