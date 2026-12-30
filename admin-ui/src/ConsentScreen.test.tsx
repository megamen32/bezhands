import { act, cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { AccessProfile, ClientInventoryItem } from "./api";
import { setLanguage } from "./i18n";
import ConsentScreen, { type ConsentScreenProps } from "./ConsentScreen";

afterEach(() => { cleanup(); setLanguage("ru"); vi.restoreAllMocks(); });

const profile = (id: string, access_mode: "full" | "readonly" = "full"): AccessProfile => ({
  id, name: id === "my-profile" ? "Только мой сервер" : id, access_mode,
  allowed_targets: ["*"], allowed_tools: ["*"], external_workspace_refs: [], version: 1, updated_at: null,
});

const profiles = [profile("owner-superuser"), profile("preset-worker"), profile("preset-readonly", "readonly"), profile("my-profile", "readonly")];

const connection = (changes: Partial<ClientInventoryItem> = {}): ClientInventoryItem => ({
  id: "chatgpt-registration", client_id: "chatgpt-registration", token_kind: "oauth", status: "registered",
  role: "client", access_mode: null, profile_id: "preset-readonly", scope: null, redirect_uris: ["https://chatgpt.com/oauth/callback"],
  issued_at: null, created_at: null, expires_at: null, revoked_at: null, ...changes,
});

function renderConsent(changes: Partial<ConsentScreenProps> = {}) {
  const props: ConsentScreenProps = {
    client: { id: "chatgpt-registration", name: "ChatGPT", origin: "chatgpt.com" },
    viewerRole: "owner", profiles, onAuthorize: vi.fn(), onCancel: vi.fn(), ...changes,
  };
  return { ...render(<ConsentScreen {...props} />), props };
}

describe("ConsentScreen", () => {
  it("switches the consent copy without authorizing or changing the selected level", async () => {
    const { props } = renderConsent({ viewerRole: "client" });
    expect(screen.getByRole("heading", { name: "ChatGPT подключается" })).toBeVisible();

    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Язык" }), "en");
    expect(screen.getByRole("heading", { name: "ChatGPT is connecting" })).toBeVisible();
    expect(screen.getByRole("radio", { name: "Read-only" })).toBeChecked();
    expect(screen.getByRole("radio", { name: "Owner" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Allow: Read-only" })).toBeEnabled();
    expect(screen.getByRole("main").textContent).not.toMatch(/\p{Script=Cyrillic}/u);
    expect(props.onAuthorize).not.toHaveBeenCalled();

    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Language" }), "ru");
    expect(screen.getByRole("radio", { name: "Только чтение" })).toBeChecked();
    expect(screen.getByRole("button", { name: "Разрешить: Только чтение" })).toBeEnabled();
    expect(screen.getByRole("main").textContent).not.toMatch(/Allow:|Choose access|is connecting/u);
    expect(props.onAuthorize).not.toHaveBeenCalled();
  });

  it("defaults a first connection to owner only for a trusted owner session", async () => {
    const { props } = renderConsent();
    expect(screen.getByRole("radio", { name: "Владелец" })).toBeChecked();
    expect(screen.queryByText(/Переподключение/)).not.toBeInTheDocument();
    expect(screen.getByText("chatgpt.com · вход как владелец")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Разрешить: Владелец" }));
    expect(props.onAuthorize).toHaveBeenCalledExactlyOnceWith("owner", undefined);
  });

  it.each(["client", null])("does not infer owner privileges from a missing or client viewer role (%s)", (viewerRole) => {
    renderConsent({ viewerRole });
    expect(screen.getByRole("radio", { name: "Только чтение" })).toBeChecked();
    expect(screen.getByRole("radio", { name: "Владелец" })).toBeDisabled();
    expect(screen.queryByText(/вход как владелец/)).not.toBeInTheDocument();
  });

  it("preserves a previous readonly connection even when its operator is the owner", async () => {
    const { props } = renderConsent({ previousConnection: connection() });
    expect(screen.getByRole("radio", { name: "Только чтение" })).toBeChecked();
    expect(screen.getByRole("note")).toHaveTextContent("Переподключение. Было: Только чтение");
    await userEvent.click(screen.getByRole("button", { name: "Разрешить: Только чтение" }));
    expect(props.onAuthorize).toHaveBeenCalledExactlyOnceWith("readonly", undefined);
  });

  it("preserves a previous custom profile and submits its actual ID", async () => {
    const { props } = renderConsent({ previousConnection: connection({ profile_id: "my-profile" }) });
    expect(screen.getByRole("radio", { name: "Свой" })).toBeChecked();
    expect(screen.getByRole("combobox", { name: "Свой профиль" })).toHaveValue("my-profile");
    expect(screen.getByRole("note")).toHaveTextContent("Переподключение. Было: Свой (Только мой сервер)");
    await userEvent.click(screen.getByRole("button", { name: "Разрешить: Свой" }));
    expect(props.onAuthorize).toHaveBeenCalledExactlyOnceWith("custom", "my-profile");
  });

  it("selects an access level without writing until the explicit allow action", async () => {
    const { props } = renderConsent();
    await userEvent.click(screen.getByRole("radio", { name: "Работник" }));
    expect(props.onAuthorize).not.toHaveBeenCalled();
    expect(screen.getByRole("radio", { name: "Работник" })).toBeChecked();
    await userEvent.click(screen.getByRole("button", { name: "Разрешить: Работник" }));
    expect(props.onAuthorize).toHaveBeenCalledExactlyOnceWith("worker", undefined);
  });

  it("requires a real custom profile instead of assigning the first profile silently", async () => {
    const { props } = renderConsent();
    await userEvent.click(screen.getByRole("radio", { name: "Свой" }));
    const select = screen.getByRole("combobox", { name: "Свой профиль" });
    expect(screen.getByRole("button", { name: "Разрешить: Свой" })).toBeDisabled();
    expect(within(select).queryByRole("option", { name: "owner-superuser" })).not.toBeInTheDocument();
    await userEvent.selectOptions(select, "my-profile");
    expect(screen.getByRole("button", { name: "Разрешить: Свой" })).toBeEnabled();
    await userEvent.click(screen.getByRole("button", { name: "Разрешить: Свой" }));
    expect(props.onAuthorize).toHaveBeenCalledExactlyOnceWith("custom", "my-profile");
  });

  it("does not silently replace a missing previous custom profile", () => {
    renderConsent({ previousConnection: connection({ profile_id: "removed-profile" }) });
    expect(screen.getByRole("radio", { name: "Свой" })).toBeChecked();
    expect(screen.getByRole("combobox", { name: "Свой профиль" })).toHaveValue("");
    expect(screen.getByRole("button", { name: "Разрешить: Свой" })).toBeDisabled();
  });

  it("keeps prior owner access visible without inferring the operator's authority from it", () => {
    renderConsent({ viewerRole: null, previousConnection: connection({ role: "owner", profile_id: "owner-superuser" }) });
    expect(screen.getByRole("note")).toHaveTextContent("Переподключение. Было: Владелец");
    expect(screen.getByRole("radio", { name: "Владелец" })).toBeChecked();
    expect(screen.getByRole("button", { name: "Разрешить: Владелец" })).toBeDisabled();
    expect(screen.getByText("chatgpt.com · роль аккаунта: нет данных")).toBeInTheDocument();
  });

  it("prevents repeated authorization while a request is pending", async () => {
    let finish!: () => void;
    const onAuthorize = vi.fn(() => new Promise<void>((resolve) => { finish = resolve; }));
    renderConsent({ onAuthorize });
    await userEvent.click(screen.getByRole("button", { name: "Разрешить: Владелец" }));
    expect(screen.getByRole("button", { name: "Применяем…" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Отмена" })).toBeDisabled();
    expect(screen.getAllByRole("radio").every((radio) => (radio as HTMLInputElement).disabled)).toBe(true);
    await userEvent.click(screen.getByRole("button", { name: "Применяем…" }));
    expect(onAuthorize).toHaveBeenCalledTimes(1);
    await act(async () => { finish(); });
    expect(screen.getByRole("button", { name: "Разрешить: Владелец" })).toBeEnabled();
  });

  it("shows submission failure, keeps the chosen level and permits retry", async () => {
    const onAuthorize = vi.fn().mockRejectedValueOnce(new Error("Не удалось сохранить роль")).mockResolvedValueOnce(undefined);
    renderConsent({ onAuthorize });
    await userEvent.click(screen.getByRole("radio", { name: "Работник" }));
    await userEvent.click(screen.getByRole("button", { name: "Разрешить: Работник" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Не удалось сохранить роль");
    expect(screen.getByRole("radio", { name: "Работник" })).toBeChecked();
    await userEvent.click(screen.getByRole("button", { name: "Разрешить: Работник" }));
    expect(onAuthorize).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("cancel leaves authorization to the host without any write", async () => {
    const { props } = renderConsent();
    await userEvent.click(screen.getByRole("button", { name: "Отмена" }));
    expect(props.onCancel).toHaveBeenCalledOnce();
    expect(props.onAuthorize).not.toHaveBeenCalled();
  });

  it("resets defaults when the host changes the actual requesting client", async () => {
    const { props, rerender } = renderConsent();
    await userEvent.click(screen.getByRole("radio", { name: "Работник" }));
    rerender(<ConsentScreen {...props} client={{ id: "different-client", name: "Другой клиент" }} />);
    expect(screen.getByRole("heading", { name: "Другой клиент подключается" })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: "Владелец" })).toBeChecked();
  });
});

it("translates the actual consent form without changing the chosen access", async () => {
  const { props } = renderConsent({ viewerRole: "client" });
  expect(screen.getByRole("heading", { name: "ChatGPT подключается" })).toBeVisible();
  expect(screen.getByRole("radio", { name: "Только чтение" })).toBeChecked();
  await userEvent.selectOptions(screen.getByRole("combobox", { name: "Язык" }), "en");
  expect(screen.getByRole("heading", { name: "ChatGPT is connecting" })).toBeVisible();
  expect(screen.getByRole("radio", { name: "Read-only" })).toBeChecked();
  expect(screen.getByRole("radio", { name: "Owner" })).toBeDisabled();
  expect(screen.getByRole("main").textContent).not.toMatch(/\\p{Script=Cyrillic}/u);
  expect(props.onAuthorize).not.toHaveBeenCalled();
});
