import { defineConfig } from "vite";
import solid from "@solidjs/vite-plugin";

const backend = "http://127.0.0.1:8080";

export default defineConfig({
  plugins: [solid()],
  server: {
    host: "127.0.0.1",
    port: 5173,
    proxy: {
      "/api": backend,
      "/_": backend,
      "/camera": { target: backend, ws: true },
    },
  },
  build: {
    target: "es2022",
  },
});
