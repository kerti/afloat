import { useEffect, useRef, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { useQueryClient } from "@tanstack/react-query";
import { ArrowCounterClockwise } from "@phosphor-icons/react";
import {
  isLostAnswer,
  type ApiError,
  type Me,
  type RestorePreview,
  type RestoreUndo,
} from "@/api/client";
import { errorMessage, inspectErrorMessage } from "@/api/errors";
import {
  useDownloadBackup,
  useInspectUploadedBackup,
  useRestoreBackup,
  useUndoRestore,
} from "@/api/queries";
import { dropHouseholdCache } from "@/api/queryClient";
import { DetailActions } from "@/components/DetailActions";
import { CountTable } from "@/components/CountTable";
import { FigureRow } from "@/components/FigureRow";
import { Field, Form } from "@/components/Form";
import { ListCard } from "@/components/List";
import { BodyText, FieldError, FieldHint } from "@/components/Text";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { passwordCodes, saveFile, type ListedBackup } from "@/lib/backups";
import { formatInstant } from "@/lib/dates";
import { toastError, toastPlain } from "@/lib/plainToast";
import { useBackupWords } from "@/lib/useBackupWords";

// A Backup's row opened: what it is, then [Download | Restore]. `error` is a
// refusal of the inspect, which waits for its answer with the dialog open. A
// Backup that only the destination holds has no Download (a download is a file
// on this server), and asks for a passphrase when the stored one does not open
// it: sent once, kept in this dialog's state and nowhere else, gone when it
// closes.
export function BackupDialog({
  me,
  backup,
  busy,
  error,
  onEdit,
  onDownload,
  onRestore,
  onClose,
}: {
  me: Me;
  backup: ListedBackup;
  busy: boolean;
  error: ApiError | null;
  onEdit: () => void;
  onDownload: () => void;
  onRestore: (passphrase?: string) => void;
  onClose: () => void;
}) {
  const { t, i18n } = useTranslation();
  const words = useBackupWords();
  const [passphrase, setPassphrase] = useState("");
  const offsiteOnly = backup.location === "offsite";
  const required = error?.code === "BACKUP_PASSPHRASE_REQUIRED";
  const wrong = error?.code === "BACKUP_WRONG_PASSPHRASE";
  // Uruni's rule (ADR 0007, T2): the stored passphrase is tried first, whatever
  // the generation, and the field appears only once it is refused. Editing
  // clears the refusal; the field it revealed must stay while they type.
  const [refused, setRefused] = useState(false);
  if ((required || wrong) && !refused) setRefused(true);
  const askPassphrase = offsiteOnly && refused;
  // With the field there, its hint says a passphrase is required.
  const fieldError = askPassphrase && wrong ? errorMessage(t, error) : null;
  const formError =
    error && !(askPassphrase && (required || wrong)) ? inspectErrorMessage(t, error) : null;
  return (
    // Not dismissible while the inspect is in flight.
    <Dialog open onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent closeLabel={t("dialog.close")}>
        <DialogHeader>
          <DialogTitle>{t("backups.detail.title")}</DialogTitle>
        </DialogHeader>
        <ListCard>
          <FigureRow label={t("backups.detail.taken")}>
            {formatInstant(backup.taken_at, i18n.language, me.time_zone)}
          </FigureRow>
          <FigureRow label={t("backups.detail.kind")}>{words.kind(backup)}</FigureRow>
          <FigureRow label={t("backups.detail.where")}>{words.where(backup)}</FigureRow>
        </ListCard>
        {askPassphrase && (
          <PassphraseField
            id="backup-offsite-passphrase"
            label={t("backups.passphrase")}
            hint={t("backups.passphraseOlder")}
            value={passphrase}
            onChange={(v) => {
              setPassphrase(v);
              onEdit();
            }}
            disabled={busy}
            error={fieldError}
          />
        )}
        {formError && <FieldError>{formError}</FieldError>}
        <DetailActions
          actions={[
            ...(offsiteOnly
              ? []
              : [
                  {
                    key: "download",
                    label: t("backups.download"),
                    disabled: busy,
                    onClick: onDownload,
                  },
                ]),
            {
              key: "restore",
              icon: ArrowCounterClockwise,
              label: busy ? t("backups.checking") : t("backups.restore"),
              disabled: busy,
              onClick: () => onRestore(askPassphrase && passphrase !== "" ? passphrase : undefined),
            },
          ]}
        />
      </DialogContent>
    </Dialog>
  );
}

// A passphrase a person types for a Backup that is not in the stored one's
// generation, or for an encrypted file: a password-type input that no browser is
// to remember, with its own error under it.
function PassphraseField({
  id,
  label,
  hint,
  value,
  onChange,
  disabled,
  error,
}: {
  id: string;
  label: string;
  hint?: string;
  value: string;
  onChange: (v: string) => void;
  disabled: boolean;
  error: string | null;
}) {
  const described = [hint && `${id}-hint`, error && `${id}-error`].filter(Boolean).join(" ");
  return (
    <Field>
      <Label htmlFor={id}>{label}</Label>
      <Input
        id={id}
        type="password"
        autoComplete="off"
        autoCapitalize="none"
        autoCorrect="off"
        spellCheck={false}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        disabled={disabled}
        aria-invalid={error ? true : undefined}
        aria-describedby={described || undefined}
      />
      {hint && <FieldHint id={`${id}-hint`}>{hint}</FieldHint>}
      {error && <FieldError id={`${id}-error`}>{error}</FieldError>}
    </Field>
  );
}

// The password field both of these ask for, with its own error under it.
export function PasswordField({
  id,
  value,
  onChange,
  disabled,
  error,
}: {
  id: string;
  value: string;
  onChange: (v: string) => void;
  disabled: boolean;
  error: string | null;
}) {
  const { t } = useTranslation();
  return (
    <Field>
      <Label htmlFor={id}>{t("backups.password")}</Label>
      <Input
        id={id}
        type="password"
        autoComplete="current-password"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        disabled={disabled}
        aria-invalid={error ? true : undefined}
        aria-describedby={error ? `${id}-error` : undefined}
      />
      {error && <FieldError id={`${id}-error`}>{error}</FieldError>}
    </Field>
  );
}

// Download: the password, then the file saved. A wrong one shows under the
// field, with the wait when the server is throttling.
export function DownloadDialog({
  backup,
  onClose,
  onStart,
  onDone,
  onGone,
}: {
  backup: ListedBackup;
  onClose: () => void;
  // The request is about to run: the page keeps this dialog up until it is
  // closed, even if history takes its param away meanwhile.
  onStart: () => void;
  onDone: () => void;
  onGone: () => void;
}) {
  const { t } = useTranslation();
  const download = useDownloadBackup();
  const [password, setPassword] = useState("");
  const err = download.error;
  const fieldMessage = err && passwordCodes.has(err.code) ? errorMessage(t, err) : null;
  const formMessage = err && !fieldMessage ? errorMessage(t, err) : null;

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (download.isPending || password === "") return;
    onStart();
    download
      .mutateAsync({ name: backup.name, password })
      .then((blob) => {
        try {
          saveFile(blob, backup.name);
        } catch {
          // The password was right; the browser would not save. Say so and
          // leave the dialog to try again.
          toastError(t("errors.UNKNOWN"));
          return;
        }
        toastPlain(t("backups.downloaded", { name: backup.name }));
        onDone();
      })
      .catch((e: ApiError) => {
        // The Backup is gone (retention): no form can say more than a toast.
        if (e.code === "NOT_FOUND") {
          toastError(errorMessage(t, e));
          onGone();
        }
      });
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !download.isPending && onClose()}>
      <DialogContent closeLabel={t("dialog.close")}>
        <Form onSubmit={onSubmit}>
          <DialogHeader>
            <DialogTitle>{t("backups.downloadTitle")}</DialogTitle>
          </DialogHeader>
          <FieldHint>{t("backups.downloadBody")}</FieldHint>
          <PasswordField
            id="backup-download-password"
            value={password}
            onChange={(v) => {
              setPassword(v);
              if (err) download.reset();
            }}
            disabled={download.isPending}
            error={fieldMessage}
          />
          {formMessage && <FieldError>{formMessage}</FieldError>}
          <DialogFooter>
            <Button type="submit" disabled={download.isPending || password === ""}>
              {download.isPending ? t("backups.downloading") : t("backups.download")}
            </Button>
          </DialogFooter>
        </Form>
      </DialogContent>
    </Dialog>
  );
}

// An encrypted (`.age`) Backup file the person picked: its passphrase, typed in
// this form and sent in the same upload as the file. A wrong one shows under the
// field. Nothing of it is kept: the field is state of this dialog, and the
// mutation is reset once it has answered.
export function FilePassphraseDialog({
  file,
  onClose,
  onStart,
  onInspected,
}: {
  file: File;
  onClose: () => void;
  onStart: () => void;
  onInspected: (preview: RestorePreview) => void;
}) {
  const { t } = useTranslation();
  const upload = useInspectUploadedBackup();
  const [passphrase, setPassphrase] = useState("");
  const err = upload.error;
  const wrong = err?.code === "BACKUP_WRONG_PASSPHRASE";
  const fieldMessage = err && wrong ? errorMessage(t, err) : null;
  const formMessage = err && !wrong ? inspectErrorMessage(t, err) : null;

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (upload.isPending || passphrase === "") return;
    onStart();
    upload
      .mutateAsync({ file, passphrase })
      .then((preview) => {
        upload.reset();
        onInspected(preview);
      })
      .catch(() => {
        // The error is on the mutation, and says itself under the field or above
        // the footer.
      });
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !upload.isPending && onClose()}>
      <DialogContent closeLabel={t("dialog.close")}>
        <Form onSubmit={onSubmit}>
          <DialogHeader>
            <DialogTitle>{t("backups.unlockTitle")}</DialogTitle>
          </DialogHeader>
          <FieldHint>{t("backups.unlockBody", { name: file.name })}</FieldHint>
          <PassphraseField
            id="backup-file-passphrase"
            label={t("backups.passphrase")}
            value={passphrase}
            onChange={(v) => {
              setPassphrase(v);
              if (err) upload.reset();
            }}
            disabled={upload.isPending}
            error={fieldMessage}
          />
          {formMessage && <FieldError>{formMessage}</FieldError>}
          <DialogFooter>
            <Button type="submit" disabled={upload.isPending || passphrase === ""}>
              {upload.isPending ? t("backups.checking") : t("backups.unlockSubmit")}
            </Button>
          </DialogFooter>
        </Form>
      </DialogContent>
    </Dialog>
  );
}

const previewKinds = ["expenses", "pockets", "categories", "budgets"] as const;

// A Restore or an undo runs to its end without the app (#408), so when its answer
// is lost the screen may be showing replaced data. As in Uruni, the dialog stays
// up to say so, and leaving it, however that happens, loads everything afresh
// (#416). With the page already left, a toast says it instead.
function useLostAnswer(message: string) {
  const qc = useQueryClient();
  const lost = useRef(false);
  const gone = useRef(false);
  useEffect(() => {
    gone.current = false;
    return () => {
      gone.current = true;
      if (lost.current) void dropHouseholdCache(qc);
    };
  }, [qc]);
  return {
    isLost: () => lost.current,
    settle: () => {
      lost.current = false;
    },
    lose: () => {
      if (!gone.current) {
        lost.current = true;
        return;
      }
      toastError(message);
      void dropHouseholdCache(qc);
    },
  };
}

// Restore, in one dialog: what would change, then the password. It informs
// and gates nothing (D1). An outside tap closes it until a password is being
// typed; the X and Esc always do, except while the request runs.
export function RestoreDialog({
  me,
  preview,
  onClose,
  onStart,
  onDone,
  onGone,
}: {
  me: Me;
  preview: RestorePreview;
  onClose: () => void;
  onStart: () => void;
  onDone: () => void;
  // The staged handle is dead: nothing is left to restore from here.
  onGone: () => void;
}) {
  const { t, i18n } = useTranslation();
  const qc = useQueryClient();
  const restore = useRestoreBackup();
  const lost = useLostAnswer(t("backups.restoreUnknownLeft"));
  const [password, setPassword] = useState("");
  const err = restore.error;
  const fieldMessage = err && passwordCodes.has(err.code) ? errorMessage(t, err) : null;
  const unknown = err !== null && isLostAnswer(err);
  const formMessage = unknown
    ? t("backups.restoreUnknown")
    : err && !fieldMessage
      ? errorMessage(t, err)
      : null;
  const time = formatInstant(preview.taken_at, i18n.language, me.time_zone);

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (restore.isPending || password === "") return;
    onStart();
    restore
      .mutateAsync({ handle: preview.handle, password })
      .then(() => {
        // One toast; then the whole Household has changed under the SPA.
        toastPlain(t("backups.restored", { time }));
        lost.settle();
        onDone();
        return dropHouseholdCache(qc);
      })
      .catch((e: ApiError) => {
        if (isLostAnswer(e)) lost.lose();
        // "Choose it again": a dead handle is never offered a second try.
        if (e.code === "BACKUP_HANDLE_GONE") {
          toastError(errorMessage(t, e));
          onGone();
        }
      });
  }

  return (
    <Dialog
      open
      onOpenChange={(o) => !o && !restore.isPending && (lost.isLost() ? onDone() : onClose())}
    >
      <DialogContent
        closeLabel={t("dialog.close")}
        onInteractOutside={(e) => {
          if (password !== "" || restore.isPending) e.preventDefault();
        }}
        onEscapeKeyDown={(e) => {
          if (restore.isPending) e.preventDefault();
        }}
      >
        <Form onSubmit={onSubmit}>
          <DialogHeader>
            <DialogTitle>{t("backups.restoreTitle")}</DialogTitle>
          </DialogHeader>
          <BodyText>
            {t("backups.restoreBody", {
              household: me.household.household_display_name,
              time,
            })}
          </BodyText>
          <CountTable
            caption={t("backups.restoreCounts")}
            columns={[
              t("backups.countLeave"),
              t("backups.countComeBack"),
              t("backups.countChanged"),
            ]}
            rows={previewKinds.map((kind) => ({
              key: kind,
              label: t(`backups.rows.${kind}`),
              counts: [
                preview.rows[kind].leave,
                preview.rows[kind].come_back,
                preview.rows[kind].changed,
              ],
            }))}
          />
          <PasswordField
            id="backup-restore-password"
            value={password}
            onChange={(v) => {
              setPassword(v);
              if (err && !unknown) restore.reset();
            }}
            disabled={restore.isPending}
            error={fieldMessage}
          />
          {formMessage && <FieldError>{formMessage}</FieldError>}
          <DialogFooter>
            <Button type="submit" disabled={restore.isPending || password === ""}>
              {restore.isPending ? t("backups.restoring") : t("backups.restore")}
            </Button>
          </DialogFooter>
        </Form>
      </DialogContent>
    </Dialog>
  );
}

// Undo last Restore (#374): no counts, because the offer only holds while
// nothing has changed since that Restore. It closes as the Restore dialog does.
export function UndoRestoreDialog({
  me,
  offer,
  onClose,
  onStart,
  onDone,
  onGone,
}: {
  me: Me;
  // The offer this dialog words and confirms: its name is sent, its time shown.
  offer: RestoreUndo;
  onClose: () => void;
  onStart: () => void;
  onDone: () => void;
  // The server no longer offers the undo.
  onGone: () => void;
}) {
  const { t, i18n } = useTranslation();
  const qc = useQueryClient();
  const undo = useUndoRestore();
  const lost = useLostAnswer(t("backups.undoUnknownLeft"));
  const [password, setPassword] = useState("");
  const err = undo.error;
  const fieldMessage = err && passwordCodes.has(err.code) ? errorMessage(t, err) : null;
  const unknown = err !== null && isLostAnswer(err);
  const formMessage = unknown
    ? t("backups.undoUnknown")
    : err && !fieldMessage
      ? errorMessage(t, err)
      : null;

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (undo.isPending || password === "") return;
    onStart();
    undo
      .mutateAsync({ name: offer.name, currentPassword: password })
      .then(() => {
        toastPlain(t("backups.undone"));
        lost.settle();
        onDone();
        return dropHouseholdCache(qc);
      })
      .catch((e: ApiError) => {
        if (isLostAnswer(e)) lost.lose();
        if (e.code === "RESTORE_UNDO_UNAVAILABLE" || e.code === "BACKUP_RESTORER_NOT_MEMBER") {
          toastError(errorMessage(t, e));
          onGone();
        }
      });
  }

  return (
    <Dialog
      open
      onOpenChange={(o) => !o && !undo.isPending && (lost.isLost() ? onDone() : onClose())}
    >
      <DialogContent
        closeLabel={t("dialog.close")}
        onInteractOutside={(e) => {
          if (password !== "" || undo.isPending) e.preventDefault();
        }}
        onEscapeKeyDown={(e) => {
          if (undo.isPending) e.preventDefault();
        }}
      >
        <Form onSubmit={onSubmit}>
          <DialogHeader>
            <DialogTitle>{t("backups.undo")}</DialogTitle>
          </DialogHeader>
          <BodyText>
            {t("backups.undoBody", {
              household: me.household.household_display_name,
              time: formatInstant(offer.taken_at, i18n.language, me.time_zone),
            })}
          </BodyText>
          <PasswordField
            id="backup-undo-password"
            value={password}
            onChange={(v) => {
              setPassword(v);
              if (err && !unknown) undo.reset();
            }}
            disabled={undo.isPending}
            error={fieldMessage}
          />
          {formMessage && <FieldError>{formMessage}</FieldError>}
          <DialogFooter>
            <Button type="submit" disabled={undo.isPending || password === ""}>
              {undo.isPending ? t("backups.undoing") : t("backups.undoSubmit")}
            </Button>
          </DialogFooter>
        </Form>
      </DialogContent>
    </Dialog>
  );
}
