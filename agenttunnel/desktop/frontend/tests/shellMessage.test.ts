// A recorded `! command` message reads back as its command and output, so the
// composer can recall it and the transcript can copy each part.
import { expect, test } from "bun:test";
import { parseShellMessage, shellRecall } from "../src/lib/shellMessage";

test("a shell message splits into command and output", () => {
  const text = "```sh\n$ ls -la\nfile-a\nfile-b\n```\nexit 0";
  expect(parseShellMessage(text)).toEqual({ command: "ls -la", output: "file-a\nfile-b" });
  expect(shellRecall(text)).toBe("!ls -la");
});

test("a command with no output has an empty output", () => {
  expect(parseShellMessage("```sh\n$ true\n```\nexit 0")).toEqual({ command: "true", output: "" });
});

test("a longer fence holds output that contains backticks", () => {
  const text = "````sh\n$ echo '```'\n```\n````\nexit 0";
  expect(parseShellMessage(text)).toEqual({ command: "echo '```'", output: "```" });
});

test("text that is not a shell block does not parse", () => {
  expect(parseShellMessage("hello")).toBeNull();
  expect(shellRecall("hello")).toBeNull();
});
