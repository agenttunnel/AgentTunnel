// The CSP for an agent's HTML document: it goes after the doctype so the doctype stays first.
import { expect, test } from "bun:test";
import { CSP, htmlWithCsp } from "../src/components/FluidFrame";

const meta = `<meta http-equiv="Content-Security-Policy" content="${CSP}">`;

test("the CSP goes right after the doctype, which stays the first token", () => {
  const out = htmlWithCsp("<!DOCTYPE html>\n<html><body>hi</body></html>");
  expect(out.startsWith("<!DOCTYPE html>")).toBe(true);
  expect(out).toBe(`<!DOCTYPE html>${meta}\n<html><body>hi</body></html>`);
});

test("a document without a doctype gets the CSP first", () => {
  expect(htmlWithCsp("<p>hi</p>")).toBe(`${meta}<p>hi</p>`);
});
