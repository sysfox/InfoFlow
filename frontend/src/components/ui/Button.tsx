import { forwardRef, type ButtonHTMLAttributes } from "react";
import { cn } from "./cn";
import { Spinner } from "./Spinner";

export type ButtonVariant = "primary" | "secondary" | "outline" | "ghost" | "danger";
export type ButtonSize = "xs" | "sm" | "md" | "lg" | "icon";

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: ButtonSize;
  loading?: boolean;
}

const variantClasses: Record<ButtonVariant, string> = {
  primary:
    "bg-accent-primary text-on-color hover:bg-accent-primary-hover active:bg-accent-primary-active border border-transparent shadow-raised-100",
  secondary:
    "bg-layer-2 text-primary hover:bg-layer-2-hover active:bg-layer-2-active border border-subtle",
  outline:
    "bg-transparent text-primary hover:bg-layer-transparent-hover active:bg-layer-transparent-active border border-strong",
  ghost:
    "bg-transparent text-secondary hover:text-primary hover:bg-layer-transparent-hover active:bg-layer-transparent-active border border-transparent",
  danger:
    "bg-danger-primary text-on-color hover:bg-danger-primary-hover active:bg-danger-primary-active border border-transparent",
};

const sizeClasses: Record<ButtonSize, string> = {
  xs: "h-6 px-2 text-11 gap-1 rounded-[5px]",
  sm: "h-7 px-2.5 text-12 gap-1.5 rounded-md",
  md: "h-8 px-3 text-13 gap-1.5 rounded-md",
  lg: "h-9 px-4 text-14 gap-2 rounded-lg",
  icon: "h-7 w-7 p-0 rounded-md justify-center",
};

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { className, variant = "secondary", size = "md", loading = false, disabled, children, type = "button", ...props },
  ref
) {
  return (
    <button
      ref={ref}
      type={type}
      disabled={disabled || loading}
      data-size={size}
      className={cn(
        "if-btn inline-flex items-center justify-center font-medium whitespace-nowrap select-none",
        "transition-[background-color,border-color,color,transform,opacity] duration-150 motion-safe:active:scale-[0.98]",
        "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-strong",
        "disabled:opacity-50 disabled:cursor-not-allowed disabled:active:scale-100",
        variantClasses[variant],
        sizeClasses[size],
        className
      )}
      {...props}
    >
      {loading && <Spinner size="xs" tone="current" className="shrink-0" />}
      {children}
    </button>
  );
});
