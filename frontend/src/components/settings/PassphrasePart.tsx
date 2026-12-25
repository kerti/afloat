import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import type { OffsiteState } from "@/api/client";
import { useBackupPassphrase } from "@/api/queries";
import { Section } from "@/components/Form";
import {
  PassphraseClearDialog,
  PassphraseSetDialog,
} from "@/components/settings/PassphraseDialogs";
import { MutedText } from "@/components/Text";
import { TextLink } from "@/components/TextLink";
import { Button } from "@/components/ui/button";
import { toastPlain } from "@/lib/plainToast";
import { routes } from "@/lib/routes";
import { useDialogParam } from "@/lib/useDialogParam";

// The Household's Backup passphrase (#377; ADR 0009), a part of the Backups
// page: the one passphrase every Backup that leaves the server is encrypted
// under, apart from off-site storage. Set and change are ?passphrase=set, clear
// is ?passphrase=clear, each asking for the password. The API says only whether
// it is set, never the passphrase.
type Pinned = "set" | "clear";

export function PassphrasePart({ offsiteState }: { offsiteState: OffsiteState | undefined }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const passphrase = useBackupPassphrase();
  const dialog = useDialogParam("passphrase");
  // A dialog whose request is running: history can take its param away, but the
  // page keeps it up until the dialog itself is closed or done.
  const [pinned, setPinned] = useState<Pinned | null>(null);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const data = passphrase.data;
  const isSet = data?.set === true;
  const needsAttention = offsiteState === "needs_attention";
  // Off-site storage uses the passphrase, so the server refuses its clearing
  // (M17); the screen says why instead of offering what would be refused.
  const usedByOffsite = offsiteState === "set" || offsiteState === "failing";
  const kind = (dialog.value === "set" || dialog.value === "clear" ? dialog.value : null) ?? pinned;

  // A link to a dialog that has nothing to do (a clear with nothing set, or a
  // param that is neither) drops the param rather than showing an empty dialog.
  const stale =
    data !== undefined &&
    dialog.value !== null &&
    (dialog.value === "clear" ? !isSet || usedByOffsite : dialog.value !== "set");
  const clear = dialog.clear;
  useEffect(() => {
    if (stale && pinned === null) clear();
  }, [stale, pinned, clear]);

  function closeWith(close: () => void) {
    return () => {
      setPinned(null);
      close();
    };
  }

  // After a save or a clear nothing of the dialog's stack is wanted back.
  function afterDialog() {
    setPinned(null);
    if (mounted.current) void navigate(routes.settingsBackups, { replace: true });
  }

  return (
    <Section
      subsection
      id="backup-passphrase"
      title={t("backupPassphrase.title")}
      description={t("backupPassphrase.body")}
    >
      {passphrase.error ? (
        <MutedText>{t("backupPassphrase.readFailed")}</MutedText>
      ) : !data ? null : needsAttention ? (
        <MutedText>{t("offsite.needsAttention")}</MutedText>
      ) : (
        <>
          <MutedText>{t(isSet ? "backupPassphrase.isSet" : "backupPassphrase.notSet")}</MutedText>
          {isSet ? (
            <>
              <Button className="w-full" onClick={() => dialog.open("set")}>
                {t("backupPassphrase.change")}
              </Button>
              {usedByOffsite ? (
                <MutedText>
                  {t("backupPassphrase.usedByOffsite")}{" "}
                  <TextLink to={routes.settingsOffsite}>
                    {t("backupPassphrase.offsiteLink")}
                  </TextLink>
                </MutedText>
              ) : (
                <Button className="w-full" variant="outline" onClick={() => dialog.open("clear")}>
                  {t("backupPassphrase.clear")}
                </Button>
              )}
            </>
          ) : (
            <Button className="w-full" onClick={() => dialog.open("set")}>
              {t("backupPassphrase.set")}
            </Button>
          )}
        </>
      )}
      {data && kind === "set" && (
        <PassphraseSetDialog
          isSet={isSet}
          onClose={closeWith(dialog.close)}
          onStart={() => setPinned("set")}
          onDone={(first) => {
            toastPlain(
              t(first ? "backupPassphrase.form.savedFirst" : "backupPassphrase.form.changed"),
            );
            afterDialog();
          }}
        />
      )}
      {data && kind === "clear" && (
        <PassphraseClearDialog
          onClose={closeWith(dialog.close)}
          onStart={() => setPinned("clear")}
          onDone={() => {
            toastPlain(t("backupPassphrase.clearForm.done"));
            afterDialog();
          }}
        />
      )}
    </Section>
  );
}
