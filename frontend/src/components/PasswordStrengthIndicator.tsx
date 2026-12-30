import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { Check, Circle } from "lucide-react";
import { cn } from "./ui/cn";
import {
  CORE_PASSWORD_RULES,
  evaluatePassword,
  PASSWORD_MAX_LENGTH,
  PASSWORD_MIN_LENGTH,
  type PasswordStrengthLevel,
} from "../lib/passwordPolicy";

export interface PasswordStrengthIndicatorProps {
  password: string;
  id?: string;
  className?: string;
  showWhenEmpty?: boolean;
}

const SEGMENT_TONE: Record<Exclude<PasswordStrengthLevel, "empty">, string> = {
  weak: "bg-danger-primary",
  fair: "bg-warning-primary",
  good: "bg-accent-primary",
  strong: "bg-success-primary",
};

const LABEL_TONE: Record<Exclude<PasswordStrengthLevel, "empty">, string> = {
  weak: "text-danger-primary",
  fair: "text-warning-primary",
  good: "text-accent-primary",
  strong: "text-success-primary",
};

export function PasswordStrengthIndicator({
  password,
  id,
  className,
  showWhenEmpty = false,
}: PasswordStrengthIndicatorProps) {
  const { t } = useTranslation("auth");
  const evaluation = useMemo(() => evaluatePassword(password), [password]);

  if (!password && !showWhenEmpty) {
    return null;
  }

  const level = evaluation.level;
  const filledSegments = evaluation.score;

  return (
    <div
      id={id}
      aria-live="polite"
      className={cn("space-y-2 rounded-md border border-subtle bg-layer-1/60 px-3 py-2.5", className)}
    >
      <div className="flex items-center justify-between gap-2">
        <div
          role="progressbar"
          aria-valuemin={0}
          aria-valuemax={4}
          aria-valuenow={filledSegments}
          aria-label={t("passwordPolicy.meterLabel")}
          className="grid flex-1 grid-cols-4 gap-1"
        >
          {[1, 2, 3, 4].map((seg) => {
            const active = level !== "empty" && seg <= filledSegments;
            return (
              <span
                key={seg}
                className={cn(
                  "h-1 rounded-full transition-colors duration-150",
                  active ? SEGMENT_TONE[level] : "bg-layer-2"
                )}
              />
            );
          })}
        </div>
        {level !== "empty" && (
          <span className={cn("shrink-0 text-11 font-medium", LABEL_TONE[level])}>
            {t(`passwordPolicy.levels.${level}`)}
          </span>
        )}
      </div>

      <ul className="grid grid-cols-2 gap-x-3 gap-y-1">
        {CORE_PASSWORD_RULES.map((ruleKey) => {
          const passed = evaluation.rules[ruleKey];
          return (
            <li
              key={ruleKey}
              className={cn(
                "flex items-center gap-1.5 text-11 transition-colors",
                passed ? "text-success-primary" : "text-tertiary"
              )}
            >
              {passed ? (
                <Check className="h-3 w-3 shrink-0" aria-hidden="true" />
              ) : (
                <Circle className="h-2.5 w-2.5 shrink-0 opacity-60" aria-hidden="true" />
              )}
              <span>
                {t(`passwordPolicy.rules.${ruleKey}`, {
                  min: PASSWORD_MIN_LENGTH,
                  max: PASSWORD_MAX_LENGTH,
                })}
              </span>
            </li>
          );
        })}
      </ul>

      {!evaluation.rules.maxLength && (
        <p className="text-11 text-danger-primary">
          {t("passwordPolicy.errors.maxLength", { max: PASSWORD_MAX_LENGTH })}
        </p>
      )}
    </div>
  );
}
