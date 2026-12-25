import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

export default defineConfig({
  plugins: [react()],
  // The marker file in dist keeps "go build" working without the interface.
  build: { emptyOutDir: false, chunkSizeWarningLimit: 1200 },
  server: { proxy: { "/api": "http://127.0.0.1:8088" } },
  test: { include: ["src/**/*.test.ts"] },
});
