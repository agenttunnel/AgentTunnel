import { memo } from "react";
import type { Rpc } from "../lib/rpc";
import { HarnessUpdateChip, harnessUpdateShown, useHarnessUpdates } from "./HarnessUpdateChip";
import { Popover } from "./Popover";
import { UpdateChip, appUpdateShown, useAppUpdate } from "./UpdateChip";

/**
 * The titlebar's one update control. An app release or a harness upgrade shows
 * as its own chip; when both are pending they fold into a single "Updates"
 * chip that opens both, so the titlebar never carries two. It holds its own
 * state, so a check never re-renders the app.
 */
export const Updates = memo(function Updates({ rpc }: { rpc: Rpc | null }) {
  const app = useAppUpdate(rpc);
  const harness = useHarnessUpdates(rpc);
  const showApp = appUpdateShown(app.status);
  const showHarness = harnessUpdateShown(harness);
  if (!showApp && !showHarness) return null;
  if (!showHarness) return <UpdateChip {...app} />;
  if (!showApp) return <HarnessUpdateChip {...harness} />;
  return (
    <Popover
      className="updates-pop"
      title="An AgentTunnel release and harness upgrades are available"
      label="Updates"
      trigger={<span className="update-chip">Updates · 2</span>}
    >
      <div className="updates-body">
        <UpdateChip {...app} />
        <HarnessUpdateChip {...harness} />
      </div>
    </Popover>
  );
});
