import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Globe, Moon, Sun } from "lucide-react";
import { useTheme } from "../../hooks/useTheme";
import { useLanguage } from "../../i18n/useLanguage";

export function AuthLayout({
  title,
  subtitle,
  children,
  footer,
}: {
  title: string;
  subtitle?: string;
  children?: ReactNode;
  footer?: ReactNode;
}) {
  const { t } = useTranslation("common");
  const { isDark, toggleTheme } = useTheme();
  const { toggleLanguage } = useLanguage();

  return (
    <div className="min-h-[100dvh] flex flex-col bg-canvas text-primary pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)]">
      <header className="flex items-center justify-between px-4 sm:px-6 h-14 shrink-0">
        <div className="flex items-center gap-2.5">
          <div className="flex h-7 w-7 items-center justify-center rounded-lg bg-accent-primary text-on-color text-13 font-bold shadow-raised-100">
            IF
          </div>
          <span className="text-15 font-semibold tracking-tight text-primary">{t("appName")}</span>
        </div>
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={toggleLanguage}
            aria-label={t("language.toggleAria")}
            className="if-touch-target inline-flex h-10 sm:h-8 items-center gap-1.5 rounded-md border border-subtle bg-surface-1 px-3 sm:px-2.5 text-12 font-medium text-icon-secondary hover:text-icon-primary hover:bg-layer-1 transition-colors"
          >
            <Globe className="h-3.5 w-3.5" />
            <span>{t("language.toggleLabel")}</span>
          </button>
          <button
            type="button"
            onClick={toggleTheme}
            aria-label={isDark ? t("theme.switchToLight") : t("theme.switchToDark")}
            className="if-touch-target inline-flex h-10 w-10 sm:h-8 sm:w-8 items-center justify-center rounded-md border border-subtle bg-surface-1 text-icon-secondary hover:text-icon-primary hover:bg-layer-1 transition-colors"
          >
            {isDark ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
          </button>
        </div>
      </header>

      <main className="flex-1 flex items-center justify-center px-3 sm:px-4 py-6 sm:py-10">
        <div className="if-page-enter w-full max-w-md rounded-xl bg-surface-1 border border-subtle shadow-overlay-100 p-5 sm:p-7">
          <div className="mb-6">
            <h1 className="text-20 font-semibold text-primary tracking-tight">{title}</h1>
            {subtitle && <p className="mt-1.5 text-13 text-secondary">{subtitle}</p>}
          </div>
          {children}
          {footer && (
            <div className="mt-5 pt-4 border-t border-subtle text-center text-12 text-secondary [&_a]:inline-flex [&_a]:items-center [&_a]:min-h-[40px] sm:[&_a]:min-h-0">
              {footer}
            </div>
          )}
        </div>
      </main>
    </div>
  );
}
