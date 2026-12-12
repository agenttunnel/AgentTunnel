import {
  memo,
  useCallback,
  useEffect,
  useMemo,
  useState,
  type CSSProperties,
  type DragEvent,
  type KeyboardEvent,
} from "react";
import {
  G,
  addCard,
  addGroup,
  composeText,
  deriveCards,
  deriveOwners,
  layoutGraph,
  composePrefKey,
  parseCompose,
  ownerHue,
  pruneCompose,
  removeCard,
  removeGroup,
  renameGroup,
  type Compose,
  type ContextCard,
} from "../lib/contextCompose";
import { getPref, setLocalPref } from "../lib/prefs";
import type { Rpc } from "../lib/rpc";
import type { HistoryEntry } from "../lib/history";
import { ContextCardSheet } from "./ContextCardSheet";

/**
 * The thread's context hub as a graph. Left to right: the owners that saved
 * cards (the orchestrator and subagents), the cards, and the groups the user
 * builds by dragging cards in. A group's "Use in next turn" puts its cards in
 * the composer as one block. Groups are kept on this client, per thread; the
 * cards themselves are the thread's shared context, written by agents with
 * `tool context`.
 */

type AgentLike = { id: string; name?: string; role: string };

type Props = {
  threadId: string;
  shared: Record<string, string> | null | undefined;
  sharedOrder: string[] | null | undefined;
  sharedAuthors: Record<string, string> | null | undefined;
  agents: AgentLike[];
  roleNames: Record<string, string>;
  /** Receives a group's composed text; the host puts it in the composer. */
  onUse: (text: string) => void;
  rpcRef: { readonly current: Rpc | null };
  record: (entry: HistoryEntry) => void;
  onError: (message: string) => void;
};

const MIME = "application/x-agenttunnel-context-card";
const hueStyle = (id: string) => ({ "--hue": ownerHue(id) }) as CSSProperties;

type CardNodeProps = {
  card: ContextCard;
  owner: string;
  x: number;
  y: number;
  inActive: boolean;
  onOpen: (title: string) => void;
};

const CardNode = memo(function CardNode({ card, owner, x, y, inActive, onOpen }: CardNodeProps) {
  const onKey = (e: KeyboardEvent) => {
    if (e.key === "Enter" || e.key === " ") {
      e.preventDefault();
      onOpen(card.title);
    }
  };
  return (
    <div
      className={`cx-card${inActive ? " in-active" : ""}`}
      style={{ ...hueStyle(card.ownerId), left: x, top: y }}
      role="button"
      tabIndex={0}
      draggable
      title={`${card.title}\n\n${card.text}\n\nClick, or press Enter, to read and edit it. Drag it onto any group.`}
      aria-label={`${card.title}, from ${owner}. Open`}
      onClick={() => onOpen(card.title)}
      onKeyDown={onKey}
      onDragStart={(e) => {
        e.dataTransfer.setData(MIME, card.title);
        e.dataTransfer.effectAllowed = "copy";
      }}
    >
      <div className="cx-card-title">{card.title}</div>
      <div className="cx-card-text">{card.text}</div>
      <div className="cx-card-owner">{owner}</div>
    </div>
  );
});

export function ContextComposer({
  threadId,
  shared,
  sharedOrder,
  sharedAuthors,
  agents,
  roleNames,
  onUse,
  rpcRef,
  record,
  onError,
}: Props) {
  const [compose, setCompose] = useState<Compose>(() => parseCompose(getPref(composePrefKey(threadId))));
  const [over, setOver] = useState<string | null>(null);
  const [openTitle, setOpenTitle] = useState<string | null>(null);

  const cards = useMemo(() => deriveCards(shared, sharedOrder, sharedAuthors), [shared, sharedOrder, sharedAuthors]);
  const owners = useMemo(() => deriveOwners(cards, agents, roleNames), [cards, agents, roleNames]);
  const byTitle = useMemo(() => new Map(cards.map((c) => [c.title, c])), [cards]);
  const ownerName = useCallback(
    (id: string) => owners.find((o) => o.id === id)?.name ?? id,
    [owners],
  );
  const layout = useMemo(() => layoutGraph(owners, cards, compose.groups), [owners, cards, compose.groups]);

  // Groups outlive restarts; a card that left the hub leaves its groups.
  useEffect(() => {
    setCompose((c) => pruneCompose(c, new Set(byTitle.keys())));
  }, [byTitle]);
  useEffect(() => setLocalPref(composePrefKey(threadId), JSON.stringify(compose)), [threadId, compose]);

  const add = useCallback((title: string) => setCompose((c) => addCard(c, title)), []);
  const open = useCallback((title: string) => setOpenTitle(title), []);
  // A card that left the hub (removed by its owner or the user) closes its sheet.
  const opened = openTitle ? byTitle.get(openTitle) : undefined;
  const active = compose.groups.find((g) => g.id === compose.active);
  const activeCards = useMemo(() => new Set(active?.cards ?? []), [active]);

  const accepts = (e: DragEvent) => e.dataTransfer.types.includes(MIME);
  const dropOn = (groupId: string | null) => (e: DragEvent) => {
    const title = e.dataTransfer.getData(MIME);
    setOver(null);
    if (!title || !byTitle.has(title)) return;
    e.preventDefault();
    setCompose((c) => (groupId ? addCard(c, title, groupId) : addGroup(c, title)));
  };
  const dragOver = (id: string) => (e: DragEvent) => {
    if (!accepts(e)) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = "copy";
    setOver((cur) => (cur === id ? cur : id));
  };

  if (cards.length === 0) {
    return (
      <div className="cx-empty">
        <h3>No context cards yet</h3>
        <p>
          Agents save a card with <code>"$AT_TOOL" tool context --name "…" --text "…"</code>. They show up here
          with the agent that owns them, ready to drag into a group and use in your next turn.
        </p>
      </div>
    );
  }

  return (
    <div className="cx">
      <div className="cx-bar">
        <span className="cx-count">
          {cards.length} {cards.length === 1 ? "card" : "cards"} from {owners.length}{" "}
          {owners.length === 1 ? "owner" : "owners"}
        </span>
        <span className="cx-hint">Drag cards into a group, then use the group in your next turn.</span>
        <button type="button" onClick={() => setCompose((c) => addGroup(c))}>
          New group
        </button>
      </div>
      <div className="cx-scroll">
        <div className="cx-canvas" style={{ width: layout.width, height: layout.height }}>
          <svg className="cx-edges" width={layout.width} height={layout.height} aria-hidden="true">
            {layout.edges.map((e) => (
              <path
                key={e.key}
                d={e.d}
                className={e.group ? (e.group === compose.active ? "cx-edge compose on" : "cx-edge compose") : "cx-edge"}
                style={hueStyle(e.owner)}
              />
            ))}
          </svg>

          {owners.map((o) => {
            const p = layout.owners[o.id];
            const n = cards.filter((c) => c.ownerId === o.id).length;
            return (
              <div
                key={o.id}
                className={`cx-owner${o.lead ? " lead" : ""}`}
                style={{ ...hueStyle(o.id), left: p.x, top: p.y }}
                title={o.id}
              >
                <span className="cx-owner-name">{o.name}</span>
                <span className="cx-owner-sub">
                  {o.lead ? "orchestrator" : "subagent"} · {n}
                </span>
              </div>
            );
          })}

          {cards.map((c) => {
            const p = layout.cards[c.title];
            return (
              <CardNode
                key={c.title}
                card={c}
                owner={ownerName(c.ownerId)}
                x={p.x}
                y={p.y}
                inActive={activeCards.has(c.title)}
                onOpen={open}
              />
            );
          })}

          {compose.groups.map((g) => {
            const p = layout.groups[g.id];
            const text = composeText(g, byTitle, ownerName);
            return (
              <div
                key={g.id}
                className={`cx-group${g.id === compose.active ? " active" : ""}${over === g.id ? " over" : ""}`}
                style={{ left: p.x, top: p.y, height: p.h }}
                onClick={() => setCompose((c) => (c.active === g.id ? c : { ...c, active: g.id }))}
                onDragOver={dragOver(g.id)}
                onDragLeave={() => setOver((cur) => (cur === g.id ? null : cur))}
                onDrop={dropOn(g.id)}
              >
                <div className="cx-group-head">
                  <input
                    value={g.name}
                    aria-label="Group name"
                    maxLength={60}
                    onChange={(e) => setCompose((c) => renameGroup(c, g.id, e.target.value))}
                    onFocus={() => setCompose((c) => (c.active === g.id ? c : { ...c, active: g.id }))}
                  />
                  <button
                    type="button"
                    className="primary"
                    disabled={!text}
                    title="Put this group's cards in the composer for your next turn"
                    onClick={() => onUse(text)}
                  >
                    Use
                  </button>
                  <button
                    type="button"
                    className="cx-x"
                    title="Delete group"
                    aria-label={`Delete ${g.name}`}
                    onClick={() => setCompose((c) => removeGroup(c, g.id))}
                  >
                    ×
                  </button>
                </div>
                <div className="cx-chips">
                  {g.cards.length === 0 && <div className="cx-chip-empty">Drop cards here</div>}
                  {g.cards.map((title) => (
                    <div className="cx-chip" key={title} style={hueStyle(byTitle.get(title)?.ownerId ?? "")}>
                      <span className="cx-chip-title">{title}</span>
                      <button
                        type="button"
                        className="cx-x"
                        aria-label={`Remove ${title} from ${g.name}`}
                        onClick={(e) => {
                          e.stopPropagation();
                          setCompose((c) => removeCard(c, g.id, title));
                        }}
                      >
                        ×
                      </button>
                    </div>
                  ))}
                </div>
              </div>
            );
          })}

          <div
            className={`cx-new${over === "new" ? " over" : ""}`}
            style={{ left: layout.newGroup.x, top: layout.newGroup.y, width: G.groupW, height: G.newGroupH }}
            role="button"
            tabIndex={0}
            onClick={() => setCompose((c) => addGroup(c))}
            onKeyDown={(e) => {
              if (e.key === "Enter" || e.key === " ") {
                e.preventDefault();
                setCompose((c) => addGroup(c));
              }
            }}
            onDragOver={dragOver("new")}
            onDragLeave={() => setOver((cur) => (cur === "new" ? null : cur))}
            onDrop={dropOn(null)}
          >
            + New group — or drop a card here
          </div>
        </div>
      </div>
      {opened && (
        <ContextCardSheet
          key={opened.title}
          threadId={threadId}
          card={opened}
          ownerName={ownerName(opened.ownerId)}
          rpcRef={rpcRef}
          record={record}
          onError={onError}
          onAddToGroup={() => add(opened.title)}
          onClose={() => setOpenTitle(null)}
        />
      )}
    </div>
  );
}
