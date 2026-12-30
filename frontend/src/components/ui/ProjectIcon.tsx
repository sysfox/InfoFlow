import { useState } from "react";
import {
  BookOpen,
  Code2,
  Compass,
  Cpu,
  Database,
  Folder,
  Globe,
  Layers,
  Rocket,
  Shield,
  Target,
  Zap,
} from "lucide-react";
import { buildApiUrl } from "../../api/client";
import { projectIdentifierInitials } from "../../lib/projectIdentifier";
import { cn } from "./cn";

function resolveImageSrc(src?: string | null): string | null {
  if (!src) return null;
  const trimmed = src.trim();
  if (!trimmed) return null;
  if (trimmed.startsWith("/") && !trimmed.startsWith("//")) {
    return buildApiUrl(trimmed);
  }
  if (/^https?:\/\//i.test(trimmed)) {
    return trimmed;
  }
  return null;
}

export function ProjectLogo({
  name,
  identifier,
  icon,
  logoUrl,
  className,
  iconClassName,
}: {
  name?: string | null;
  identifier?: string | null;
  icon?: string | null;
  logoUrl?: string | null;
  className?: string;
  iconClassName?: string;
}) {
  const [failedSrc, setFailedSrc] = useState<string | null>(null);
  const resolvedSrc = resolveImageSrc(logoUrl);
  const showImage = Boolean(resolvedSrc && failedSrc !== logoUrl);

  return (
    <span
      className={cn(
        "flex items-center justify-center overflow-hidden rounded-lg bg-accent-subtle text-accent-primary font-bold shrink-0",
        className
      )}
    >
      {showImage ? (
        <img
          src={resolvedSrc!}
          alt={name || identifier || "Project logo"}
          className="h-full w-full object-cover"
          onError={() => setFailedSrc(logoUrl ?? null)}
        />
      ) : icon ? (
        <ProjectIcon name={icon} className={iconClassName} />
      ) : (
        projectIdentifierInitials(identifier ?? "")
      )}
    </span>
  );
}

export function ProjectIcon({ name, className }: { name?: string | null; className?: string }) {
  const cls = cn("h-4 w-4", className);
  switch (name) {
    case "rocket":
      return <Rocket className={cls} />;
    case "code":
      return <Code2 className={cls} />;
    case "layers":
      return <Layers className={cls} />;
    case "zap":
      return <Zap className={cls} />;
    case "shield":
      return <Shield className={cls} />;
    case "globe":
      return <Globe className={cls} />;
    case "database":
      return <Database className={cls} />;
    case "cpu":
      return <Cpu className={cls} />;
    case "target":
      return <Target className={cls} />;
    case "book":
      return <BookOpen className={cls} />;
    case "compass":
      return <Compass className={cls} />;
    case "folder":
    default:
      return <Folder className={cls} />;
  }
}
