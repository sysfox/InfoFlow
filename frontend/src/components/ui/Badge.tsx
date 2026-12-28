import type { HTMLAttributes, ReactNode } from "react";
import { cn } from "./cn";

export type BadgeVariant = "neutral" | "accent" | "success" | "warning" | "danger" | "info";
export type BadgeSize = "sm" | "md";

export interface BadgeProps extends HTMLAttributes<HTMLSpanElement> {
  variant?: BadgeVariant;
  size?: BadgeSize;
  dotColor?: string;
  children: ReactNode;
}

const variantClasses: Record<BadgeVariant, string> = {
  neutral: "bg-layer-2 text-secondary border-subtle",
  accent: "bg-accent-subtle text-accent-primary border-accent-subtle",
  success: "bg-success-subtle text-success-primary border-success-subtle",
  warning: "bg-warning-subtle text-warning-primary border-warning-subtle",
  danger: "bg-danger-subtle text-danger-primary border-danger-subtle",
  info: "bg-info-subtle text-info-primary border-info-subtle",
};

const sizeClasses: Record<BadgeSize, string> = {
  sm: "h-5 px-1.5 text-11 gap-1",
  md: "h-6 px-2 text-12 gap-1.5",
};

export function Badge({
  className,
  variant = "neutral",
  size = "sm",
  dotColor,
  children,
  ...props
}: BadgeProps) {
  return (
    <span
      className={cn(
        "inline-flex items-center rounded-full border font-medium whitespace-nowrap",
        variantClasses[variant],
        sizeClasses[size],
        className
      )}
      {...props}
    >
      {dotColor && (
        <span
          className="h-1.5 w-1.5 rounded-full shrink-0"
          style={{ backgroundColor: dotColor }}
          aria-hidden="true"
        />
      )}
      {children}
    </span>
  );
}
