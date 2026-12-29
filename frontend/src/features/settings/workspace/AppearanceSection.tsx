import { useTranslation } from "react-i18next";
import { Check, Globe, Languages, Monitor, Moon, Sun } from "lucide-react";
import { useTheme, type ThemePreference } from "../../../hooks/useTheme";
import { useLanguage } from "../../../i18n/useLanguage";
import type { LanguagePreference } from "../../../i18n/types";
import { cn } from "../../../components/ui";
import { SettingsCard } from "../SettingsComponents";

const THEME_OPTION_META: {
  id: ThemePreference;
  labelKey: `settings:appearance.themes.${ThemePreference}.label`;
  descriptionKey: `settings:appearance.themes.${ThemePreference}.description`;
  icon: typeof Sun;
}[] = [
  {
    id: "light",
    labelKey: "settings:appearance.themes.light.label",
    descriptionKey: "settings:appearance.themes.light.description",
    icon: Sun,
  },
  {
    id: "dark",
    labelKey: "settings:appearance.themes.dark.label",
    descriptionKey: "settings:appearance.themes.dark.description",
    icon: Moon,
  },
  {
    id: "system",
    labelKey: "settings:appearance.themes.system.label",
    descriptionKey: "settings:appearance.themes.system.description",
    icon: Monitor,
  },
];

const LANGUAGE_OPTION_META: {
  id: LanguagePreference;
  labelKey: "settings:appearance.languages.zhCN.label" | "settings:appearance.languages.en.label" | "settings:appearance.languages.system.label";
  descriptionKey: "settings:appearance.languages.zhCN.description" | "settings:appearance.languages.en.description" | "settings:appearance.languages.system.description";
  icon: typeof Globe;
}[] = [
  {
    id: "zh-CN",
    labelKey: "settings:appearance.languages.zhCN.label",
    descriptionKey: "settings:appearance.languages.zhCN.description",
    icon: Languages,
  },
  {
    id: "en",
    labelKey: "settings:appearance.languages.en.label",
    descriptionKey: "settings:appearance.languages.en.description",
    icon: Globe,
  },
  {
    id: "system",
    labelKey: "settings:appearance.languages.system.label",
    descriptionKey: "settings:appearance.languages.system.description",
    icon: Monitor,
  },
];

function ThemePreview({ mode }: { mode: ThemePreference }) {
  if (mode === "light") {
    return (
      <div className="flex h-24 overflow-hidden rounded-lg border border-black/10 bg-[#f6f7f9] p-2 gap-1.5">
        <div className="w-10 rounded bg-white border border-black/5 p-1 space-y-1">
          <div className="h-2 w-full rounded-sm bg-[#3f76ff]/25" />
          <div className="h-1.5 w-3/4 rounded-sm bg-black/10" />
          <div className="h-1.5 w-4/5 rounded-sm bg-black/10" />
        </div>
        <div className="flex-1 rounded bg-white border border-black/5 p-1.5 space-y-1.5">
          <div className="h-2 w-1/2 rounded-sm bg-black/15" />
          <div className="h-1.5 w-4/5 rounded-sm bg-black/10" />
          <div className="mt-2 grid grid-cols-2 gap-1">
            <div className="h-7 rounded bg-[#f3f4f6] border border-black/5" />
            <div className="h-7 rounded bg-[#f3f4f6] border border-black/5" />
          </div>
        </div>
      </div>
    );
  }

  if (mode === "dark") {
    return (
      <div className="flex h-24 overflow-hidden rounded-lg border border-white/10 bg-[#141517] p-2 gap-1.5">
        <div className="w-10 rounded bg-[#1d1f23] border border-white/5 p-1 space-y-1">
          <div className="h-2 w-full rounded-sm bg-[#3f76ff]/40" />
          <div className="h-1.5 w-3/4 rounded-sm bg-white/15" />
          <div className="h-1.5 w-4/5 rounded-sm bg-white/10" />
        </div>
        <div className="flex-1 rounded bg-[#1d1f23] border border-white/5 p-1.5 space-y-1.5">
          <div className="h-2 w-1/2 rounded-sm bg-white/25" />
          <div className="h-1.5 w-4/5 rounded-sm bg-white/10" />
          <div className="mt-2 grid grid-cols-2 gap-1">
            <div className="h-7 rounded bg-[#26292e] border border-white/5" />
            <div className="h-7 rounded bg-[#26292e] border border-white/5" />
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="flex h-24 overflow-hidden rounded-lg border border-subtle">
      <div className="flex flex-1 flex-col bg-[#f6f7f9] p-2 gap-1.5 border-r border-subtle">
        <div className="h-2 w-10 rounded-sm bg-[#3f76ff]/30" />
        <div className="flex-1 rounded bg-white border border-black/5 p-1 space-y-1">
          <div className="h-1.5 w-3/4 rounded-sm bg-black/15" />
          <div className="h-1.5 w-1/2 rounded-sm bg-black/10" />
        </div>
      </div>
      <div className="flex flex-1 flex-col bg-[#141517] p-2 gap-1.5">
        <div className="h-2 w-10 rounded-sm bg-[#3f76ff]/45" />
        <div className="flex-1 rounded bg-[#1d1f23] border border-white/5 p-1 space-y-1">
          <div className="h-1.5 w-3/4 rounded-sm bg-white/25" />
          <div className="h-1.5 w-1/2 rounded-sm bg-white/15" />
        </div>
      </div>
    </div>
  );
}

export function AppearanceSection() {
  const { t } = useTranslation(["settings", "common"]);
  const { theme, resolvedTheme, systemTheme, setTheme } = useTheme();
  const { language, resolvedLanguage, systemLanguage, setLanguage } = useLanguage();

  const resolvedLanguageLabel =
    resolvedLanguage === "zh-CN" ? t("common:language.zhCN") : t("common:language.english");
  const systemLanguageLabel =
    systemLanguage === "zh-CN" ? t("common:language.zhCN") : t("common:language.english");

  return (
    <div className="space-y-6">
      <SettingsCard
        title={t("settings:appearance.themeTitle")}
        description={t("settings:appearance.themeDescription")}
        footer={
          <span className="text-12 text-tertiary">
            {t("settings:appearance.activeApplied")}
            <strong className="ml-1 font-medium text-primary">
              {resolvedTheme === "dark" ? t("common:theme.darkMode") : t("common:theme.lightMode")}
            </strong>
            {theme === "system" && (
              <span className="ml-1">
                {t("settings:appearance.detectedSystem", {
                  mode: systemTheme === "dark" ? t("common:theme.dark") : t("common:theme.light"),
                })}
              </span>
            )}
          </span>
        }
      >
        <div
          className="grid grid-cols-1 gap-4 sm:grid-cols-3"
          role="radiogroup"
          aria-label={t("settings:appearance.themeGroupAria")}
        >
          {THEME_OPTION_META.map((option) => {
            const selected = theme === option.id;
            const Icon = option.icon;
            return (
              <button
                key={option.id}
                type="button"
                role="radio"
                aria-checked={selected}
                onClick={() => setTheme(option.id)}
                className={cn(
                  "group relative flex flex-col rounded-xl border p-3 text-left transition-all",
                  "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-strong",
                  selected
                    ? "border-accent-strong bg-accent-subtle/40 shadow-raised-100"
                    : "border-subtle bg-surface-1 hover:border-strong hover:bg-layer-1/50"
                )}
              >
                <ThemePreview mode={option.id} />

                <div className="mt-3 flex items-center justify-between gap-2">
                  <div className="flex items-center gap-1.5">
                    <Icon
                      className={cn(
                        "h-4 w-4 shrink-0",
                        selected ? "text-accent-primary" : "text-icon-tertiary"
                      )}
                    />
                    <span className="text-13 font-semibold text-primary">{t(option.labelKey)}</span>
                  </div>
                  <span
                    className={cn(
                      "flex h-4 w-4 items-center justify-center rounded-full border transition-colors",
                      selected
                        ? "border-transparent bg-accent-primary text-white"
                        : "border-strong bg-surface-1"
                    )}
                  >
                    {selected && <Check className="h-2.5 w-2.5" />}
                  </span>
                </div>

                <p className="mt-1.5 text-12 text-secondary leading-relaxed">
                  {t(option.descriptionKey)}
                </p>
              </button>
            );
          })}
        </div>
      </SettingsCard>

      <SettingsCard
        title={t("settings:appearance.languageTitle")}
        description={t("settings:appearance.languageDescription")}
        footer={
          <span className="text-12 text-tertiary">
            {t("settings:appearance.activeLanguage")}
            <strong className="ml-1 font-medium text-primary">{resolvedLanguageLabel}</strong>
            {language === "system" && (
              <span className="ml-1">
                {t("settings:appearance.detectedBrowserLanguage", {
                  language: systemLanguageLabel,
                })}
              </span>
            )}
          </span>
        }
      >
        <div
          className="grid grid-cols-1 gap-4 sm:grid-cols-3"
          role="radiogroup"
          aria-label={t("settings:appearance.languageGroupAria")}
        >
          {LANGUAGE_OPTION_META.map((option) => {
            const selected = language === option.id;
            const Icon = option.icon;
            return (
              <button
                key={option.id}
                type="button"
                role="radio"
                aria-checked={selected}
                onClick={() => setLanguage(option.id)}
                className={cn(
                  "group relative flex flex-col rounded-xl border p-3.5 text-left transition-all",
                  "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-strong",
                  selected
                    ? "border-accent-strong bg-accent-subtle/40 shadow-raised-100"
                    : "border-subtle bg-surface-1 hover:border-strong hover:bg-layer-1/50"
                )}
              >
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-1.5">
                    <Icon
                      className={cn(
                        "h-4 w-4 shrink-0",
                        selected ? "text-accent-primary" : "text-icon-tertiary"
                      )}
                    />
                    <span className="text-13 font-semibold text-primary">{t(option.labelKey)}</span>
                  </div>
                  <span
                    className={cn(
                      "flex h-4 w-4 items-center justify-center rounded-full border transition-colors",
                      selected
                        ? "border-transparent bg-accent-primary text-white"
                        : "border-strong bg-surface-1"
                    )}
                  >
                    {selected && <Check className="h-2.5 w-2.5" />}
                  </span>
                </div>
                <p className="mt-1.5 text-12 text-secondary leading-relaxed">
                  {t(option.descriptionKey)}
                </p>
              </button>
            );
          })}
        </div>
      </SettingsCard>
    </div>
  );
}
