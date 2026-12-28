import { forwardRef, type InputHTMLAttributes, type ReactNode } from "react";
import { cn } from "./cn";

export interface InputProps extends InputHTMLAttributes<HTMLInputElement> {
  label?: string;
  error?: string;
  hint?: string;
  leftIcon?: ReactNode;
}

export const Input = forwardRef<HTMLInputElement, InputProps>(function Input(
  { className, label, error, hint, leftIcon, id, ...props },
  ref
) {
  const inputEl = (
    <div className="relative flex items-center w-full">
      {leftIcon && (
        <span className="pointer-events-none absolute left-2.5 flex items-center text-icon-tertiary">
          {leftIcon}
        </span>
      )}
      <input
        ref={ref}
        id={id}
        aria-invalid={error ? true : undefined}
        className={cn(
          "w-full h-8 rounded-md bg-surface-1 border text-13 text-primary placeholder:text-placeholder",
          "transition-colors outline-none",
          "focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle",
          "disabled:bg-layer-disabled disabled:text-disabled disabled:cursor-not-allowed",
          error ? "border-danger-strong focus:border-danger-strong focus:ring-danger-subtle" : "border-subtle",
          leftIcon ? "pl-8 pr-3" : "px-3",
          className
        )}
        {...props}
      />
    </div>
  );

  if (!label && !error && !hint) {
    return inputEl;
  }

  return (
    <div className="flex flex-col gap-1.5 w-full">
      {label && (
        <label htmlFor={id} className="text-12 font-medium text-secondary">
          {label}
        </label>
      )}
      {inputEl}
      {error ? (
        <p className="text-12 text-danger-primary">{error}</p>
      ) : hint ? (
        <p className="text-12 text-tertiary">{hint}</p>
      ) : null}
    </div>
  );
});
