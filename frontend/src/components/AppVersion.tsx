import { useTranslation } from "react-i18next";
import { appVersion, isDevBuild } from "@/lib/build";

// The running build, a muted line under the app's name in the Shell's header
// and under the sign-in card, so which release a server runs can be read from
// any screen of a phone (Uruni web/src/components/AppVersion.tsx,
// github.com/kerti/uruni). A dev build is a bold "Dev build" tag on --dev
// instead, wherever the line appears (ruled 11 Dec 2026).
export function AppVersion({ className = "" }: { className?: string }) {
  const { t } = useTranslation();
  if (!isDevBuild) {
    return (
      <p className={`truncate text-xs leading-4 text-muted-foreground tabular-nums ${className}`}>
        {appVersion}
      </p>
    );
  }
  return (
    <p
      className={`w-fit max-w-full truncate rounded-sm bg-dev px-1 text-xs leading-4 font-bold text-dev-foreground tabular-nums ${className}`}
    >
      <span className="uppercase">{t("app.devBuild")}</span> · <span>{appVersion}</span>
    </p>
  );
}
