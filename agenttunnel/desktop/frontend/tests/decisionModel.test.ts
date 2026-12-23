import { describe, expect, test } from "bun:test";
import type { AutopilotDecisionModelView } from "../src/lib/appTypes";
import {
  decisionModelSelection,
  deployServeModel,
  pickServeModel,
} from "../src/lib/decisionModel";

const models: AutopilotDecisionModelView[] = [
  {
    spec: "LiquidAI/d1-2B-GGUF:Q4_K_M",
    model: "LiquidAI/d1-2B",
    label: "d1 2B · Q4_K_M",
    size: "1.3 GB",
    note: "Default",
  },
  {
    spec: "LiquidAI/d1-Omni-2B-GGUF:Q8_0",
    model: "LiquidAI/d1-Omni-2B",
    label: "d1 Omni 2B · Q8_0",
    size: "2.17 GB",
    note: "Omni",
  },
];

describe("decision model card", () => {
  test("an empty served model falls back to the first preset", () => {
    const sel = decisionModelSelection(models, "");
    expect(sel.selected?.spec).toBe(models[0].spec);
    expect(sel.label).toBe("d1 2B · Q4_K_M · 1.3 GB");
    expect(sel.options.map((o) => o.value)).toEqual(models.map((m) => m.spec));
  });

  test("no catalog still labels the default download", () => {
    expect(decisionModelSelection([], "").label).toBe("d1 2B · Q4_K_M · 1.3 GB");
  });

  test("a known preset is selected by its exact spec", () => {
    const sel = decisionModelSelection(models, models[1].spec);
    expect(sel.selected?.spec).toBe(models[1].spec);
    expect(sel.label).toBe("d1 Omni 2B · Q8_0 · 2.17 GB");
  });

  test("a custom spec shows as itself with a synthetic dropdown option", () => {
    const custom = "someone/custom-d1-GGUF:Q4_0";
    const sel = decisionModelSelection(models, custom);
    expect(sel.selected).toBeUndefined();
    expect(sel.label).toBe(custom);
    expect(sel.options[0]).toEqual({ value: custom, label: custom });
    expect(sel.options.slice(1).map((o) => o.value)).toEqual(models.map((m) => m.spec));
  });

  test("picking a model while serving is off leaves the decision model name alone", () => {
    expect(pickServeModel(models, models[1].spec, false)).toEqual({
      serveModel: models[1].spec,
    });
  });

  test("picking a model while serving updates the decision model name", () => {
    expect(pickServeModel(models, models[1].spec, true)).toEqual({
      serveModel: models[1].spec,
      decisionModel: "LiquidAI/d1-Omni-2B",
    });
  });

  test("deploying applies a preset's decision model name and keeps a custom spec's", () => {
    expect(deployServeModel(models, models[1].spec)).toEqual({
      decisionModel: "LiquidAI/d1-Omni-2B",
    });
    expect(deployServeModel(models, "")).toEqual({ decisionModel: "LiquidAI/d1-2B" });
    expect(deployServeModel(models, "someone/custom-d1-GGUF:Q4_0")).toEqual({});
  });
});
