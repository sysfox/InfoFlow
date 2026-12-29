import { useCallback, useEffect, useState } from "react";
import i18n, {
  LANGUAGE_STORAGE_KEY,
  applyLanguageToDocument,
  getSystemLanguage,
  readStoredLanguagePreference,
  resolveLanguage,
  type LanguagePreference,
  type SupportedLanguage,
} from "./index";

const LANGUAGE_CHANGE_EVENT = "infoflow-language-change";

function notifyLanguageChange() {
  if (typeof window !== "undefined") {
    window.dispatchEvent(new Event(LANGUAGE_CHANGE_EVENT));
  }
}

export function useLanguage() {
  const [preference, setPreferenceState] = useState<LanguagePreference>(() =>
    readStoredLanguagePreference()
  );
  const [systemLanguage, setSystemLanguage] = useState<SupportedLanguage>(() =>
    getSystemLanguage()
  );

  const resolvedLanguage: SupportedLanguage = resolveLanguage(preference, systemLanguage);

  useEffect(() => {
    applyLanguageToDocument(resolvedLanguage);
  }, [resolvedLanguage]);

  useEffect(() => {
    if (typeof window === "undefined") return;

    const onLanguageChange = () => {
      const nextSys = getSystemLanguage();
      setSystemLanguage(nextSys);
      const pref = readStoredLanguagePreference();
      if (pref === "system") {
        void i18n.changeLanguage(nextSys);
      }
    };

    const onStorage = (e: StorageEvent) => {
      if (e.key === LANGUAGE_STORAGE_KEY || e.key === null) {
        const nextPref = readStoredLanguagePreference();
        setPreferenceState(nextPref);
        void i18n.changeLanguage(resolveLanguage(nextPref));
      }
    };

    const onLocalSync = () => {
      setPreferenceState(readStoredLanguagePreference());
      setSystemLanguage(getSystemLanguage());
    };

    window.addEventListener("languagechange", onLanguageChange);
    window.addEventListener("storage", onStorage);
    window.addEventListener(LANGUAGE_CHANGE_EVENT, onLocalSync);

    return () => {
      window.removeEventListener("languagechange", onLanguageChange);
      window.removeEventListener("storage", onStorage);
      window.removeEventListener(LANGUAGE_CHANGE_EVENT, onLocalSync);
    };
  }, []);

  useEffect(() => {
    const onI18nChanged = () => {
      setPreferenceState(readStoredLanguagePreference());
    };
    i18n.on("languageChanged", onI18nChanged);
    return () => {
      i18n.off("languageChanged", onI18nChanged);
    };
  }, []);

  const setLanguage = useCallback((next: LanguagePreference) => {
    try {
      if (next === "system") {
        localStorage.removeItem(LANGUAGE_STORAGE_KEY);
      } else {
        localStorage.setItem(LANGUAGE_STORAGE_KEY, next);
      }
    } catch {
      // ignore storage access errors
    }
    const sys = getSystemLanguage();
    const resolved = resolveLanguage(next, sys);
    setSystemLanguage(sys);
    setPreferenceState(next);
    applyLanguageToDocument(resolved);
    void i18n.changeLanguage(resolved);
    notifyLanguageChange();
  }, []);

  const toggleLanguage = useCallback(() => {
    const current = resolveLanguage(readStoredLanguagePreference(), getSystemLanguage());
    const next: SupportedLanguage = current === "zh-CN" ? "en" : "zh-CN";
    setLanguage(next);
  }, [setLanguage]);

  return {
    language: preference,
    resolvedLanguage,
    systemLanguage,
    setLanguage,
    toggleLanguage,
  };
}
