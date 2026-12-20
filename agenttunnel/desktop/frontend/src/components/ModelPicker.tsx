import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import { HarnessMark } from "./HarnessMark";
import { thinkingLevels } from "./ThinkingPicker";
import { HOLD_MOD_LABEL } from "../lib/dictation";
import { getPref, setPref } from "../lib/prefs";
import {
  FAVORITES_TAB,
  initialTab,
  levelLabel,
  levelsEnabled,
  modelKey,
  modelLabel,
  parseFavorites,
  pickerRail,
  pickerRows,
  toggleFavorite,
  type ModelRef,
} from "../lib/modelPicker";

const FAVORITES_KEY = "at.favoriteModels";
/** Rows shown before "Show more". */
const COLLAPSED = 5;
const MOD = HOLD_MOD_LABEL === "Command" ? "⌘" : "Ctrl+";

export type ModelPickerProps = {
  /** The solo agent's runtime; an empty harness on a team, plan or design thread. */
  harness: string;
  model: string;
  variant: string;
  /** Shown on the trigger when there is no solo harness. */
  teamLabel: string;
  harnesses: string[];
  models: Record<string, string[]> | null;
  /** The thread has turns, so another harness continues as a new thread. */
  forks: boolean;
  onPick: (harness: string, model: string, variant: string) => void;
  onRefresh: (harness: string) => Promise<unknown>;
  onAdd: (harness: string, model: string) => Promise<unknown>;
  /** A setup row, not the composer: the popover hangs below the trigger. */
  inline?: boolean;
  disabled?: boolean;
  /** A row that can follow another row's runtime; the footer offers it. */
  inherit?: { label: string; onPick: () => void };
  /** The popover closed from the keyboard or a pick; focus goes back to typing. */
  onDone?: () => void;
};

/** The harness, model and reasoning picker: the composer's, and each setup row's. */
export function ModelPicker(props: ModelPickerProps) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement | null>(null);
  const { harness, model, variant, teamLabel, inline, disabled } = props;

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("mousedown", onDown);
    return () => document.removeEventListener("mousedown", onDown);
  }, [open]);

  return (
    <div className={inline ? "mp mp-inline" : "mp"} ref={rootRef}>
      <button
        type="button"
        className={`mp-trigger${open ? " open" : ""}`}
        onClick={() => setOpen((o) => !o)}
        disabled={disabled}
        aria-expanded={open}
        aria-haspopup="dialog"
        title={
          harness
            ? `${harness}: pick the model and reasoning level`
            : inline
              ? teamLabel
              : "Continue as one agent on a model: a new thread with this thread's turns, files and what its agents knew."
        }
      >
        {harness ? (
          <>
            <HarnessMark harness={harness} />
            <span className="mp-trigger-label">{model ? modelLabel(model) : `${harness} default`}</span>
            {variant && <span className="mp-trigger-level">{levelLabel(variant)}</span>}
          </>
        ) : (
          <span className="mp-trigger-label">{teamLabel}</span>
        )}
        <span aria-hidden="true">▾</span>
      </button>
      {open && (
        <PickerPopover
          {...props}
          close={() => {
            setOpen(false);
            props.onDone?.();
          }}
        />
      )}
    </div>
  );
}

function PickerPopover({
  harness,
  model,
  variant,
  harnesses,
  models,
  forks,
  onPick,
  onRefresh,
  onAdd,
  inherit,
  close,
}: ModelPickerProps & { close: () => void }) {
  const current: ModelRef | null = harness ? { harness, model } : null;
  const [tab, setTab] = useState(() => initialTab(harness, pickerRail(harnesses)));
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const [expanded, setExpanded] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  const [favorites, setFavorites] = useState(() => parseFavorites(getPref(FAVORITES_KEY)));
  const inputRef = useRef<HTMLInputElement | null>(null);
  const listRef = useRef<HTMLDivElement | null>(null);

  const rows = pickerRows({ tab, query, harnesses: pickerRail(harnesses), models: models ?? {}, favorites, current });
  const currentKey = current ? modelKey(current) : "";
  const selectedAt = rows.findIndex((r) => modelKey(r) === currentKey);
  // The selected model is never folded away.
  const collapsed = !expanded && !query.trim() && rows.length > COLLAPSED + 1 && selectedAt < COLLAPSED;
  const visible = collapsed ? rows.slice(0, COLLAPSED) : rows;

  const typed = query.trim();
  const canAdd =
    tab !== FAVORITES_TAB && typed !== "" && !/\s/.test(typed) && !(models?.[tab] ?? []).includes(typed);
  const count = visible.length + (canAdd ? 1 : 0);
  const cursor = Math.min(active, count - 1);

  useEffect(() => inputRef.current?.focus(), []);
  useEffect(() => {
    listRef.current?.querySelector(".active")?.scrollIntoView({ block: "nearest" });
  }, [cursor]);

  const showTab = (next: string) => {
    setTab(next);
    setQuery("");
    setActive(0);
    setExpanded(false);
    setError("");
  };

  const pick = (ref: ModelRef) => {
    const same = ref.harness === harness;
    // A reasoning level belongs to one harness; another starts at its default.
    onPick(ref.harness, ref.model, same ? variant : "");
    // Staying open lets the level be set next; a fork moves to another thread.
    if (forks && !same) close();
  };

  const add = () => {
    onAdd(tab, typed)
      .then(() => {
        setQuery("");
        pick({ harness: tab, model: typed });
      })
      .catch((e) => setError(e instanceof Error ? e.message : String(e)));
  };

  const refresh = () => {
    setRefreshing(true);
    setError("");
    onRefresh(tab)
      .then((failed) => setError(typeof failed === "string" ? failed : ""))
      .finally(() => setRefreshing(false));
  };

  const star = (ref: ModelRef) => {
    const next = toggleFavorite(favorites, ref);
    setFavorites(next);
    setPref(FAVORITES_KEY, JSON.stringify(next.map(modelKey)));
  };

  const onKeyDown = (e: KeyboardEvent) => {
    if (e.nativeEvent.isComposing) return;
    if ((e.metaKey || e.ctrlKey) && /^[1-9]$/.test(e.key)) {
      e.preventDefault();
      const row = visible[Number(e.key) - 1];
      if (row) pick(row);
    } else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      if (count > 0) setActive((cursor + (e.key === "ArrowDown" ? 1 : -1) + count) % count);
    } else if (e.key === "Enter" && e.target === inputRef.current) {
      e.preventDefault();
      if (visible[cursor]) pick(visible[cursor]);
      else if (canAdd) add();
    } else if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      close();
    }
  };

  // The reasoning column acts on the current harness, so it is only offered
  // while that harness is in the rail: picking a level for a since-disabled
  // harness would re-attach exactly what the rail refuses to offer.
  const canLevel = levelsEnabled(harness, pickerRail(harnesses));
  const levels = canLevel ? thinkingLevels(harness, variant) : [];
  const levelRows = levels.length === 0 ? [] : ["", ...levels];

  return (
    <div
      className="mp-pop"
      role="dialog"
      aria-label="Pick a model"
      onKeyDown={onKeyDown}
      // Clicks keep focus in the search box, so the keys keep working.
      onMouseDown={(e) => {
        if (e.target !== inputRef.current) e.preventDefault();
      }}
    >
      <div className="mp-main">
        <div className="mp-rail">
          <button
            type="button"
            className={`mp-tab${tab === FAVORITES_TAB ? " on" : ""}`}
            onClick={() => showTab(FAVORITES_TAB)}
            title="Favorites"
            aria-label="Favorites"
            aria-pressed={tab === FAVORITES_TAB}
          >
            ★
          </button>
          {pickerRail(harnesses).map((h) => (
            <button
              key={h}
              type="button"
              className={`mp-tab${tab === h ? " on" : ""}`}
              onClick={() => showTab(h)}
              title={h}
              aria-label={h}
              aria-pressed={tab === h}
            >
              <HarnessMark harness={h} />
            </button>
          ))}
        </div>
        <div className="mp-models">
          <input
            ref={inputRef}
            className="mp-search"
            value={query}
            placeholder="Search models…"
            aria-label="Search models"
            onChange={(e) => {
              setQuery(e.target.value);
              setActive(0);
            }}
          />
          <div className="mp-list" ref={listRef} role="listbox">
            {visible.map((r, i) => {
              const key = modelKey(r);
              const fav = favorites.some((f) => modelKey(f) === key);
              return (
                <div
                  key={key}
                  role="option"
                  aria-selected={key === currentKey}
                  className={`mp-row${i === cursor ? " active" : ""}`}
                  onMouseMove={() => setActive(i)}
                  onClick={() => pick(r)}
                >
                  <HarnessMark harness={r.harness} />
                  <span className="mp-name" title={r.model || `${r.harness}'s own default`}>
                    {modelLabel(r.model)}
                  </span>
                  {key === currentKey && <span className="mp-check">✓</span>}
                  <button
                    type="button"
                    className={`mp-star${fav ? " on" : ""}`}
                    title={fav ? "Remove from favorites" : "Add to favorites"}
                    aria-label={fav ? "Remove from favorites" : "Add to favorites"}
                    aria-pressed={fav}
                    onClick={(e) => {
                      e.stopPropagation();
                      star(r);
                    }}
                  >
                    {fav ? "★" : "☆"}
                  </button>
                  {i < 9 && (
                    <kbd>
                      {MOD}
                      {i + 1}
                    </kbd>
                  )}
                </div>
              );
            })}
            {canAdd && (
              <div
                role="option"
                aria-selected={false}
                className={`mp-row${cursor === visible.length ? " active" : ""}`}
                onMouseMove={() => setActive(visible.length)}
                onClick={add}
              >
                <HarnessMark harness={tab} />
                <span className="mp-name">Add “{typed}”</span>
              </div>
            )}
            {collapsed && (
              <button type="button" className="mp-more" onClick={() => setExpanded(true)}>
                Show more
              </button>
            )}
            {count === 0 && (
              <div className="mp-empty">
                {tab === FAVORITES_TAB && !typed ? "Star a model to keep it here" : "No matches"}
              </div>
            )}
          </div>
        </div>
        <div className="mp-levels">
          <div className="mp-levels-head">
            <span>Reasoning</span>
            {harness && <span className="mp-levels-model">{model ? modelLabel(model).replace("Claude ", "") : harness}</span>}
          </div>
          {levelRows.map((l) => (
            <button
              key={l}
              type="button"
              className="mp-level"
              disabled={!canLevel}
              aria-pressed={l === variant}
              onClick={() => {
                onPick(harness, model, l);
                close();
              }}
            >
              <span>{levelLabel(l)}</span>
              {l === variant && <span className="mp-check">✓</span>}
            </button>
          ))}
          {levelRows.length === 0 && (
            <div className="mp-empty">{harness ? `${harness} has no reasoning levels` : "Pick a model first"}</div>
          )}
        </div>
      </div>
      <div className="mp-foot">
        {inherit && (
          <button
            type="button"
            className="mp-refresh"
            onClick={() => {
              inherit.onPick();
              close();
            }}
          >
            {inherit.label}
          </button>
        )}
        <span className={error ? "mp-note error" : "mp-note"} role={error ? "alert" : undefined}>
          {error ||
            (forks && tab !== FAVORITES_TAB && tab !== harness
              ? "Picking here continues as a new thread"
              : tab === FAVORITES_TAB
                ? ""
                : "Type a model id to add it")}
        </span>
        {tab !== FAVORITES_TAB && (
          <button type="button" className="mp-refresh" onClick={refresh} disabled={refreshing}>
            {refreshing ? "Refreshing…" : "Refresh models"}
          </button>
        )}
      </div>
    </div>
  );
}
