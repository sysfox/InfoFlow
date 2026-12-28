import type { ReactNode } from "react";
import { Moon, Sun } from "lucide-react";
import { useTheme } from "../../hooks/useTheme";

export function AuthLayout({
  title,
  subtitle,
  children,
  footer,
}: {
  title: string;
  subtitle?: string;
  children: ReactNode;
  footer?: ReactNode;
}) {
  const { isDark, toggleTheme } = useTheme();

  return (
    <div className="min-h-screen flex flex-col bg-canvas text-primary">
      <header className="flex items-center justify-between px-6 h-14 shrink-0">
        <div className="flex items-center gap-2.5">
          <div className="flex h-7 w-7 items-center justify-center rounded-lg bg-accent-primary text-on-color text-13 font-bold shadow-raised-100">
            IF
          </div>
          <span className="text-15 font-semibold tracking-tight text-primary">InfoFlow</span>
        </div>
        <button
          type="button"
          onClick={toggleTheme}
          aria-label={isDark ? "Switch to light mode" : "Switch to dark mode"}
          className="inline-flex h-8 w-8 items-center justify-center rounded-md border border-subtle bg-surface-1 text-icon-secondary hover:text-icon-primary hover:bg-layer-1 transition-colors"
        >
          {isDark ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
        </button>
      </header>

      <main className="flex-1 flex items-center justify-center px-4 py-10">
        <div className="w-full max-w-md rounded-xl bg-surface-1 border border-subtle shadow-overlay-100 p-7">
          <div className="mb-6">
            <h1 className="text-20 font-semibold text-primary tracking-tight">{title}</h1>
            {subtitle && <p className="mt-1.5 text-13 text-secondary">{subtitle}</p>}
          </div>
          {children}
          {footer && <div className="mt-5 pt-4 border-t border-subtle text-center text-12 text-secondary">{footer}</div>}
        </div>
      </main>
    </div>
  );
}
