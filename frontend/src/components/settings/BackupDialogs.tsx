import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { useQueryClient } from "@tanstack/react-query";
import type { ApiError, Backup, Me, RestorePreview } from "@/api/client";
import { errorMessage } from "@/api/errors";
import { useDownloadBackup, useRestoreBackup } from "@/api/queries";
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
import { saveFile } from "@/lib/backups";
import { formatInstant } from "@/lib/dates";
import { toastError, toastPlain } from "@/lib/plainToast";
import { useBackupWords } from "@/lib/useBackupWords";

// A Backup's row opened: what it is, then [Download | Restore]. `error` is a
// refusal of the inspect, which waits for its answer with the dialog open.
export function BackupDialog({
  me,
  backup,
  busy,
  error,
  onDownload,
  onRestore,
  onClose,
}: {
  me: Me;
  backup: Backup;
  busy: boolean;
  error: string | null;
  onDownload: () => void;
  onRestore: () => void;
  onClose: () => void;
}) {
  const { t, i18n } = useTranslation();
  const words = useBackupWords();
  return (
    // Not dismissible while the inspect is in flight.
    <Dialog open onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent closeLabel={t("dialog.close")}>
        <DialogHeader>
          <DialogTitle>{t("backups.detail.title")}</DialogTitle>
        </DialogHeader>
        <ListCard>
          <FigureRow label={t("backups.detail.kind")}>{words.kind(backup)}</FigureRow>
          <FigureRow label={t("backups.detail.taken")}>
            {formatInstant(backup.taken_at, i18n.language, me.time_zone)}
          </FigureRow>
          <FigureRow label={t("backups.detail.where")}>{words.where(backup)}</FigureRow>
        </ListCard>
        {error && <FieldError>{error}</FieldError>}
        <DetailActions
          actions={[
            {
              key: "download",
              label: t("backups.download"),
              disabled: busy,
              onClick: onDownload,
            },
            {
              key: "restore",
              label: busy ? t("backups.checking") : t("backups.restore"),
              disabled: busy,
              onClick: onRestore,
            },
          ]}
        />
      </DialogContent>
    </Dialog>
  );
}

// The password field both of these ask for, with its own error under it.
function PasswordField({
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

// The refusals that belong to the password field itself.
const passwordCodes = new Set(["INVALID_CURRENT_PASSWORD", "TOO_MANY_ATTEMPTS"]);

// Download: the password, then the file saved. A wrong one shows under the
// field, with the wait when the server is throttling.
export function DownloadDialog({
  backup,
  onClose,
  onStart,
  onDone,
  onGone,
}: {
  backup: Backup;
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

const previewKinds = ["expenses", "pockets", "categories", "budgets"] as const;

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
  const [password, setPassword] = useState("");
  const err = restore.error;
  const fieldMessage = err && passwordCodes.has(err.code) ? errorMessage(t, err) : null;
  const formMessage = err && !fieldMessage ? errorMessage(t, err) : null;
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
        onDone();
        return dropHouseholdCache(qc);
      })
      .catch((e: ApiError) => {
        // "Choose it again": a dead handle is never offered a second try.
        if (e.code === "BACKUP_HANDLE_GONE") {
          toastError(errorMessage(t, e));
          onGone();
        }
      });
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !restore.isPending && onClose()}>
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
          <BodyText>{t("backups.restoreBody", { time })}</BodyText>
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
              if (err) restore.reset();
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
