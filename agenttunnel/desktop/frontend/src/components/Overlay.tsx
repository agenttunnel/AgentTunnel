import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { Events } from "@wailsio/runtime";
import type { HistoryChange } from "../lib/history";
import { Rpc, discover, rediscover, inDesktopShell, openExternal } from "../lib/rpc";
import { applyRemotePrefs } from "../lib/prefs";
import { loadTheme, paintTheme, onRemoteTheme } from "../lib/themes";
import { changesThreadList } from "../lib/threadFold";
import { STATUS_LABEL, threadStatus } from "../lib/threadStatus";
import {
  commandSections,
  lastReply,
  launcherCommands,
  overlayCounts,
  overlayItems,
  overlayProgress,
  overlaySections,
  preferredProject,
  projectSections,
  type LauncherActions,
  type OverlayItem,
  type OverlayProject,
  type OverlayThread,
} from "../lib/overlay";
import { matchCommands, parseSlash, slashQuery, type SlashCommand } from "../lib/commands";
import { GENERAL_PROJECT } from "../lib/threads";
import {
  INTERVIEW_OPENER,
  LAST_LAUNCH_KEY,
  initialConfig,
  launchCalls,
  nextLastLaunch,
  parseLastLaunch,
} from "../lib/launch";
import type { LaunchConfig, LaunchMode } from "../lib/launch";
import type { HarnessInfo, SettingsView } from "../App";
import { getPref, setPref } from "../lib/prefs";
import { chatTitle, newMasterThread, sendMaster, type MasterMessage } from "../lib/master";
import { LaunchPanel } from "./LaunchPanel";
import { type DropdownOption } from "./Dropdown";
import { SlashMenu } from "./SlashMenu";
import { fmtAge } from "../components/ThreadClock";
import type { AgentQuestion } from "../lib/questions";
import { QuestionCard } from "./QuestionCard";
import { Markdown } from "./Markdown";

/** The thread.get fields the thread view and the preview read. */
type Detail = {
  id: string;
  messages: { author: string; text: string; at?: string }[] | null;
  questions: AgentQuestion[] | null;
  tasks?: { name?: string; title?: string; status?: string }[] | null;
  agents?: Record<string, { status?: string; name?: string; role?: string }> | null;
};

/** One line of the launcher's master orchestrator view. `threadId` is a
 * thread the orchestrator started, offered to open. */
type MasterEntry = { role: "user" | "assistant"; text: string; error?: string; threadId?: string };

/** A side question (/btw) and its answer, shown atop the thread view. */
type BtwNote = { question: string; answer: string | null; error: string | null };

/** Coalesces a burst of thread.changed pushes into one refetch. */
const RELOAD_MS = 250;

/** hide asks the shell to dismiss the launcher, optionally bringing the main window forward. */
function hide(focusMain = false, threadId?: string) {
  try {
    Promise.resolve(
      Events.Emit("at:overlay-hide", { focusMain, ...(threadId ? { threadId } : {}) }),
    ).catch(() => undefined);
  } catch {
    /* not running under the desktop shell */
  }
}

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e));

/**
 * Overlay is the quick launcher the global shortcut (Option+T) summons over any
 * app. It is a plain daemon client: type to start a thread or find one, browse
 * the live list with a preview beside it, then reply, steer, stop, answer a
 * thread's questions, or open it in the desktop window or the web app. A
 * leading "/" runs the composer's slash commands (plus rename, archive and
 * delete) on the highlighted or open thread, and the master orchestrator takes
 * a prompt in its own view.
 *
 * It only fetches while shown: pushes that arrive while it is hidden are
 * dropped, and every summons reloads the list.
 */
export default function Overlay() {
  const rpcRef = useRef<Rpc | null>(null);
  const [online, setOnline] = useState(false);
  const [projects, setProjects] = useState<OverlayProject[]>([]);
  const [threads, setThreads] = useState<OverlayThread[]>([]);
  const [query, setQuery] = useState("");
  /** The prompt waiting for a project: set once "Start a thread" is chosen. */
  const [startPrompt, setStartPrompt] = useState<string | null>(null);
  const [selected, setSelected] = useState(0);
  const [openId, setOpenId] = useState<string | null>(null);
  const [detail, setDetail] = useState<Detail | null>(null);
  const [previewId, setPreviewId] = useState<string | null>(null);
  const [preview, setPreview] = useState<Detail | null>(null);
  const [reply, setReply] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  /** The web app's address, when the daemon serves one. */
  const [webUrl, setWebUrl] = useState("");
  /** A non-error result line for the footer (a command's outcome). */
  const [notice, setNotice] = useState<string | null>(null);
  const [btw, setBtw] = useState<BtwNote | null>(null);
  /** Highlighted row in the reply box's slash menu. */
  const [slashIndex, setSlashIndex] = useState(0);
  // The master orchestrator view: open while masterOpen, and one durable
  // master conversation per summons.
  const [masterOpen, setMasterOpen] = useState(false);
  const [masterEntries, setMasterEntries] = useState<MasterEntry[]>([]);
  const masterThreadRef = useRef<string | null>(null);
  // The start view: open while launchOpen, with the project still to pick and
  // the config Start will pin. The prompt is carried in from the search box.
  const [launchOpen, setLaunchOpen] = useState(false);
  const [launchProject, setLaunchProject] = useState<OverlayProject | null>(null);
  const [launchConfig, setLaunchConfig] = useState<LaunchConfig | null>(null);
  const [launchPrompt, setLaunchPrompt] = useState("");
  const [launchReviewUrl, setLaunchReviewUrl] = useState("");
  const [harnessInfo, setHarnessInfo] = useState<HarnessInfo>({ all: [], available: [], enabled: null, models: null });
  /** The thread /delete armed; a second /delete on it deletes. */
  const armedDeleteRef = useRef<string | null>(null);
  /** The last thread highlighted in the list: what "/" commands act on once
   * the list turns into commands. */
  const lastThreadRef = useRef<string | null>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const replyRef = useRef<HTMLTextAreaElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  // The panel is created hidden; the shell's at:overlay-shown flips this.
  const shown = useRef(false);
  const openIdRef = useRef(openId);
  openIdRef.current = openId;
  const previewIdRef = useRef(previewId);
  previewIdRef.current = previewId;

  const loadList = useCallback(async () => {
    const rpc = rpcRef.current;
    if (!rpc) return;
    const [p, t] = await Promise.all([
      rpc.call<OverlayProject[]>("project.list"),
      rpc.call<OverlayThread[]>("thread.list"),
    ]);
    setProjects(p ?? []);
    setThreads(t ?? []);
  }, []);

  const loadDetail = useCallback(async (id: string) => {
    const rpc = rpcRef.current;
    if (!rpc) return;
    const d = await rpc.call<Detail>("thread.get", { threadId: id });
    if (openIdRef.current === id) setDetail(d);
    if (previewIdRef.current === id) setPreview(d);
  }, []);

  /** Loads the harnesses and roles, and answers the harness a fresh launch
   * should pin: the Orchestrator's, else the first enabled one. */
  const loadHarnesses = useCallback(async (): Promise<string> => {
    const rpc = rpcRef.current;
    if (!rpc) return "";
    const [info, settings] = await Promise.all([
      rpc.call<HarnessInfo>("harness.list"),
      rpc.call<SettingsView>("settings.get").catch(() => null),
    ]);
    if (info) setHarnessInfo(info);
    const enabled = info?.enabled ?? info?.all ?? [];
    return settings?.roles.find((r) => r.id === "orchestrator")?.harness || enabled[0] || "";
  }, []);

  /** Discovers a harness's models and keeps them for the start view's pickers. */
  const refreshModels = useCallback(async (harness: string) => {
    const rpc = rpcRef.current;
    if (!rpc || !harness) return;
    const res = await rpc.call<{ harness: string; models: string[] | null }>("models.refresh", { harness });
    setHarnessInfo((prev) => ({
      ...prev,
      models: { ...(prev.models ?? {}), [res.harness]: res.models ?? [] },
    }));
  }, []);

  const addModel = useCallback(async (harness: string, model: string) => {
    const rpc = rpcRef.current;
    if (!rpc) return;
    const res = await rpc.call<{ harness: string; models: string[] | null }>("models.add", { harness, model });
    setHarnessInfo((prev) => ({
      ...prev,
      models: { ...(prev.models ?? {}), [res.harness]: res.models ?? [] },
    }));
  }, []);

  const enabledHarnesses = harnessInfo.enabled ?? harnessInfo.all;

  /** The harnesses a mode may pin: enabled ones, plus the current value so a
   * disabled harness stays visible instead of silently jumping. */
  const harnessOptionsFor = useCallback(
    (current: string): DropdownOption[] =>
      harnessInfo.all
        .filter((h) => enabledHarnesses.includes(h) || h === current)
        .map((h) => ({ value: h, label: enabledHarnesses.includes(h) ? h : `${h} (disabled)` })),
    [harnessInfo, enabledHarnesses],
  );

  const modelOptions = useCallback(
    (harness: string, current: string): DropdownOption[] => {
      const opts: DropdownOption[] = [{ value: "", label: "model (default)", group: "Default" }];
      const list = harnessInfo.models?.[harness] ?? [];
      const merged = current && !list.includes(current) ? [current, ...list] : list;
      for (const m of merged) {
        const slash = m.indexOf("/");
        opts.push({ value: m, label: m, group: slash > 0 ? m.slice(0, slash) : "Other" });
      }
      return opts;
    },
    [harnessInfo],
  );

  // Connect once; refetch on pushes only while the launcher is on screen.
  useEffect(() => {
    paintTheme(loadTheme());
    let live = true;
    let timer: number | undefined;
    const touched = new Set<string>();
    let listChanged = false;
    const flush = () => {
      timer = undefined;
      if (listChanged) loadList().catch(() => undefined);
      for (const id of touched) {
        if (id === openIdRef.current || id === previewIdRef.current) loadDetail(id).catch(() => undefined);
      }
      listChanged = false;
      touched.clear();
    };
    let rpc: Rpc | null = null;
    discover()
      .then(async (conn) => {
        if (!live) return;
        rpc = new Rpc(conn, rediscover);
        rpc.onStatus((s) => setOnline(s === "online"));
        rpc.onReconnect(() => {
          if (shown.current) loadList().catch(() => undefined);
        });
        rpc.onNotification(({ method, params }) => {
          if (method === "prefs.changed") {
            applyRemotePrefs(params as Record<string, string | null>);
            return;
          }
          if (method !== "thread.changed" || !shown.current) return;
          const p = (params ?? {}) as { threadId?: string; type?: string };
          if (changesThreadList(p.type ?? "")) listChanged = true;
          if (p.threadId) touched.add(p.threadId);
          if (timer === undefined) timer = window.setTimeout(flush, RELOAD_MS);
        });
        // The daemon's launcher push: the shell toggles the panel itself, so
        // this window only has to pass the request along.
        rpc.onLauncher(() => forwardLauncherRef.current());
        await rpc.connect();
        if (!live) return;
        // Published only once open: calls on a socket still connecting reject.
        rpcRef.current = rpc;
        setOnline(true);
        await loadList();
        // Where a browser finds the same app; a daemon that hosts no page omits it.
        rpc
          .call<{ webUrl?: string }>("app.info")
          .then((info) => setWebUrl(info?.webUrl ?? ""))
          .catch(() => setWebUrl(""));
      })
      .catch((e) => live && setError(errText(e)));
    return () => {
      live = false;
      window.clearTimeout(timer);
      rpc?.close();
      rpcRef.current = null;
    };
  }, [loadList, loadDetail]);

  // Another window saved a theme: repaint this panel to match.
  useEffect(() => onRemoteTheme(paintTheme), []);

  // Each summons starts fresh at the search box. Losing focus hides the panel
  // (the shell does it), so blur is when it stops listening.
  useEffect(() => {
    const off = Events.On("at:overlay-shown", () => {
      shown.current = true;
      paintTheme(loadTheme());
      setOpenId(null);
      setDetail(null);
      setPreviewId(null);
      setPreview(null);
      setQuery("");
      setStartPrompt(null);
      setReply("");
      setSelected(0);
      setError(null);
      setNotice(null);
      setBtw(null);
      setMasterOpen(false);
      setMasterEntries([]);
      masterThreadRef.current = null;
      setLaunchOpen(false);
      setLaunchProject(null);
      setLaunchConfig(null);
      setLaunchPrompt("");
      setLaunchReviewUrl("");
      armedDeleteRef.current = null;
      lastThreadRef.current = null;
      inputRef.current?.focus();
      if (rpcRef.current) loadList().catch((e) => setError(errText(e)));
    });
    const onBlur = () => {
      shown.current = false;
    };
    window.addEventListener("blur", onBlur);
    return () => {
      if (typeof off === "function") off();
      window.removeEventListener("blur", onBlur);
    };
  }, [loadList]);

  // The daemon owns the shortcut; its push asks this (the launcher window) to
  // show. Forwarding through the shell keeps one toggle path for both the
  // daemon's push and the shell's own fallback binding. Subscribed in the
  // connect effect below, where the Rpc exists.
  const forwardLauncher = () => {
    try {
      Promise.resolve(Events.Emit("at:overlay", null)).catch(() => undefined);
    } catch {
      /* not running under the desktop shell */
    }
  };
  const forwardLauncherRef = useRef(forwardLauncher);
  forwardLauncherRef.current = forwardLauncher;

  const shell = inDesktopShell();
  // Built once: each command reads the latest actions when it runs.
  const actionsRef = useRef<LauncherActions | null>(null);
  const commands = useMemo(() => launcherCommands(() => actionsRef.current!, shell), [shell]);
  const slashMode = query.trimStart().startsWith("/");
  const targetId = openId ?? lastThreadRef.current;
  const targetTitle = targetId ? threads.find((t) => t.id === targetId)?.title : undefined;
  const sections = useMemo(
    () =>
      startPrompt !== null
        ? projectSections(query, startPrompt, projects, threads)
        : slashMode
          ? commandSections(query, commands, targetTitle)
          : overlaySections(query, projects, threads),
    [startPrompt, slashMode, query, commands, targetTitle, projects, threads],
  );
  const items = useMemo(() => overlayItems(sections), [sections]);
  /** Key → flat position, so each row renders in O(1). */
  const indexOfKey = useMemo(() => new Map(items.map((item, i) => [item.key, i])), [items]);
  const current = Math.min(selected, Math.max(0, items.length - 1));
  const currentItem = items[current];
  const currentThread = currentItem?.kind === "thread" ? currentItem.thread : undefined;
  if (currentThread) lastThreadRef.current = currentThread.id;
  /** The reply box's slash menu: open while a command name is being typed. */
  const replySlash = slashQuery(reply);
  const replyCommands = useMemo(
    () => (replySlash === null || masterOpen ? [] : matchCommands(commands, replySlash)),
    [replySlash, masterOpen, commands],
  );
  const row = openId ? threads.find((t) => t.id === openId) : undefined;
  const running = (row?.runningAgents ?? 0) > 0;
  const pending = useMemo(() => (detail?.questions ?? []).filter((q) => q.status === "pending"), [detail]);
  const latest = useMemo(() => lastReply(detail?.messages), [detail]);
  const tallies = useMemo(
    () => overlayCounts(items.flatMap((i) => (i.kind === "thread" ? [i] : []))),
    [items],
  );
  const progress = useMemo(
    () => overlayProgress(currentThread, preview?.id === currentThread?.id ? preview : null),
    [currentThread, preview],
  );

  useEffect(() => {
    listRef.current?.querySelector(`[data-index="${current}"]`)?.scrollIntoView({ block: "nearest" });
  }, [current]);

  // Fetch the highlighted thread's detail for the preview, and drop the old one
  // at once so the pane never shows another thread's numbers.
  useEffect(() => {
    const id = currentThread?.id;
    if (!id) {
      setPreviewId(null);
      setPreview(null);
      return;
    }
    if (id === previewIdRef.current) return;
    setPreviewId(id);
    setPreview(null);
    loadDetail(id).catch(() => undefined);
  }, [currentThread?.id, loadDetail]);

  const run = async (fn: (rpc: Rpc) => Promise<void>) => {
    const rpc = rpcRef.current;
    if (!rpc || busy) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      await fn(rpc);
    } catch (e) {
      setError(errText(e));
    } finally {
      setBusy(false);
    }
  };

  const openThread = (id: string) => {
    setOpenId(id);
    setDetail(null);
    setReply("");
    setError(null);
    loadDetail(id).catch((e) => setError(errText(e)));
    const t = threads.find((x) => x.id === id);
    if (t?.unseen) rpcRef.current?.call("thread.markSeen", { threadId: id }).catch(() => undefined);
    requestAnimationFrame(() => replyRef.current?.focus());
  };

  const openInApp = (id: string | undefined) =>
    run(async (rpc) => {
      await rpc.call("app.open", id ? { threadId: id } : {});
      // The thread rides the hide: when keep-running destroyed the main
      // window, app.open's broadcast has no page to receive it, and only the
      // shell's recreation path can still land the choice.
      hide(true, id);
    });

  /** openInWeb opens the thread in the browser. The page it loads reads the
   * daemon's own /conn, so it signs in on its own; the launcher only hands the
   * browser a URL. */
  const openInWeb = (id: string | undefined) => {
    if (!webUrl) return;
    openExternal(id ? `${webUrl}/threads/${encodeURIComponent(id)}` : webUrl);
    hide();
  };

  /** Opens the start view for a project, carrying the mode and prompt in from
   * the search box or a `/start` line. The config derives from what the last
   * launch ran on, so the common case is one Enter away. */
  const openLaunch = (project: OverlayProject | null, mode: LaunchMode, prompt = "") => {
    setLaunchProject(project);
    setLaunchPrompt(prompt);
    setLaunchReviewUrl("");
    setLaunchConfig(null);
    setLaunchOpen(true);
    setMasterOpen(false);
    setOpenId(null);
    setQuery("");
    // The panel waits on the harness list: a config built from a guess would
    // pin the wrong harness on a machine whose first isn't the Orchestrator's.
    loadHarnesses()
      .then((harness) => setLaunchConfig({ ...initialConfig(parseLastLaunch(getPref(LAST_LAUNCH_KEY)), harness), mode }))
      .catch((e) => {
        setError(errText(e));
        setLaunchOpen(false);
      });
  };

  /** launch pins the picked config on a fresh thread before its first turn, so
   * the turn runs what the start view shows instead of the roles' defaults. */
  const launch = (projectId: string, cfg: LaunchConfig) =>
    run(async (rpc) => {
      const { threadId } = await rpc.call<{ threadId: string }>("thread.create", { projectId });
      let turned = false;
      try {
        for (const call of launchCalls(threadId, cfg)) await rpc.call(call.method, call.params);
        // A review opens its request before the first message: the daemon fetches
        // the head into the thread's own worktree and records the link.
        const reviewUrl = launchReviewUrl.trim();
        if (cfg.mode === "review" && reviewUrl !== "") {
          await rpc.call("review.open", { threadId, url: reviewUrl });
        }
        const prompt = launchPrompt.trim() || (cfg.mode === "review" ? INTERVIEW_OPENER : "");
        // Detached: the turn belongs to the daemon, not to this launcher.
        if (prompt !== "") {
          await rpc.call("thread.turn.start", { threadId, text: prompt, detach: true });
          turned = true;
        }
      } catch (e) {
        // Nothing ran, so the thread is an empty misconfigured shell: remove it
        // rather than leave it in the list. Once a turn started, the thread is
        // real work and stays; the reason is shown either way.
        if (!turned) await rpc.call("thread.delete", { threadId }).catch(() => undefined);
        await loadList().catch(() => undefined);
        throw e;
      }
      setPref(LAST_LAUNCH_KEY, JSON.stringify(nextLastLaunch(parseLastLaunch(getPref(LAST_LAUNCH_KEY)), cfg)));
      setLaunchOpen(false);
      setLaunchProject(null);
      setLaunchConfig(null);
      setLaunchPrompt("");
      setLaunchReviewUrl("");
      await loadList();
      openThread(threadId);
    });

  /** askMaster sends one message to the master orchestrator and shows its
   * view. The first message makes the conversation durable (it lands in the
   * desktop's master history); if that fails the exchange still runs
   * statelessly with what is on screen as history. */
  const askMaster = (text: string) => {
    const prompt = text.trim();
    if (busy) return;
    setMasterOpen(true);
    setOpenId(null);
    setQuery("");
    requestAnimationFrame(() => replyRef.current?.focus());
    if (prompt === "") return;
    const history: MasterMessage[] = masterEntries.map((e) => ({ role: e.role, text: e.text }));
    setMasterEntries((prev) => [...prev, { role: "user", text: prompt }]);
    setReply("");
    return run(async (rpc) => {
      let tid = masterThreadRef.current;
      if (!tid) {
        try {
          tid = (await newMasterThread(rpc, chatTitle(prompt))).id;
          masterThreadRef.current = tid;
        } catch {
          /* no durable history: the exchange still runs statelessly */
        }
      }
      const r = await sendMaster(rpc, prompt, tid, tid ? [] : history);
      setMasterEntries((prev) => [
        ...prev,
        { role: "assistant", text: r.reply, error: r.error ?? r.warning, threadId: r.threadId },
      ]);
      if ((r.results ?? []).some((x) => x.ok)) await loadList();
    });
  };

  /** onThread runs a command against the open thread, else the one last
   * highlighted in the list. */
  /** Tells the main window about a reversible change, so its undo covers this one. */
  const reportChange = (change: HistoryChange) => {
    Promise.resolve(Events.Emit("at:overlay-change", change)).catch(() => undefined);
  };

  const onThread = (fn: (rpc: Rpc, id: string, title: string) => Promise<void>) => {
    const id = openIdRef.current ?? lastThreadRef.current;
    if (!id) {
      setError("Highlight a thread first, then type the command.");
      return;
    }
    const title = threads.find((t) => t.id === id)?.title ?? "thread";
    return run((rpc) => fn(rpc, id, title));
  };

  const toggleFlag = (field: "autoMode" | "peerMailbox" | "ralph") =>
    onThread(async (rpc, id) => {
      const d = await rpc.call<{ autoMode?: boolean; peerMailbox?: boolean; ralph?: boolean }>("thread.get", { threadId: id });
      const before = !!d[field];
      const enabled = !before;
      const method = { autoMode: "thread.setAutoMode", peerMailbox: "thread.setPeerMailbox", ralph: "thread.setRalph" }[field];
      await rpc.call(method, { threadId: id, enabled });
      const name = { autoMode: "auto mode", peerMailbox: "peer messages", ralph: "ralph loop" }[field];
      reportChange({
        label: `${name} ${enabled ? "on" : "off"}`,
        threadId: id,
        undo: { method, params: { threadId: id, enabled: before } },
        redo: { method, params: { threadId: id, enabled } },
      });
      const title = { autoMode: "Auto mode", peerMailbox: "Peer messages", ralph: "Ralph loop" }[field];
      setNotice(`${title} ${enabled ? "on" : "off"}.`);
    });

  actionsRef.current = {
    forward: (name, arg) => {
      const id = openIdRef.current ?? lastThreadRef.current ?? undefined;
      void run(async (rpc) => {
        await rpc.call("app.open", { ...(id ? { threadId: id } : {}), command: `/${name}${arg ? ` ${arg}` : ""}` });
        hide(true);
      });
    },
    stop: () =>
      onThread(async (rpc, id, title) => {
        await rpc.call("thread.turn.stop", { threadId: id });
        await loadList();
        setNotice(`Stopped “${title}”.`);
      }),
    toggleAuto: () => toggleFlag("autoMode"),
    togglePeers: () => toggleFlag("peerMailbox"),
    toggleRalph: () => toggleFlag("ralph"),
    btw: (question) =>
      onThread(async (rpc, id) => {
        if (openIdRef.current !== id) openThread(id);
        setBtw({ question, answer: null, error: null });
        try {
          const r = await rpc.call<{ answer: string }>("thread.btw", { threadId: id, question });
          setBtw({ question, answer: r.answer, error: null });
        } catch (e) {
          setBtw({ question, answer: null, error: errText(e) });
        }
      }),
    newThread: (prompt) => {
      const p = preferredProject(threads, projects);
      if (!p) setError("Add a project in AgentTunnel first.");
      else openLaunch(p, "implement", prompt);
    },
    start: (mode, prompt) => openLaunch(preferredProject(threads, projects) ?? null, mode, prompt),
    rename: (title) =>
      onThread(async (rpc, id, before) => {
        await rpc.call("thread.rename", { threadId: id, title });
        if (before !== title) {
          reportChange({
            label: "rename",
            threadId: id,
            undo: { method: "thread.rename", params: { threadId: id, title: before } },
            redo: { method: "thread.rename", params: { threadId: id, title } },
          });
        }
        await loadList();
        setNotice(`Renamed to “${title}”.`);
      }),
    archive: () =>
      onThread(async (rpc, id, title) => {
        await rpc.call("thread.setArchived", { threadId: id, enabled: true });
        reportChange({
          label: "archive",
          threadId: id,
          undo: { method: "thread.setArchived", params: { threadId: id, enabled: false } },
          redo: { method: "thread.setArchived", params: { threadId: id, enabled: true } },
        });
        if (openIdRef.current === id) back();
        await loadList();
        setNotice(`Archived “${title}”.`);
      }),
    remove: () =>
      onThread(async (rpc, id, title) => {
        if (armedDeleteRef.current !== id) {
          armedDeleteRef.current = id;
          setNotice(`Run /delete again to delete “${title}”. Its worktree is kept.`);
          return;
        }
        armedDeleteRef.current = null;
        await rpc.call("thread.delete", { threadId: id });
        if (openIdRef.current === id) back();
        lastThreadRef.current = null;
        await loadList();
        setNotice(`Deleted “${title}”.`);
      }),
    master: (text) => void askMaster(text),
  };

  /** runCommand runs a picked command, or completes its name in the box when
   * it still needs an argument (a `<placeholder>`; `right|down` is optional). */
  const runCommand = (cmd: SlashCommand, arg: string, setText: (text: string) => void) => {
    if (cmd.args?.startsWith("<") && arg === "") {
      setText(`/${cmd.name} `);
      return;
    }
    setText("");
    setSelected(0);
    setSlashIndex(0);
    cmd.run(arg);
  };

  const send = () => {
    const text = reply.trim();
    if (masterOpen) return askMaster(text);
    if (busy) return;
    // A slash line naming a known command runs it; anything else is a message.
    const slash = parseSlash(text);
    const cmd = slash && commands.find((c) => c.name === slash.name);
    if (slash && cmd) return runCommand(cmd, slash.arg, setReply);
    if (!openId || text === "") return;
    const id = openId;
    return run(async (rpc) => {
      // A running turn takes the message as steering; otherwise it opens a turn.
      if (running) await rpc.call("thread.steer", { threadId: id, text });
      else await rpc.call("thread.turn.start", { threadId: id, text, detach: true });
      setReply("");
      await Promise.all([loadList(), loadDetail(id)]);
    });
  };

  const stop = () => {
    if (!openId || !running) return;
    const id = openId;
    return run(async (rpc) => {
      await rpc.call("thread.turn.stop", { threadId: id });
      await loadList();
    });
  };

  const activate = (item: OverlayItem | undefined, inApp: boolean) => {
    if (!item) return;
    if (item.kind === "command") runCommand(item.command, item.arg, setQuery);
    else if (item.kind === "master") void askMaster(item.prompt);
    else if (item.kind === "new") {
      setStartPrompt(item.prompt);
      setQuery("");
      setSelected(0);
    } else if (item.kind === "project") {
      // The prompt has its project: the start view takes over from here.
      setStartPrompt(null);
      openLaunch(item.project, "implement", item.prompt);
    }
    else if (inApp && shell) void openInApp(item.thread.id);
    else if (inApp && webUrl) openInWeb(item.thread.id);
    else openThread(item.thread.id);
  };

  const back = () => {
    setOpenId(null);
    setDetail(null);
    setError(null);
    setBtw(null);
    setMasterOpen(false);
    setLaunchOpen(false);
    setReply("");
    requestAnimationFrame(() => inputRef.current?.focus());
  };

  const onSearchKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "ArrowDown" || (e.ctrlKey && e.key === "n")) {
      e.preventDefault();
      setSelected(Math.min(current + 1, Math.max(0, items.length - 1)));
    } else if (e.key === "ArrowUp" || (e.ctrlKey && e.key === "p")) {
      e.preventDefault();
      setSelected(Math.max(current - 1, 0));
    } else if (e.key === "Enter" && !e.nativeEvent.isComposing) {
      e.preventDefault();
      const mod = e.metaKey || e.ctrlKey;
      // Shift+Enter is the browser even though Enter alone opens the thread.
      if (e.shiftKey && mod && webUrl && items[current]?.kind === "thread") {
        openInWeb((items[current] as Extract<OverlayItem, { kind: "thread" }>).thread.id);
        return;
      }
      activate(items[current], mod);
    } else if (e.key === "Tab" && currentItem?.kind === "command") {
      e.preventDefault();
      setQuery(`/${currentItem.command.name}${currentItem.command.args ? " " : ""}`);
    } else if (e.key === "Escape") {
      e.preventDefault();
      if (startPrompt !== null) {
        // Back to the prompt, so it can still be searched or re-chosen.
        setQuery(startPrompt);
        setStartPrompt(null);
        setSelected(0);
      } else if (query) {
        setQuery("");
        setSelected(0);
      } else hide();
    }
  };

  const onThreadKey = (e: KeyboardEvent<HTMLElement>) => {
    if (masterOpen && e.key === "Escape") {
      e.preventDefault();
      back();
      return;
    }
    if (!openId) return;
    const mod = e.metaKey || e.ctrlKey;
    if (e.key === "Escape") {
      e.preventDefault();
      back();
    } else if (mod && e.shiftKey && e.key === "o") {
      e.preventDefault();
      openInWeb(openId);
    } else if (mod && e.key === "o") {
      e.preventDefault();
      if (shell) void openInApp(openId);
      else openInWeb(openId);
    } else if (mod && e.key === ".") {
      e.preventDefault();
      void stop();
    }
  };

  const onReplyKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (replyCommands.length > 0) {
      const at = Math.min(slashIndex, replyCommands.length - 1);
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        const step = e.key === "ArrowDown" ? 1 : -1;
        setSlashIndex((at + step + replyCommands.length) % replyCommands.length);
        return;
      }
      if (e.key === "Tab" || (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing)) {
        e.preventDefault();
        if (e.key === "Tab") setReply(`/${replyCommands[at].name}${replyCommands[at].args ? " " : ""}`);
        else runCommand(replyCommands[at], "", setReply);
        return;
      }
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        setReply("");
        return;
      }
    }
    if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault();
      void send();
    }
  };

  const replyBox = (
    <div className="ql-reply">
      {replyCommands.length > 0 && (
        <SlashMenu
          items={replyCommands}
          index={Math.min(slashIndex, replyCommands.length - 1)}
          onPick={(cmd) => runCommand(cmd, "", setReply)}
        />
      )}
      <textarea
        ref={replyRef}
        rows={2}
        placeholder={masterOpen ? "Ask the orchestrator…" : running ? "Steer the running turn… (/ for commands)" : "Reply… (/ for commands)"}
        value={reply}
        onChange={(e) => {
          setReply(e.target.value);
          setSlashIndex(0);
        }}
        onKeyDown={onReplyKey}
      />
      <button className="primary ql-send" onClick={() => void send()} disabled={busy || reply.trim() === ""}>
        {masterOpen ? "Ask" : running ? "Steer" : "Send"}
      </button>
    </div>
  );

  return (
    <div className="ql" data-busy={busy || undefined}>
      {openId ? (
        <section className="ql-thread" onKeyDown={onThreadKey}>
          <header className="ql-head">
            <button className="ql-back" onClick={back} title="Back (Esc)">
              ←
            </button>
            <span className="ql-head-title">
              <span>{row?.title ?? "Thread"}</span>
              <span className="ql-head-sub">
                {[
                  row ? (row.general ? GENERAL_PROJECT.name : projects.find((p) => p.id === row.projectId)?.name) : undefined,
                  row ? STATUS_LABEL[threadStatus(row)] : "",
                ]
                  .filter(Boolean)
                  .join(" · ")}
              </span>
            </span>
            {shell && (
              <button className="sm" onClick={() => void openInApp(openId)} title="Open in the desktop app (⌘O)">
                Open app
              </button>
            )}
            {webUrl && (
              <button className="sm ghost" onClick={() => openInWeb(openId)} title="Open in the browser (⇧⌘O)">
                Web
              </button>
            )}
          </header>
          <div className="ql-body-thread">
            {btw && (
              <div className="ql-btw">
                <div className="ql-pv-label">By the way · {btw.question}</div>
                {btw.error ? (
                  <p className="ql-error">{btw.error}</p>
                ) : btw.answer === null ? (
                  <p className="ql-empty">Asking…</p>
                ) : (
                  <Markdown text={btw.answer} />
                )}
              </div>
            )}
            {pending.map((q) => (
              <QuestionCard
                key={q.questionId}
                question={q}
                askedBy={q.agentId}
                onAnswer={async (selected, text) => {
                  await rpcRef.current?.call("question.answer", {
                    threadId: openId,
                    questionId: q.questionId,
                    selected,
                    text,
                  });
                  await loadDetail(openId);
                }}
                onDismiss={async () => {
                  await rpcRef.current?.call("question.dismiss", { threadId: openId, questionId: q.questionId });
                  await loadDetail(openId);
                }}
                onSettled={() => replyRef.current?.focus()}
              />
            ))}
            {latest ? (
              <Markdown text={latest} />
            ) : (
              <p className="ql-empty">{detail ? (running ? "Working…" : "No reply yet.") : "Loading…"}</p>
            )}
          </div>
          {replyBox}
        </section>
      ) : launchOpen && !launchConfig ? (
        <p className="ql-empty">Loading harnesses…</p>
      ) : launchOpen && launchConfig ? (
        <LaunchPanel
          config={launchConfig}
          setConfig={setLaunchConfig}
          // Enabled harnesses validate; the config already pins one, so this is
          // the list a launch may send, not every key the daemon knows.
          harnesses={enabledHarnesses}
          projects={projects}
          project={launchProject}
          setProject={setLaunchProject}
          prompt={launchPrompt}
          setPrompt={setLaunchPrompt}
          reviewUrl={launchReviewUrl}
          setReviewUrl={setLaunchReviewUrl}
          onLaunch={() => launchProject && void launch(launchProject.id, launchConfig)}
          onCancel={back}
          busy={busy}
          refreshModels={refreshModels}
          addModel={addModel}
          modelOptions={modelOptions}
          harnessOptionsFor={harnessOptionsFor}
        />
      ) : masterOpen ? (
        <section className="ql-thread" onKeyDown={onThreadKey}>
          <header className="ql-head">
            <button className="ql-back" onClick={back} title="Back (Esc)">
              ←
            </button>
            <span className="ql-head-title">
              <span>Master orchestrator</span>
              <span className="ql-head-sub">Starts, steers, stops and renames threads across projects</span>
            </span>
          </header>
          <div className="ql-body-thread">
            {masterEntries.length === 0 && <p className="ql-empty">Ask the orchestrator anything about your threads.</p>}
            {masterEntries.map((m, i) =>
              m.role === "user" ? (
                <p key={i} className="ql-master-user">
                  {m.text}
                </p>
              ) : (
                <div key={i} className="ql-master-reply">
                  <Markdown text={m.text} />
                  {m.error && <p className="ql-error">{m.error}</p>}
                  {m.threadId && (
                    <button className="sm" onClick={() => openThread(m.threadId!)}>
                      Open the started thread
                    </button>
                  )}
                </div>
              ),
            )}
            {busy && <p className="ql-empty">Thinking…</p>}
          </div>
          {replyBox}
        </section>
      ) : (
        <>
          <div className="ql-search">
            <span className="ql-search-icon" aria-hidden="true">
              ⌕
            </span>
            <input
              ref={inputRef}
              autoFocus
              spellCheck={false}
              placeholder={
                startPrompt !== null
                  ? "Pick a project…"
                  : online
                    ? "Ask an agent, find a thread, or / for commands…"
                    : "Connecting to the daemon…"
              }
              value={query}
              onChange={(e) => {
                setQuery(e.target.value);
                setSelected(0);
              }}
              onKeyDown={onSearchKey}
              aria-label="Ask an agent or find a thread"
            />
            <div className="ql-tally">
              {tallies.asking > 0 && <span className="status-chip asking">{tallies.asking} need you</span>}
              {tallies.running > 0 && <span className="status-chip running">{tallies.running} working</span>}
              {tallies.unseen > 0 && <span className="status-chip unseen">{tallies.unseen} done</span>}
            </div>
          </div>

          <div className={`ql-body${currentThread ? "" : " solo"}`}>
            <div className="ql-list" ref={listRef} role="listbox" aria-label="Threads and new prompts">
              {sections.map((section) => (
                <div key={section.key}>
                  {section.title && <div className="ql-section">{section.title}</div>}
                  {section.items.map((item) => {
                    const index = indexOfKey.get(item.key) ?? 0;
                    return (
                      <LauncherRow
                        key={item.key}
                        item={item}
                        index={index}
                        active={index === current}
                        onHover={() => index !== current && setSelected(index)}
                        onClick={(e) => activate(item, e.metaKey || e.ctrlKey)}
                      />
                    );
                  })}
                </div>
              ))}
              {online && items.length === 0 && (
                <p className="ql-empty">
                  {projects.length === 0
                    ? "Add a project in AgentTunnel first."
                    : startPrompt !== null
                      ? "No project matches."
                      : slashMode
                        ? "No such command."
                        : query.trim()
                          ? "No matching threads. Press Enter to start one."
                          : "No threads yet. Type to start one."}
                </p>
              )}
            </div>
            {currentThread && (
              <aside className="ql-preview" aria-label="Thread preview">
                <PreviewPane
                  row={currentThread}
                  detail={preview?.id === currentThread.id ? preview : null}
                  progress={progress}
                />
              </aside>
            )}
          </div>
        </>
      )}
      <footer className="ql-foot">
        {error ? (
          <span className="ql-error">{error}</span>
        ) : notice ? (
          <span className="ql-notice">{notice}</span>
        ) : masterOpen ? (
          <span className="ql-keys">
            <span>
              <kbd className="ql-kbd">↵</kbd> ask
            </span>
            <span>
              <kbd className="ql-kbd">esc</kbd> back
            </span>
          </span>
        ) : openId ? (
          <span className="ql-keys">
            <span>
              <kbd className="ql-kbd">↵</kbd> send
            </span>
            <span>
              <kbd className="ql-kbd">/</kbd> commands
            </span>
            {running && (
              <span>
                <kbd className="ql-kbd">⌘.</kbd> stop
              </span>
            )}
            {shell && (
              <span>
                <kbd className="ql-kbd">⌘O</kbd> app
              </span>
            )}
            {webUrl && (
              <span>
                <kbd className="ql-kbd">⇧⌘O</kbd> web
              </span>
            )}
            <span>
              <kbd className="ql-kbd">esc</kbd> back
            </span>
          </span>
        ) : (
          <span className="ql-keys">
            <span>
              <kbd className="ql-kbd">↑↓</kbd> select
            </span>
            <span>
              <kbd className="ql-kbd">↵</kbd> {ENTER_LABEL[currentItem?.kind ?? "thread"]}
            </span>
            {currentItem?.kind === "command" ? (
              <span>
                <kbd className="ql-kbd">⇥</kbd> complete
              </span>
            ) : (
              <span>
                <kbd className="ql-kbd">/</kbd> commands
              </span>
            )}
            {shell && (
              <span>
                <kbd className="ql-kbd">⌘↵</kbd> app
              </span>
            )}
            {webUrl && (
              <span>
                <kbd className="ql-kbd">⇧⌘↵</kbd> web
              </span>
            )}
            <span>
              <kbd className="ql-kbd">esc</kbd> close
            </span>
          </span>
        )}
      </footer>
    </div>
  );
}

/** What Enter does on the highlighted row, for the footer. */
const ENTER_LABEL: Record<OverlayItem["kind"], string> = {
  thread: "open",
  new: "choose",
  project: "start",
  master: "ask",
  command: "run",
};

/** LauncherRow is one line in the list: a thread, a prompt to start one or
 * hand to the orchestrator, or a slash command. */
function LauncherRow({
  item,
  index,
  active,
  onHover,
  onClick,
}: {
  item: OverlayItem;
  index: number;
  active: boolean;
  onHover: () => void;
  onClick: (e: { metaKey: boolean; ctrlKey: boolean }) => void;
}) {
  if (item.kind === "command") {
    const c = item.command;
    return (
      <div
        data-index={index}
        role="option"
        aria-selected={active}
        className={`ql-row cmd${active ? " on" : ""}`}
        onMouseMove={onHover}
        onClick={onClick}
      >
        <span className="ql-row-main">
          <span className="ql-row-title">
            /{c.name}
            {item.arg ? <em> {item.arg}</em> : c.args && <span className="slash-args"> {c.args}</span>}
          </span>
          <span className="ql-row-sub">{c.description}</span>
        </span>
        {c.hint && <span className="ql-row-meta">{c.hint === "app" ? "opens app" : c.hint}</span>}
      </div>
    );
  }
  if (item.kind === "master") {
    return (
      <div
        data-index={index}
        role="option"
        aria-selected={active}
        className={`ql-row new${active ? " on" : ""}`}
        onMouseMove={onHover}
        onClick={onClick}
      >
        <span className="ql-row-main">
          <span className="ql-row-title">
            Ask the orchestrator <em>“{item.prompt}”</em>
          </span>
          <span className="ql-row-sub">Master orchestrator · acts across all threads</span>
        </span>
        <span className="ql-new-label">↵ ask</span>
      </div>
    );
  }
  if (item.kind === "new") {
    return (
      <div
        data-index={index}
        role="option"
        aria-selected={active}
        className={`ql-row new${active ? " on" : ""}`}
        onMouseMove={onHover}
        onClick={onClick}
      >
        <span className="ql-row-main">
          <span className="ql-row-title">
            Start a thread <em>“{item.prompt}”</em>
          </span>
          <span className="ql-row-sub">Choose a project next</span>
        </span>
        <span className="ql-new-label">↵ choose</span>
      </div>
    );
  }
  if (item.kind === "project") {
    return (
      <div
        data-index={index}
        role="option"
        aria-selected={active}
        className={`ql-row new${active ? " on" : ""}`}
        onMouseMove={onHover}
        onClick={onClick}
      >
        <span className="ql-row-main">
          <span className="ql-row-title">{item.project.name}</span>
          <span className="ql-row-sub">{item.project.path ?? ""}</span>
        </span>
        <span className="ql-new-label">↵ start</span>
      </div>
    );
  }
  const t = item.thread;
  const status = STATUS_LABEL[item.status];
  const running = (t.runningAgents ?? 0) > 0;
  return (
    <div
      data-index={index}
      role="option"
      aria-selected={active}
      className={`ql-row${active ? " on" : ""}`}
      onMouseMove={onHover}
      onClick={onClick}
    >
      <span className="ql-row-main">
        <span className="ql-row-title">{t.title}</span>
        <span className="ql-row-sub">{threadSubtitle(t, item.project?.name)}</span>
      </span>
      <span className="ql-row-side">
        {running && (
          <span className="ql-mark run" title={`${t.runningAgents} agent(s) running`}>
            <i className="ql-dot spin" />
            {t.runningAgents}
          </span>
        )}
        {status && <span className={`status-chip ${item.status}`}>{status}</span>}
        <span className="ql-row-meta">{item.project?.name ?? ""}</span>
      </span>
    </div>
  );
}

/** threadSubtitle is the quiet second line: activity age plus the shape of the
 * work (agents, draft, subthread, schedule). */
function threadSubtitle(t: OverlayThread, projectName?: string): string {
  const bits: string[] = [];
  const age = fmtAge(t.updatedAt);
  if (age) bits.push(age === "now" ? "active now" : `active ${age} ago`);
  if (t.draft) bits.push("draft");
  if (t.parentThreadId) bits.push("subthread");
  if (t.waiting) bits.push("scheduled");
  if ((t.agents ?? 0) > 1) bits.push(`${t.agents} agents`);
  if (bits.length === 0) bits.push(projectName ?? "thread");
  return bits.join(" · ");
}

/** PreviewPane is the right-hand glance at the highlighted thread: status,
 * progress, the plan, the team, and the newest reply. */
function PreviewPane({
  row,
  detail,
  progress,
}: {
  row: OverlayThread;
  detail: Detail | null;
  progress: ReturnType<typeof overlayProgress>;
}) {
  const reply = detail ? lastReply(detail.messages) : undefined;
  const loaded = detail?.id === row.id;
  const agents = loaded ? Object.entries(detail?.agents ?? {}) : [];
  const planPct = progress.tasksTotal > 0 ? Math.round((progress.tasksDone / progress.tasksTotal) * 100) : 0;
  return (
    <>
      <div className="ql-pv-head">
        <span className="ql-pv-title">{row.title}</span>
        <span className={`status-chip ${threadStatus(row)}`}>{STATUS_LABEL[threadStatus(row)]}</span>
      </div>
      <div className="ql-pv-meta">
        {row.worktree?.branch && (
          <span>
            branch <b>{row.worktree.branch}</b>
          </span>
        )}
        <span>
          <b>{row.messages}</b> messages
        </span>
        {row.updatedAt && <span>updated {fmtAge(row.updatedAt)}</span>}
      </div>

      <div className="ql-pv-stats">
        <div className="ql-stat">
          <div className="ql-stat-k">Agents</div>
          <div className={`ql-stat-v${progress.agentsRunning > 0 ? " run" : ""}`}>
            {progress.agentsTotal === 0 ? "—" : `${progress.agentsRunning}/${progress.agentsTotal}`}
          </div>
        </div>
        <div className="ql-stat">
          <div className="ql-stat-k">Done</div>
          <div className={`ql-stat-v${progress.agentsDone > 0 ? " ok" : ""}`}>{progress.agentsDone}</div>
        </div>
        {progress.agentsFailed > 0 && (
          <div className="ql-stat">
            <div className="ql-stat-k">Failed</div>
            <div className="ql-stat-v err">{progress.agentsFailed}</div>
          </div>
        )}
        <div className="ql-stat">
          <div className="ql-stat-k">Messages</div>
          <div className="ql-stat-v">{row.messages}</div>
        </div>
      </div>

      {progress.tasksTotal > 0 && (
        <div>
          <div className="ql-pv-label">
            Plan · {progress.tasksDone}/{progress.tasksTotal} done
          </div>
          <div className="ql-bar" role="progressbar" aria-valuenow={planPct} aria-valuemin={0} aria-valuemax={100}>
            <i style={{ width: `${planPct}%` }} />
          </div>
        </div>
      )}

      {agents.length > 0 && (
        <div>
          <div className="ql-pv-label">Team</div>
          <ul className="ql-team">
            {agents.slice(0, 6).map(([id, a]) => (
              <li key={id}>
                <i className={`ql-dot${a.status === "running" ? " spin" : ""}`} style={dotStyle(a.status)} />
                <span className="ql-team-name">{a.name || a.role || id}</span>
                <span className="ql-team-status">{a.status}</span>
              </li>
            ))}
          </ul>
        </div>
      )}

      <div className="ql-pv-reply-wrap">
        <div className="ql-pv-label">Latest reply</div>
        <div className="ql-pv-reply">
          {!loaded ? (
            <p className="ql-empty">Loading…</p>
          ) : reply ? (
            <Markdown text={reply} />
          ) : (
            <p className="ql-empty">{row.runningAgents ? "Working…" : "No reply yet."}</p>
          )}
        </div>
      </div>
    </>
  );
}

/** dotStyle colours the roster dot by agent status; a running agent keeps the
 * spinner's transparent centre. */
function dotStyle(status?: string): { background: string } {
  switch (status) {
    case "running":
      return { background: "transparent" };
    case "succeeded":
      return { background: "var(--ok)" };
    case "failed":
    case "cancelled":
      return { background: "var(--err)" };
    default:
      return { background: "var(--faint)" };
  }
}
