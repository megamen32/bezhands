import { afterEach, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import AccessOperations from "./AccessOperations";

afterEach(() => { cleanup(); vi.restoreAllMocks(); });

it("never shows a piece of an address as the changed object", async () => {
  vi.spyOn(globalThis, "fetch").mockImplementation(async () => Response.json({ total: 2, operations: [
    { operation_id: "op-1", actor: "owner", action: "POST", target: "/admin/api/mcp/issue-token", status: "completed", started_at: "2026-12-28T04:00:00Z" },
    { operation_id: "op-2", actor: "owner", action: "PUT", target: "/admin/api/access-profiles/preset-worker", status: "completed", started_at: "2026-12-28T04:01:00Z" },
  ] }));
  render(<AccessOperations />);
  expect(await screen.findByText("Создание подключения")).toBeInTheDocument();
  expect(screen.queryByText("issue-token")).not.toBeInTheDocument();
  expect(screen.getByText("preset-worker")).toBeInTheDocument();
  expect(screen.getByRole("link", { name: "Что агенты запускали, смотрите в разделе «Команды»." })).toHaveAttribute("href", "#calls");
});
