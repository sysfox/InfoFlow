import { useTranslation } from "react-i18next";
import { cn } from "./cn";

export type AvatarSize = "xs" | "sm" | "md" | "lg";

export interface AvatarProps {
  name?: string | null;
  color?: string | null;
  size?: AvatarSize;
  shape?: "circle" | "square";
  className?: string;
}

const sizeClasses: Record<AvatarSize, string> = {
  xs: "h-4 w-4 text-[9px]",
  sm: "h-5 w-5 text-10",
  md: "h-6 w-6 text-11",
  lg: "h-8 w-8 text-13",
};

function getInitials(name?: string | null): string {
  if (!name) return "?";
  const parts = name.trim().split(/\s+/).filter(Boolean);
  if (parts.length === 0) return "?";
  if (parts.length === 1) return parts[0].slice(0, 2).toUpperCase();
  return (parts[0][0] + parts[parts.length - 1][0]).toUpperCase();
}

export function Avatar({
  name,
  color,
  size = "md",
  shape = "circle",
  className,
}: AvatarProps) {
  const { t } = useTranslation("common");
  const bg = color || "var(--bg-accent-primary)";
  return (
    <span
      title={name || undefined}
      aria-label={name || t("labels.userAvatar")}
      className={cn(
        "inline-flex items-center justify-center font-semibold text-white shrink-0 select-none uppercase",
        shape === "circle" ? "rounded-full" : "rounded-md",
        sizeClasses[size],
        className
      )}
      style={{ backgroundColor: bg }}
    >
      {getInitials(name)}
    </span>
  );
}
