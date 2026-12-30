import type common from "./locales/en/common.json";
import type auth from "./locales/en/auth.json";
import type issues from "./locales/en/issues.json";
import type cycles from "./locales/en/cycles.json";
import type modules from "./locales/en/modules.json";
import type pages from "./locales/en/pages.json";
import type nodes from "./locales/en/nodes.json";
import type compute from "./locales/en/compute.json";
import type printers from "./locales/en/printers.json";
import type slicer from "./locales/en/slicer.json";
import type settings from "./locales/en/settings.json";
import type inbox from "./locales/en/inbox.json";
import type intake from "./locales/en/intake.json";
import type myIssues from "./locales/en/myIssues.json";
import type issueExt from "./locales/en/issueExt.json";
import type pageExt from "./locales/en/pageExt.json";
import type whiteboard from "./locales/en/whiteboard.json";
import type planning from "./locales/en/planning.json";
import type insights from "./locales/en/insights.json";
import type planner from "./locales/en/planner.json";
import type channels from "./locales/en/channels.json";
import type checkins from "./locales/en/checkins.json";
import type customFields from "./locales/en/customFields.json";
import type automations from "./locales/en/automations.json";
import type gitLinks from "./locales/en/gitLinks.json";
import type entityLinks from "./locales/en/entityLinks.json";
import type alertRoutes from "./locales/en/alertRoutes.json";
import type aiAssist from "./locales/en/aiAssist.json";
import type admin from "./locales/en/admin.json";

export type SupportedLanguage = "en" | "zh-CN";
export type LanguagePreference = SupportedLanguage | "system";

export const SUPPORTED_LANGUAGES: readonly SupportedLanguage[] = ["en", "zh-CN"] as const;
export const LANGUAGE_STORAGE_KEY = "infoflow-language";

export const LANGUAGE_ENDONYMS: Record<SupportedLanguage, string> = {
  en: "English",
  "zh-CN": "简体中文",
};

export const I18N_NAMESPACES = [
  "common",
  "auth",
  "issues",
  "cycles",
  "modules",
  "pages",
  "nodes",
  "compute",
  "printers",
  "slicer",
  "settings",
  "inbox",
  "intake",
  "myIssues",
  "issueExt",
  "pageExt",
  "whiteboard",
  "planning",
  "insights",
  "planner",
  "channels",
  "checkins",
  "customFields",
  "automations",
  "gitLinks",
  "entityLinks",
  "alertRoutes",
  "aiAssist",
  "admin",
] as const;

export type I18nNamespace = (typeof I18N_NAMESPACES)[number];

declare module "i18next" {
  interface CustomTypeOptions {
    defaultNS: "common";
    resources: {
      common: typeof common;
      auth: typeof auth;
      issues: typeof issues;
      cycles: typeof cycles;
      modules: typeof modules;
      pages: typeof pages;
      nodes: typeof nodes;
      compute: typeof compute;
      printers: typeof printers;
      slicer: typeof slicer;
      settings: typeof settings;
      inbox: typeof inbox;
      intake: typeof intake;
      myIssues: typeof myIssues;
      issueExt: typeof issueExt;
      pageExt: typeof pageExt;
      whiteboard: typeof whiteboard;
      planning: typeof planning;
      insights: typeof insights;
      planner: typeof planner;
      channels: typeof channels;
      checkins: typeof checkins;
      customFields: typeof customFields;
      automations: typeof automations;
      gitLinks: typeof gitLinks;
      entityLinks: typeof entityLinks;
      alertRoutes: typeof alertRoutes;
      aiAssist: typeof aiAssist;
      admin: typeof admin;
    };
  }
}
