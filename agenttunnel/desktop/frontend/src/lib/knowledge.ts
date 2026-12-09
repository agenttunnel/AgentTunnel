import { useCallback, useEffect, useRef, useState } from "react";
import type { Rpc } from "./rpc";

/** One fact in the environment's knowledge graph (knowledge.graph omits body). */
export type KnowledgeNode = {
  id: string;
  kind: string;
  title: string;
  /** Card text drawn from the body; knowledge.graph carries it for every node. */
  summary?: string;
  body?: string;
  projectId?: string;
  threadId?: string;
  author?: string;
  at: string;
};

/** A directed, named link: `from` <rel> `to`. */
export type KnowledgeEdge = { from: string; to: string; rel: string; at: string };

export type KnowledgeGraph = { kinds: string[]; nodes: KnowledgeNode[]; edges: KnowledgeEdge[] };

const EMPTY: KnowledgeGraph = { kinds: [], nodes: [], edges: [] };

/** Coalesces a burst of graph writes (an agent filing several nodes) into one reload. */
const RELOAD_DEBOUNCE_MS = 400;

/**
 * Loads the knowledge graph and reloads it when the daemon says it changed.
 * The pushed nudge carries no data, so a burst of writes costs one fetch.
 */
export function useKnowledgeGraph(rpc: Rpc | null) {
  const [graph, setGraph] = useState<KnowledgeGraph>(EMPTY);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [reload, setReload] = useState(0);
  const timer = useRef<number | undefined>(undefined);

  useEffect(() => {
    if (!rpc) return;
    let live = true;
    setLoading(true);
    rpc
      .call<KnowledgeGraph>("knowledge.graph", {})
      .then((g) => {
        if (!live) return;
        setGraph({ kinds: g.kinds ?? [], nodes: g.nodes ?? [], edges: g.edges ?? [] });
        setError(null);
      })
      .catch((e: unknown) => live && setError(e instanceof Error ? e.message : String(e)))
      .finally(() => live && setLoading(false));
    return () => {
      live = false;
    };
  }, [rpc, reload]);

  useEffect(() => {
    if (!rpc) return;
    const off = rpc.onNotification(({ method }) => {
      if (method !== "knowledge.changed") return;
      window.clearTimeout(timer.current);
      timer.current = window.setTimeout(() => setReload((n) => n + 1), RELOAD_DEBOUNCE_MS);
    });
    return () => {
      off();
      window.clearTimeout(timer.current);
    };
  }, [rpc]);

  const refresh = useCallback(() => setReload((n) => n + 1), []);
  return { graph, loading, error, refresh };
}

/** Every word of the query must appear in the card's title or summary (case-insensitive). */
export function matchesQuery(node: KnowledgeNode, query: string): boolean {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 0) return true;
  const hay = `${node.title}\n${node.summary ?? ""}`.toLowerCase();
  return words.every((w) => hay.includes(w));
}
