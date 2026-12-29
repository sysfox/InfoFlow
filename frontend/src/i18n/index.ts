import i18n from "i18next";
import { initReactI18next } from "react-i18next";
import {
  I18N_NAMESPACES,
  LANGUAGE_STORAGE_KEY,
  type LanguagePreference,
  type SupportedLanguage,
} from "./types";

import enCommon from "./locales/en/common.json";
import enAuth from "./locales/en/auth.json";
import enIssues from "./locales/en/issues.json";
import enCycles from "./locales/en/cycles.json";
import enModules from "./locales/en/modules.json";
import enPages from "./locales/en/pages.json";
import enNodes from "./locales/en/nodes.json";
import enCompute from "./locales/en/compute.json";
import enPrinters from "./locales/en/printers.json";
import enSlicer from "./locales/en/slicer.json";
import enSettings from "./locales/en/settings.json";

import zhCommon from "./locales/zh-CN/common.json";
import zhAuth from "./locales/zh-CN/auth.json";
import zhIssues from "./locales/zh-CN/issues.json";
import zhCycles from "./locales/zh-CN/cycles.json";
import zhModules from "./locales/zh-CN/modules.json";
import zhPages from "./locales/zh-CN/pages.json";
import zhNodes from "./locales/zh-CN/nodes.json";
import zhCompute from "./locales/zh-CN/compute.json";
import zhPrinters from "./locales/zh-CN/printers.json";
import zhSlicer from "./locales/zh-CN/slicer.json";
import zhSettings from "./locales/zh-CN/settings.json";

export {
  I18N_NAMESPACES,
  LANGUAGE_ENDONYMS,
  LANGUAGE_STORAGE_KEY,
  SUPPORTED_LANGUAGES,
  type I18nNamespace,
  type LanguagePreference,
  type SupportedLanguage,
} from "./types";

export function normalizeLanguage(raw?: string | null): SupportedLanguage {
  if (raw && raw.trim().toLowerCase().startsWith("zh")) {
    return "zh-CN";
  }
  return "en";
}

export function getSystemLanguage(): SupportedLanguage {
  if (typeof navigator === "undefined") return "en";
  const candidate = navigator.languages?.[0] ?? navigator.language;
  return normalizeLanguage(candidate);
}

export function readStoredLanguagePreference(): LanguagePreference {
  try {
    const val = localStorage.getItem(LANGUAGE_STORAGE_KEY);
    if (val === "en" || val === "zh-CN") {
      return val;
    }
  } catch {
    // ignore storage access errors
  }
  return "system";
}

export function resolveLanguage(
  preference: LanguagePreference,
  systemLanguage: SupportedLanguage = getSystemLanguage()
): SupportedLanguage {
  return preference === "system" ? systemLanguage : preference;
}

export function applyLanguageToDocument(language: SupportedLanguage): void {
  if (typeof document === "undefined") return;
  document.documentElement.lang = language;
}

export const resources = {
  en: {
    common: enCommon,
    auth: enAuth,
    issues: enIssues,
    cycles: enCycles,
    modules: enModules,
    pages: enPages,
    nodes: enNodes,
    compute: enCompute,
    printers: enPrinters,
    slicer: enSlicer,
    settings: enSettings,
  },
  "zh-CN": {
    common: zhCommon,
    auth: zhAuth,
    issues: zhIssues,
    cycles: zhCycles,
    modules: zhModules,
    pages: zhPages,
    nodes: zhNodes,
    compute: zhCompute,
    printers: zhPrinters,
    slicer: zhSlicer,
    settings: zhSettings,
  },
} as const;

const initialLanguage = resolveLanguage(readStoredLanguagePreference());

void i18n.use(initReactI18next).init({
  resources,
  lng: initialLanguage,
  fallbackLng: "en",
  defaultNS: "common",
  ns: [...I18N_NAMESPACES],
  interpolation: {
    escapeValue: false,
  },
  returnNull: false,
});

i18n.on("languageChanged", (lng) => {
  applyLanguageToDocument(normalizeLanguage(lng));
});

applyLanguageToDocument(normalizeLanguage(i18n.language));

export default i18n;
