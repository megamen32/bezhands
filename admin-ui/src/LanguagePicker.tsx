import { useEffect, useSyncExternalStore } from "react";
import { getLanguage, isLanguage, setLanguage, subscribeLanguage, t } from "./i18n";

export function usePanelLanguage() {
  const language = useSyncExternalStore(subscribeLanguage, getLanguage, getLanguage);
  useEffect(() => { document.documentElement.lang = language; }, [language]);
  return language;
}

export default function LanguagePicker() {
  const language = usePanelLanguage();
  return <label className="v2-language-picker">
    <span>{t("language.label")}</span>
    <select value={language} onChange={(event) => {
      const next = event.target.value;
      if (isLanguage(next)) setLanguage(next);
    }}>
      <option value="en">{t("language.en")}</option>
      <option value="ru">{t("language.ru")}</option>
    </select>
  </label>;
}
