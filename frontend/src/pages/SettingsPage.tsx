import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Me } from "@/api/client";
import { useAuthMethods, useBackups, usePockets, useUsers } from "@/api/queries";
import { BackLink } from "@/components/BackLink";
import { IndexGroup, IndexRow } from "@/components/IndexGroup";
import { BackupsSection } from "@/components/settings/BackupsSection";
import { HouseholdSection } from "@/components/settings/HouseholdSection";
import { MembersSection } from "@/components/settings/MembersSection";
import { OffsiteSection } from "@/components/settings/OffsiteSection";
import { PocketsSection } from "@/components/settings/PocketsSection";
import { MailSection } from "@/components/settings/MailSection";
import { ProfileSection, SignInSection } from "@/components/settings/YouSection";
import { PageTitle } from "@/components/Text";
import { routes } from "@/lib/routes";

// Settings is an index of sub-pages, one for each thing (ui-conventions, Layout
// and navigation; #339). The Pocket dialogs (?new=pocket, ?edit=pocket:<id>)
// and the invite dialog (?new=invitation) are URL-driven on their own pages.
// Sign out is in the top bar (Shell), not here (ruled 15 Dec 2026, #186).
export function SettingsPage({ me }: { me: Me }) {
  const { t } = useTranslation();
  // Only to say how many; a read that is loading or has failed leaves its state
  // off and never blocks or errors the index.
  const users = useUsers();
  const pockets = usePockets();
  // Sign-in exists only where local sign-in is on; the row shows on
  // a positive answer, as the forms did.
  const local = useAuthMethods().data?.local === true;

  const backups = useBackups();

  const members = users.data?.items.length;
  // The Pockets page lists the active ones unless "Show inactive" is ticked.
  const activePockets = pockets.data?.items.filter((p) => p.active).length;

  return (
    <>
      <PageTitle>{t("settings.title")}</PageTitle>
      <IndexGroup
        id="settings-you"
        heading={t("settings.index.you.heading")}
        body={t("settings.index.you.body")}
      >
        <IndexRow
          to={routes.settingsProfile}
          label={t("settings.user.profile.heading")}
          state={me.user_display_name}
        />
        {local && (
          <IndexRow
            to={routes.settingsSignIn}
            label={t("settings.user.signIn.title")}
            state={me.email}
          />
        )}
        {me.mail_enabled && <IndexRow to={routes.settingsMail} label={t("mail.title")} />}
      </IndexGroup>
      <IndexGroup
        id="settings-household"
        heading={t("settings.index.household.heading")}
        body={t("settings.index.household.body")}
      >
        <IndexRow
          to={routes.settingsHousehold}
          label={t("settings.household.title")}
          state={me.household.household_display_name}
        />
        <IndexRow
          to={routes.settingsMembers}
          label={t("members.title")}
          state={
            members === undefined ? undefined : t("settings.index.members", { count: members })
          }
        />
        <IndexRow
          to={routes.settingsPockets}
          label={t("settings.pockets.title")}
          state={
            activePockets === undefined
              ? undefined
              : t("settings.index.pockets", { count: activePockets })
          }
        />
      </IndexGroup>
      <IndexGroup
        id="settings-backups"
        heading={t("settings.index.backups.heading")}
        body={t("settings.index.backups.body")}
      >
        <IndexRow
          to={routes.settingsBackups}
          label={t("backups.title")}
          state={
            backups.data === undefined
              ? undefined
              : t("settings.index.backupCount", { count: backups.data.items.length })
          }
        />
        <IndexRow
          to={routes.settingsOffsite}
          label={t("offsite.title")}
          state={
            backups.data === undefined
              ? undefined
              : t(`settings.index.offsite.${backups.data.offsite_state}`)
          }
        />
      </IndexGroup>
    </>
  );
}

// A page of the index: its way back, its title, then the section as it was.
// The title names the section's region, as its own h2 did.
function SettingsSubPage({
  id,
  title,
  children,
}: {
  id: string;
  title: string;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  return (
    <>
      <BackLink to={routes.settings} label={t("settings.title")} />
      <PageTitle id={`${id}-heading`}>{title}</PageTitle>
      {children}
    </>
  );
}

export function SettingsProfilePage({ me }: { me: Me }) {
  const { t } = useTranslation();
  return (
    <SettingsSubPage id="profile" title={t("settings.user.profile.heading")}>
      <ProfileSection me={me} />
    </SettingsSubPage>
  );
}

export function SettingsSignInPage({ me }: { me: Me }) {
  const { t } = useTranslation();
  return (
    <SettingsSubPage id="sign-in" title={t("settings.user.signIn.title")}>
      <SignInSection me={me} />
    </SettingsSubPage>
  );
}

export function SettingsMailPage({ me }: { me: Me }) {
  const { t } = useTranslation();
  return (
    <SettingsSubPage id="mail" title={t("mail.title")}>
      <MailSection me={me} />
    </SettingsSubPage>
  );
}

export function SettingsHouseholdPage({ me }: { me: Me }) {
  const { t } = useTranslation();
  return (
    <SettingsSubPage id="household" title={t("settings.household.title")}>
      <HouseholdSection me={me} />
    </SettingsSubPage>
  );
}

export function SettingsMembersPage({ me }: { me: Me }) {
  const { t } = useTranslation();
  return (
    <SettingsSubPage id="members" title={t("members.title")}>
      <MembersSection meId={me.id} />
    </SettingsSubPage>
  );
}

export function SettingsPocketsPage() {
  const { t } = useTranslation();
  return (
    <SettingsSubPage id="pockets" title={t("settings.pockets.title")}>
      <PocketsSection />
    </SettingsSubPage>
  );
}

export function SettingsBackupsPage({ me }: { me: Me }) {
  const { t } = useTranslation();
  return (
    <SettingsSubPage id="backups" title={t("backups.title")}>
      <BackupsSection me={me} />
    </SettingsSubPage>
  );
}

export function SettingsOffsitePage({ me }: { me: Me }) {
  const { t } = useTranslation();
  return (
    <SettingsSubPage id="offsite" title={t("offsite.title")}>
      <OffsiteSection me={me} />
    </SettingsSubPage>
  );
}
