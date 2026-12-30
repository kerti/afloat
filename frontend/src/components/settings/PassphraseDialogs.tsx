import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import type { ApiError } from "@/api/client";
import { errorMessage, unsureErrorMessage } from "@/api/errors";
import { useClearBackupPassphrase, useSetBackupPassphrase } from "@/api/queries";
import { Form } from "@/components/Form";
import { PasswordField } from "@/components/settings/BackupDialogs";
import { OffsiteField } from "@/components/settings/OffsiteDialogs";
import { BodyText, FieldError, FieldHint, WarningText } from "@/components/Text";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { passwordCodes } from "@/lib/backups";

// The two forms of the Backup passphrase part of the Backups page (#377; ADR
// 0009, R1 to R4). The passphrase the person types lives in the state of the
// form that asked for it and in the one request that sends it: not in the query
// cache (`gcTime: 0`), not in a URL, a toast, a log or storage, and gone when
// the dialog closes or the request answers. The API never returns it. The
// fields, the copy and the checks are the off-site form's, which held the
// passphrase until it became the Household's own.

const passphraseMin = 12;

type FieldName = "passphrase" | "passphrase_again";

// What the person typed. The passphrase is never trimmed (used exactly as
// typed), so a stray space is the person's to remove.
type Values = { passphrase: string; passphrase_again: string; current_password: string };

// The client's checks mirror the server's, which still wins (ui-conventions,
// Forms). Null is fine.
function check(t: TFunction, field: FieldName, f: Values): string | null {
  switch (field) {
    case "passphrase":
      if (f.passphrase === "") return t("backupPassphrase.errors.required");
      if (f.passphrase !== f.passphrase.trim()) return t("backupPassphrase.errors.space");
      return [...f.passphrase].length < passphraseMin ? t("backupPassphrase.errors.short") : null;
    case "passphrase_again":
      return f.passphrase_again !== f.passphrase ? t("backupPassphrase.errors.mismatch") : null;
  }
}

const fields: FieldName[] = ["passphrase", "passphrase_again"];

// A refusal that names the passphrase shows under its field, in this form's
// words for it.
function serverPassphraseMessage(t: TFunction, err: ApiError): string | null {
  if (err.code !== "VALIDATION" || err.args.field !== "passphrase") return null;
  switch (err.args.rule) {
    case "pattern":
      return t("backupPassphrase.errors.space");
    case "min":
      return t("backupPassphrase.errors.short");
    case "required":
      return t("backupPassphrase.errors.required");
    default:
      return errorMessage(t, err);
  }
}

// Set the Household's Backup passphrase, or change it: the passphrase twice and
// the password (D2). `isSet` says which this is. `onDone` is told whether it
// was the first.
export function PassphraseSetDialog({
  isSet,
  onClose,
  onStart,
  onDone,
}: {
  isSet: boolean;
  onClose: () => void;
  // The request is about to run: the page keeps this dialog up until it is
  // closed, even if history takes its param away meanwhile.
  onStart: () => void;
  onDone: (first: boolean) => void;
}) {
  const { t } = useTranslation();
  const save = useSetBackupPassphrase();
  const [form, setForm] = useState<Values>({
    passphrase: "",
    passphrase_again: "",
    current_password: "",
  });
  // A field's error shows once it was edited and left, and all at once on submit.
  const [touched, setTouched] = useState<ReadonlySet<FieldName>>(new Set());
  const [submitted, setSubmitted] = useState(false);
  const err = save.error;
  const serverMessage = err ? serverPassphraseMessage(t, err) : null;
  const passwordMessage = err && passwordCodes.has(err.code) ? errorMessage(t, err) : null;
  const formMessage =
    err && !passwordMessage && serverMessage === null ? unsureErrorMessage(t, err) : null;

  const set = <K extends keyof Values>(key: K, value: Values[K]) => {
    setForm((f) => ({ ...f, [key]: value }));
    if (err) save.reset();
  };
  const touch = (field: FieldName) => setTouched((s) => new Set(s).add(field));
  const shown = (field: FieldName): string | null => {
    if (field === "passphrase" && serverMessage) return serverMessage;
    return submitted || touched.has(field) ? check(t, field, form) : null;
  };

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (save.isPending || form.current_password === "") return;
    setSubmitted(true);
    if (fields.some((f) => check(t, f, form) !== null)) return;
    onStart();
    save
      .mutateAsync({ passphrase: form.passphrase, password: form.current_password })
      .then(() => {
        // The request is done with: let go of what it held before anything else.
        save.reset();
        onDone(!isSet);
      })
      .catch(() => {
        // The error is on the mutation; it shows under its field or above the footer.
      });
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !save.isPending && onClose()}>
      <DialogContent
        closeLabel={t("dialog.close")}
        // As the off-site form: a stray tap closes it only until the password is
        // being typed.
        onInteractOutside={(e) => {
          if (form.current_password !== "" || save.isPending) e.preventDefault();
        }}
        onEscapeKeyDown={(e) => {
          if (save.isPending) e.preventDefault();
        }}
      >
        <Form onSubmit={onSubmit}>
          <DialogHeader>
            <DialogTitle>
              {isSet ? t("backupPassphrase.form.changeTitle") : t("backupPassphrase.form.setTitle")}
            </DialogTitle>
          </DialogHeader>
          <FieldHint>
            {isSet ? t("backupPassphrase.form.changeBody") : t("backupPassphrase.form.setBody")}
          </FieldHint>
          <OffsiteField
            id="backup-passphrase"
            label={t("backupPassphrase.form.passphrase")}
            hint={t("backupPassphrase.form.passphraseHint")}
            secret
            newSecret
            value={form.passphrase}
            onChange={(v) => {
              set("passphrase", v);
              if (v === "") set("passphrase_again", "");
            }}
            onBlur={() => form.passphrase !== "" && touch("passphrase")}
            disabled={save.isPending}
            error={shown("passphrase")}
          />
          {form.passphrase !== "" && (
            <OffsiteField
              id="backup-passphrase-again"
              label={t("backupPassphrase.form.passphraseAgain")}
              secret
              newSecret
              value={form.passphrase_again}
              onChange={(v) => set("passphrase_again", v)}
              onBlur={() => form.passphrase_again !== "" && touch("passphrase_again")}
              disabled={save.isPending}
              error={shown("passphrase_again")}
            />
          )}
          <BodyText>{t("backupPassphrase.warning")}</BodyText>
          <PasswordField
            id="backup-passphrase-password"
            value={form.current_password}
            onChange={(v) => set("current_password", v)}
            disabled={save.isPending}
            error={passwordMessage}
          />
          {formMessage && <FieldError>{formMessage}</FieldError>}
          <DialogFooter>
            <Button
              type="submit"
              disabled={save.isPending || form.current_password === "" || form.passphrase === ""}
            >
              {save.isPending ? t("backupPassphrase.form.saving") : t("backupPassphrase.form.save")}
            </Button>
          </DialogFooter>
        </Form>
      </DialogContent>
    </Dialog>
  );
}

// Clear the Backup passphrase: the password, then it is forgotten. Backups
// already sent stay encrypted under it, which the copy says. The server refuses
// while off-site storage is set, and while any Member has Backups by mail on, and the answer is worded above the footer.
export function PassphraseClearDialog({
  onClose,
  onStart,
  onDone,
}: {
  onClose: () => void;
  onStart: () => void;
  onDone: () => void;
}) {
  const { t } = useTranslation();
  const clear = useClearBackupPassphrase();
  const [password, setPassword] = useState("");
  const err = clear.error;
  const fieldMessage = err && passwordCodes.has(err.code) ? errorMessage(t, err) : null;
  const formMessage = err && !fieldMessage ? unsureErrorMessage(t, err) : null;

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (clear.isPending || password === "") return;
    onStart();
    clear
      .mutateAsync(password)
      .then(() => {
        clear.reset();
        onDone();
      })
      .catch(() => {
        // Shown under the field or above the footer, from the mutation's error.
      });
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !clear.isPending && onClose()}>
      <DialogContent closeLabel={t("dialog.close")}>
        <Form onSubmit={onSubmit}>
          <DialogHeader>
            <DialogTitle>{t("backupPassphrase.clearForm.title")}</DialogTitle>
          </DialogHeader>
          <WarningText>{t("backupPassphrase.clearForm.body")}</WarningText>
          <PasswordField
            id="backup-passphrase-clear-password"
            value={password}
            onChange={(v) => {
              setPassword(v);
              if (err) clear.reset();
            }}
            disabled={clear.isPending}
            error={fieldMessage}
          />
          {formMessage && <FieldError>{formMessage}</FieldError>}
          <DialogFooter>
            <Button type="submit" disabled={clear.isPending || password === ""}>
              {clear.isPending
                ? t("backupPassphrase.clearForm.submitting")
                : t("backupPassphrase.clearForm.submit")}
            </Button>
          </DialogFooter>
        </Form>
      </DialogContent>
    </Dialog>
  );
}
