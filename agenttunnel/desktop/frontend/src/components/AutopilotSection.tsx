// The experimental Autopilot's settings: the mode, the user's rules, the models
// it may pick from, and the decision server it asks. The section keeps its own
// draft, so typing a rule re-renders nothing else.

import { useState } from "react";
import type { AutopilotModelView, AutopilotServeStatus, AutopilotView, SettingsView } from "../lib/appTypes";
import type { Rpc } from "../lib/rpc";
import { Dropdown, type DropdownOption } from "./Dropdown";

const MODES: DropdownOption[] = [
  { value: "off", label: "Off" },
  { value: "shadow", label: "Shadow — only say what it would pick" },
  { value: "on", label: "On — apply its picks" },
];

const RULES_EXAMPLE = `- Typos, renames and questions go to haiku
- Use opus for architecture, migrations and bugs that are hard to reproduce
- Plan first when the request is vague
- When rate limited, switch to another harness before waiting`;

const SERVE_LABEL: Record<AutopilotServeStatus["state"], string> = {
  stopped: "Stopped",
  starting: "Starting (downloads the model on first start)…",
  running: "Running",
  failed: "Failed",
};

export function AutopilotSection({
  rpc,
  saved,
  serving,
  saveSettings,
  onSaved,
  harnessOptionsFor,
  modelOptions,
  refreshModels,
}: {
  rpc: Rpc | null;
  saved: AutopilotView;
  serving?: AutopilotServeStatus;
  saveSettings: (patch: object) => Promise<SettingsView>;
  onSaved: () => void;
  harnessOptionsFor: (current: string) => DropdownOption[];
  modelOptions: (harness: string, current: string) => DropdownOption[];
  refreshModels: (harness: string) => Promise<void>;
}) {
  const [draft, setDraft] = useState(saved);
  const [error, setError] = useState<string | null>(null);
  const edit = (patch: Partial<AutopilotView>) => setDraft((d) => ({ ...d, ...patch }));
  const editModel = (i: number, patch: Partial<AutopilotModelView>) =>
    edit({ models: draft.models.map((m, j) => (i === j ? { ...m, ...patch } : m)) });

  const save = async (next: AutopilotView) => {
    if (!rpc) return;
    try {
      const s = await saveSettings({ autopilot: next });
      if (s.autopilot) setDraft(s.autopilot);
      setError(null);
      onSaved();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  return (
    <section className="set-section">
      <h4>
        Autopilot<span className="badge experimental">Experimental</span>
      </h4>
      <p className="hint">
        A decision model picks solo, team or plan-first and the model for each request and task,
        decides whether a new request is split into subthreads or handed to one of your saved
        workflows, and whether to resume, switch model or stop when a run fails or is rate limited.
        Each decision shows in the thread. A model you change on a thread afterwards is kept.
        The decision server receives your request text and a failed run's error output.
      </p>
      <label className="field">
        <input
          type="checkbox"
          checked={draft.serve}
          onChange={(e) => {
            const next = { ...draft, serve: e.target.checked };
            setDraft(next);
            void save(next);
          }}
        />
        <span>Serve the decision model here (llama.cpp, d1 2B, Q4_K_M)</span>
      </label>
      {draft.serve && serving && (
        <p className={serving.state === "failed" ? "hint warn" : "hint"}>
          Decision model: {SERVE_LABEL[serving.state]}
          {serving.error ? ` — ${serving.error}` : ""}
        </p>
      )}
      <Dropdown
        value={draft.mode}
        options={MODES}
        onChange={(mode) => {
          const next = { ...draft, mode: mode as AutopilotView["mode"] };
          setDraft(next);
          void save(next);
        }}
      />
      {draft.mode !== "off" && (
        <>
          <label className="field" style={{ marginTop: 12 }}>
            <span>Your rules, one per line. The decision model reads them as written.</span>
            <textarea
              rows={6}
              value={draft.rules}
              onChange={(e) => edit({ rules: e.target.value })}
              placeholder={RULES_EXAMPLE}
            />
          </label>
          <div className="field" style={{ marginTop: 12 }}>
            <span>Models it may pick, and what each is good for</span>
            {draft.models.map((m, i) => (
              // Rows have no id of their own and are only appended or removed.
              <div className="autopilot-model" key={i}>
                <Dropdown
                  value={m.harness}
                  options={harnessOptionsFor(m.harness)}
                  onChange={(harness) => {
                    editModel(i, { harness, model: "" });
                    refreshModels(harness).catch(() => undefined);
                  }}
                />
                <Dropdown
                  value={m.model ?? ""}
                  options={modelOptions(m.harness, m.model ?? "")}
                  searchable
                  placeholder="model (default)"
                  onAdd={(model) => editModel(i, { model })}
                  addLabel="Use model"
                  onRefresh={() => refreshModels(m.harness).catch(() => undefined)}
                  onChange={(model) => editModel(i, { model })}
                />
                <input
                  value={m.note ?? ""}
                  onChange={(e) => editModel(i, { note: e.target.value })}
                  placeholder="good for…"
                  aria-label={`What ${m.harness} ${m.model ?? ""} is good for`}
                />
                <button
                  type="button"
                  className="sm"
                  onClick={() => edit({ models: draft.models.filter((_, j) => j !== i) })}
                  aria-label={`Remove ${m.harness} ${m.model ?? ""}`}
                >
                  Remove
                </button>
              </div>
            ))}
            <button
              type="button"
              className="sm"
              onClick={() =>
                edit({
                  models: [...draft.models, { harness: draft.models[draft.models.length - 1]?.harness ?? "claude" }],
                })
              }
            >
              Add model
            </button>
          </div>
          <label className="field" style={{ marginTop: 12 }}>
            <span>Decision server (vLLM or llama.cpp, serving /v1/systemone)</span>
            <input value={draft.endpoint} onChange={(e) => edit({ endpoint: e.target.value })} />
          </label>
          <label className="field">
            <span>Decision model</span>
            <input
              value={draft.decisionModel}
              onChange={(e) => edit({ decisionModel: e.target.value })}
            />
          </label>
          <div className="sheet-actions">
            <button onClick={() => void save(draft)}>Save Autopilot</button>
          </div>
        </>
      )}
      {error && <p className="hint warn">{error}</p>}
    </section>
  );
}
