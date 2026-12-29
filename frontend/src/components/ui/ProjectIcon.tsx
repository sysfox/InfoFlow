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
import { cn } from "./cn";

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
