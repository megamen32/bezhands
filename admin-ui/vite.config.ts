import { defineConfig, searchForWorkspaceRoot } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  base: "/admin/",
  plugins: [react()],
  server: {
    fs: {
      allow: [searchForWorkspaceRoot("."), "../go-hub/internal/hub/panelcopy"],
    },
  },
});
