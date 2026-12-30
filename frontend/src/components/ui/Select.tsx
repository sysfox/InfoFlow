import {
  Children,
  Fragment,
  forwardRef,
  isValidElement,
  useMemo,
  useState,
  type ChangeEvent,
  type ReactElement,
  type ReactNode,
  type SelectHTMLAttributes,
} from "react";
import { ChevronDown } from "lucide-react";
import { cn } from "./cn";

interface OptionEntry {
  value: string;
  label: ReactNode;
}

function collectOptions(children: ReactNode, out: OptionEntry[] = []): OptionEntry[] {
  Children.forEach(children, (child) => {
    if (!isValidElement(child)) return;
    const el = child as ReactElement<{ value?: string | number | readonly string[]; children?: ReactNode }>;
    if (el.type === "option") {
      const rawVal = el.props.value !== undefined ? el.props.value : el.props.children;
      out.push({
        value: rawVal === undefined || rawVal === null ? "" : String(rawVal),
        label: el.props.children,
      });
    } else if (el.type === "optgroup" || el.type === Fragment) {
      collectOptions(el.props.children, out);
    }
  });
  return out;
}

export interface SelectProps extends SelectHTMLAttributes<HTMLSelectElement> {
  displayLabel?: ReactNode;
  selectClassName?: string;
}

export const Select = forwardRef<HTMLSelectElement, SelectProps>(function Select(
  {
    className,
    selectClassName,
    displayLabel,
    children,
    value,
    defaultValue,
    disabled,
    onChange,
    ...props
  },
  ref
) {
  const isControlled = value !== undefined;
  const [uncontrolledValue, setUncontrolledValue] = useState<string>(() =>
    defaultValue !== undefined ? String(defaultValue) : ""
  );

  const options = useMemo(() => collectOptions(children), [children]);
  const currentValue = isControlled ? String(value ?? "") : uncontrolledValue;

  const resolvedLabel = useMemo<ReactNode>(() => {
    if (displayLabel !== undefined) return displayLabel;
    const match = options.find((opt) => opt.value === currentValue);
    if (match) return match.label;
    return options[0]?.label ?? "";
  }, [displayLabel, options, currentValue]);

  const handleChange = (e: ChangeEvent<HTMLSelectElement>) => {
    if (!isControlled) {
      setUncontrolledValue(e.target.value);
    }
    onChange?.(e);
  };

  return (
    <div
      className={cn(
        "relative inline-flex h-8 min-w-0 items-center justify-between gap-1.5 rounded-md border border-subtle bg-surface-1 px-2.5 text-12 text-primary transition-colors",
        disabled
          ? "cursor-not-allowed bg-layer-disabled text-disabled opacity-60"
          : "hover:bg-layer-1 focus-within:border-accent-strong focus-within:ring-2 focus-within:ring-accent-subtle",
        className
      )}
    >
      <span className="min-w-0 flex-1 truncate">{resolvedLabel}</span>
      <ChevronDown
        className="h-3.5 w-3.5 shrink-0 text-icon-tertiary"
        aria-hidden="true"
      />
      <select
        ref={ref}
        value={value}
        defaultValue={defaultValue}
        disabled={disabled}
        onChange={handleChange}
        className={cn(
          "absolute inset-0 h-full w-full cursor-pointer appearance-none bg-surface-1 text-primary opacity-0 disabled:cursor-not-allowed",
          selectClassName
        )}
        {...props}
      >
        {children}
      </select>
    </div>
  );
});
