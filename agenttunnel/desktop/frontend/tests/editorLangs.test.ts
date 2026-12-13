import { expect, test } from "bun:test";
import { glyphOf, langOf } from "../src/lib/editorLangs";

test("langOf matches by extension, case-insensitively", () => {
  expect(langOf("main.go")?.id).toBe("go");
  expect(langOf("a/b/c.TSX")?.id).toBe("tsx");
  expect(langOf("config.YAML")?.id).toBe("yaml");
  expect(langOf("x.cpp")?.id).toBe("cpp");
  expect(langOf("styles.min.css")?.id).toBe("css");
});

test("langOf knows files by name and dotfile prefix", () => {
  expect(langOf("Dockerfile")?.id).toBe("docker");
  expect(langOf("deploy/Dockerfile")?.id).toBe("docker");
  expect(langOf(".env")?.id).toBe("ini");
  expect(langOf(".env.local")?.id).toBe("ini");
});

test("plain and unknown files have no language", () => {
  expect(langOf(".gitignore")).toBeNull();
  expect(langOf("README")).toBeNull();
  expect(langOf("logo.png")).toBeNull();
});

test("glyphOf marks every file, unknown ones included", () => {
  expect(glyphOf("main.go").text).toBe("GO");
  expect(glyphOf("SITE.Dockerfile").text).toBe("DK");
  expect(glyphOf("logo.png").kind).toBe("file");
});
