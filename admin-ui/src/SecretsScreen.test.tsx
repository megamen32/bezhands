import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import SecretsScreen from "./SecretsScreen";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

const items = [
  { secret_ref: "r1", name: "router-admin", label: "router-admin", scope: ["router.example"], account: "root", created_at: "2026-12-27T10:00:00Z", visibility: "chat" },
  { secret_ref: "r2", name: "old-key", label: "old-key", created_at: "2026-12-26T10:00:00Z", visibility: "decoy" },
  { secret_ref: "r3", name: "mail", label: "mail", created_at: "2026-12-25T10:00:00Z", visibility: "shared" },
  { secret_ref: "r4", name: "synced", label: "synced", created_at: "2026-12-25T10:00:00Z", visibility: "shared", source: "bitwarden" },
];
type Sent = Record<string, unknown>;

async function open(proof: Sent = { password: true }, sets = {}) {
  const sent: Sent[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    const reply = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
    if (!String(url).includes("/admin/api/secrets")) return reply({ profiles: [] });
    const body = JSON.parse(String(init?.body)) as Sent;
    sent.push(body);
    if (body.action === "reveal_begin") return reply(proof);
    if (body.action === "reveal") return body.password === "right" ? reply({ value: "s3cret" }) : reply({ detail: "no" }, 403);
    return reply({ items, sets });
  }));
  render(<SecretsScreen />);
  const card = (await screen.findByRole("heading", { name: "router-admin" })).closest("article")!;
  return { sent, card };
}
const dialog = () => screen.findByRole("dialog");

it("shows a secret saved by a chat, without the move that would take it from the chat", async () => {
  const { card } = await open();
  expect(within(card).getByText(/Сохранён из чата/)).toBeInTheDocument();
  expect(within(card).getByRole("button", { name: "Заменить значение" })).toBeInTheDocument();
  expect(within(card).queryByRole("button", { name: "Имя и доступ" })).toBeNull();
  const shared = screen.getByRole("heading", { name: "mail" }).closest("article")!;
  expect(within(shared).getByRole("button", { name: "Имя и доступ" })).toBeInTheDocument();
  const synced = screen.getByRole("heading", { name: "synced" }).closest("article")!;
  expect(within(synced).queryByRole("button", { name: "Удалить" })).toBeNull();
});

it("finds a secret by any part of its name, site or account", async () => {
  await open();
  expect(screen.getByText("Всего: 4")).toBeInTheDocument();
  await userEvent.type(screen.getByRole("searchbox"), "ROOT router.ex");
  expect(screen.getByText("Найдено: 1 из 4")).toBeInTheDocument();
  expect(screen.queryByRole("heading", { name: "mail" })).toBeNull();
});

it("asks for the password alone when no second factor is set up, and shows the value at once", async () => {
  const { sent, card } = await open();
  await userEvent.click(within(card).getByRole("button", { name: "Показать значение" }));
  const box = await dialog();
  await userEvent.type(await within(box).findByLabelText(/Пароль, с которым вы входите/), "right");
  expect(within(box).queryByLabelText(/Код/)).toBeNull();
  await userEvent.click(within(box).getByRole("button", { name: "Показать" }));
  expect(await within(box).findByLabelText("Значение секрета")).toHaveValue("s3cret");
  expect(within(box).getByRole("button", { name: "Копировать" })).toBeInTheDocument();
  expect(sent.at(-1)).toEqual({ action: "reveal", ref: "r1", password: "right" });
  await userEvent.click(within(box).getByRole("button", { name: "Скрыть" }));
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("says that the password is wrong and lets the owner try again", async () => {
  const { sent, card } = await open();
  await userEvent.click(within(card).getByRole("button", { name: "Показать значение" }));
  const box = await dialog();
  await userEvent.type(await within(box).findByLabelText(/Пароль/), "wrong{Enter}");
  expect(await within(box).findByRole("alert")).toHaveTextContent("Пароль не подошёл");
  await userEvent.type(within(box).getByLabelText(/Пароль/), "right{Enter}");
  expect(await within(box).findByLabelText("Значение секрета")).toHaveValue("s3cret");
  expect(sent.filter((item) => item.action === "reveal_begin")).toHaveLength(2);
});

it("asks for a code where the Hub needs one, and says so where it is not set up yet", async () => {
  const first = await open({ password: true, code: "required" });
  await userEvent.click(within(first.card).getByRole("button", { name: "Показать значение" }));
  expect(await screen.findByLabelText("Код из приложения")).toBeRequired();
  cleanup();
  const second = await open({ password: true, code: "missing" });
  await userEvent.click(within(second.card).getByRole("button", { name: "Показать значение" }));
  expect(await screen.findByText(/второй фактор, а он ещё не настроен/)).toBeInTheDocument();
  expect(screen.queryByLabelText(/Пароль/)).toBeNull();
});

it("adds an ordinary secret for everybody without further choices", async () => {
  const { sent } = await open({}, { "set-1": "Бухгалтерия" });
  await userEvent.click(screen.getByRole("button", { name: "+ Добавить секрет" }));
  const box = await dialog();
  await userEvent.type(within(box).getByLabelText("Имя"), "deploy-key");
  await userEvent.type(within(box).getByLabelText("Значение"), "abc");
  expect(within(box).getByRole("radio", { name: /Всем подключениям/ })).toBeChecked();
  await userEvent.click(within(box).getByRole("button", { name: "Сохранить" }));
  expect(await screen.findByText("Секрет «deploy-key» сохранён.")).toBeInTheDocument();
  expect(sent.at(-1)).toEqual({ action: "add", name: "deploy-key", value: "abc", scope: "", account: "", visibility: "shared", confirm: true });
});

it("gives a secret to the chosen sets only", async () => {
  const { sent } = await open({}, { "set-1": "Бухгалтерия", "set-2": "Стройка" });
  await userEvent.click(within(screen.getByRole("heading", { name: "mail" }).closest("article")!).getByRole("button", { name: "Имя и доступ" }));
  const box = await dialog();
  await userEvent.click(within(box).getByRole("radio", { name: /Только выбранным наборам/ }));
  expect(within(box).getByRole("button", { name: "Сохранить" })).toBeDisabled();
  await userEvent.click(within(box).getByRole("checkbox", { name: "Стройка" }));
  await userEvent.click(within(box).getByRole("button", { name: "Сохранить" }));
  await waitFor(() => expect(sent.at(-1)).toMatchObject({ action: "update", ref: "r3", visibility: "sets", sets: ["set-2"] }));
});
