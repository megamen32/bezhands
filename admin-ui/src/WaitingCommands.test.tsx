import { afterEach, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import WaitingCommands from "./WaitingCommands";

afterEach(() => { cleanup(); vi.restoreAllMocks(); });
const response = (body: object, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

it("asks with the number of commands and cancels only those it counted", async () => {
  let waiting = 3;
  const posts: unknown[] = [];
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    expect(String(input)).toBe("/admin/api/waiting?target=shell%3Aone");
    if (init?.method === "POST") { posts.push(JSON.parse(String(init.body))); waiting = 0; return response({ cancelled: 3 }); }
    return response({ waiting, observed_at: 1700000000.5 });
  });
  render(<WaitingCommands target="shell:one" machine="Первая" />);
  fireEvent.click(await screen.findByRole("button", { name: "Отменить все не начатые" }));
  expect(screen.getByRole("heading", { name: "Отменить: 3 команды?" })).toBeInTheDocument();
  expect(posts).toEqual([]);
  fireEvent.click(screen.getByRole("button", { name: "Отменить команды" }));
  expect(await screen.findByText("Отменено: 3 команды. Они не выполнялись.")).toBeInTheDocument();
  expect(posts).toEqual([{ confirm: true, observed_at: 1700000000.5 }]);
  expect(screen.queryByRole("button", { name: "Отменить все не начатые" })).not.toBeInTheDocument();
});

it("says that a cancellation was not confirmed and shows nothing without commands", async () => {
  let waiting = 1;
  vi.spyOn(globalThis, "fetch").mockImplementation(async (_, init) => init?.method === "POST" ? response({ detail: "нет связи" }, 503) : response({ waiting, observed_at: 5 }));
  const first = render(<WaitingCommands target="shell:one" machine="Первая" />);
  fireEvent.click(await screen.findByRole("button", { name: "Отменить все не начатые" }));
  fireEvent.click(screen.getByRole("button", { name: "Отменить команды" }));
  expect(await screen.findByRole("alert")).toBeInTheDocument();
  first.unmount();
  waiting = 0;
  const { container } = render(<WaitingCommands target="shell:one" machine="Первая" />);
  await Promise.resolve();
  expect(container).toBeEmptyDOMElement();
});
