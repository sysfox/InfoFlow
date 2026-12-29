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

const CJK_CHAR_RE = /[\u3040-\u30ff\u3400-\u4dbf\u4e00-\u9fff\uac00-\ud7af]/;

function getInitials(name?: string | null): string {
  if (!name) return "?";
  const cleaned = name
    .replace(/\s*[（(][^）)]*[）)]\s*/g, " ")
    .trim();
  const base = cleaned || name.trim();
  if (!base) return "?";

  const firstChar = Array.from(base)[0];
  if (firstChar && CJK_CHAR_RE.test(firstChar)) {
    return firstChar;
  }

  const parts = base.split(/\s+/).filter(Boolean);
  if (parts.length === 0) return "?";
  if (parts.length === 1) return Array.from(parts[0]).slice(0, 2).join("").toUpperCase();
  const first = Array.from(parts[0])[0] ?? "";
  const last = Array.from(parts[parts.length - 1])[0] ?? "";
  return (first + last).toUpperCase();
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
        "inline-flex items-center justify-center overflow-hidden leading-none whitespace-nowrap font-semibold text-white shrink-0 select-none uppercase",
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
