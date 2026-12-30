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
import enInbox from "./locales/en/inbox.json";
import enIntake from "./locales/en/intake.json";
import enMyIssues from "./locales/en/myIssues.json";
import enIssueExt from "./locales/en/issueExt.json";
import enPageExt from "./locales/en/pageExt.json";
import enWhiteboard from "./locales/en/whiteboard.json";
import enPlanning from "./locales/en/planning.json";
import enInsights from "./locales/en/insights.json";
import enPlanner from "./locales/en/planner.json";
import enChannels from "./locales/en/channels.json";
import enCheckins from "./locales/en/checkins.json";
import enCustomFields from "./locales/en/customFields.json";
import enAutomations from "./locales/en/automations.json";
import enGitLinks from "./locales/en/gitLinks.json";
import enEntityLinks from "./locales/en/entityLinks.json";
import enAlertRoutes from "./locales/en/alertRoutes.json";
import enAiAssist from "./locales/en/aiAssist.json";
import enAdmin from "./locales/en/admin.json";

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
import zhInbox from "./locales/zh-CN/inbox.json";
import zhIntake from "./locales/zh-CN/intake.json";
import zhMyIssues from "./locales/zh-CN/myIssues.json";
import zhIssueExt from "./locales/zh-CN/issueExt.json";
import zhPageExt from "./locales/zh-CN/pageExt.json";
import zhWhiteboard from "./locales/zh-CN/whiteboard.json";
import zhPlanning from "./locales/zh-CN/planning.json";
import zhInsights from "./locales/zh-CN/insights.json";
import zhPlanner from "./locales/zh-CN/planner.json";
import zhChannels from "./locales/zh-CN/channels.json";
import zhCheckins from "./locales/zh-CN/checkins.json";
import zhCustomFields from "./locales/zh-CN/customFields.json";
import zhAutomations from "./locales/zh-CN/automations.json";
import zhGitLinks from "./locales/zh-CN/gitLinks.json";
import zhEntityLinks from "./locales/zh-CN/entityLinks.json";
import zhAlertRoutes from "./locales/zh-CN/alertRoutes.json";
import zhAiAssist from "./locales/zh-CN/aiAssist.json";
import zhAdmin from "./locales/zh-CN/admin.json";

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
    inbox: enInbox,
    intake: enIntake,
    myIssues: enMyIssues,
    issueExt: enIssueExt,
    pageExt: enPageExt,
    whiteboard: enWhiteboard,
    planning: enPlanning,
    insights: enInsights,
    planner: enPlanner,
    channels: enChannels,
    checkins: enCheckins,
    customFields: enCustomFields,
    automations: enAutomations,
    gitLinks: enGitLinks,
    entityLinks: enEntityLinks,
    alertRoutes: enAlertRoutes,
    aiAssist: enAiAssist,
    admin: enAdmin,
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
    inbox: zhInbox,
    intake: zhIntake,
    myIssues: zhMyIssues,
    issueExt: zhIssueExt,
    pageExt: zhPageExt,
    whiteboard: zhWhiteboard,
    planning: zhPlanning,
    insights: zhInsights,
    planner: zhPlanner,
    channels: zhChannels,
    checkins: zhCheckins,
    customFields: zhCustomFields,
    automations: zhAutomations,
    gitLinks: zhGitLinks,
    entityLinks: zhEntityLinks,
    alertRoutes: zhAlertRoutes,
    aiAssist: zhAiAssist,
    admin: zhAdmin,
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
