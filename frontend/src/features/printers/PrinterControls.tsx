import type { CSSProperties, ReactNode } from "react";
import { cn } from "../../components/ui";

export type ToggleTone = "accent" | "warning" | "success";

export interface ToggleSwitchProps {
  checked: boolean;
  onChange: (next: boolean) => void;
  disabled?: boolean;
  label?: string;
  tone?: ToggleTone;
  size?: "sm" | "md";
  className?: string;
}

const activeTrackTone: Record<ToggleTone, string> = {
  accent: "bg-accent-primary border-accent-primary",
  warning: "bg-warning-primary border-warning-primary",
  success: "bg-success-primary border-success-primary",
};

/** Accessible pill toggle switch driven by local design tokens. */
export function ToggleSwitch({
  checked,
  onChange,
  disabled = false,
  label,
  tone = "accent",
  size = "md",
  className,
}: ToggleSwitchProps) {
  const isSm = size === "sm";
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={cn(
        "relative inline-flex shrink-0 items-center rounded-full border transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-strong disabled:opacity-45 disabled:cursor-not-allowed",
        isSm ? "h-5 w-9" : "h-6 w-10",
        checked ? activeTrackTone[tone] : "bg-layer-2 border-strong",
        className
      )}
    >
      <span
        aria-hidden="true"
        className={cn(
          "pointer-events-none inline-block rounded-full bg-surface-1 shadow-raised-100 transition-transform duration-150",
          isSm ? "h-3.5 w-3.5" : "h-4 w-4",
          checked ? (isSm ? "translate-x-[18px]" : "translate-x-[18px]") : "translate-x-[2px]"
        )}
      />
    </button>
  );
}

export interface ToggleChipProps {
  active: boolean;
  onClick: () => void;
  disabled?: boolean;
  tone?: ToggleTone;
  icon?: ReactNode;
  children: ReactNode;
  className?: string;
  title?: string;
}

const activeChipTone: Record<ToggleTone, string> = {
  accent: "border-accent-primary bg-accent-subtle text-accent-primary font-medium",
  warning: "border-warning-primary bg-warning-subtle text-warning-primary font-medium",
  success: "border-success-primary bg-success-subtle text-success-primary font-medium",
};

const activeDotTone: Record<ToggleTone, string> = {
  accent: "bg-accent-primary",
  warning: "bg-warning-primary",
  success: "bg-success-primary",
};

/** Button with explicit aria-pressed toggle visual state. */
export function ToggleChip({
  active,
  onClick,
  disabled = false,
  tone = "accent",
  icon,
  children,
  className,
  title,
}: ToggleChipProps) {
  return (
    <button
      type="button"
      aria-pressed={active}
      disabled={disabled}
      title={title}
      onClick={onClick}
      className={cn(
        "inline-flex items-center justify-center gap-1.5 h-8 px-2.5 rounded-md border text-12 transition-colors whitespace-nowrap focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-accent-strong disabled:opacity-45 disabled:cursor-not-allowed",
        active
          ? activeChipTone[tone]
          : "border-subtle bg-layer-1 text-secondary hover:text-primary hover:border-strong",
        className
      )}
    >
      {icon ?? (
        <span
          aria-hidden="true"
          className={cn(
            "h-1.5 w-1.5 rounded-full shrink-0 transition-colors",
            active ? activeDotTone[tone] : "bg-strong"
          )}
        />
      )}
      {children}
    </button>
  );
}

export interface SegmentedToggleOption {
  value: boolean;
  label: string;
}

export interface TriStateToggleProps {
  /** `null` means unknown from device telemetry until changed locally. */
  value: boolean | null;
  onChange: (next: boolean) => void;
  disabled?: boolean;
  onLabel: string;
  offLabel: string;
  label: string;
}

/** Honest On/Off segmented toggle that avoids pretending unknown telemetry is on or off. */
export function TriStateToggle({
  value,
  onChange,
  disabled = false,
  onLabel,
  offLabel,
  label,
}: TriStateToggleProps) {
  return (
    <div
      role="group"
      aria-label={label}
      className="inline-flex rounded-md border border-subtle bg-surface-1 p-0.5 gap-0.5 shrink-0"
    >
      <button
        type="button"
        aria-pressed={value === false}
        disabled={disabled}
        onClick={() => onChange(false)}
        className={cn(
          "px-2 py-1 rounded text-11 transition-colors disabled:opacity-45 disabled:cursor-not-allowed",
          value === false
            ? "bg-layer-2-active text-primary font-medium"
            : "text-tertiary hover:text-primary"
        )}
      >
        {offLabel}
      </button>
      <button
        type="button"
        aria-pressed={value === true}
        disabled={disabled}
        onClick={() => onChange(true)}
        className={cn(
          "px-2 py-1 rounded text-11 transition-colors disabled:opacity-45 disabled:cursor-not-allowed",
          value === true
            ? "bg-accent-primary text-on-color font-medium"
            : "text-tertiary hover:text-primary"
        )}
      >
        {onLabel}
      </button>
    </div>
  );
}

export interface OptionSwitchRowProps {
  checked: boolean;
  onChange: (next: boolean) => void;
  disabled?: boolean;
  label: string;
  tone?: ToggleTone;
}

/** Labeled row wrapping a ToggleSwitch with full-row clickable target. */
export function OptionSwitchRow({
  checked,
  onChange,
  disabled = false,
  label,
  tone = "accent",
}: OptionSwitchRowProps) {
  return (
    <div
      className={cn(
        "flex items-center justify-between gap-2 rounded-lg border px-2.5 py-2 text-12 transition-colors",
        checked ? "border-accent-subtle bg-accent-subtle/40 text-primary" : "border-subtle bg-layer-1 text-secondary"
      )}
    >
      <span className="truncate">{label}</span>
      <ToggleSwitch
        size="sm"
        checked={checked}
        onChange={onChange}
        disabled={disabled}
        label={label}
        tone={tone}
      />
    </div>
  );
}

export interface RangeSliderProps {
  value: number;
  min: number;
  max: number;
  step?: number;
  disabled?: boolean;
  ariaLabel?: string;
  tone?: "accent" | "warning";
  onChange: (value: number) => void;
  onCommit?: (value: number) => void;
  className?: string;
}

/** Token-styled range slider with live percentage track fill. */
export function RangeSlider({
  value,
  min,
  max,
  step = 1,
  disabled = false,
  ariaLabel,
  tone = "accent",
  onChange,
  onCommit,
  className,
}: RangeSliderProps) {
  const clamped = Math.min(max, Math.max(min, value));
  const pct = max > min ? ((clamped - min) / (max - min)) * 100 : 0;
  const style = {
    "--if-range-pct": `${pct}%`,
    "--if-range-color": tone === "warning" ? "var(--bg-warning-primary)" : "var(--bg-accent-primary)",
  } as CSSProperties;

  return (
    <input
      type="range"
      min={min}
      max={max}
      step={step}
      value={clamped}
      disabled={disabled}
      aria-label={ariaLabel}
      onChange={(e) => onChange(Number(e.target.value))}
      onMouseUp={(e) => onCommit?.(Number(e.currentTarget.value))}
      onTouchEnd={(e) => onCommit?.(Number(e.currentTarget.value))}
      onKeyUp={(e) => {
        if (
          e.key === "ArrowLeft" ||
          e.key === "ArrowRight" ||
          e.key === "ArrowUp" ||
          e.key === "ArrowDown" ||
          e.key === "Home" ||
          e.key === "End"
        ) {
          onCommit?.(Number(e.currentTarget.value));
        }
      }}
      style={style}
      className={cn("if-range flex-1 min-w-[80px]", className)}
    />
  );
}
