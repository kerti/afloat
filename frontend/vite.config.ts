import { execFileSync } from "node:child_process";
import path from "node:path";
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { VitePWA } from "vite-plugin-pwa";

// The dev server on 16730, the front door (ADR-052, BOOTSTRAP §1), forwards the
// API to the Go server on 16731, so the browser sees one origin, as it does in
// production where the binary serves both on 16730 (§8). AFLOAT_API_TARGET
// moves it. No changeOrigin: the CSRF check compares Origin to the request's
// Host, so the browser's Host must reach the backend unchanged.
const apiTarget = process.env.AFLOAT_API_TARGET ?? "http://localhost:16731";

// The installable PWA (PRD N14). The service worker precaches the built shell
// and nothing else: no runtimeCaching, so no /api answer ever sits in a cache
// where a stale screen could read as current data, and writes fail visibly
// offline rather than silently queueing.
const pwa = VitePWA({
  // 'prompt', not 'autoUpdate': a reload on deploy would discard whatever the
  // user was typing. UpdatePrompt offers it instead.
  registerType: "prompt",
  // UpdatePrompt registers the worker; no second registration script.
  injectRegister: null,
  manifest: {
    name: "Afloat",
    short_name: "Afloat",
    description: "How much is left to spend today.",
    start_url: "/",
    scope: "/",
    display: "standalone",
    // Neutral until the brand session (PRD §9). background_color is the dark
    // --background in src/styles/theme.css (the install splash; a manifest takes
    // one value, so it stays dark in light mode); theme_color is the light
    // --header. The running app's bar follows the scheme through the
    // theme-color metas in index.html.
    background_color: "#0c1820",
    theme_color: "#fbfcfd",
    // The PNGs are generated once from icon.svg with rsvg-convert. The maskable
    // and apple-touch ones drop the rect's rounded corners (full-bleed tile), so
    // the platform's own mask shows no dark ring; the mark is inside the safe zone.
    icons: [
      { src: "/icon.svg", sizes: "any", type: "image/svg+xml", purpose: "any" },
      { src: "/icon-192.png", sizes: "192x192", type: "image/png", purpose: "any" },
      { src: "/icon-512.png", sizes: "512x512", type: "image/png", purpose: "any" },
      { src: "/icon-maskable-512.png", sizes: "512x512", type: "image/png", purpose: "maskable" },
    ],
  },
  workbox: {
    globPatterns: ["**/*.{js,css,html,svg,png,woff2}"],
    navigateFallback: "/index.html",
    // The Go binary owns /api; an installed worker must never answer a
    // navigation there with the cached shell.
    navigateFallbackDenylist: [/^\/api(\/|$)/],
  },
});

// The build the header names (Uruni's AppVersion). The SPA is embedded in the
// Go binary it ships with, so the version can be fixed here at build time:
// AFLOAT_VERSION when a release sets it, else "dev" and the short commit, as
// Uruni shows an untagged build. No git, plain "dev". A local build never reads
// a tag: on a tagged commit with uncommitted edits it would pass for the
// release (ruled 11 Dec 2026).
function git(...args: string[]): string | null {
  try {
    return execFileSync("git", args, { stdio: ["ignore", "pipe", "ignore"] })
      .toString()
      .trim();
  } catch {
    return null;
  }
}

function appVersion(): string {
  if (process.env.AFLOAT_VERSION) return process.env.AFLOAT_VERSION;
  const commit = git("rev-parse", "--short=7", "HEAD");
  return commit ? `dev (${commit})` : "dev";
}

export default defineConfig({
  plugins: [react(), tailwindcss(), pwa],
  define: {
    __APP_VERSION__: JSON.stringify(appVersion()),
  },
  resolve: {
    alias: {
      "@": path.resolve(import.meta.dirname, "./src"),
    },
  },
  server: {
    port: 16730,
    strictPort: true,
    proxy: {
      // The object form, not the string shorthand: Vite turns the shorthand into
      // changeOrigin: true, which rewrites Host to the target.
      "/api": { target: apiTarget },
    },
  },
});
