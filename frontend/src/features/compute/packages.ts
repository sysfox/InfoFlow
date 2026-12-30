import type { InstalledPackageDTO } from "./types";

export interface RequirementSpec {
  raw: string;
  name: string;
  normalized: string;
  constraints: Array<{ op: string; version: string }>;
}

export type PackageCheckStatus = "installed" | "upgrade" | "missing";

export interface PackageCheckItem {
  raw: string;
  name: string;
  normalized: string;
  status: PackageCheckStatus;
  installedVersion?: string;
  note?: "version_mismatch" | "cpu_torch";
}

export interface PackageDiffResult {
  items: PackageCheckItem[];
  installed: PackageCheckItem[];
  pending: PackageCheckItem[];
}

export function normalizePkgName(name: string): string {
  return name.trim().toLowerCase().replace(/[-_.]+/g, "-");
}

function stripLocalSuffix(ver: string): string {
  const idx = ver.indexOf("+");
  return idx >= 0 ? ver.slice(0, idx) : ver;
}

function parseVersionTokens(ver: string): Array<number | string> {
  const clean = stripLocalSuffix(ver.trim()).replace(/^[vV]/, "");
  const tokens: Array<number | string> = [];
  for (const part of clean.split(/[._-]/)) {
    if (!part) continue;
    const match = part.match(/^(\d+)([a-zA-Z]+)?(\d+)?$/);
    if (match) {
      tokens.push(Number(match[1]));
      if (match[2]) tokens.push(match[2].toLowerCase());
      if (match[3]) tokens.push(Number(match[3]));
    } else if (/^\d+$/.test(part)) {
      tokens.push(Number(part));
    } else {
      tokens.push(part.toLowerCase());
    }
  }
  return tokens;
}

export function compareVersions(a: string, b: string): number {
  const ta = parseVersionTokens(a);
  const tb = parseVersionTokens(b);
  const maxLen = Math.max(ta.length, tb.length);
  for (let i = 0; i < maxLen; i += 1) {
    const va = ta[i] ?? 0;
    const vb = tb[i] ?? 0;
    if (typeof va === "number" && typeof vb === "number") {
      if (va !== vb) return va < vb ? -1 : 1;
      continue;
    }
    const sa = String(va);
    const sb = String(vb);
    if (sa !== sb) return sa < sb ? -1 : 1;
  }
  return 0;
}

function matchesWildcardEq(installed: string, target: string): boolean {
  const prefix = target.slice(0, -1).replace(/\.$/, "");
  const inst = stripLocalSuffix(installed.trim());
  return inst === prefix || inst.startsWith(`${prefix}.`);
}

function satisfiesConstraint(installed: string, op: string, target: string): boolean {
  const inst = stripLocalSuffix(installed.trim());
  const tgt = stripLocalSuffix(target.trim());
  if (!tgt || tgt === "*") return true;
  if (tgt.endsWith(".*") && (op === "==" || op === "===")) {
    return matchesWildcardEq(inst, tgt);
  }
  const cmp = compareVersions(inst, tgt);
  switch (op) {
    case "==":
    case "===":
      return cmp === 0;
    case "!=":
      return cmp !== 0;
    case ">=":
      return cmp >= 0;
    case "<=":
      return cmp <= 0;
    case ">":
      return cmp > 0;
    case "<":
      return cmp < 0;
    case "~=": {
      if (cmp < 0) return false;
      const parts = tgt.split(".");
      if (parts.length <= 1) return true;
      const upperParts = parts.slice(0, -1);
      const lastIdx = upperParts.length - 1;
      const lastNum = Number(upperParts[lastIdx]);
      if (!Number.isFinite(lastNum)) return true;
      upperParts[lastIdx] = String(lastNum + 1);
      return compareVersions(inst, upperParts.join(".")) < 0;
    }
    default:
      return true;
  }
}

export function parseRequirementsText(text: string): RequirementSpec[] {
  const out: RequirementSpec[] = [];
  const seen = new Set<string>();
  const lines = text.split(/\r?\n/);
  for (const rawLine of lines) {
    const noComment = rawLine.split("#", 1)[0]?.trim() ?? "";
    if (!noComment) continue;
    // Skip pip option directives (-r, --index-url, -e, etc.)
    if (noComment.startsWith("-")) continue;
    // Strip environment markers (; python_version < ...)
    const specPart = noComment.split(";", 1)[0]?.trim() ?? "";
    if (!specPart) continue;
    // Strip direct URL references (`pkg @ https://...`)
    const atIdx = specPart.indexOf("@");
    const core = (atIdx >= 0 ? specPart.slice(0, atIdx) : specPart).trim();
    const match = core.match(/^([A-Za-z0-9][A-Za-z0-9._-]*)(?:\[[^\]]*\])?(.*)$/);
    if (!match) continue;
    const name = match[1];
    const normalized = normalizePkgName(name);
    if (seen.has(normalized)) continue;
    seen.add(normalized);

    const rest = (match[2] ?? "").trim();
    const constraints: Array<{ op: string; version: string }> = [];
    if (rest && atIdx < 0) {
      for (const piece of rest.split(",")) {
        const cm = piece.trim().match(/^(===|==|!=|>=|<=|~=|>|<)\s*(.+)$/);
        if (cm) {
          constraints.push({ op: cm[1].trim(), version: cm[2].trim() });
        }
      }
    }
    out.push({ raw: specPart, name, normalized, constraints });
  }
  return out;
}

export function diffPackages(
  requested: RequirementSpec[],
  installedPackages: InstalledPackageDTO[],
  options?: { torchCuda?: string | null; hostCudaVersion?: string | null }
): PackageDiffResult {
  const map = new Map<string, InstalledPackageDTO>();
  for (const pkg of installedPackages) {
    const key = normalizePkgName(pkg.name);
    if (!map.has(key)) map.set(key, pkg);
  }

  const hostHasCuda = Boolean(options?.hostCudaVersion);
  const torchIsCpu = !options?.torchCuda;

  const items: PackageCheckItem[] = [];
  const installed: PackageCheckItem[] = [];
  const pending: PackageCheckItem[] = [];

  for (const req of requested) {
    const hit = map.get(req.normalized);
    if (!hit) {
      const item: PackageCheckItem = {
        raw: req.raw,
        name: req.name,
        normalized: req.normalized,
        status: "missing",
      };
      items.push(item);
      pending.push(item);
      continue;
    }

    const versionOk = req.constraints.every((c) =>
      satisfiesConstraint(hit.version, c.op, c.version)
    );
    if (!versionOk) {
      const item: PackageCheckItem = {
        raw: req.raw,
        name: req.name,
        normalized: req.normalized,
        status: "upgrade",
        installedVersion: hit.version,
        note: "version_mismatch",
      };
      items.push(item);
      pending.push(item);
      continue;
    }

    if (req.normalized === "torch" && hostHasCuda && torchIsCpu) {
      const item: PackageCheckItem = {
        raw: req.raw,
        name: req.name,
        normalized: req.normalized,
        status: "upgrade",
        installedVersion: hit.version,
        note: "cpu_torch",
      };
      items.push(item);
      pending.push(item);
      continue;
    }

    const item: PackageCheckItem = {
      raw: req.raw,
      name: req.name,
      normalized: req.normalized,
      status: "installed",
      installedVersion: hit.version,
    };
    items.push(item);
    installed.push(item);
  }

  return { items, installed, pending };
}
