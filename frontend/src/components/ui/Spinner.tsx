import { useTranslation } from "react-i18next";
import { cn } from "./cn";

export type SpinnerTone = "accent" | "current" | "muted";

export interface SpinnerProps {
  size?: "xs" | "sm" | "md" | "lg";
  tone?: SpinnerTone;
  className?: string;
  label?: string;
}

const sizeClasses: Record<NonNullable<SpinnerProps["size"]>, string> = {
  xs: "h-3 w-3 border-[1.5px]",
  sm: "h-4 w-4 border-2",
  md: "h-5 w-5 border-2",
  lg: "h-7 w-7 border-[2.5px]",
};

const toneClasses: Record<SpinnerTone, string> = {
  accent: "text-accent-primary",
  current: "text-current",
  muted: "text-tertiary",
};

export function Spinner({ size = "md", tone = "accent", className, label }: SpinnerProps) {
  const { t } = useTranslation("common");
  return (
    <span
      role="status"
      aria-label={label ?? t("loading")}
      className={cn(
        "inline-block rounded-full border-current border-r-transparent animate-spin motion-reduce:animate-pulse",
        sizeClasses[size],
        toneClasses[tone],
        className
      )}
    />
  );
}
