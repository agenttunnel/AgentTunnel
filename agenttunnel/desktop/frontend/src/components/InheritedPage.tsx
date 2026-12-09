import { memo, useCallback, useEffect, useRef, useState } from "react";
import type { Rpc } from "../lib/rpc";
import type { HistoryEntry } from "../lib/history";
import { inheritedDiff, inheritedRuleEntry, inheritedSaveEntry } from "../lib/inheritedHistory";
import { Markdown } from "./Markdown";

/** The environment's cross-project memory: guide, learnings log, rules, and the
 * harness-improvement ledger. */
export type InheritedView = {
  dir: string;
  guide: string;
  log: string;
  /** Suggestions about the harness itself, appended by orchestrators. */
  improvements: string;
  rules: { name: string; body: string }[] | null;
  rendered: string;
};

type Drafts = { guide: string; log: string; improvements: string };

const emptyDrafts: Drafts = { guide: "", log: "", improvements: "" };

/**
 * InheritedPage is the environment-wide view of the context every agent
 * inherits. Read is the rendered form agents actually receive; Edit covers each
 * source file. It loads on mount and on refresh; agents append mid-turn, so the
 * page never polls.
 */
export const InheritedPage = memo(function InheritedPage({
  rpc,
  record,
}: {
  rpc: Rpc | null;
  /** Adds a change to the app's undo history. */
  record: (entry: HistoryEntry) => void;
}) {
  const [view, setView] = useState<InheritedView | null>(null);
  const [drafts, setDrafts] = useState<Drafts>(emptyDrafts);
  const [rules, setRules] = useState<{ name: string; body: string }[]>([]);
  const [dirty, setDirty] = useState(false);
  const [newRuleName, setNewRuleName] = useState("");
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  const savedTimer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(savedTimer.current), []);

  const load = useCallback(async () => {
    if (!rpc) return;
    setLoading(true);
    setError(null);
    try {
      const next = await rpc.call<InheritedView>("context.inherited.get");
      setView(next);
      setDrafts({ guide: next.guide, log: next.log, improvements: next.improvements });
      setRules(next.rules ?? []);
      setDirty(false);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  }, [rpc]);

  useEffect(() => {
    load();
  }, [load]);

  const edit = (field: keyof Drafts, value: string) => {
    setDrafts((prev) => ({ ...prev, [field]: value }));
    setDirty(true);
  };

  const call = (method: string, params: object) =>
    rpc ? rpc.call(method, params).then(() => undefined) : Promise.reject(new Error("Not connected to the daemon"));

  const save = async () => {
    if (!rpc || !view) return;
    const { from, to, changed } = inheritedDiff(view, drafts);
    setSaving(true);
    setError(null);
    try {
      if (changed) {
        await rpc.call("context.inherited.save", to);
        record(inheritedSaveEntry(call, from, to));
      }
      setDirty(false);
      setSaved(true);
      window.clearTimeout(savedTimer.current);
      savedTimer.current = window.setTimeout(() => setSaved(false), 1600);
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  };

  const saveRule = async (name: string, body: string) => {
    if (!rpc) return;
    const before = rules.find((r) => r.name === name)?.body ?? null;
    try {
      await rpc.call("context.inherited.rule.save", { name, body });
      if (before !== body) record(inheritedRuleEntry(call, name, before, body));
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const deleteRule = async (name: string) => {
    if (!rpc) return;
    const before = rules.find((r) => r.name === name)?.body ?? null;
    try {
      await rpc.call("context.inherited.rule.delete", { name });
      if (before !== null) record(inheritedRuleEntry(call, name, before, null));
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  return (
    <div className="inh-page">
      <div className="inh-top">
        <span className="inh-path" title={view?.dir}>
          {view?.dir ?? ""}
        </span>
        {saved && <span className="inh-saved">Saved</span>}
        <button className="inh-refresh" onClick={load} disabled={loading}>
          {loading ? "Refreshing…" : "Refresh"}
        </button>
        <button className="primary" onClick={save} disabled={!dirty || saving}>
          {saving ? "Saving…" : "Save changes"}
        </button>
      </div>

      {error && <p className="hint err-text">{error}</p>}
      {!view && !error && <p className="hint">Loading inherited context…</p>}

      {view && (
        <div className="inh-columns">
          <section className="inh-panel">
            <header className="inh-panel-head">
              <h3>What agents receive</h3>
              <span className="hint">GUIDE.md + rules/*.md + LOG.md, in that order</span>
            </header>
            <div className="inh-read">
              {view.rendered.trim() ? (
                <Markdown text={view.rendered} />
              ) : (
                <p className="empty-state">This context is empty.</p>
              )}
            </div>
          </section>

          <section className="inh-panel">
            <header className="inh-panel-head">
              <h3>Edit</h3>
              <span className="hint">
                Agents append learnings with <code>tool learn</code> and harness suggestions with{" "}
                <code>tool improve</code>.
              </span>
            </header>
            <div className="inh-edit-block">
              <label className="field-label" htmlFor="inh-guide">
                GUIDE.md — standing guidance
              </label>
              <textarea
                id="inh-guide"
                className="inh-edit-page"
                rows={12}
                value={drafts.guide}
                onChange={(e) => edit("guide", e.target.value)}
              />
            </div>
            <div className="inh-edit-block">
              <label className="field-label" htmlFor="inh-improvements">
                IMPROVEMENTS.md — suggested improvements to the AgentTunnel harness
              </label>
              <p className="hint">
                What the orchestrators would change about the harness itself. Kept out of the
                prompt so it stays a backlog rather than instructions.
              </p>
              <textarea
                id="inh-improvements"
                className="inh-edit-page"
                rows={10}
                value={drafts.improvements}
                onChange={(e) => edit("improvements", e.target.value)}
              />
            </div>
            <div className="inh-edit-block">
              <label className="field-label" htmlFor="inh-log">
                LOG.md — learnings log
              </label>
              <textarea
                id="inh-log"
                className="inh-edit-page"
                rows={10}
                value={drafts.log}
                onChange={(e) => edit("log", e.target.value)}
              />
            </div>
            <div className="inh-edit-block">
              <span className="field-label">Rules (rules/*.md)</span>
              {rules.length === 0 && <p className="hint">No rules yet.</p>}
              {rules.map((rule) => (
                <div className="inh-rule" key={rule.name}>
                  <div className="cm-row">
                    <span className="inh-rule-name">{rule.name}</span>
                    <button
                      className="cm-remove"
                      title="Delete this rule"
                      onClick={() => deleteRule(rule.name)}
                    >
                      ×
                    </button>
                  </div>
                  <textarea
                    className="inh-edit-page"
                    rows={5}
                    defaultValue={rule.body}
                    onBlur={(e) => {
                      if (e.target.value !== rule.body) {
                        saveRule(rule.name, e.target.value);
                      }
                    }}
                  />
                </div>
              ))}
              <div className="cm-row">
                <input
                  className="cm-name"
                  placeholder="new rule name"
                  value={newRuleName}
                  onChange={(e) => setNewRuleName(e.target.value)}
                />
                <button
                  className="cm-add"
                  disabled={!newRuleName.trim()}
                  onClick={() => {
                    if (!newRuleName.trim()) return;
                    saveRule(newRuleName.trim(), "").then(() => setNewRuleName(""));
                  }}
                >
                  + Add rule
                </button>
              </div>
            </div>
          </section>
        </div>
      )}
    </div>
  );
});
