import { useEffect, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
  AlertCircle,
  AlertTriangle,
  BookOpen,
  Check,
  CheckCircle2,
  Circle,
  CircleDashed,
  CircleDot,
  Code2,
  Compass,
  Copy,
  Cpu,
  Database,
  Folder,
  Globe,
  Info,
  Layers,
  Rocket,
  Shield,
  Target,
  X,
  XCircle,
  Zap,
} from "lucide-react";
import { Button, cn, Input, Modal } from "../../components/ui";
import type { StateGroup } from "../../types/api";
import { copyToClipboard } from "./constants";

export interface SettingsNavItem<T extends string = string> {
  id: T;
  label: string;
  icon: ReactNode;
  badge?: ReactNode;
  group?: string;
}

export function SettingsLayout<T extends string>({
  title,
  subtitle,
  items,
  activeTab,
  onSelectTab,
  headerBadge,
  children,
}: {
  title: string;
  subtitle?: string;
  items: SettingsNavItem<T>[];
  activeTab: T;
  onSelectTab: (tab: T) => void;
  headerBadge?: ReactNode;
  children: ReactNode;
}) {
  const { t } = useTranslation("settings");
  // Group items while preserving order
  const groups: { name: string | null; items: SettingsNavItem<T>[] }[] = [];
  for (const item of items) {
    const key = item.group ?? null;
    const existing = groups.find((g) => g.name === key);
    if (existing) existing.items.push(item);
    else groups.push({ name: key, items: [item] });
  }

  return (
    <div className="mx-auto w-full max-w-6xl px-4 py-6 sm:px-6 lg:px-8 lg:py-8">
      {/* Page header */}
      <div className="mb-6 flex flex-wrap items-start justify-between gap-3 border-b border-subtle pb-5">
        <div className="min-w-0">
          <div className="flex items-center gap-2.5">
            <h1 className="text-20 font-semibold tracking-tight text-primary">{title}</h1>
            {headerBadge}
          </div>
          {subtitle && <p className="mt-1 text-13 text-secondary">{subtitle}</p>}
        </div>
      </div>

      <div className="flex flex-col gap-6 lg:flex-row lg:items-start lg:gap-8">
        {/* Desktop left settings sidebar */}
        <aside className="hidden w-56 shrink-0 lg:block" aria-label={t("layout.navAriaLabel")}>
          <nav className="sticky top-6 space-y-5">
            {groups.map((group, idx) => (
              <div key={group.name ?? `group-${idx}`} className="space-y-1">
                {group.name && (
                  <p className="px-2.5 pb-1 text-11 font-medium uppercase tracking-wider text-tertiary">
                    {group.name}
                  </p>
                )}
                {group.items.map((item) => {
                  const isActive = item.id === activeTab;
                  return (
                    <button
                      key={item.id}
                      type="button"
                      onClick={() => onSelectTab(item.id)}
                      aria-current={isActive ? "page" : undefined}
                      className={cn(
                        "flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-13 transition-colors",
                        isActive
                          ? "bg-accent-subtle font-medium text-accent-primary"
                          : "text-secondary hover:bg-layer-transparent-hover hover:text-primary"
                      )}
                    >
                      <span className="shrink-0">{item.icon}</span>
                      <span className="min-w-0 flex-1 truncate">{item.label}</span>
                      {item.badge}
                    </button>
                  );
                })}
              </div>
            ))}
          </nav>
        </aside>

        {/* Mobile/tablet horizontal tabs */}
        <div
          className="-mx-4 flex gap-1 overflow-x-auto border-b border-subtle px-4 pb-2 scrollbar-sm lg:hidden"
          role="tablist"
          aria-label={t("layout.navAriaLabel")}
        >
          {items.map((item) => {
            const isActive = item.id === activeTab;
            return (
              <button
                key={item.id}
                type="button"
                role="tab"
                aria-selected={isActive}
                onClick={() => onSelectTab(item.id)}
                className={cn(
                  "inline-flex shrink-0 items-center gap-1.5 rounded-md px-3 py-1.5 text-12 transition-colors whitespace-nowrap",
                  isActive
                    ? "bg-accent-subtle font-medium text-accent-primary"
                    : "text-secondary hover:bg-layer-transparent-hover hover:text-primary"
                )}
              >
                <span className="shrink-0">{item.icon}</span>
                <span>{item.label}</span>
              </button>
            );
          })}
        </div>

        {/* Main section content */}
        <div className="min-w-0 flex-1 space-y-6">{children}</div>
      </div>
    </div>
  );
}

export function SettingsCard({
  title,
  description,
  actions,
  danger,
  children,
  footer,
  className,
}: {
  title?: string;
  description?: string;
  actions?: ReactNode;
  danger?: boolean;
  children?: ReactNode;
  footer?: ReactNode;
  className?: string;
}) {
  return (
    <section
      className={cn(
        "rounded-xl border bg-surface-1 shadow-raised-100",
        danger ? "border-danger-subtle" : "border-subtle",
        className
      )}
    >
      {(title || description || actions) && (
        <div
          className={cn(
            "flex flex-wrap items-start justify-between gap-3 px-5 py-4",
            Boolean(children || footer) && "border-b",
            danger ? "border-danger-subtle" : "border-subtle"
          )}
        >
          <div className="min-w-0">
            {title && (
              <h2
                className={cn(
                  "text-15 font-semibold leading-snug",
                  danger ? "text-danger-primary" : "text-primary"
                )}
              >
                {title}
              </h2>
            )}
            {description && <p className="mt-1 text-12 text-secondary">{description}</p>}
          </div>
          {actions && <div className="flex shrink-0 items-center gap-2">{actions}</div>}
        </div>
      )}
      {children && <div className="px-5 py-4">{children}</div>}
      {footer && (
        <div
          className={cn(
            "flex flex-wrap items-center justify-between gap-3 rounded-b-xl border-t px-5 py-3",
            danger ? "border-danger-subtle bg-danger-subtle/30" : "border-subtle bg-layer-1/60"
          )}
        >
          {footer}
        </div>
      )}
    </section>
  );
}

export function SettingsNotice({
  variant = "info",
  title,
  children,
  className,
}: {
  variant?: "info" | "warning" | "danger" | "success";
  title?: string;
  children: ReactNode;
  className?: string;
}) {
  const styles = {
    info: {
      box: "border-accent-subtle bg-accent-subtle/60 text-primary",
      icon: <Info className="h-4 w-4 shrink-0 text-accent-primary" />,
    },
    warning: {
      box: "border-warning-subtle bg-warning-subtle/70 text-primary",
      icon: <AlertTriangle className="h-4 w-4 shrink-0 text-warning-primary" />,
    },
    danger: {
      box: "border-danger-subtle bg-danger-subtle/70 text-danger-primary",
      icon: <AlertCircle className="h-4 w-4 shrink-0 text-danger-primary" />,
    },
    success: {
      box: "border-success-subtle bg-success-subtle/70 text-success-primary",
      icon: <CheckCircle2 className="h-4 w-4 shrink-0 text-success-primary" />,
    },
  }[variant];

  return (
    <div
      role={variant === "danger" ? "alert" : "status"}
      className={cn("flex items-start gap-2.5 rounded-lg border px-3.5 py-2.5 text-12", styles.box, className)}
    >
      <span className="mt-0.5">{styles.icon}</span>
      <div className="min-w-0 flex-1 space-y-0.5">
        {title && <p className="font-semibold">{title}</p>}
        <div className="leading-relaxed">{children}</div>
      </div>
    </div>
  );
}

export function ToggleSwitch({
  id,
  checked,
  onChange,
  disabled,
  label,
  description,
}: {
  id?: string;
  checked: boolean;
  onChange: (next: boolean) => void;
  disabled?: boolean;
  label: string;
  description?: string;
}) {
  return (
    <div className="flex items-start justify-between gap-4">
      <div className="min-w-0">
        <label
          htmlFor={id}
          className={cn(
            "block text-13 font-medium text-primary",
            disabled ? "cursor-not-allowed opacity-70" : "cursor-pointer"
          )}
        >
          {label}
        </label>
        {description && <p className="mt-0.5 text-12 text-secondary">{description}</p>}
      </div>
      <button
        id={id}
        type="button"
        role="switch"
        aria-checked={checked}
        disabled={disabled}
        onClick={() => onChange(!checked)}
        className={cn(
          "relative mt-0.5 inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors",
          "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-strong",
          "disabled:cursor-not-allowed disabled:opacity-50",
          checked ? "border-transparent bg-accent-primary" : "border-subtle bg-layer-2"
        )}
      >
        <span
          className={cn(
            "inline-block h-3.5 w-3.5 rounded-full bg-white shadow-sm transition-transform",
            checked ? "translate-x-[18px]" : "translate-x-[2px]"
          )}
        />
      </button>
    </div>
  );
}

export function ColorSwatchPicker({
  value,
  onChange,
  colors,
  allowCustom = false,
  disabled = false,
  label,
}: {
  value: string;
  onChange: (color: string) => void;
  colors: readonly string[];
  allowCustom?: boolean;
  disabled?: boolean;
  label?: string;
}) {
  const { t } = useTranslation("settings");
  const normalized = value.toLowerCase();

  return (
    <div className="space-y-2">
      {label && <span className="block text-12 font-medium text-secondary">{label}</span>}
      <div className="flex flex-wrap items-center gap-2" role="radiogroup" aria-label={label ?? t("common.chooseColor")}>
        {colors.map((color) => {
          const selected = color.toLowerCase() === normalized;
          return (
            <button
              key={color}
              type="button"
              role="radio"
              aria-checked={selected}
              aria-label={t("common.colorAria", { color })}
              title={color}
              disabled={disabled}
              onClick={() => onChange(color)}
              className={cn(
                "flex h-7 w-7 items-center justify-center rounded-full border-2 transition-transform",
                "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-strong",
                "disabled:cursor-not-allowed disabled:opacity-50",
                selected ? "scale-110 border-primary" : "border-transparent hover:scale-105"
              )}
              style={{ backgroundColor: color }}
            >
              {selected && <Check className="h-3.5 w-3.5 text-white drop-shadow-sm" />}
            </button>
          );
        })}

        {allowCustom && (
          <div className="ml-1 flex items-center gap-1.5">
            <input
              type="color"
              aria-label={t("common.customColor")}
              disabled={disabled}
              value={/^#[0-9a-fA-F]{6}$/.test(value) ? value : "#3f76ff"}
              onChange={(e) => onChange(e.target.value)}
              className="h-7 w-7 cursor-pointer rounded border border-subtle bg-surface-1 p-0.5 disabled:cursor-not-allowed"
            />
            <Input
              aria-label={t("common.hexColorCode")}
              value={value}
              disabled={disabled}
              onChange={(e) => onChange(e.target.value)}
              placeholder="#3f76ff"
              maxLength={7}
              className="h-7 w-24 font-code text-12"
            />
          </div>
        )}
      </div>
    </div>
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

export function StateGroupIcon({
  group,
  color,
  className,
}: {
  group: StateGroup;
  color?: string;
  className?: string;
}) {
  const cls = cn("h-4 w-4 shrink-0", className);
  const style = color ? { color } : undefined;
  switch (group) {
    case "backlog":
      return <CircleDashed className={cls} style={style} />;
    case "unstarted":
      return <Circle className={cls} style={style} />;
    case "started":
      return <CircleDot className={cls} style={style} />;
    case "completed":
      return <CheckCircle2 className={cls} style={style} />;
    case "cancelled":
      return <XCircle className={cls} style={style} />;
  }
}

export function CopyableSecretBanner({
  title,
  description,
  value,
  onDismiss,
}: {
  title: string;
  description: string;
  value: string;
  onDismiss: () => void;
}) {
  const { t } = useTranslation("settings");
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await copyToClipboard(value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
    }
  };

  return (
    <div
      role="status"
      className="rounded-xl border border-success-subtle bg-success-subtle/40 p-4 shadow-raised-100"
    >
      <div className="flex items-start justify-between gap-3">
        <div className="flex items-start gap-2.5 min-w-0">
          <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-success-primary" />
          <div className="min-w-0">
            <h3 className="text-13 font-semibold text-primary">{title}</h3>
            <p className="mt-0.5 text-12 text-secondary">{description}</p>
          </div>
        </div>
        <button
          type="button"
          onClick={onDismiss}
          aria-label={t("common.dismissNotice")}
          className="rounded-md p-1 text-icon-tertiary hover:bg-layer-transparent-hover hover:text-icon-primary transition-colors"
        >
          <X className="h-3.5 w-3.5" />
        </button>
      </div>

      <div className="mt-3 flex flex-col gap-2 sm:flex-row sm:items-center">
        <code className="min-w-0 flex-1 break-all rounded-md border border-subtle bg-surface-1 px-3 py-2 font-code text-12 text-primary select-all">
          {value}
        </code>
        <Button
          variant={copied ? "secondary" : "primary"}
          size="md"
          onClick={() => void handleCopy()}
          className="shrink-0"
        >
          {copied ? (
            <>
              <Check className="h-3.5 w-3.5 text-success-primary" />
              <span>{t("common.copied")}</span>
            </>
          ) : (
            <>
              <Copy className="h-3.5 w-3.5" />
              <span>{t("common.copy")}</span>
            </>
          )}
        </Button>
      </div>
    </div>
  );
}

export function ConfirmDeleteModal({
  open,
  onClose,
  onConfirm,
  title,
  description,
  confirmText,
  confirmLabel,
  expectedValue,
  expectedLabel,
  loading = false,
  error,
}: {
  open: boolean;
  onClose: () => void;
  onConfirm: () => void;
  title: string;
  description: ReactNode;
  confirmText?: string;
  confirmLabel?: string;
  expectedValue?: string;
  expectedLabel?: string;
  loading?: boolean;
  error?: string;
}) {
  const { t } = useTranslation("settings");
  const [typed, setTyped] = useState("");
  const target = expectedValue ?? "";
  const needsTyping = Boolean(target);
  const canConfirm = !needsTyping || typed.trim() === target;

  useEffect(() => {
    setTyped("");
  }, [open, expectedValue]);

  const handleClose = () => {
    setTyped("");
    onClose();
  };

  return (
    <Modal
      open={open}
      onClose={handleClose}
      title={title}
      size="sm"
      footer={
        <>
          <Button variant="ghost" onClick={handleClose} disabled={loading}>
            {t("common.cancel")}
          </Button>
          <Button
            variant="danger"
            loading={loading}
            disabled={!canConfirm}
            onClick={onConfirm}
          >
            {confirmText ?? confirmLabel ?? t("common.confirmDelete")}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <div className="text-13 text-secondary leading-relaxed">{description}</div>
        {needsTyping && (
          <Input
            id="confirm-delete-input"
            label={expectedLabel ?? t("common.expectedConfirmLabel", { value: target })}
            placeholder={target}
            value={typed}
            autoFocus
            onChange={(e) => setTyped(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && canConfirm && !loading) {
                e.preventDefault();
                onConfirm();
              }
            }}
          />
        )}
        {error && <SettingsNotice variant="danger">{error}</SettingsNotice>}
      </div>
    </Modal>
  );
}
