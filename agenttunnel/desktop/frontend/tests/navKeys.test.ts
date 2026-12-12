// The Back/Forward key matchers: the web UI's browser-history chords, reused
// for the desktop's own place stack. Alt+arrows belong to word motion while
// typing, so those still fire — the caller filters typed targets.
// Run with: npm test (bun test tests, no extra dependencies).
import { expect, test } from "bun:test";
import { isBackKey, isForwardKey, isPaletteKey } from "../src/lib/navKeys";

const key = (over: Partial<KeyboardEvent>) =>
  ({ metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, defaultPrevented: false, ...over }) as KeyboardEvent;

test("back matches Cmd/Ctrl+[ and Alt+Left, forward ] and Alt+Right", () => {
  expect(isBackKey(key({ key: "[", metaKey: true }))).toBe(true);
  expect(isBackKey(key({ key: "[", ctrlKey: true }))).toBe(true);
  expect(isBackKey(key({ key: "ArrowLeft", altKey: true }))).toBe(true);
  expect(isForwardKey(key({ key: "]", metaKey: true }))).toBe(true);
  expect(isForwardKey(key({ key: "ArrowRight", altKey: true }))).toBe(true);
});

test("chords with shift, both modifiers, or a consumed event do not match", () => {
  expect(isBackKey(key({ key: "[", metaKey: true, shiftKey: true }))).toBe(false);
  expect(isBackKey(key({ key: "ArrowLeft", altKey: true, metaKey: true }))).toBe(false);
  expect(isForwardKey(key({ key: "]", metaKey: true, altKey: true }))).toBe(false);
  expect(isBackKey(key({ key: "[", metaKey: true, defaultPrevented: true }))).toBe(false);
  expect(isForwardKey(key({ key: "]", ctrlKey: true, defaultPrevented: true }))).toBe(false);
});

test("plain keys and the palette chord are not navigation", () => {
  expect(isBackKey(key({ key: "[" }))).toBe(false);
  expect(isBackKey(key({ key: "ArrowLeft" }))).toBe(false);
  expect(isForwardKey(key({ key: "]" }))).toBe(false);
  expect(isBackKey(key({ key: "k", metaKey: true }))).toBe(false);
  expect(isPaletteKey(key({ key: "k", metaKey: true }))).toBe(true);
});
