// The all-threads view starts a new thread in the project the user is working in.
import { expect, test } from "bun:test";
import type { Project } from "../src/App";
import { defaultNewThreadProject } from "../src/components/SuperView";

const projects: Project[] = [
  { id: "p1", name: "one", path: "/one", threads: 0 },
  { id: "p2", name: "two", path: "/two", threads: 0 },
];

test("a new thread defaults to the project the user is in", () => {
  expect(defaultNewThreadProject(projects, "p2")).toBe("p2");
});

test("a missing or unknown current project falls back to the first project", () => {
  expect(defaultNewThreadProject(projects, null)).toBe("p1");
  expect(defaultNewThreadProject(projects, "gone")).toBe("p1");
});

test("no projects means no default", () => {
  expect(defaultNewThreadProject([], "p1")).toBeNull();
});
