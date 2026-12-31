import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  // rootPage.test.tsx reads the page that the hub serves.
  server: { fs: { allow: [".."] } },
  test: { environment: "jsdom", setupFiles: "./src/test/setup.ts", css: true }
});
