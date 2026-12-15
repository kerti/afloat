import { useTranslation } from "react-i18next";
import type { Me } from "@/api/client";
import { HouseholdSection } from "@/components/settings/HouseholdSection";
import { MembersSection } from "@/components/settings/MembersSection";
import { PocketsSection } from "@/components/settings/PocketsSection";
import { YouSection } from "@/components/settings/YouSection";
import { PageTitle } from "@/components/Text";

// One screen in four sections (ui-conventions, Layout and navigation). The
// Pocket dialogs are URL-driven (?new=pocket, ?edit=pocket:<id>), as is the invite dialog (?new=invitation) on this path.
// Sign out is in the top bar (Shell), not here (ruled 15 Dec 2026, #186).
export function SettingsPage({ me }: { me: Me }) {
  const { t } = useTranslation();
  return (
    <>
      <PageTitle>{t("settings.title")}</PageTitle>
      <HouseholdSection me={me} />
      <MembersSection meId={me.id} />
      <PocketsSection />
      <YouSection me={me} />
    </>
  );
}
