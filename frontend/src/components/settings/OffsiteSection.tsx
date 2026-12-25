import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import type { ApiError, Me, OffsiteCheck, OffsiteStatus, OffsiteTestResult } from "@/api/client";
import { errorMessage, offsiteCategory } from "@/api/errors";
import {
  useBackupPassphrase,
  useBackups,
  useOffsiteSettings,
  useOffsiteStatus,
  useTestOffsiteSettings,
} from "@/api/queries";
import { FigureRow } from "@/components/FigureRow";
import { Section } from "@/components/Form";
import { ListCard } from "@/components/List";
import { OffsiteRemoveDialog, OffsiteSetupDialog } from "@/components/settings/OffsiteDialogs";
import { ErrorState, Loading } from "@/components/states";
import { BodyText, MutedText } from "@/components/Text";
import { TextLink } from "@/components/TextLink";
import { Button } from "@/components/ui/button";
import { formatInstant } from "@/lib/dates";
import { toastError, toastPlain } from "@/lib/plainToast";
import { routes } from "@/lib/routes";
import { useDialogParam } from "@/lib/useDialogParam";

// The off-site storage page (#329; ADR 0007, Off-site storage): where this
// Household's Backups are uploaded, if anywhere. The page shows the settings
// the API returns, which never include a secret, only whether each is set.
// ?offsite=setup is the setup and change dialog, ?offsite=remove the removal.
const checks = ["put", "get", "list"] as const;

type Pinned = "setup" | "remove";

export function OffsiteSection({ me }: { me: Me }) {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const settings = useOffsiteSettings();
  const passphrase = useBackupPassphrase();
  const backups = useBackups();
  const test = useTestOffsiteSettings();
  const dialog = useDialogParam("offsite");
  // The answer of the last test, kept only while the settings it tested stand.
  const [result, setResult] = useState<OffsiteTestResult | null>(null);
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

  const state = backups.data?.offsite_state;
  const status = useOffsiteStatus(state === "set" || state === "failing");
  const data = settings.data;
  const configured = data?.configured === true;
  const needsAttention = state === "needs_attention";
  // Off-site storage needs the Household's Backup passphrase first (#377, R4):
  // the page says so and points to where it is set, so the save is never met
  // with a refusal. Unknown (the read failed) leaves the way in open, and the
  // server's own refusal is worded if it comes.
  const needsPassphrase = passphrase.data?.set === false && !needsAttention;
  const kind =
    (dialog.value === "setup" || dialog.value === "remove" ? dialog.value : null) ?? pinned;

  // A link to a removal with nothing to remove, or to a param that is neither
  // dialog, drops the param rather than showing an empty dialog.
  const stale =
    data !== undefined &&
    dialog.value !== null &&
    (dialog.value === "remove"
      ? !configured
      : dialog.value !== "setup" || (needsPassphrase && !configured));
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

  // After a save or a removal nothing of the dialog's stack is wanted back.
  function afterDialog() {
    setPinned(null);
    setResult(null);
    if (mounted.current) void navigate(routes.settingsOffsite, { replace: true });
  }

  function onTest() {
    if (test.isPending) return;
    setResult(null);
    test
      .mutateAsync()
      .then(setResult)
      .catch((e: ApiError) => toastError(errorMessage(t, e)));
  }

  const at = (iso: string) => formatInstant(iso, i18n.language, me.time_zone);
  const word = (isSet: boolean) => t(isSet ? "offsite.view.set" : "offsite.view.unset");

  return (
    <Section id="offsite" labelledBy="offsite-heading" description={t("offsite.body")}>
      {settings.error ? (
        <ErrorState error={settings.error} onRetry={() => void settings.refetch()} />
      ) : !data || (!configured && passphrase.isPending) ? (
        <Loading />
      ) : (
        <>
          {needsAttention && <MutedText>{t("offsite.needsAttention")}</MutedText>}
          {!configured ? (
            <>
              {!needsAttention && <MutedText>{t("offsite.notSet")}</MutedText>}
              {needsPassphrase && (
                <MutedText>
                  {t("offsite.needsPassphrase")}{" "}
                  <TextLink to={routes.settingsBackups}>{t("offsite.passphraseLink")}</TextLink>
                </MutedText>
              )}
              {!needsAttention && !needsPassphrase && (
                <Button className="w-full" onClick={() => dialog.open("setup")}>
                  {t("offsite.setUp")}
                </Button>
              )}
            </>
          ) : (
            <>
              <ListCard label={t("offsite.settingsList")}>
                <FigureRow label={t("offsite.view.endpoint")}>{data.endpoint}</FigureRow>
                <FigureRow label={t("offsite.view.bucket")}>{data.bucket_name}</FigureRow>
                <FigureRow label={t("offsite.view.region")}>{data.region}</FigureRow>
                <FigureRow label={t("offsite.view.pathStyle")}>
                  {t(data.path_style ? "offsite.view.yes" : "offsite.view.no")}
                </FigureRow>
                <FigureRow label={t("offsite.view.accessKey")}>
                  {word(data.access_key_id_set)}
                </FigureRow>
                <FigureRow label={t("offsite.view.secretKey")}>
                  {word(data.secret_access_key_set)}
                </FigureRow>
              </ListCard>
              {status.data?.last_offsite_at && (
                <MutedText>
                  {t("offsite.lastUpload", { time: at(status.data.last_offsite_at) })}
                </MutedText>
              )}
              {state === "failing" && <FailingLine status={status.data} me={me} />}
              <BodyText>{t("offsite.passphraseWarning")}</BodyText>
              <TextLink to={routes.settingsBackups}>{t("offsite.passphraseChange")}</TextLink>
              <Button className="w-full" onClick={() => dialog.open("setup")}>
                {t("offsite.change")}
              </Button>
              <Button
                className="w-full"
                variant="outline"
                disabled={test.isPending}
                onClick={onTest}
              >
                {test.isPending ? t("offsite.test.testing") : t("offsite.test.button")}
              </Button>
              {/* Mounted before it is needed, so the answer is announced. */}
              <div role="status" className="flex flex-col gap-1">
                {result && <TestAnswer result={result} />}
              </div>
              <Button className="w-full" variant="outline" onClick={() => dialog.open("remove")}>
                {t("offsite.remove")}
              </Button>
            </>
          )}
        </>
      )}
      {data && kind === "setup" && (
        <OffsiteSetupDialog
          settings={data}
          onClose={closeWith(dialog.close)}
          onStart={() => setPinned("setup")}
          onDone={(first) => {
            toastPlain(t(first ? "offsite.form.savedFirst" : "toast.saved"));
            afterDialog();
          }}
        />
      )}
      {data && kind === "remove" && (
        <OffsiteRemoveDialog
          onClose={closeWith(dialog.close)}
          onStart={() => setPinned("remove")}
          onDone={() => {
            toastPlain(t("offsite.removeForm.done"));
            afterDialog();
          }}
        />
      )}
    </Section>
  );
}

// The upload failure in one plain line: what failed and when it was last tried,
// from the status route, else the general sentence. A time, never "for N days".
export function FailingLine({ status, me }: { status: OffsiteStatus | undefined; me: Me }) {
  const { t, i18n } = useTranslation();
  const failure = status?.failure;
  if (!failure) return <MutedText>{t("offsite.failing")}</MutedText>;
  return (
    <MutedText>
      {t("offsite.failingAt", {
        time: formatInstant(failure.at, i18n.language, me.time_zone),
        reason: t(`offsite.category.${offsiteCategory(failure.category)}`),
      })}
    </MutedText>
  );
}

// Where Take a Backup now stands off-site: sending while the press waits, then
// what its run found, until the next press or a change of destination. A failed
// press is said once, by the failure line above the list, so `failureShown`
// leaves it out here (the maintainer, 23 Dec 2026).
export function PressLine({
  status,
  failureShown,
}: {
  status: OffsiteStatus | undefined;
  failureShown: boolean;
}) {
  const { t } = useTranslation();
  if (status?.pending) return <MutedText>{t("offsite.press.pending")}</MutedText>;
  const button = status?.button;
  if (!button || (button.result === "failed" && failureShown)) return null;
  return (
    <MutedText>
      {button.result === "failed"
        ? t("offsite.press.failed", {
            reason: t(`offsite.category.${offsiteCategory(button.category)}`),
          })
        : t(`offsite.press.${button.result}`)}
    </MutedText>
  );
}

// What a connection test found, in plain words: one sentence when all three
// permissions work, else a line for each, since it is the one that failed that
// the person needs. Categories only, never the provider's own words.
function TestAnswer({ result }: { result: OffsiteTestResult }) {
  const { t } = useTranslation();
  if (checks.every((c) => result[c] === "passed")) {
    return <MutedText>{t("offsite.test.allPassed")}</MutedText>;
  }
  return (
    <>
      {checks.map((c) => (
        <MutedText key={c}>
          {t("offsite.test.line", {
            what: t(`offsite.test.what.${c}`),
            result:
              result[c] === "passed"
                ? t("offsite.test.result.passed")
                : t(`offsite.category.${offsiteCategory(result[c] satisfies OffsiteCheck)}`),
          })}
        </MutedText>
      ))}
    </>
  );
}
