import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";
import { QueryClientProvider } from "@tanstack/react-query";
import { IconContext } from "@phosphor-icons/react";
import { initI18n } from "@/i18n";
import { createQueryClient } from "@/api/queryClient";
import { prefetchBoot } from "@/api/boot";
import { App } from "@/App";
import { isDevBuild } from "@/lib/build";
import "@/styles/index.css";

// A dev build says so in the tab switcher too (ruled 11 Dec 2026).
if (isDevBuild) document.title = `[dev] ${document.title}`;
const queryClient = createQueryClient();
// /api/me and Home's dashboard start now, beside the i18n and React work below.
prefetchBoot(queryClient, window.location);

// en-GB renders at once; id-ID waits for its chunk, so it never shows English
// first. A chunk that fails to load still renders, in en-GB, never a blank page.
void initI18n().finally(() => {
  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      {/* Every icon is duotone, set once (Uruni web/src/main.tsx). */}
      <IconContext.Provider value={{ weight: "duotone", size: 24 }}>
        <QueryClientProvider client={queryClient}>
          <BrowserRouter>
            <App />
          </BrowserRouter>
        </QueryClientProvider>
      </IconContext.Provider>
    </StrictMode>,
  );
});
