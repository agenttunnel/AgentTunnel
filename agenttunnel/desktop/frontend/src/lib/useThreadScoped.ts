import { useCallback, useEffect, useRef, useState } from "react";
import { getPref, setPref } from "./prefs";

/** UI state that belongs to one thread. A thread with no value of its own reads
 * the global default; writing sets only that thread's value. Writing while no
 * thread is selected changes the default. `storageKey` keeps the default across
 * launches; a thread's own values live for the session. */
export function useThreadScoped<T>(threadId: string | null, initial: T | (() => T), storageKey?: string) {
  const [fallback, setFallback] = useState<T>(() => {
    if (storageKey) {
      try {
        const raw = getPref(storageKey);
        if (raw !== null) return JSON.parse(raw) as T;
      } catch {
        /* corrupt: use the built-in default */
      }
    }
    return typeof initial === "function" ? (initial as () => T)() : initial;
  });
  const [byThread, setByThread] = useState<Record<string, T>>({});
  const threadRef = useRef(threadId);
  threadRef.current = threadId;
  const fallbackRef = useRef(fallback);
  fallbackRef.current = fallback;
  useEffect(() => {
    if (!storageKey) return;
    setPref(storageKey, JSON.stringify(fallback));
  }, [fallback, storageKey]);
  const value = threadId !== null && threadId in byThread ? byThread[threadId] : fallback;
  const set = useCallback((next: T | ((prev: T) => T)) => {
    const id = threadRef.current;
    const apply = (prev: T) => (typeof next === "function" ? (next as (p: T) => T)(prev) : next);
    if (id === null) setFallback((prev) => apply(prev));
    else setByThread((prev) => ({ ...prev, [id]: apply(id in prev ? prev[id] : fallbackRef.current) }));
  }, []);
  return [value, set, setFallback] as const;
}
