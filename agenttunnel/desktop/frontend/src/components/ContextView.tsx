import { useState, type ComponentProps } from "react";
import { ContextComposer } from "./ContextComposer";
import { ThreadContextPanel } from "./ThreadContextPanel";

type Props = Omit<ComponentProps<typeof ContextComposer>, "threadId"> &
  Pick<ComponentProps<typeof ThreadContextPanel>, "rpcRef" | "activeId" | "busy" | "onError" | "record">;

const VIEWS = [
  { id: "cards", label: "Cards" },
  { id: "notebook", label: "Notebook" },
] as const;

/**
 * The Context center tab: the shared context as a card graph to compose from,
 * or as the notebook to read and correct entry by entry. The parent keys this
 * view by thread, so a switch starts clean.
 */
export function ContextView({ rpcRef, activeId, busy, onError, record, ...cards }: Props) {
  const [view, setView] = useState<(typeof VIEWS)[number]["id"]>("cards");
  return (
    <div className="cx-view">
      <div className="cx-switch" role="group" aria-label="Context view">
        {VIEWS.map((v) => (
          <button key={v.id} type="button" aria-pressed={view === v.id} onClick={() => setView(v.id)}>
            {v.label}
          </button>
        ))}
      </div>
      {view === "cards" ? (
        <ContextComposer
          threadId={activeId}
          rpcRef={rpcRef}
          record={record}
          onError={onError}
          {...cards}
        />
      ) : (
        <div className="stream context-view">
          <ThreadContextPanel
            rpcRef={rpcRef}
            activeId={activeId}
            busy={busy}
            shared={cards.shared}
            onError={onError}
            record={record}
          />
        </div>
      )}
    </div>
  );
}
