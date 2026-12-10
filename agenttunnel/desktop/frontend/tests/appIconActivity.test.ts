// The app icon shows activity only for threads the user drives.
import { expect, test } from "bun:test";
import { isWorking } from "../src/lib/threadStatus";

const thread = (over: object) => ({ id: "t", title: "t", ...over });

test("working means an agent is running in a watched thread", () => {
  expect(isWorking([])).toBe(false);
  expect(isWorking([thread({ runningAgents: 0 })])).toBe(false);
  expect(isWorking([thread({ runningAgents: 1 })])).toBe(true);
});

test("archived and orchestrator-owned threads do not count", () => {
  expect(isWorking([thread({ runningAgents: 1, archived: true })])).toBe(false);
  expect(isWorking([thread({ runningAgents: 1, owner: "orchestrator" })])).toBe(false);
});
