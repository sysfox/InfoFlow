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
    };
  }
}
