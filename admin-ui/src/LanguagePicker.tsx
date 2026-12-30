import { useEffect, useId, useSyncExternalStore } from "react";
import { getLanguage, isLanguage, setLanguage, subscribeLanguage, t } from "./i18n";

export function usePanelLanguage() {
  const language = useSyncExternalStore(subscribeLanguage, getLanguage, getLanguage);
  useEffect(() => { document.documentElement.lang = language; }, [language]);
  return language;
}

export default function LanguagePicker() {
  const language = usePanelLanguage();
  const id = useId();
  return <div className="v2-language-picker">
    <label htmlFor={id}>{t("language.label")}</label>
    <select id={id} value={language} onChange={(event) => {
      const next = event.target.value;
      if (isLanguage(next)) setLanguage(next);
    }}>
      <option value="en">{t("language.en")}</option>
      <option value="ru">{t("language.ru")}</option>
    </select>
  </div>;
}
