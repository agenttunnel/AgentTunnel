// The thread group sheet: labels a thread with the group it sits in. Threads
// with the same label cluster together in the sidebar. The label being typed
// is local, so a keystroke re-renders this sheet only.

import { memo, useState } from "react";
import { useEscapeClose } from "../lib/escape";
import { useDialogFocus } from "../lib/dialogFocus";

export const GroupDialog = memo(function GroupDialog({
  initial,
  groups,
  onSave,
  onCancel,
}: {
  initial: string;
  /** Existing group labels, offered as completions. */
  groups: string[];
  /** Called with the trimmed label; an empty label takes the thread out of its group. */
  onSave: (group: string) => void;
  onCancel: () => void;
}) {
  const [value, setValue] = useState(initial);
  useEscapeClose(onCancel);
  const boxRef = useDialogFocus<HTMLDivElement>();
  const listId = "group-dialog-groups";
  return (
    <div className="overlay" onClick={onCancel}>
      <div className="sheet" role="dialog" aria-modal="true" aria-label="Thread group" tabIndex={-1} ref={boxRef} onClick={(e) => e.stopPropagation()}>
        <div className="sheet-head">
          <strong>Group</strong>
          <button onClick={onCancel}>Cancel</button>
        </div>
        <div className="sheet-body">
          <input
            autoFocus
            value={value}
            list={listId}
            placeholder="Group name — leave empty to ungroup"
            maxLength={40}
            onChange={(e) => setValue(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") onSave(value.trim());
            }}
          />
          <datalist id={listId}>
            {groups.map((g) => (
              <option key={g} value={g} />
            ))}
          </datalist>
          <div className="sheet-actions">
            <button className="primary" onClick={() => onSave(value.trim())}>
              Save
            </button>
          </div>
        </div>
      </div>
    </div>
  );
});
