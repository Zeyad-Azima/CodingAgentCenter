import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  build: { outDir: "dist", emptyOutDir: true, sourcemap: false, target: "es2022" },
  server: {
    port: 5173,
    proxy: { "/api": { target: process.env.CAC_API ?? "http://127.0.0.1:8420", changeOrigin: false } },
  },
});
