import type { ReactNode } from "react";
import { useDialogFocus } from "../lib/dialogFocus";

/** A modal sheet over a dimmed overlay: role, modal, name, and focus held inside. */
export function ModalSheet({
  label,
  onDismiss,
  className,
  children,
}: {
  label: string;
  /** Sizes this sheet beside the shared `.sheet`. */
  className?: string;
  onDismiss: () => void;
  children: ReactNode;
}) {
  const box = useDialogFocus<HTMLDivElement>();
  return (
    <div className="overlay" onClick={onDismiss}>
      <div
        ref={box}
        className={className ? `sheet ${className}` : "sheet"}
        role="dialog"
        aria-modal="true"
        aria-label={label}
        tabIndex={-1}
        onClick={(e) => e.stopPropagation()}
      >
        {children}
      </div>
    </div>
  );
}
