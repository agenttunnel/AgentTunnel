import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { Rpc } from "../lib/rpc";
import {
  NO_FILTERS,
  SORT_LABEL,
  ago,
  filterRows,
  groupRows,
  mergeListings,
  sortRows,
  type Filters,
  type PullRow,
  type RepoListing,
  type RequestState,
  type SortKey,
} from "../lib/pullRequests";
import { Checks, PullRequestDetail, StateIcon } from "./PullRequestDetail";

/** A listing this old is read again when the page opens; younger ones show as they are. */
const FRESH_MS = 60_000;
/** Projects listed at once: each is a forge CLI process. */
const AT_ONCE = 4;

type Cached = { listing: RepoListing; at: number };
// Kept outside the component so leaving the page and coming back shows the rows
// at once. Keyed by connection: another daemon has other projects.
const caches = new WeakMap<Rpc, Map<string, Cached>>();
function cacheFor(rpc: Rpc): Map<string, Cached> {
  let cache = caches.get(rpc);
  if (!cache) caches.set(rpc, (cache = new Map()));
  return cache;
}

export type PullRequestsProps = {
  rpc: Rpc | null;
  projects: { id: string; name: string }[];
  /** Shows one project and hides the project picker. */
  projectId?: string;
  /** Opens the request in a new review thread of its project. Throws the reason on failure. */
  onReview: (projectId: string, url: string) => Promise<void>;
};

/**
 * PullRequestsPage lists the pull and merge requests of one project's
 * repository, or of every project's at once, with the chosen one beside the
 * list. Everything is read from the forge through the daemon; nothing is stored.
 */
export const PullRequestsPage = memo(function PullRequestsPage({ rpc, projects, projectId, onReview }: PullRequestsProps) {
  const [state, setState] = useState<RequestState>("open");
  const [picked, setPicked] = useState("");
  const [filters, setFilters] = useState<Filters>(NO_FILTERS);
  const [sort, setSort] = useState<SortKey>("updated");
  const [listings, setListings] = useState<ReadonlyMap<string, RepoListing>>(new Map());
  const [pending, setPending] = useState(0);
  const [selected, setSelected] = useState<PullRow | null>(null);
  // Only the latest load may write, so switching state never mixes listings.
  const loadSeq = useRef(0);

  const scope = projectId ?? picked;
  const inScope = useMemo(() => (scope ? projects.filter((p) => p.id === scope) : projects), [projects, scope]);
  const ids = inScope.map((p) => p.id).join(",");

  const load = useCallback(
    async (force: boolean) => {
      if (!rpc) return;
      const seq = ++loadSeq.current;
      const cache = cacheFor(rpc);
      const queue: string[] = [];
      const known = new Map<string, RepoListing>();
      for (const id of ids ? ids.split(",") : []) {
        const hit = cache.get(`${id}:${state}`);
        if (hit) known.set(id, hit.listing);
        if (force || !hit || Date.now() - hit.at > FRESH_MS) queue.push(id);
      }
      setListings(known);
      let left = queue.length;
      setPending(left);
      const worker = async () => {
        for (let id = queue.shift(); id !== undefined && seq === loadSeq.current; id = queue.shift()) {
          let listing: RepoListing;
          try {
            listing = await rpc.call<RepoListing>("pr.browse", { projectId: id, state });
            if (listing.status === "ready") cache.set(`${id}:${state}`, { listing, at: Date.now() });
          } catch (e) {
            listing = { status: "error", message: e instanceof Error ? e.message : String(e), requests: [] };
          }
          if (seq !== loadSeq.current) return;
          const [at, next] = [id, listing];
          setListings((prev) => new Map(prev).set(at, next));
          setPending(--left);
        }
      };
      await Promise.all(Array.from({ length: AT_ONCE }, worker));
    },
    [rpc, ids, state],
  );

  useEffect(() => {
    void load(false);
  }, [load]);

  const listed = useMemo(() => mergeListings(inScope, listings), [inScope, listings]);
  const groups = useMemo(
    () => groupRows(sortRows(filterRows(listed.rows, filters), sort)),
    [listed, filters, sort],
  );
  const shown = groups.reduce((n, g) => n + g.rows.length, 0);
  const many = inScope.length > 1;

  const select = useCallback((row: PullRow) => setSelected(row), []);
  const changed = useCallback(() => void load(true), [load]);
  const close = useCallback(() => setSelected(null), []);

  // A selection from a project no longer in view goes away with it.
  // The row is taken from the latest listing, so a refresh reaches the open
  // request too; one that has left the listing (merged) keeps its last row.
  const detail =
    selected && inScope.some((p) => p.id === selected.projectId)
      ? (listed.rows.find((r) => r.url === selected.url) ?? selected)
      : null;

  return (
    <div className="prs">
      <div className="prs-toolbar">
        <input
          type="search"
          className="prs-search"
          placeholder="Search pull requests…"
          aria-label="Search pull requests"
          value={filters.query}
          onChange={(e) => setFilters((f) => ({ ...f, query: e.target.value }))}
        />
        <div className="view-toggle" role="group" aria-label="Request state">
          {(["open", "merged", "closed"] as const).map((s) => (
            <button
              key={s}
              className={state === s ? "primary" : undefined}
              aria-pressed={state === s}
              onClick={() => {
                setSelected(null);
                setState(s);
              }}
            >
              {s[0].toUpperCase() + s.slice(1)}
            </button>
          ))}
        </div>
        {!projectId && (
          <select aria-label="Project" value={picked} onChange={(e) => setPicked(e.target.value)}>
            <option value="">All projects</option>
            {projects.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </select>
        )}
        <select aria-label="Sort" value={sort} onChange={(e) => setSort(e.target.value as SortKey)}>
          {(Object.keys(SORT_LABEL) as SortKey[]).map((k) => (
            <option key={k} value={k}>
              {SORT_LABEL[k]}
            </option>
          ))}
        </select>
        <select
          aria-label="Checks filter"
          value={filters.checks}
          onChange={(e) => setFilters((f) => ({ ...f, checks: e.target.value as Filters["checks"] }))}
        >
          <option value="">Any checks</option>
          <option value="passing">Checks passing</option>
          <option value="failing">Checks failing</option>
          <option value="pending">Checks pending</option>
        </select>
        <label className="prs-drafts">
          <input
            type="checkbox"
            checked={filters.drafts}
            onChange={(e) => setFilters((f) => ({ ...f, drafts: e.target.checked }))}
          />
          Drafts
        </label>
        <button onClick={() => void load(true)} disabled={pending > 0}>
          {pending > 0 ? "Refreshing…" : "Refresh"}
        </button>
      </div>

      <div className={`prs-split${detail ? " has-detail" : ""}`}>
        <nav className="prs-list" aria-label="Pull requests">
          {listed.problems.map((p) => (
            <p key={p.projectId} className="prs-problem">
              <strong>{p.projectName}</strong> {p.message}
            </p>
          ))}
          {shown === 0 && (
            <p className="hint prs-none">
              {pending > 0
                ? "Reading pull requests…"
                : projects.length === 0
                  ? "Open a project to see its pull requests."
                  : listed.rows.length > 0
                    ? "Nothing matches these filters."
                    : `No ${state} pull or merge requests.`}
            </p>
          )}
          {groups.map((g) => (
            <section key={g.key} aria-label={g.label}>
              <header className="prs-group">
                {g.label} <span>{g.rows.length}</span>
              </header>
              <ul>
                {g.rows.map((r) => (
                  <li key={r.url}>
                    <Row row={r} where={many ? r.repo : ""} on={detail?.url === r.url} onSelect={select} />
                  </li>
                ))}
              </ul>
            </section>
          ))}
          {listed.clipped.map((c) => (
            <p key={c.repo} className="hint prs-none">
              {c.repo}: {c.listed} of {c.total.toLocaleString()} listed, most recently updated first.
            </p>
          ))}
        </nav>
        <div className="prs-detail">
          {detail && rpc ? (
            <PullRequestDetail key={detail.url} rpc={rpc} row={detail} onReview={onReview} onChanged={changed} onClose={close} />
          ) : (
            <p className="hint prs-none">Select a pull request to read it.</p>
          )}
        </div>
      </div>
    </div>
  );
});

const Row = memo(function Row({
  row,
  where,
  on,
  onSelect,
}: {
  row: PullRow;
  /** The repository, shown when several are listed together. */
  where: string;
  on: boolean;
  onSelect: (row: PullRow) => void;
}) {
  const label = row.labels?.[0];
  return (
    <button type="button" className={`prs-row${on ? " on" : ""}`} aria-current={on || undefined} onClick={() => onSelect(row)}>
      <StateIcon state={row.state} draft={row.draft} />
      <span className="prs-row-title">
        <span className="prs-num">#{row.number}</span> {row.title}
      </span>
      <span className="prs-row-facts">
        {row.checks && <Checks state={row.checks} />}
        {row.review === "approved" && <span className="prs-approved" title="Approved">Approved</span>}
        {(row.additions || row.deletions) ? (
          <>
            <span className="prs-add">+{(row.additions ?? 0).toLocaleString()}</span>
            <span className="prs-del">−{(row.deletions ?? 0).toLocaleString()}</span>
          </>
        ) : null}
      </span>
      <span className="prs-row-meta">
        <span className="prs-who">{row.author}</span>
        {where && <span className="prs-where" title={where}>{where.replace(/^(github|gitlab)\.com\//, "")}</span>}
        {label && (
          <span className="prs-label" style={label.color ? { borderColor: `#${label.color}` } : undefined}>
            {label.name}
            {row.labels!.length > 1 ? ` +${row.labels!.length - 1}` : ""}
          </span>
        )}
      </span>
      <time className="prs-row-time" dateTime={row.updatedAt}>
        {ago(row.updatedAt)}
      </time>
    </button>
  );
});
