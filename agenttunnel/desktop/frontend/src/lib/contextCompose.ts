// The context composer's pure model: cards from the thread's shared context,
// the user's groups of them, the graph layout, and the text a group becomes.
// Groups are UI state only; nothing here touches the daemon.

/** One card of the thread's context hub: the title is the shared-context key. */
export type ContextCard = { title: string; text: string; ownerId: string };

/** Who saved cards: an orchestrator or a subagent. */
export type Owner = { id: string; name: string; lead: boolean };

/** A named bundle of cards, by title, in the order the user added them. */
export type ComposeGroup = { id: string; name: string; cards: string[] };

export type Compose = { groups: ComposeGroup[]; active: string | null };

/** The owner id of the first lead, whichever of its names the daemon wrote. A
 * card with no author (the council's, the curator's) belongs to it. */
export const LEAD_OWNER = "agent-orchestrator";
const LEAD_ALIASES = new Set(["", "orchestrator", LEAD_OWNER]);
/** Later leads of a team are agent-orchestrator-lead<N>. */
const isLead = (id: string) => id === LEAD_OWNER || id.startsWith("agent-orchestrator-lead");

export const ownerKey = (author: string | undefined): string =>
  !author || LEAD_ALIASES.has(author) ? LEAD_OWNER : author;

/** Cards in the order they were first saved. */
export function deriveCards(
  shared: Record<string, string> | null | undefined,
  order: string[] | null | undefined,
  authors: Record<string, string> | null | undefined,
): ContextCard[] {
  const out: ContextCard[] = [];
  for (const title of order ?? []) {
    const text = shared?.[title];
    if (text === undefined) continue;
    out.push({ title, text, ownerId: ownerKey(authors?.[title]) });
  }
  return out;
}

type AgentLike = { id: string; name?: string; role: string };

/** Owners that hold at least one card: leads first, then subagents in the
 * order their first card appeared. */
export function deriveOwners(
  cards: ContextCard[],
  agents: AgentLike[],
  roleNames: Record<string, string>,
): Owner[] {
  const byId = new Map(agents.map((a) => [a.id, a]));
  const seen = new Set<string>();
  const out: Owner[] = [];
  for (const c of cards) {
    if (seen.has(c.ownerId)) continue;
    seen.add(c.ownerId);
    const a = byId.get(c.ownerId);
    const lead = isLead(c.ownerId);
    out.push({
      id: c.ownerId,
      lead,
      name: a?.name || roleNames[a?.role ?? ""] || (lead ? "Orchestrator" : c.ownerId),
    });
  }
  return out.sort((a, b) => Number(b.lead) - Number(a.lead));
}

/** A stable hue per owner, so a card and its edge share a color. */
export function ownerHue(id: string): number {
  let h = 0;
  for (let i = 0; i < id.length; i++) h = (h * 31 + id.charCodeAt(i)) % 360;
  return h;
}

// --- groups --------------------------------------------------------------

const nextGroupId = (groups: ComposeGroup[]) =>
  `g${groups.reduce((max, g) => Math.max(max, Number(g.id.slice(1)) || 0), 0) + 1}`;

export const emptyCompose: Compose = { groups: [], active: null };

/** Starts a group, optionally holding a first card, and makes it the active one. */
export function addGroup(c: Compose, card?: string): Compose {
  const id = nextGroupId(c.groups);
  const group: ComposeGroup = { id, name: `Group ${id.slice(1)}`, cards: card ? [card] : [] };
  return { groups: [...c.groups, group], active: id };
}

export function renameGroup(c: Compose, id: string, name: string): Compose {
  return { ...c, groups: c.groups.map((g) => (g.id === id ? { ...g, name } : g)) };
}

export function removeGroup(c: Compose, id: string): Compose {
  const groups = c.groups.filter((g) => g.id !== id);
  return { groups, active: c.active === id ? (groups[groups.length - 1]?.id ?? null) : c.active };
}

/** Adds a card to a group. A card already there stays where it is. With no
 * target group the card goes to the active one, or starts the first. */
export function addCard(c: Compose, card: string, groupId?: string | null): Compose {
  const target = groupId ?? c.active;
  if (!target || !c.groups.some((g) => g.id === target)) return addGroup(c, card);
  return {
    groups: c.groups.map((g) =>
      g.id === target && !g.cards.includes(card) ? { ...g, cards: [...g.cards, card] } : g,
    ),
    active: target,
  };
}

export function removeCard(c: Compose, groupId: string, card: string): Compose {
  return {
    ...c,
    groups: c.groups.map((g) => (g.id === groupId ? { ...g, cards: g.cards.filter((t) => t !== card) } : g)),
  };
}

/** Forgets cards the hub no longer holds. Returns the same object when nothing changed. */
export function pruneCompose(c: Compose, live: Set<string>): Compose {
  if (c.groups.every((g) => g.cards.every((t) => live.has(t)))) return c;
  return { ...c, groups: c.groups.map((g) => ({ ...g, cards: g.cards.filter((t) => live.has(t)) })) };
}

// --- the text a group becomes -------------------------------------------

/** Caps on one card and on the whole block, so a group of long cards cannot
 * flood a prompt. Cards are already small; this is a backstop. */
const CARD_CHARS = 2000;
const BLOCK_CHARS = 12000;

/** The markdown a group adds to the next turn: each card with its title and owner. */
export function composeText(
  group: ComposeGroup,
  cards: Map<string, ContextCard>,
  ownerName: (id: string) => string,
): string {
  const parts: string[] = [];
  let used = 0;
  for (const title of group.cards) {
    const card = cards.get(title);
    if (!card) continue;
    const text = card.text.length > CARD_CHARS ? `${card.text.slice(0, CARD_CHARS)}…` : card.text;
    const part = `### ${card.title} (from ${ownerName(card.ownerId)})\n${text}`;
    if (used + part.length > BLOCK_CHARS) break;
    used += part.length;
    parts.push(part);
  }
  if (parts.length === 0) return "";
  return `Context to use for this turn — ${group.name}:\n\n${parts.join("\n\n")}`;
}

// --- layout --------------------------------------------------------------

/** Fixed geometry: the graph is laid out by arithmetic, never measured, so
 * edges stay exact and a hundred cards cost no layout reads. The styles use
 * the same numbers (see .cx-* in styles/agents.css). */
export const G = {
  ownerW: 168,
  ownerH: 44,
  cardW: 268,
  cardH: 92,
  cardGap: 10,
  groupW: 268,
  groupHead: 40,
  chipH: 28,
  chipGap: 4,
  groupPad: 8,
  groupGap: 14,
  newGroupH: 56,
  colGap: 96,
  pad: 16,
} as const;

export type Pos = { x: number; y: number };
export type Edge = { key: string; d: string; owner: string; group?: string };

export type Layout = {
  width: number;
  height: number;
  owners: Record<string, Pos>;
  cards: Record<string, Pos>;
  groups: Record<string, Pos & { h: number }>;
  /** Where the "new group" drop target sits. */
  newGroup: Pos;
  edges: Edge[];
};

const chips = (n: number) => Math.max(1, n);
export const groupHeight = (cardCount: number) =>
  G.groupHead + G.groupPad * 2 + chips(cardCount) * G.chipH + (chips(cardCount) - 1) * G.chipGap;

const curve = (x1: number, y1: number, x2: number, y2: number) => {
  const mid = (x2 - x1) / 2;
  return `M${x1},${y1} C${x1 + mid},${y1} ${x2 - mid},${y2} ${x2},${y2}`;
};

/** Cards stack grouped by owner, each owner node centered on its run; groups
 * stack in the last column with an edge from every card they hold. */
export function layoutGraph(owners: Owner[], cards: ContextCard[], groups: ComposeGroup[]): Layout {
  const cardX = G.pad + G.ownerW + G.colGap;
  const groupX = cardX + G.cardW + G.colGap;
  const out: Layout = {
    width: groupX + G.groupW + G.pad,
    height: 0,
    owners: {},
    cards: {},
    groups: {},
    newGroup: { x: groupX, y: G.pad },
    edges: [],
  };

  const byOwner = new Map<string, ContextCard[]>();
  for (const c of cards) byOwner.set(c.ownerId, [...(byOwner.get(c.ownerId) ?? []), c]);

  let y = G.pad;
  for (const o of owners) {
    const run = byOwner.get(o.id) ?? [];
    const top = y;
    for (const c of run) {
      out.cards[c.title] = { x: cardX, y };
      y += G.cardH + G.cardGap;
    }
    const runH = run.length * (G.cardH + G.cardGap) - G.cardGap;
    const oy = top + Math.max(0, (runH - G.ownerH) / 2);
    out.owners[o.id] = { x: G.pad, y: oy };
    for (const c of run) {
      out.edges.push({
        key: `o:${c.title}`,
        owner: o.id,
        d: curve(G.pad + G.ownerW, oy + G.ownerH / 2, cardX, out.cards[c.title].y + G.cardH / 2),
      });
    }
  }

  const ownerOf = new Map(cards.map((c) => [c.title, c.ownerId]));
  let gy = G.pad;
  for (const g of groups) {
    out.groups[g.id] = { x: groupX, y: gy, h: groupHeight(g.cards.length) };
    g.cards.forEach((title, i) => {
      const p = out.cards[title];
      if (!p) return;
      const chipY = gy + G.groupHead + G.groupPad + i * (G.chipH + G.chipGap) + G.chipH / 2;
      out.edges.push({
        key: `g:${g.id}:${title}`,
        owner: ownerOf.get(title) ?? LEAD_OWNER,
        group: g.id,
        d: curve(cardX + G.cardW, p.y + G.cardH / 2, groupX, chipY),
      });
    });
    gy += out.groups[g.id].h + G.groupGap;
  }
  out.newGroup = { x: groupX, y: gy };
  out.height = Math.max(y - G.cardGap, gy + G.newGroupH) + G.pad;
  return out;
}

// --- persistence ---------------------------------------------------------

/** The pref a thread's groups are kept under, on this client only. */
export const composePrefKey = (threadId: string) => `at.contextCompose.${threadId}`;

/** Reads saved groups; anything unreadable is no groups. */
export function parseCompose(raw: string | null): Compose {
  try {
    if (!raw) return emptyCompose;
    const p = JSON.parse(raw) as Partial<Compose>;
    const groups = (Array.isArray(p.groups) ? p.groups : [])
      .filter(
        (g): g is ComposeGroup =>
          !!g && typeof g.id === "string" && typeof g.name === "string" && Array.isArray(g.cards),
      )
      .map((g) => ({ id: g.id, name: g.name, cards: g.cards.filter((t) => typeof t === "string") }));
    const active = groups.some((g) => g.id === p.active) ? (p.active as string) : (groups[groups.length - 1]?.id ?? null);
    return { groups, active };
  } catch {
    return emptyCompose;
  }
}
