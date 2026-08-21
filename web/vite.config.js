import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  // Development UI is intentionally reachable from the developer's LAN and
  // Tailnet. This personal demo does not add HTTPS or application auth.
  server: { host: "0.0.0.0", port: 4173, allowedHosts: true },
  preview: { host: "127.0.0.1", port: 4173 },
});
