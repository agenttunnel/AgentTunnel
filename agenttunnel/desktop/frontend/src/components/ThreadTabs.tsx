// The center tab strip of an open thread: the view tabs (Chat, Review, Files,
// …) left of the rule, the detail panels right of it, and the panel picker.
// Extracted whole from App; which tab is lit and which panels exist stay in
// App's state, this only draws the strip.

import { ASIDE_META, type AsideTabId } from "../lib/commands";
import { ASIDE_PINNED } from "../lib/persisted";
import type { MainTab, ThreadState, ThreadSummary } from "../lib/appTypes";
import type { MinimalModule } from "../lib/minimal";
import { type DocReaderState, docBasename } from "../lib/markdownDocs";
import { tabProps } from "../lib/tabProps";

export type PendingPanelMenu = { x: number; y: number };

export function ThreadTabs({
  tab,
  setTab,
  soloTint,
  thread,
  activeSummary,
  hasDesign,
  soloOnly,
  commentsCount,
  boardCount,
  agentsCount,
  docs,
  minimalShows,
  showPanels,
  asideTabs,
  shownPanel,
  showPanel,
  closePanel,
  setPanelMenu,
}: {
  tab: MainTab;
  setTab: (tab: MainTab) => void;
  /** A solo thread's identity hue, tinting the thread's own tabs. */
  soloTint: string | null;
  thread: ThreadState | null;
  activeSummary: ThreadSummary | null;
  /** This thread carries a design to show. */
  hasDesign: boolean;
  /** Solo threads have no agents, so no graph or peer chat. */
  soloOnly: boolean;
  commentsCount: number;
  boardCount: number;
  /** The agents panel's badge: App's ordered agent list. */
  agentsCount: number;
  /** The doc reader's open documents. */
  docs: DocReaderState;
  minimalShows: (id: MinimalModule) => boolean;
  showPanels: boolean;
  asideTabs: AsideTabId[];
  shownPanel: AsideTabId | null;
  showPanel: (id: AsideTabId) => void;
  closePanel: (id: AsideTabId) => void;
  setPanelMenu: (menu: PendingPanelMenu | null) => void;
}) {
  const sharedCount = Object.keys(thread?.shared ?? {}).length;
  const mailboxCount = thread?.mailbox?.length ?? 0;
  return (
    <div className="tabs" role="tablist" aria-label="Thread view">
      <div
        className={`tab ${tab === "chat" ? "on" : ""}${soloTint ? ` ${soloTint}` : ""}`}
        {...tabProps(tab === "chat", () => setTab("chat"))}
        title="Chat"
      >
        Chat
      </div>
      {hasDesign && (
        <div
          className={`tab ${tab === "design" ? "on" : ""}`}
          {...tabProps(tab === "design", () => setTab("design"))}
          title="The architecture diagrams: edit by hand or ask the planner or designer"
        >
          Design
        </div>
      )}
      {(minimalShows("review") || tab === "review") && !activeSummary?.general && (
        <div
          className={`tab ${tab === "review" ? "on" : ""}${soloTint ? ` ${soloTint}` : ""}`}
          {...tabProps(tab === "review", () => setTab("review"))}
          title="Review"
        >
          Review
          {commentsCount > 0 && <span className="pill">{commentsCount}</span>}
        </div>
      )}
      {(minimalShows("files") || tab === "files") && (
        <div
          className={`tab ${tab === "files" ? "on" : ""}${soloTint ? ` ${soloTint}` : ""}`}
          {...tabProps(tab === "files", () => setTab("files"))}
          title="Files"
        >
          Files
        </div>
      )}
      <div
        className={`tab ${tab === "context" ? "on" : ""}${soloTint ? ` ${soloTint}` : ""}`}
        {...tabProps(tab === "context", () => setTab("context"))}
        title="Context cards and the shared notebook"
      >
        Context
        {sharedCount > 0 && <span className="pill">{sharedCount}</span>}
      </div>
      {!soloOnly && (minimalShows("graph") || tab === "graph") && (
        <div
          className={`tab ${tab === "graph" ? "on" : ""}${soloTint ? ` ${soloTint}` : ""}`}
          {...tabProps(tab === "graph", () => setTab("graph"))}
          title="Graph"
        >
          Graph
          {mailboxCount > 0 && <span className="pill">{mailboxCount}</span>}
        </div>
      )}
      {!soloOnly && (minimalShows("p2p") || tab === "p2p") && (
        <div
          className={`tab ${tab === "p2p" ? "on" : ""}${soloTint ? ` ${soloTint}` : ""}`}
          {...tabProps(tab === "p2p", () => setTab("p2p"))}
          title="Agent messages"
        >
          P2P
          {mailboxCount > 0 && <span className="pill">{mailboxCount}</span>}
        </div>
      )}
      {(minimalShows("board") || tab === "board") && (
        <div
          className={`tab ${tab === "board" ? "on" : ""}`}
          {...tabProps(tab === "board", () => setTab("board"))}
          title="This thread's tasks and agents"
        >
          Tasks
          {boardCount > 0 && <span className="pill">{boardCount}</span>}
        </div>
      )}
      {docs.open.length > 0 && (
        <div
          className={`tab ${tab === "doc" ? "on" : ""}`}
          title={`Documents: ${docs.open.join(", ")}`}
          {...tabProps(tab === "doc", () => setTab("doc"))}
        >
          {docs.panes[0] ? docBasename(docs.panes[0]) : "Docs"}
          {docs.open.length > 1 && <span className="pill">{docs.open.length}</span>}
        </div>
      )}
      {/* Left of the rule the tabs switch the view; right of it, detail panels. */}
      {showPanels && <span className="tabs-sep" aria-hidden="true" />}
      {showPanels && asideTabs.filter((id) => !(soloOnly && id === "agents")).map((id) => (
        <div
          key={id}
          className={`tab ${shownPanel === id ? "on" : ""}`}
          {...tabProps(shownPanel === id, () => showPanel(id))}
        >
          {id === "agents" ? (
            <>
              Agents <span className="pill">{agentsCount}</span>
            </>
          ) : (
            ASIDE_META[id].label
          )}
          {!ASIDE_PINNED.includes(id) && (
            <span
              className="tab-x"
              role="button"
              tabIndex={0}
              title={`Close ${ASIDE_META[id].label}`}
              aria-label={`Close ${ASIDE_META[id].label}`}
              onClick={(e) => {
                e.stopPropagation();
                closePanel(id);
              }}
              onKeyDown={(e) => {
                if (e.key === "Enter" || e.key === " ") {
                  e.preventDefault();
                  e.stopPropagation();
                  closePanel(id);
                }
              }}
            >
              ×
            </span>
          )}
        </div>
      ))}
      {showPanels && (
        <div
          className="tab tab-add"
          role="button"
          tabIndex={0}
          aria-label="Add panel"
          title="Add panel"
          onClick={(e) => {
            const r = e.currentTarget.getBoundingClientRect();
            setPanelMenu({ x: r.left, y: r.bottom + 4 });
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter" || e.key === " ") {
              e.preventDefault();
              const r = e.currentTarget.getBoundingClientRect();
              setPanelMenu({ x: r.left, y: r.bottom + 4 });
            }
          }}
        >
          +
        </div>
      )}
    </div>
  );
}
