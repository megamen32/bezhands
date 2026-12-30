import { describe, expect, it } from "vitest";
import { chooseLanguage, formatNumber, messagePattern, translate } from "./i18n";

describe("panel language", () => {
  it.each([
    ["ru", ["en-US"], "ru"],
    ["broken", ["fr-FR", "ru-RU", "en-GB"], "ru"],
    [undefined, ["EN-gb", "ru-RU"], "en"],
    [undefined, ["de-DE"], "en"],
  ] as const)("chooses %s over or from %j", (saved, preferred, expected) => {
    expect(chooseLanguage(saved, preferred)).toBe(expected);
  });

  it.each([undefined, "", " "])("falls back to English for a missing message (%j)", (missing) => {
    expect(messagePattern("Settings", missing)).toBe("Settings");
  });

  it("uses the chosen language for numbers and message arguments", () => {
    expect(formatNumber(1234.5, "en")).toBe("1,234.5");
    expect(formatNumber(1234.5, "ru")).toBe("1\u00a0234,5");
    expect(translate("en", "consent.is-connecting", { name: "Example" })).toBe("Example is connecting");
    expect(translate("ru", "consent.is-connecting", { name: "Example" })).toBe("Example подключается");
  });
});
