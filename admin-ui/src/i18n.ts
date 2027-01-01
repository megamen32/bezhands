import en from "../../go-hub/internal/hub/panelcopy/en.json";
import ru from "../../go-hub/internal/hub/panelcopy/ru.json";

export type Language = "en" | "ru";
export type MessageKey = keyof typeof en;
// Pure models can identify a failure without choosing the display language.
export class CopyError extends Error {
  constructor(readonly key: MessageKey) { super(key); }
}

type Values = Readonly<Record<string, string | number>>;
const dictionaries: Record<Language, Partial<Record<MessageKey, string>>> = { en, ru };

export function isLanguage(value: string | null | undefined): value is Language {
  return value === "en" || value === "ru";
}

export function chooseLanguage(saved: string | undefined, preferred: readonly string[]): Language {
  if (isLanguage(saved)) return saved;
  for (const tag of preferred) {
    const language = tag.split("-")[0].toLowerCase();
    if (isLanguage(language)) return language;
  }
  return "en";
}

export function translate(language: Language, key: MessageKey, values: Values = {}): string {
  const pattern = dictionaries[language][key] || en[key] || key;
  return pattern.replace(/\{(\w+)\}/g, (original, name: string) => {
    const value = values[name];
    return typeof value === "number" ? formatNumber(value, language) : value ?? original;
  });
}

export function languageTag(language: Language): string {
  return language === "ru" ? "ru-RU" : "en-US";
}

export function formatNumber(value: number, language: Language, options?: Intl.NumberFormatOptions): string {
  return new Intl.NumberFormat(languageTag(language), options).format(value);
}

const cookie = "bezhands_panel_language";

function savedLanguage(): string | undefined {
  try {
    return document.cookie.match(/(?:^|;\s*)bezhands_panel_language=([^;]*)/)?.[1];
  } catch {
    return undefined;
  }
}

// Browser adapter: one language per page, including imperative API feedback.
let current = chooseLanguage(savedLanguage(), typeof navigator === "undefined" ? [] : navigator.languages);
const listeners = new Set<() => void>();

export function getLanguage(): Language { return current; }
export function locale(): string { return languageTag(current); }
export function t(key: MessageKey, values?: Values): string { return translate(current, key, values); }
// Settings and status catalogs use identifiers supplied by the server. Keep
// unfamiliar identifiers or server-provided descriptions when versions differ.
export function copyOr(key: string, fallback: string): string {
  return Object.hasOwn(en, key) ? t(key as MessageKey) : fallback;
}
export function number(value: number, options?: Intl.NumberFormatOptions): string { return formatNumber(value, current, options); }

export function subscribeLanguage(listener: () => void): () => void {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

export function setLanguage(next: Language): void {
  if (!isLanguage(next)) return;
  current = next;
  try {
    const secure = location.protocol === "https:" ? "; Secure" : "";
    document.cookie = `${cookie}=${next}; Path=/admin; Max-Age=31536000; SameSite=Lax${secure}`;
  } catch {
    // The selection still works for this page if browser persistence is blocked.
  }
  for (const listener of listeners) listener();
}
