import { afterEach, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import SecurityScreen from "./SecurityScreen";

afterEach(() => { cleanup(); vi.restoreAllMocks(); });

it("shows what was read and names what was not", async () => {
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const url = String(input);
    if (url === "/admin/api/security/env") return Response.json({ detail: "env file not found" }, { status: 404 });
    if (url === "/admin/api/security/preset") return Response.json({ preset: "maximum_security", mfa_enrolled: true });
    if (url === "/admin/api/approvals") return Response.json({ approvals: [{ approval_id: "a1", status: "pending", tool: "mcp_add", target: "build-server" }] });
    return Response.json({ enabled: true });
  });
  render(<SecurityScreen />);
  expect(await screen.findByText("Доп. защита включена")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Разрешить" })).toBeInTheDocument();
  expect(screen.getByRole("alert")).toHaveTextContent("Не прочитано: дополнительная проверка связи");
  expect(screen.getByRole("checkbox", { name: /Дополнительная проверка связи/ })).toBeDisabled();
  expect(screen.getByRole("checkbox", { name: /Локальная статистика/ })).toBeChecked();
});
