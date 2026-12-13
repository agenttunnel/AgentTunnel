/**
 * The editor's language table: which language a file path is, and what marks it
 * in the tree and tab bar. Pure data and functions so tests run without a DOM;
 * CodeEditor owns the CodeMirror imports.
 */

export type Lang = { id: string; label: string; exts: string[] };

export const LANGS: Lang[] = [
  { id: "ts", label: "TypeScript", exts: ["ts", "mts", "cts"] },
  { id: "tsx", label: "TypeScript (JSX)", exts: ["tsx"] },
  { id: "js", label: "JavaScript", exts: ["js", "mjs", "cjs", "jsx"] },
  { id: "go", label: "Go", exts: ["go"] },
  { id: "py", label: "Python", exts: ["py", "pyi"] },
  { id: "md", label: "Markdown", exts: ["md", "markdown"] },
  { id: "json", label: "JSON", exts: ["json"] },
  { id: "yaml", label: "YAML", exts: ["yml", "yaml"] },
  { id: "toml", label: "TOML", exts: ["toml"] },
  { id: "ini", label: "INI", exts: ["ini", "properties", "env"] },
  { id: "css", label: "CSS", exts: ["css"] },
  { id: "html", label: "HTML", exts: ["html", "htm"] },
  { id: "xml", label: "XML", exts: ["xml", "svg", "xsl", "plist"] },
  { id: "sql", label: "SQL", exts: ["sql"] },
  { id: "rust", label: "Rust", exts: ["rs"] },
  { id: "cpp", label: "C/C++", exts: ["c", "h", "cpp", "cc", "cxx", "hpp", "hh", "ino"] },
  { id: "java", label: "Java", exts: ["java"] },
  { id: "shell", label: "Shell", exts: ["sh", "bash", "zsh"] },
  { id: "docker", label: "Dockerfile", exts: ["dockerfile"] },
  { id: "diff", label: "Diff", exts: ["diff", "patch"] },
];

// Files whose whole name, not their extension, says what they are.
const NAMED: Record<string, string> = { dockerfile: "docker" };

export function langOf(path: string): Lang | null {
  const name = (path.split("/").pop() ?? "").toLowerCase();
  const named = NAMED[name] ?? (/^\.env($|\..*$)/.test(name) ? "ini" : null);
  if (named) return LANGS.find((l) => l.id === named) ?? null;
  const dot = name.lastIndexOf(".");
  if (dot < 1) return null; // extensionless or dotfiles like .gitignore
  const ext = name.slice(dot + 1);
  return LANGS.find((l) => l.exts.includes(ext)) ?? null;
}

export type Glyph = { text: string; kind: string };

// Small monospace badges; the color comes from the fi-<kind> CSS class.
const GLYPHS: Record<string, Glyph> = {
  ts: { text: "TS", kind: "ts" },
  tsx: { text: "TS", kind: "ts" },
  js: { text: "JS", kind: "js" },
  go: { text: "GO", kind: "go" },
  py: { text: "PY", kind: "py" },
  md: { text: "MD", kind: "md" },
  json: { text: "{ }", kind: "json" },
  yaml: { text: "YM", kind: "yaml" },
  toml: { text: "TL", kind: "cfg" },
  ini: { text: "IN", kind: "cfg" },
  css: { text: "#", kind: "css" },
  html: { text: "<>", kind: "html" },
  xml: { text: "<>", kind: "html" },
  sql: { text: "SQ", kind: "sql" },
  rust: { text: "RS", kind: "rust" },
  cpp: { text: "C+", kind: "cpp" },
  java: { text: "JV", kind: "java" },
  shell: { text: "SH", kind: "shell" },
  docker: { text: "DK", kind: "docker" },
  diff: { text: "±", kind: "diff" },
};

const UNKNOWN: Glyph = { text: "·", kind: "file" };

/** glyphOf marks a file for the tree and tab bar; every file gets one. */
export function glyphOf(path: string): Glyph {
  const lang = langOf(path);
  return (lang && GLYPHS[lang.id]) || UNKNOWN;
}
