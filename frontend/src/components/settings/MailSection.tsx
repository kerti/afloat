import { useEffect, useRef, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { isLostAnswer, type ApiError, type BackupsByMail, type Me } from "@/api/client";
import { errorMessage, mailFailureReason, unsureErrorMessage } from "@/api/errors";
import {
  useBackupPassphrase,
  useMyMailSettings,
  useSendMyBackupNow,
  useSetMyMailSettings,
} from "@/api/queries";
import { CheckboxRow } from "@/components/CheckboxRow";
import { Field, Form, Section } from "@/components/Form";
import { PasswordField } from "@/components/settings/BackupDialogs";
import { ErrorState, Loading } from "@/components/states";
import { BodyText, FieldError, FieldHint, MutedText } from "@/components/Text";
import { TextLink } from "@/components/TextLink";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger } from "@/components/ui/select";
import { passwordCodes } from "@/lib/backups";
import { formatInstant } from "@/lib/dates";
import { toastPlain } from "@/lib/plainToast";
import { routes } from "@/lib/routes";
import { useChoice } from "@/lib/useChoice";
import { useDialogParam } from "@/lib/useDialogParam";

// The Member's own mail settings (#378; ADR 0009, L1 to L5), a page of the You
// group: the alerts they are mailed, and whether a Backup is mailed to them
// daily or weekly. Shown only where the server's mail is on. Both are choices,
// so they save on change; turning Backups by mail on from off asks for the
// password in a dialog (?mail=daily|weekly). Send a Backup now (#380) asks for
// it too (?mail=now), whatever the frequency.
const modes: BackupsByMail[] = ["off", "daily", "weekly"];
type TurnOn = Exclude<BackupsByMail, "off">;

export function MailSection({ me }: { me: Me }) {
  const { t, i18n } = useTranslation();
  const settings = useMyMailSettings(me.mail_enabled);
  const passphrase = useBackupPassphrase();
  const save = useSetMyMailSettings();
  const navigate = useNavigate();
  const dialog = useDialogParam("mail");
  // A dialog whose request is running: history can take its param away, but
  // the page keeps the dialog up until it is closed or done.
  const [pinned, setPinned] = useState<TurnOn | "now" | null>(null);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const stored = settings.data;
  const storedMode: BackupsByMail = stored?.backups_by_mail ?? "off";
  const storedAlerts = stored?.backup_alerts ?? true;
  // PUT replaces both settings, so each control sends the other's value as
  // shown, pending choice included: two quick changes, one to each control,
  // must not let the second write put back what the first changed. A mode
  // shown here is never an unconfirmed turn-on, which goes through the dialog.
  const latestAlerts = useRef(storedAlerts);
  const latestMode = useRef(storedMode);
  const [alerts, chooseAlerts] = useChoice<"on" | "off">(
    storedAlerts ? "on" : "off",
    (v) => save.mutateAsync({ backup_alerts: v === "on", backups_by_mail: latestMode.current }),
    unsureErrorMessage,
  );
  const [shown, chooseMode] = useChoice<BackupsByMail>(
    storedMode,
    (v) => save.mutateAsync({ backup_alerts: latestAlerts.current, backups_by_mail: v }),
    unsureErrorMessage,
  );
  useEffect(() => {
    latestAlerts.current = alerts === "on";
    latestMode.current = shown;
  }, [alerts, shown]);

  // Only a positive "not set" disables: while the answer is unknown the
  // server's own refusal says so.
  const noPassphrase = passphrase.data?.set === false;
  const requested =
    dialog.value === "daily" || dialog.value === "weekly" || dialog.value === "now"
      ? dialog.value
      : null;
  // A link to a dialog that has nothing to do (the turn-on is on already, there
  // is no passphrase to send with, or the param names neither) drops the param
  // rather than showing an empty dialog.
  const stale =
    stored !== undefined &&
    dialog.value !== null &&
    (requested === null || (requested === "now" ? noPassphrase : storedMode !== "off"));
  const clear = dialog.clear;
  useEffect(() => {
    if (stale && pinned === null) clear();
  }, [stale, pinned, clear]);
  const open = (stale ? null : requested) ?? pinned;

  if (!me.mail_enabled) return <MutedText>{t("mail.off")}</MutedText>;
  if (settings.isPending) return <Loading />;
  if (settings.error) {
    return settings.error.code === "MAIL_NOT_ENABLED" ? (
      <MutedText>{errorMessage(t, settings.error)}</MutedText>
    ) : (
      <ErrorState error={settings.error} onRetry={() => void settings.refetch()} />
    );
  }

  const time = (iso: string) => formatInstant(iso, i18n.language, me.time_zone);
  const failure = stored?.last_failure;

  function pickMode(next: string) {
    const v = next as BackupsByMail;
    if (storedMode === "off" && v !== "off") {
      dialog.open(v);
      return;
    }
    chooseMode(v);
  }

  function closeDialog() {
    setPinned(null);
    dialog.close();
  }

  function finishDialog(message: string) {
    toastPlain(message);
    setPinned(null);
    // Nothing of the dialog's history entry is wanted back.
    if (mounted.current) void navigate(routes.settingsMail, { replace: true });
  }

  return (
    <Section id="mail" labelledBy="mail-heading">
      <MutedText>{t("mail.body", { email: me.email })}</MutedText>
      <Field>
        <CheckboxRow
          className="justify-start"
          checked={alerts === "on"}
          onChange={(c) => chooseAlerts(c ? "on" : "off")}
        >
          {t("mail.alerts.label")}
        </CheckboxRow>
        <FieldHint>{t("mail.alerts.hint")}</FieldHint>
      </Field>
      <Field>
        <Label htmlFor="mail-backups">{t("mail.mode.label")}</Label>
        <Select value={shown} onValueChange={pickMode}>
          <SelectTrigger id="mail-backups" />
          <SelectContent>
            {modes.map((v) => (
              <SelectItem key={v} value={v} disabled={v !== "off" && noPassphrase}>
                {t(`mail.mode.${v}`)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <FieldHint>{t("mail.mode.hint")}</FieldHint>
        {noPassphrase && (
          <FieldHint>
            {t("mail.noPassphrase")}{" "}
            <TextLink to={routes.settingsBackups}>{t("mail.passphraseLink")}</TextLink>
          </FieldHint>
        )}
      </Field>
      <Button className="w-full" disabled={noPassphrase} onClick={() => dialog.open("now")}>
        {t("mail.send.button")}
      </Button>
      {stored?.last_mailed_at && (
        <MutedText>{t("mail.lastMailed", { time: time(stored.last_mailed_at) })}</MutedText>
      )}
      {failure && (
        <MutedText>
          {t("mail.failure.line", {
            time: time(failure.at),
            reason: mailFailureReason(t, failure.code),
          })}
        </MutedText>
      )}
      {open === "now" && (
        <SendNowDialog
          email={me.email}
          onClose={closeDialog}
          onStart={() => setPinned("now")}
          onDone={(attached) =>
            finishDialog(t(attached ? "mail.send.done" : "mail.send.doneNotAttached"))
          }
        />
      )}
      {(open === "daily" || open === "weekly") && (
        <TurnOnDialog
          mode={open}
          email={me.email}
          alerts={storedAlerts}
          onClose={closeDialog}
          onStart={() => setPinned(open)}
          onDone={() => finishDialog(t("mail.turnOn.done"))}
        />
      )}
    </Section>
  );
}

// Turning Backups by mail on: the password, once. The password lives in this
// form's state and the one request that sends it, never in the query cache.
function TurnOnDialog({
  mode,
  email,
  alerts,
  onClose,
  onStart,
  onDone,
}: {
  mode: TurnOn;
  email: string;
  alerts: boolean;
  onClose: () => void;
  onStart: () => void;
  onDone: () => void;
}) {
  const { t } = useTranslation();
  const save = useSetMyMailSettings();
  const [password, setPassword] = useState("");
  const err: ApiError | null = save.error;
  const fieldMessage = err && passwordCodes.has(err.code) ? errorMessage(t, err) : null;
  const formMessage = err && !fieldMessage ? unsureErrorMessage(t, err) : null;

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (save.isPending || password === "") return;
    onStart();
    save
      .mutateAsync({
        backup_alerts: alerts,
        backups_by_mail: mode,
        current_password: password,
      })
      .then(() => {
        save.reset();
        onDone();
      })
      .catch(() => {
        // Shown under the field or above the footer, from the mutation's error.
      });
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !save.isPending && onClose()}>
      <DialogContent closeLabel={t("dialog.close")}>
        <Form onSubmit={onSubmit}>
          <DialogHeader>
            <DialogTitle>{t("mail.turnOn.title")}</DialogTitle>
          </DialogHeader>
          <BodyText>{t(`mail.turnOn.body.${mode}`, { email })}</BodyText>
          <PasswordField
            id="mail-turn-on-password"
            value={password}
            onChange={(v) => {
              setPassword(v);
              if (err) save.reset();
            }}
            disabled={save.isPending}
            error={fieldMessage}
          />
          {formMessage && <FieldError>{formMessage}</FieldError>}
          <DialogFooter>
            <Button type="submit" disabled={save.isPending || password === ""}>
              {save.isPending ? t("mail.turnOn.submitting") : t("mail.turnOn.submit")}
            </Button>
          </DialogFooter>
        </Form>
      </DialogContent>
    </Dialog>
  );
}

// Send a Backup now: the password, every time, held as TurnOnDialog holds it.
// The request waits for the mail, so the dialog stays until it answers.
function SendNowDialog({
  email,
  onClose,
  onStart,
  onDone,
}: {
  email: string;
  onClose: () => void;
  onStart: () => void;
  onDone: (attached: boolean) => void;
}) {
  const { t } = useTranslation();
  const send = useSendMyBackupNow();
  const [password, setPassword] = useState("");
  const err: ApiError | null = send.error;
  const fieldMessage = err && passwordCodes.has(err.code) ? errorMessage(t, err) : null;
  const formMessage =
    err && !fieldMessage
      ? isLostAnswer(err)
        ? t("mail.send.unknown")
        : errorMessage(t, err)
      : null;

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (send.isPending || password === "") return;
    onStart();
    send
      .mutateAsync({ current_password: password })
      .then(({ attached }) => {
        send.reset();
        onDone(attached);
      })
      .catch(() => {
        // Shown under the field or above the footer, from the mutation's error.
      });
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !send.isPending && onClose()}>
      <DialogContent closeLabel={t("dialog.close")}>
        <Form onSubmit={onSubmit}>
          <DialogHeader>
            <DialogTitle>{t("mail.send.title")}</DialogTitle>
          </DialogHeader>
          <div>
            <BodyText>{t("mail.send.body", { email })}</BodyText>
            {/* Mounted before it is needed, so the wait is announced. */}
            <div role="status">
              {send.isPending && <MutedText className="mt-4">{t("mail.send.wait")}</MutedText>}
            </div>
          </div>
          <PasswordField
            id="mail-send-now-password"
            value={password}
            onChange={(v) => {
              setPassword(v);
              if (err) send.reset();
            }}
            disabled={send.isPending}
            error={fieldMessage}
          />
          {formMessage && (
            <FieldError>
              {formMessage}
              {/* Nothing to send: taking a Backup is on the Backups page (M19). It
                  replaces the dialog's entry, so Back returns to the Mail page. */}
              {err?.code === "SEND_NOW_NO_BACKUP" && (
                <>
                  {" "}
                  <TextLink to={routes.settingsBackups} replace>
                    {t("backups.take")}
                  </TextLink>
                </>
              )}
            </FieldError>
          )}
          <DialogFooter>
            <Button type="submit" disabled={send.isPending || password === ""}>
              {send.isPending ? t("mail.send.submitting") : t("mail.send.submit")}
            </Button>
          </DialogFooter>
        </Form>
      </DialogContent>
    </Dialog>
  );
}
