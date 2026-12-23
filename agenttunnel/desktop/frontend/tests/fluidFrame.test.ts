// The CSP for an agent's HTML document: it goes after the doctype so the doctype stays first.
import { expect, test } from "bun:test";
import { ARTIFACT_CSP, CSP, htmlWithCsp } from "../src/components/FluidFrame";

const meta = `<meta http-equiv="Content-Security-Policy" content="${CSP}">`;

test("an artifact page has no script source at all, and no network", () => {
  expect(ARTIFACT_CSP).not.toContain("script-src");
  expect(ARTIFACT_CSP.startsWith("default-src 'none'")).toBe(true);
});

test("an artifact page carries its own CSP and a base that sends links to a blocked window", () => {
  const out = htmlWithCsp("<!doctype html><p>hi</p>", ARTIFACT_CSP, '<base target="_blank">');
  expect(out).toBe(
    `<!doctype html><meta http-equiv="Content-Security-Policy" content="${ARTIFACT_CSP}"><base target="_blank"><p>hi</p>`,
  );
  expect(out).not.toContain("script-src");
});

test("the CSP goes right after the doctype, which stays the first token", () => {
  const out = htmlWithCsp("<!DOCTYPE html>\n<html><body>hi</body></html>");
  expect(out.startsWith("<!DOCTYPE html>")).toBe(true);
  expect(out).toBe(`<!DOCTYPE html>${meta}\n<html><body>hi</body></html>`);
});

test("a document without a doctype gets the CSP first", () => {
  expect(htmlWithCsp("<p>hi</p>")).toBe(`${meta}<p>hi</p>`);
});
