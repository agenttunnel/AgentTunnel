// The launcher fills its own panel; the app's global sheet styles `.overlay`
// as a full-screen centred modal. Sharing that class is what once shrank the
// launcher into a narrow centred column, so this pins the separation.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { join } from "node:path";

const root = join(import.meta.dir, "..");
const launcher = readFileSync(join(root, "src/components/Overlay.tsx"), "utf8");
const launcherCSS = readFileSync(join(root, "src/styles/overlay.css"), "utf8");

test("the launcher root does not use the app's modal overlay class", () => {
  // className="overlay" (and template variants) would pick up position: fixed
  // and a centred flex layout from style.css.
  expect(launcher).not.toMatch(/className=\{?["'`]overlay["'`\s}]/);
  expect(launcher).toMatch(/className="ql"/);
});

test("every launcher rule is namespaced under .ql", () => {
  const css = launcherCSS.replace(/\/\*[\s\S]*?\*\//g, "");
  let depth = 0;
  let sel = "";
  const selectors: string[] = [];
  for (const ch of css) {
    if (ch === "{") {
      if (depth === 0) selectors.push(sel.trim());
      depth++;
      sel = "";
    } else if (ch === "}") {
      depth--;
      sel = "";
    } else if (depth === 0) {
      sel += ch;
    }
  }
  const parts = selectors
    .flatMap((s) => (s.startsWith("@") ? [] : s.split(",")))
    .map((s) => s.trim())
    .filter(Boolean);
  expect(parts.length).toBeGreaterThan(10);
  const leaks = parts.filter((s) => !s.startsWith(".ql") && !s.startsWith("html[data-view"));
  expect(leaks).toEqual([]);
});
