import { memo, useState, type FormEvent } from "react";
import { forgetRemote, linkRow, pairRemote, type RemoteLink } from "../lib/remoteLink";
import { REMOTE_DOT } from "../lib/remote";

/**
 * RemoteDaemon pairs this app with a daemon on another machine and shows that
 * link. It works without a daemon connection, so the splash can offer it while
 * the remote daemon is unreachable or the pairing was revoked.
 */
export const RemoteDaemon = memo(function RemoteDaemon({ link }: { link: RemoteLink }) {
  const [open, setOpen] = useState(false);
  const [relay, setRelay] = useState<string | null>(null);
  const [code, setCode] = useState("");
  const [confirm, setConfirm] = useState(false);

  const form = open || link.state === "revoked";
  // A revoked pairing is usually redone at the same relay.
  const relayValue = relay ?? link.relayUrl ?? "";
  const submit = (e: FormEvent) => {
    e.preventDefault();
    pairRemote(relayValue.trim(), code.trim());
  };
  const forget = () => {
    if (!confirm) {
      setConfirm(true);
      return;
    }
    setConfirm(false);
    forgetRemote();
  };
  const row = link.paired ? linkRow(link) : null;

  return (
    <div className="remote-item">
      {row ? (
        <div className="remote-row" title={link.detail || link.relayUrl}>
          <span className={`dot ${REMOTE_DOT[row.state]}`} aria-hidden="true" />
          <span className="remote-label">{row.label}</span>
          <span className={`remote-state ${row.state}`} role="status">
            {row.text}
          </span>
        </div>
      ) : (
        <button
          type="button"
          className="remote-row"
          aria-expanded={form}
          onClick={() => setOpen((v) => !v)}
          title="Use a daemon that runs on another machine"
        >
          <span className="dot pending" aria-hidden="true" />
          <span className="remote-label">Another computer</span>
          <span className="remote-state">{form ? "Cancel" : "Pair…"}</span>
        </button>
      )}
      {link.restart && (
        <p className="hint remote-note">Pairing removed. Quit and reopen AgentTunnel to run on this computer.</p>
      )}
      {form && (
        <form className="remote-adv-panel" onSubmit={submit}>
          <p className="hint">
            On the other machine, run <code>agenttunnel pair</code> and enter what it prints.
          </p>
          <label className="field">
            <span>Relay URL</span>
            <input
              value={relayValue}
              onChange={(e) => setRelay(e.target.value)}
              placeholder="wss://relay.example.com"
              spellCheck={false}
              autoCapitalize="off"
              disabled={link.busy}
            />
          </label>
          <label className="field">
            <span>Pairing code</span>
            <input
              value={code}
              onChange={(e) => setCode(e.target.value)}
              placeholder="XXXXX-XXXXX"
              spellCheck={false}
              autoCapitalize="characters"
              autoComplete="off"
              disabled={link.busy}
            />
          </label>
          <button type="submit" disabled={link.busy || !relayValue.trim() || !code.trim()}>
            {link.busy ? "Pairing…" : "Pair"}
          </button>
        </form>
      )}
      {link.paired && (
        <button type="button" className="remote-adv" onClick={forget} disabled={link.busy}>
          {confirm ? "Confirm: unpair this computer" : "Unpair this computer"}
        </button>
      )}
      {link.error && (
        <p className="err-text remote-err" role="alert">
          {link.error}
        </p>
      )}
    </div>
  );
});
