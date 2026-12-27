import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import SecretsScreen from "./SecretsScreen";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

const items = [
  { secret_ref: "r1", name: "router-admin", label: "router-admin", scope: ["router.example"], account: "root", created_at: "2026-12-27T10:00:00Z", visibility: "chat" },
  { secret_ref: "r2", name: "old-key", label: "old-key", created_at: "2026-12-26T10:00:00Z", visibility: "decoy" },
  { secret_ref: "r3", name: "mail", label: "mail", created_at: "2026-12-25T10:00:00Z", visibility: "shared" },
];

async function open() {
  vi.stubGlobal("fetch", vi.fn(async (url: string) => new Response(JSON.stringify(
    String(url).includes("/admin/api/secrets") ? { items, sets: {} } : { profiles: [] }), { status: 200, headers: { "Content-Type": "application/json" } })));
  render(<SecretsScreen />);
  return (await screen.findByRole("heading", { name: "router-admin" })).closest("article")!;
}

it("shows a secret saved by a chat, without the move that would take it from the chat", async () => {
  const card = await open();
  expect(within(card).getByText(/Сохранён из чата/)).toBeTruthy();
  expect(within(card).getByRole("button", { name: "Показать значение" })).toBeTruthy();
  expect(within(card).getByRole("button", { name: "Заменить" })).toBeTruthy();
  expect(within(card).queryByRole("button", { name: "Изменить" })).toBeNull();
  const shared = screen.getByRole("heading", { name: "mail" }).closest("article")!;
  expect(within(shared).getByRole("button", { name: "Изменить" })).toBeTruthy();
});

it("finds a secret by any part of its name, site or account", async () => {
  await open();
  expect(screen.getByText("Всего: 3")).toBeTruthy();
  fireEvent.change(screen.getByRole("searchbox"), { target: { value: "ROOT router.ex" } });
  expect(screen.getByText("Найдено: 1 из 3")).toBeTruthy();
  expect(screen.queryByRole("heading", { name: "mail" })).toBeNull();
});
