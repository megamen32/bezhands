import "@testing-library/jest-dom/vitest";

// Existing panel scenarios specify Russian copy. The browser test covers language discovery.
Object.defineProperty(navigator, "languages", { configurable: true, value: ["ru-RU"] });
