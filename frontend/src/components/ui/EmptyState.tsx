import type { ReactNode } from "react";
import { cn } from "./cn";

export interface EmptyStateProps {
  icon?: ReactNode;
  title: string;
  description?: string;
  action?: ReactNode;
  className?: string;
}

export function EmptyState({ icon, title, description, action, className }: EmptyStateProps) {
  return (
    <div
      className={cn(
        "flex flex-col items-center justify-center text-center px-6 py-14 rounded-xl border border-dashed border-subtle bg-surface-1/60",
        className
      )}
    >
      {icon && (
        <div className="mb-3 flex h-11 w-11 items-center justify-center rounded-xl bg-layer-2 border border-subtle text-icon-tertiary">
          {icon}
        </div>
      )}
      <h3 className="text-15 font-semibold text-primary">{title}</h3>
      {description && <p className="mt-1.5 max-w-md text-13 text-secondary">{description}</p>}
      {action && <div className="mt-5 flex items-center gap-2">{action}</div>}
    </div>
  );
}
