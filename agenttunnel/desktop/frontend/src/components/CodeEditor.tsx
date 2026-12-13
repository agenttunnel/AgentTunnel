import { useEffect, useRef, useState } from "react";
import { Compartment, type Extension } from "@codemirror/state";
import { glyphOf, langOf, type Lang } from "../lib/editorLangs";
import { getPref, onPrefsChanged, setPref } from "../lib/prefs";

const VIM_PREF = "at.editor.vim";

/** loadVimPref reads the shared vim-mode preference (off by default). */
export function loadVimPref(): boolean {
  return getPref(VIM_PREF) === "1";
}

function saveVimPref(on: boolean) {
  setPref(VIM_PREF, on ? "1" : "0");
}

/** Language extension for a document's language; plain when null. Every
 * specifier is literal so Vite splits one lazy chunk per language. */
async function languageExtension(lang: Lang | null): Promise<Extension> {
  switch (lang?.id) {
    case "ts":
      return (await import("@codemirror/lang-javascript")).javascript({ typescript: true });
    case "tsx":
      return (await import("@codemirror/lang-javascript")).javascript({ typescript: true, jsx: true });
    case "js":
      return (await import("@codemirror/lang-javascript")).javascript();
    case "go":
      return (await import("@codemirror/lang-go")).go();
    case "py":
      return (await import("@codemirror/lang-python")).python();
    case "md":
      return (await import("@codemirror/lang-markdown")).markdown();
    case "json":
      return (await import("@codemirror/lang-json")).json();
    case "yaml":
      return (await import("@codemirror/lang-yaml")).yaml();
    case "toml":
      return streamLanguage(import("@codemirror/legacy-modes/mode/toml"), "toml");
    case "ini":
      return streamLanguage(import("@codemirror/legacy-modes/mode/properties"), "properties");
    case "css":
      return (await import("@codemirror/lang-css")).css();
    case "html":
      return (await import("@codemirror/lang-html")).html();
    case "xml":
      return (await import("@codemirror/lang-xml")).xml();
    case "sql":
      return (await import("@codemirror/lang-sql")).sql();
    case "rust":
      return (await import("@codemirror/lang-rust")).rust();
    case "cpp":
      return (await import("@codemirror/lang-cpp")).cpp();
    case "java":
      return (await import("@codemirror/lang-java")).java();
    case "shell":
      return streamLanguage(import("@codemirror/legacy-modes/mode/shell"), "shell");
    case "docker":
      return streamLanguage(import("@codemirror/legacy-modes/mode/dockerfile"), "dockerFile");
    case "diff":
      return streamLanguage(import("@codemirror/legacy-modes/mode/diff"), "diff");
    default:
      return [];
  }
}

async function streamLanguage(mode: Promise<Record<string, unknown>>, key: string): Promise<Extension> {
  const [{ StreamLanguage }, m] = await Promise.all([import("@codemirror/language"), mode]);
  return StreamLanguage.define(m[key] as Parameters<typeof StreamLanguage.define>[0]);
}

type Pos = { line: number; col: number };

/**
 * CodeEditor is the app's text editor: a lazily mounted CodeMirror 6 view with
 * per-language syntax highlighting, an optional vim mode (with its status
 * panel), search (Mod-f), and a status line (vim toggle, language, cursor).
 * CodeMirror loads on first mount so it stays out of the initial bundle.
 * Mounted per document (the parent keys it), so `initial` and `path` are read
 * once; the language and vim-mode compartments reconfigure the live view.
 */
export function CodeEditor({
  initial,
  path,
  onChange,
  onSave,
}: {
  initial: string;
  /** The file being edited: picks the language and colors the glyphs. */
  path: string;
  onChange?: (text: string) => void;
  onSave?: () => void;
}) {
  const host = useRef<HTMLDivElement>(null);
  // Written by the async mount; the compartment effects below reconfigure it.
  const viewRef = useRef<{ dispatch: (spec: object) => void; destroy: () => void } | null>(null);
  const langComp = useRef<Compartment | null>(null);
  const vimComp = useRef<Compartment | null>(null);
  const changeRef = useRef(onChange);
  const saveRef = useRef(onSave);
  changeRef.current = onChange;
  saveRef.current = onSave;
  // The buffer is owned by CodeMirror after mount; `initial` changes on every
  // keystroke, so it must be captured once rather than used as an effect dep.
  const [start] = useState(initial);
  const [lang] = useState<Lang | null>(() => langOf(path));
  const [vim, setVim] = useState(loadVimPref);
  const [ready, setReady] = useState(false);
  const [fallback, setFallback] = useState(false);
  const [pos, setPos] = useState<Pos>({ line: 1, col: 1 });
  const vimRef = useRef(vim);
  vimRef.current = vim;

  useEffect(() => {
    let cancelled = false;
    let view: { dispatch: (spec: object) => void; destroy: () => void } | undefined;
    Promise.all([
      import("codemirror"),
      import("@codemirror/view"),
      import("@codemirror/language"),
      import("@codemirror/search"),
      import("@lezer/highlight"),
      import("@replit/codemirror-vim"),
    ])
      .then(([cm, cmView, cmLang, cmSearch, hl, cmVim]) => {
        if (cancelled || !host.current) return;
        const langC = new Compartment();
        const vimC = new Compartment();
        langComp.current = langC;
        vimComp.current = vimC;

        // Token colors reuse the --hljs-* palette the chat's code blocks use,
        // so the editor matches every theme.
        const { tags: t } = hl;
        const syntax = cmLang.syntaxHighlighting(
          cmLang.HighlightStyle.define([
            { tag: [t.comment, t.meta, t.processingInstruction], color: "var(--hljs-comment)" },
            {
              tag: [t.keyword, t.modifier, t.controlKeyword, t.operatorKeyword, t.definitionKeyword],
              color: "var(--hljs-keyword)",
            },
            { tag: [t.string, t.special(t.string), t.docString], color: "var(--hljs-string)" },
            { tag: [t.number, t.bool, t.atom], color: "var(--hljs-number)" },
            { tag: [t.typeName, t.className, t.namespace], color: "var(--hljs-type)" },
            { tag: [t.function(t.variableName), t.labelName, t.propertyName], color: "var(--hljs-title)" },
            { tag: [t.tagName], color: "var(--hljs-tag)" },
            { tag: [t.attributeName, t.attributeValue], color: "var(--hljs-meta)" },
            { tag: [t.variableName], color: "var(--hljs-variable)" },
            { tag: [t.heading], color: "var(--hljs-type)", fontWeight: "700" },
            { tag: [t.strong], fontWeight: "700" },
            { tag: [t.emphasis], fontStyle: "italic" },
            { tag: [t.link, t.url], color: "var(--hljs-title)", textDecoration: "underline" },
            { tag: [t.invalid], color: "var(--err)" },
          ]),
        );

        const theme = cmView.EditorView.theme(
          {
            "&": { height: "100%", fontSize: "12.5px", backgroundColor: "var(--surface-1)", color: "var(--text)" },
            ".cm-scroller": { fontFamily: "var(--mono)", lineHeight: "1.6" },
            ".cm-gutters": { backgroundColor: "var(--surface-1)", color: "var(--faint)", border: "none" },
            ".cm-activeLine": { backgroundColor: "var(--panel)" },
            ".cm-activeLineGutter": { backgroundColor: "transparent", color: "var(--dim)" },
            ".cm-cursor, .cm-dropCursor": { borderLeftColor: "var(--accent)", borderLeftWidth: "2px" },
            "&.cm-focused": { outline: "none" },
            "&.cm-focused .cm-selectionBackground, .cm-selectionBackground": {
              backgroundColor: "var(--accent-soft)",
            },
            ".cm-searchMatch, .cm-selectionMatch": {
              backgroundColor: "var(--accent-soft)",
              outline: "1px solid var(--accent-line)",
            },
            ".cm-searchMatch-selected": { backgroundColor: "var(--accent-line)" },
            ".cm-panels": { backgroundColor: "var(--surface-2)", color: "var(--text)" },
            ".cm-panel": {
              padding: "4px 8px",
              background: "var(--surface-2)",
              fontSize: "11.5px",
            },
            ".cm-panel input": {
              background: "var(--surface-3)",
              border: "1px solid var(--border-strong)",
              borderRadius: "var(--r-sm)",
              color: "var(--text)",
              padding: "1px 5px",
            },
            ".cm-panel button": {
              background: "var(--surface-3)",
              border: "1px solid var(--border-strong)",
              borderRadius: "var(--r-sm)",
              color: "var(--dim)",
              padding: "1px 8px",
            },
            ".cm-panel button[name=close]": { padding: "1px 5px" },
            ".cm-panel label": { color: "var(--faint)" },
            ".cm-vim-panel": {
              display: "flex",
              alignItems: "center",
              gap: "8px",
              font: "11.5px var(--mono)",
              color: "var(--dim)",
              minHeight: "22px",
            },
            ".cm-tooltip": {
              background: "var(--surface-2)",
              border: "1px solid var(--border-strong)",
              borderRadius: "var(--r-md)",
              boxShadow: "0 4px 14px rgba(0, 0, 0, 0.3)",
              color: "var(--dim)",
            },
            ".cm-tooltip.cm-tooltip-autocomplete > ul > li[aria-selected]": {
              background: "var(--accent-soft)",
              color: "var(--text)",
            },
            ".cm-foldPlaceholder": { background: "var(--surface-3)", border: "none", color: "var(--faint)" },
          },
          { dark: true },
        );

        view = new cmView.EditorView({
          doc: start,
          parent: host.current,
          extensions: [
            cm.basicSetup,
            // The search panel loads at the top: the vim status owns the bottom.
            cmSearch.search({ top: true }),
            theme,
            syntax,
            cmView.keymap.of([
              {
                key: "Mod-s",
                preventDefault: true,
                run: () => {
                  saveRef.current?.();
                  return true;
                },
              },
            ]),
            langC.of([]),
            vimC.of(vimRef.current ? cmVim.vim({ status: true }) : []),
            cmView.EditorView.updateListener.of((u: {
              docChanged: boolean;
              selectionSet: boolean;
              state: {
                doc: { toString(): string; lineAt(pos: number): { number: number; from: number } };
                selection: { main: { head: number } };
              };
            }) => {
              if (u.docChanged) changeRef.current?.(u.state.doc.toString());
              if (u.docChanged || u.selectionSet) {
                const head = u.state.selection.main.head;
                const line = u.state.doc.lineAt(head);
                setPos({ line: line.number, col: head - line.from + 1 });
              }
            }),
          ],
        });
        viewRef.current = view;
        setReady(true);
      })
      .catch(() => {
        if (!cancelled) setFallback(true);
      });
    return () => {
      cancelled = true;
      viewRef.current = null;
      view?.destroy();
    };
  }, [start]);

  // The language lands once the view is up; the compartment keeps it lazy.
  useEffect(() => {
    const view = viewRef.current;
    const comp = langComp.current;
    if (!view || !comp) return;
    let cancelled = false;
    void languageExtension(lang).then((ext) => {
      if (!cancelled && viewRef.current === view) view.dispatch({ effects: comp.reconfigure(ext) });
    });
    return () => {
      cancelled = true;
    };
  }, [lang, ready]);

  // Vim reconfigures the live view so the toggle needs no remount. Its state
  // panel (mode, pending keys, : commands) renders at the editor's bottom.
  useEffect(() => {
    const view = viewRef.current;
    const comp = vimComp.current;
    if (!view || !comp) return;
    void import("@replit/codemirror-vim").then((m) => {
      if (viewRef.current === view) view.dispatch({ effects: comp.reconfigure(vim ? m.vim({ status: true }) : []) });
    });
  }, [vim, ready]);

  // Another client's toggle applies here too: saves are mirrored, not echoed.
  useEffect(
    () =>
      onPrefsChanged((keys) => {
        if (keys.includes(VIM_PREF)) setVim(loadVimPref());
      }),
    [],
  );

  const toggleVim = () => {
    setVim((v) => {
      saveVimPref(!v);
      return !v;
    });
  };

  const glyph = glyphOf(path);

  return (
    <div className="code-editor">
      {fallback ? (
        <textarea
          className="files-fallback"
          defaultValue={start}
          spellCheck={false}
          onChange={(e) => changeRef.current?.(e.target.value)}
        />
      ) : (
        <div className="code-editor-host" ref={host} />
      )}
      <footer className="code-status" role="status">
        <button
          type="button"
          className={`sm code-vim${vim ? " on" : ""}`}
          aria-pressed={vim}
          title="Vim keybindings (Esc normal · i insert · :w saves)"
          onClick={toggleVim}
        >
          Vim
        </button>
        <span className={`fi fi-${glyph.kind === "file" ? "file" : glyph.kind}`} aria-hidden="true">
          {glyph.text}
        </span>
        <span className="code-lang">{lang?.label ?? "Plain text"}</span>
        {!ready && !fallback && <span className="code-loading">loading editor…</span>}
        <span className="code-pos">
          Ln {pos.line}, Col {pos.col}
        </span>
      </footer>
    </div>
  );
}
