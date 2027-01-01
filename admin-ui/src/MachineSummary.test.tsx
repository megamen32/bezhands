import { cleanup, render } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import { setLanguage, type Language } from "./i18n";
import MachineSummary from "./MachineSummary";
import type { Machine } from "./machineData";

afterEach(() => { cleanup(); setLanguage("ru"); });

const machine: Machine = {
  id: "full-fixture", name: "Full", status: "online", identityVerified: true,
  primaryAvailable: true, computerHint: "synthetic", nodeCount: 1,
};
const worker: Machine = {
  id: "standalone-fixture", name: "Worker", status: "online", identityVerified: true,
  primaryAvailable: true, computerHint: "synthetic", nodeCount: 0,
};

it.each([
  ["en", "Another BezHands application on this computer: “Worker”, standalone client. This entry: full. Show as one machine"],
  ["ru", "На этом же компьютере стоит ещё одна программа BezHands: «Worker», отдельный клиент. А эта запись: full (хаб и клиент). Показывать как одну машину"],
] as const)("localizes the entire association sentence in %s", (language: Language, expected: string) => {
  setLanguage(language);
  const { container } = render(<MachineSummary machine={machine}
    group={{ id: "group", name: "Full", status: "online", instances: [machine] }}
    machines={[machine, worker]} revision={1} versions={{ hub: "", shell: "" }}
    onSelect={() => {}} onSaved={() => {}} />);
  expect(container.querySelector(".v2-notice")?.textContent).toBe(expected);
});
