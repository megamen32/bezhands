import { render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import page from "../../go-hub/internal/hub/rootpage/index.html?raw";
import App from "./App";

afterEach(() => { vi.unstubAllGlobals(); window.location.hash = ""; });

/** The root page is served by the hub without the panel, yet it is one app: the menu must not drift. */
it("has the same menu on the root page as in the panel", () => {
  vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));
  render(<App />);
  const menu = (nav: Element) => [...nav.querySelectorAll("a")].map((link) => [link.textContent, link.getAttribute("href")?.replace(/^#/, "/admin/#"), link.querySelector("svg")?.innerHTML]);
  const panel = menu(screen.getByRole("navigation", { name: "Основная навигация" }));
  const root = new DOMParser().parseFromString(page, "text/html");
  expect(menu(root.querySelector("nav")!)).toEqual(panel);
  expect(panel.at(-1)?.slice(0, 2)).toEqual(["Разрешения root", "/admin/root/"]);
});
