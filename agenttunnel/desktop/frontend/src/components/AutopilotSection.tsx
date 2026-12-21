// The experimental Autopilot's settings: the mode, the user's rules, the models
// it may pick from, and the decision server it asks. Rendered as an item of the
// Experimental section in Settings; the block keeps its own draft, so typing a
// rule re-renders nothing else.

import { useState } from "react";
import type {
  AutopilotDecisionModelView,
  AutopilotView,
  AutopilotServeStatus,
  HarnessInfo,
  SettingsView,
} from "../lib/appTypes";
import type { Rpc } from "../lib/rpc";
import { DecisionServer } from "./DecisionServer";
import { AutopilotModelsPicker } from "./AutopilotModelsPicker";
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

export function AutopilotSection({
  rpc,
  saved,
  serving,
  decisionModels,
  saveSettings,
  onSaved,
  harnesses,
}: {
  rpc: Rpc | null;
  saved: AutopilotView;
  serving?: AutopilotServeStatus;
  /** Decision models the daemon can serve. */
  decisionModels: AutopilotDecisionModelView[];
  saveSettings: (patch: object) => Promise<SettingsView>;
  onSaved: () => void;
  /** Discovered models per harness, for the models multi-select. */
  harnesses: HarnessInfo;
}) {
  const [draft, setDraft] = useState(saved);
  const [error, setError] = useState<string | null>(null);
  const edit = (patch: Partial<AutopilotView>) => setDraft((d) => ({ ...d, ...patch }));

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
    <div className="exp-item">
      <strong className="exp-name">
        Autopilot<span className="badge experimental">Experimental</span>
      </strong>
      <p className="hint">
        A decision model picks solo, team or plan-first and the model for each request and task,
        decides whether a new request is split into subthreads or handed to one of your saved
        workflows, whether to resume, switch model or stop when a run fails or is rate limited,
        and whether finished work gets a review, which opens in a review thread under it.
        Each decision shows in the thread. A model you change on a thread afterwards is kept.
        The decision server receives your request text, a failed run's error output, and the names
        of the files a turn changed.
      </p>
      <DecisionServer
        rpc={rpc}
        draft={draft}
        serving={serving}
        models={decisionModels}
        apply={async (patch) => {
          const next = { ...draft, ...patch };
          setDraft(next);
          await save(next);
        }}
      />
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
            <AutopilotModelsPicker
              value={draft.models}
              onChange={(models) => edit({ models })}
              models={harnesses.models}
              harnessOrder={harnesses.all}
            />
          </div>
          <label className="field" style={{ marginTop: 12 }}>
            <span>Decision server (vLLM or llama.cpp, serving /v1/systemone)</span>
            <input value={draft.endpoint} onChange={(e) => edit({ endpoint: e.target.value })} />
          </label>
          <label className="field">
            <span>Decision model name (sent to the decision server)</span>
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
    </div>
  );
}
