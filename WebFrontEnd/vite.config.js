import { defineConfig, loadEnv } from "vite";
import react from "@vitejs/plugin-react";

// `npm run dev`: /api goes to the gateway of the root compose (self-signed certificate,
// hence secure: false), so the browser only talks to the Vite server and needs no CORS.
export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), "");
  const target = env.VITE_DEV_API_TARGET || env.VITE_API_BASE_URL || "https://localhost";
  return {
    plugins: [react()],
    server: {
      port: 5173,
      proxy: { "/api": { target, changeOrigin: true, secure: false } },
    },
    build: { sourcemap: false, chunkSizeWarningLimit: 600 },
    test: { environment: "node", include: ["src/**/*.test.{js,jsx}"], setupFiles: ["src/test/setup.js"] },
  };
});
