import { useEffect, useRef, useState, type ChangeEvent } from "react";
import { useTranslation } from "react-i18next";
import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "react-router";
import type { ApiError, Me, RestorePreview } from "@/api/client";
import { errorMessage } from "@/api/errors";
import {
  backupsKey,
  useBackups,
  useInspectStoredBackup,
  useInspectUploadedBackup,
  useTakeBackup,
} from "@/api/queries";
import { ListCard, ListRow } from "@/components/List";
import { Section } from "@/components/Form";
import { ErrorState, Loading } from "@/components/states";
import { EmptyState, MutedText } from "@/components/Text";
import { Button } from "@/components/ui/button";
import { backupFileMaxBytes } from "@/lib/backups";
import { formatInstant } from "@/lib/dates";
import { toastError, toastPlain } from "@/lib/plainToast";
import { routes } from "@/lib/routes";
import { useDialogParam } from "@/lib/useDialogParam";
import { BackupDialog, DownloadDialog, RestoreDialog } from "@/components/settings/BackupDialogs";
import { useBackupWords } from "@/lib/useBackupWords";

// The Backups page (#326; ADR 0007). A row opens its dialog (?backup=<name>);
// Download (?download=<name>) and Restore (?restore=<name>, or ?restore=file
// for a file the person picked) stack on it as their own entries, so back
// returns to the row. Nothing here reads the device clock: every time is the
// server's instant in the Member's own zone.
const FILE = "file";

type Staged = { key: string; preview: RestorePreview };

// A dialog whose request is running (or has run and not been closed): history
// can take its param away, but nothing closes it while the request runs, so
// the page keeps it up until the dialog itself is closed or done.
type Pinned = { kind: "detail" | "download" | "restore"; key: string };

export function BackupsSection({ me }: { me: Me }) {
  const { t, i18n } = useTranslation();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const words = useBackupWords();
  const backups = useBackups();
  const take = useTakeBackup();
  const inspectStored = useInspectStoredBackup();
  const inspectUpload = useInspectUploadedBackup();
  const detail = useDialogParam("backup");
  const download = useDialogParam("download");
  const restore = useDialogParam("restore");
  const fileInput = useRef<HTMLInputElement>(null);
  // The staged preview of the Restore on screen. It lingers after its dialog
  // closes (the param decides what shows) and the next inspect replaces it.
  const [staged, setStaged] = useState<Staged | null>(null);
  // A refusal of the stored inspect, shown in the row's dialog.
  const [inspectErr, setInspectErr] = useState<ApiError | null>(null);
  const [pinned, setPinned] = useState<Pinned | null>(null);
  // Answers land long after the click: no navigation once the page is gone, as
  // useDialogParam.close does.
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const items = backups.data?.items;
  const find = (name: string | null) => items?.find((b) => b.name === name);
  const pin = (kind: Pinned["kind"]) => (pinned?.kind === kind ? pinned.key : null);
  const detailBackup = find(detail.value) ?? find(pin("detail"));
  const downloadBackup = find(download.value) ?? find(pin("download"));
  const restoring = staged !== null && (staged.key === restore.value || pinned?.kind === "restore");

  // A link to a Backup that is not there (retention swept it, a stale link)
  // drops the param rather than showing an empty dialog.
  const staleDetail = items && detail.value !== null && !find(detail.value);
  const staleDownload = items && download.value !== null && !find(download.value);
  const staleRestore = restore.value !== null && (staged === null || staged.key !== restore.value);
  const clearDetail = detail.clear;
  const clearDownload = download.clear;
  const clearRestore = restore.clear;
  useEffect(() => {
    if (staleDetail) clearDetail();
  }, [staleDetail, clearDetail]);
  useEffect(() => {
    if (staleDownload) clearDownload();
  }, [staleDownload, clearDownload]);
  useEffect(() => {
    if (staleRestore) clearRestore();
  }, [staleRestore, clearRestore]);

  function openDetail(name: string) {
    setInspectErr(null);
    detail.open(name);
  }

  function onTake() {
    if (take.isPending) return;
    take
      .mutateAsync()
      .then((r) => toastPlain(t(r.created ? "backups.taken" : "backups.nothingNew")))
      .catch((e: ApiError) => toastError(errorMessage(t, e)));
  }

  // Restore from a stored Backup: inspect first, with the row's dialog open.
  function onRestoreStored(name: string) {
    if (inspectStored.isPending) return;
    setInspectErr(null);
    setPinned({ kind: "detail", key: name });
    inspectStored
      .mutateAsync(name)
      .then((preview) => {
        setStaged({ key: name, preview });
        setPinned(null);
        if (mounted.current) restore.open(name);
      })
      .catch((e: ApiError) => {
        if (e.code === "NOT_FOUND") {
          toastError(errorMessage(t, e));
          void qc.invalidateQueries({ queryKey: backupsKey });
          setPinned(null);
          detail.close();
        } else {
          setInspectErr(e);
        }
      });
  }

  // Restore from a file: the size is checked against the published cap before
  // anything is sent. No form is open, so a refusal is a toast.
  function onPick(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file || inspectUpload.isPending) return;
    if (file.size > backupFileMaxBytes) {
      toastError(t("backups.fileTooLarge"));
      return;
    }
    inspectUpload
      .mutateAsync(file)
      .then((preview) => {
        setStaged({ key: FILE, preview });
        if (mounted.current) restore.open(FILE);
      })
      .catch((err: ApiError) => toastError(errorMessage(t, err)));
  }

  // After a Restore or a Download nothing of the dialogs' stack is wanted back.
  function afterDialogs() {
    setPinned(null);
    if (mounted.current) void navigate(routes.settingsBackups, { replace: true });
  }

  // A dialog's own close: it no longer needs holding up.
  function closeWith(close: () => void) {
    return () => {
      setPinned(null);
      close();
    };
  }

  const at = (iso: string) => formatInstant(iso, i18n.language, me.time_zone);

  return (
    <Section id="backups" labelledBy="backups-heading" description={t("backups.body")}>
      {backups.error ? (
        <ErrorState error={backups.error} onRetry={() => void backups.refetch()} />
      ) : !backups.data ? (
        <Loading />
      ) : (
        <>
          {backups.data.last_backup_at && (
            <MutedText>{t("backups.status", { time: at(backups.data.last_backup_at) })}</MutedText>
          )}
          {backups.data.items.length === 0 ? (
            <EmptyState>{t("backups.empty")}</EmptyState>
          ) : (
            <ListCard label={t("backups.title")}>
              {backups.data.items.map((b) => (
                <ListRow
                  key={b.name}
                  label={t("backups.rowFor", {
                    time: at(b.taken_at),
                    kind: words.kind(b),
                    where: words.where(b),
                  })}
                  onClick={() => openDetail(b.name)}
                  trailing={`${words.kind(b)} · ${words.where(b)}`}
                  trailingMuted
                >
                  {at(b.taken_at)}
                </ListRow>
              ))}
            </ListCard>
          )}
          <Button className="w-full" disabled={take.isPending} onClick={onTake}>
            {take.isPending ? t("backups.taking") : t("backups.take")}
          </Button>
          <Button
            className="w-full"
            variant="outline"
            disabled={inspectUpload.isPending}
            onClick={() => fileInput.current?.click()}
          >
            {inspectUpload.isPending ? t("backups.checking") : t("backups.restoreFromFile")}
          </Button>
          <input
            ref={fileInput}
            type="file"
            accept=".gz,application/gzip"
            className="hidden"
            tabIndex={-1}
            aria-hidden="true"
            data-testid="backup-file"
            onChange={onPick}
          />
        </>
      )}
      {detailBackup && !downloadBackup && !restoring && (
        <BackupDialog
          me={me}
          backup={detailBackup}
          busy={inspectStored.isPending}
          error={inspectErr ? errorMessage(t, inspectErr) : null}
          onDownload={() => download.open(detailBackup.name)}
          onRestore={() => onRestoreStored(detailBackup.name)}
          onClose={closeWith(detail.close)}
        />
      )}
      {downloadBackup && (
        <DownloadDialog
          key={downloadBackup.name}
          backup={downloadBackup}
          onClose={closeWith(download.close)}
          onStart={() => setPinned({ kind: "download", key: downloadBackup.name })}
          onDone={afterDialogs}
          onGone={() => {
            void qc.invalidateQueries({ queryKey: backupsKey });
            afterDialogs();
          }}
        />
      )}
      {restoring && (
        <RestoreDialog
          key={staged.preview.handle}
          me={me}
          preview={staged.preview}
          onClose={closeWith(restore.close)}
          onStart={() => setPinned({ kind: "restore", key: staged.key })}
          onDone={afterDialogs}
          onGone={() => {
            // Not close(): the staged answer is dropped, so the param is
            // stripped in place and a typed link finds nothing to reopen.
            setStaged(null);
            setPinned(null);
            restore.clear();
          }}
        />
      )}
    </Section>
  );
}
