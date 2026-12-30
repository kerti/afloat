import { useEffect, useRef, useState, type ChangeEvent } from "react";
import { useTranslation } from "react-i18next";
import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "react-router";
import { Cloud, CloudCheck, HardDrives } from "@phosphor-icons/react";
import type { ApiError, Me, RestorePreview, RestoreUndo } from "@/api/client";
import { errorMessage, inspectErrorMessage } from "@/api/errors";
import {
  backupsKey,
  offsiteBackupsKey,
  useBackups,
  useInspectOffsiteBackup,
  useInspectStoredBackup,
  useInspectUploadedBackup,
  useOffsiteBackups,
  useOffsiteStatus,
  useTakeBackup,
} from "@/api/queries";
import { ListCard, ListRow } from "@/components/List";
import { Section } from "@/components/Form";
import { ErrorState, Loading } from "@/components/states";
import { EmptyState, MutedText } from "@/components/Text";
import { FailingLine, PressLine } from "@/components/settings/OffsiteSection";
import { PassphrasePart } from "@/components/settings/PassphrasePart";
import { Button } from "@/components/ui/button";
import { backupFileMaxBytes, mergeBackups, type ListedBackup } from "@/lib/backups";
import { formatInstant } from "@/lib/dates";
import { toastError, toastPlain } from "@/lib/plainToast";
import { routes } from "@/lib/routes";
import { useDialogParam } from "@/lib/useDialogParam";
import {
  BackupDialog,
  DownloadDialog,
  FilePassphraseDialog,
  RestoreDialog,
  UndoRestoreDialog,
} from "@/components/settings/BackupDialogs";
import { useBackupWords } from "@/lib/useBackupWords";

// The Backups page (#326; ADR 0007). A row opens its dialog (?backup=<name>);
// Download (?download=<name>) and Restore (?restore=<name>, or ?restore=file
// for a file the person picked) stack on it as their own entries, so back
// returns to the row. Nothing here reads the device clock: every time is the
// server's instant in the Member's own zone.
//
// Off-site storage (#329): while it is set, the destination's own Backups are
// listed beside the local ones, and a row only the destination holds restores
// through the same preview, password and Restore. An encrypted file
// (?unlock=file) asks for its passphrase first, in a form of its own.
//
// Undo last Restore (#374; ?undo=restore) is there only while the list carries
// the offer.
//
// The Backup passphrase (#377) has its own part at the foot of the page
// (PassphrasePart), with dialogs of its own (?passphrase=).
const FILE = "file";

type Staged = { key: string; preview: RestorePreview };

// A dialog whose request is running (or has run and not been closed): history
// can take its param away, but nothing closes it while the request runs, so
// the page keeps it up until the dialog itself is closed or done.
type Pinned =
  | { kind: "detail" | "download" | "restore" | "unlock"; key: string }
  | { kind: "undo"; offer: RestoreUndo };

export function BackupsSection({ me }: { me: Me }) {
  const { t, i18n } = useTranslation();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const words = useBackupWords();
  const backups = useBackups();
  const take = useTakeBackup();
  const inspectStored = useInspectStoredBackup();
  const inspectOffsite = useInspectOffsiteBackup();
  const inspectUpload = useInspectUploadedBackup();
  const offsiteState = backups.data?.offsite_state;
  // The destination is asked only while it is set; with it unreadable or unset
  // the answer is a 409 and the list is the server's alone.
  const offsiteOn = offsiteState === "set" || offsiteState === "failing";
  const offsite = useOffsiteBackups(offsiteOn);
  const status = useOffsiteStatus(offsiteOn);
  const detail = useDialogParam("backup");
  const download = useDialogParam("download");
  const restore = useDialogParam("restore");
  const unlock = useDialogParam("unlock");
  const undo = useDialogParam("undo");
  const fileInput = useRef<HTMLInputElement>(null);
  // The staged preview of the Restore on screen. It lingers after its dialog
  // closes (the param decides what shows) and the next inspect replaces it.
  const [staged, setStaged] = useState<Staged | null>(null);
  // A refusal of the stored inspect, shown in the row's dialog.
  const [inspectErr, setInspectErr] = useState<ApiError | null>(null);
  const [pinned, setPinned] = useState<Pinned | null>(null);
  // The encrypted file waiting for its passphrase. Held in state, not in the
  // URL: a File cannot be.
  const [locked, setLocked] = useState<File | null>(null);
  // Answers land long after the click: no navigation once the page is gone, as
  // useDialogParam.close does.
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  // Until the destination has answered (or failed to) the list is not whole, so
  // a link to a row only it holds is not judged stale yet.
  const listed = backups.data ? mergeBackups(backups.data.items, offsite.data?.items) : undefined;
  const items = backups.data && !(offsiteOn && offsite.isPending) ? listed : undefined;
  const find = (name: string | null) => items?.find((b) => b.name === name);
  const pin = (kind: Exclude<Pinned["kind"], "undo">) =>
    pinned?.kind === kind ? pinned.key : null;
  const detailBackup = find(detail.value) ?? find(pin("detail"));
  const downloadBackup = find(download.value) ?? find(pin("download"));
  const restoring = staged !== null && (staged.key === restore.value || pinned?.kind === "restore");

  const offer = backups.data?.undo;
  // The offer a request was confirmed with, name and time together, outlasts a
  // refetch that takes it away or brings another: the dialog never words one
  // Backup and sends another.
  const undoing =
    pinned?.kind === "undo" ? pinned.offer : undo.value === "restore" ? offer : undefined;

  // A link to a Backup that is not there (retention swept it, a stale link)
  // drops the param rather than showing an empty dialog.
  const staleDetail = items && detail.value !== null && !find(detail.value);
  const staleDownload = items && download.value !== null && !find(download.value);
  const staleRestore = restore.value !== null && (staged === null || staged.key !== restore.value);
  const staleUnlock = unlock.value !== null && locked === null && pinned?.kind !== "unlock";
  const staleUndo =
    backups.data !== undefined &&
    undo.value !== null &&
    (undo.value !== "restore" || !offer) &&
    pinned?.kind !== "undo";
  const clearDetail = detail.clear;
  const clearDownload = download.clear;
  const clearRestore = restore.clear;
  const clearUnlock = unlock.clear;
  const clearUndo = undo.clear;
  useEffect(() => {
    if (staleDetail) clearDetail();
  }, [staleDetail, clearDetail]);
  useEffect(() => {
    if (staleDownload) clearDownload();
  }, [staleDownload, clearDownload]);
  useEffect(() => {
    if (staleRestore) clearRestore();
  }, [staleRestore, clearRestore]);
  useEffect(() => {
    if (staleUnlock) clearUnlock();
  }, [staleUnlock, clearUnlock]);
  useEffect(() => {
    if (staleUndo) clearUndo();
  }, [staleUndo, clearUndo]);

  function openDetail(name: string) {
    setInspectErr(null);
    detail.open(name);
  }

  function onTake() {
    if (take.isPending) return;
    take
      .mutateAsync()
      .then((r) => toastPlain(t(r.created ? "backups.taken" : "backups.nothingNew")))
      // Its own words at the limit: pressing again is safe (#435).
      .catch((e: ApiError) =>
        toastError(e.code === "TIMEOUT" ? t("backups.takeUnknown") : errorMessage(t, e)),
      );
  }

  // Restore from a Backup in the list: inspect first, with the row's dialog open.
  // One the destination alone holds is read from there, with the passphrase of
  // an earlier key generation when the person typed one (sent once, kept nowhere).
  function onRestoreRow(row: ListedBackup, passphrase?: string) {
    if (inspectStored.isPending || inspectOffsite.isPending) return;
    setInspectErr(null);
    setPinned({ kind: "detail", key: row.name });
    const inspected =
      row.location === "offsite"
        ? inspectOffsite.mutateAsync({ name: row.name, passphrase })
        : inspectStored.mutateAsync(row.name);
    inspected
      .finally(() => {
        // The passphrase rode in the mutation's variables: let go of them now,
        // before anything else shows (an error is kept in `inspectErr`).
        inspectOffsite.reset();
      })
      .then((preview) => {
        setStaged({ key: row.name, preview });
        setPinned(null);
        if (mounted.current) restore.open(row.name);
      })
      .catch((e: ApiError) => {
        if (e.code === "NOT_FOUND") {
          toastError(errorMessage(t, e));
          void qc.invalidateQueries({ queryKey: backupsKey });
          void qc.invalidateQueries({ queryKey: offsiteBackupsKey });
          setPinned(null);
          detail.close();
        } else {
          setInspectErr(e);
        }
      });
  }

  // Restore from a file: the size is checked against the published cap before
  // anything is sent. An `.age` file waits for its passphrase in a form of its
  // own; any other is sent at once, and a refusal for want of a passphrase (an
  // encrypted file under another name) opens that form too. No form is open, so
  // any other refusal is a toast.
  function onPick(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file || inspectUpload.isPending) return;
    if (file.size > backupFileMaxBytes) {
      toastError(t("backups.fileTooLarge"));
      return;
    }
    if (file.name.toLowerCase().endsWith(".age")) {
      askPassphrase(file);
      return;
    }
    inspectUpload
      .mutateAsync({ file })
      .then((preview) => {
        setStaged({ key: FILE, preview });
        if (mounted.current) restore.open(FILE);
      })
      .catch((err: ApiError) => {
        if (err.code === "BACKUP_PASSPHRASE_REQUIRED") askPassphrase(file);
        else toastError(inspectErrorMessage(t, err));
      });
  }

  function askPassphrase(file: File) {
    setLocked(file);
    if (mounted.current) unlock.open(FILE);
  }

  // After a Restore or a Download nothing of the dialogs' stack is wanted back.
  // `locked` stays: dropping it here would make a pending ?unlock= param stale in
  // the same render, and its in-place clear would undo this navigation.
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
  // D8: plain lines. The off-site instant comes from the status route: the
  // newest Backup the destination is known to hold, else nothing is claimed.
  const lastBackupAt = backups.data?.last_backup_at;
  const lastOffsiteAt = offsiteOn ? status.data?.last_offsite_at : undefined;

  return (
    <Section id="backups" labelledBy="backups-heading" description={t("backups.body")}>
      {backups.error ? (
        <ErrorState error={backups.error} onRetry={() => void backups.refetch()} />
      ) : !backups.data ? (
        <Loading />
      ) : (
        <>
          <Button className="w-full" disabled={take.isPending} onClick={onTake}>
            {take.isPending ? t("backups.taking") : t("backups.take")}
          </Button>
          {/* Mounted before it is needed, so the press's answer is announced.
              The space above is the answer's own, so an empty region adds none. */}
          {offsiteOn && (
            <div role="status" className="-mt-4 *:mt-4">
              <PressLine status={status.data} failureShown={offsiteState === "failing"} />
            </div>
          )}
          {(lastBackupAt || lastOffsiteAt) && (
            <div className="flex flex-col gap-1">
              {lastBackupAt && (
                <MutedText>{t("backups.status", { time: at(lastBackupAt) })}</MutedText>
              )}
              {lastOffsiteAt && (
                <MutedText>{t("backups.statusOffsite", { time: at(lastOffsiteAt) })}</MutedText>
              )}
            </div>
          )}
          {offsiteState === "failing" && <FailingLine status={status.data} me={me} />}
          {offsiteState === "needs_attention" && (
            <MutedText>{t("offsite.needsAttention")}</MutedText>
          )}
          {offsite.error && <MutedText>{t("backups.offsiteListFailed")}</MutedText>}
          {offer && (
            <Button className="w-full" variant="outline" onClick={() => undo.open("restore")}>
              {t("backups.undo")}
            </Button>
          )}
          {listed && listed.length === 0 ? (
            <EmptyState>{t("backups.empty")}</EmptyState>
          ) : (
            <ListCard label={t("backups.title")}>
              {listed?.map((b) => (
                <ListRow
                  key={b.name}
                  verb={t("backups.rowVerb")}
                  onClick={() => openDetail(b.name)}
                  detail={`${words.kind(b)} · ${words.where(b)}`}
                  trailing={<WhereIcon where={b.location} />}
                  trailingMuted
                >
                  {at(b.taken_at)}
                </ListRow>
              ))}
            </ListCard>
          )}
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
            accept=".gz,.age,application/gzip"
            className="hidden"
            tabIndex={-1}
            aria-hidden="true"
            data-testid="backup-file"
            onChange={onPick}
          />
          <PassphrasePart offsiteState={offsiteState} />
        </>
      )}
      {detailBackup && !downloadBackup && !restoring && (
        <BackupDialog
          me={me}
          backup={detailBackup}
          busy={inspectStored.isPending || inspectOffsite.isPending}
          error={inspectErr}
          onEdit={() => setInspectErr(null)}
          onDownload={() => download.open(detailBackup.name)}
          onRestore={(passphrase) => onRestoreRow(detailBackup, passphrase)}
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
      {locked && !restoring && (unlock.value !== null || pinned?.kind === "unlock") && (
        <FilePassphraseDialog
          file={locked}
          onClose={closeWith(unlock.close)}
          onStart={() => setPinned({ kind: "unlock", key: FILE })}
          onInspected={(preview) => {
            setStaged({ key: FILE, preview });
            setPinned(null);
            if (mounted.current) restore.open(FILE);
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
      {undoing && (
        <UndoRestoreDialog
          me={me}
          offer={undoing}
          onClose={closeWith(undo.close)}
          onStart={() => setPinned({ kind: "undo", offer: undoing })}
          onDone={afterDialogs}
          onGone={() => {
            closeWith(undo.close)();
            void qc.invalidateQueries({ queryKey: backupsKey });
          }}
        />
      )}
    </Section>
  );
}

// Where a Backup lives, as a cue beside the words that say it; the words stay
// the label. Confirmed on the phone, 23 Dec 2026 (#329).
const whereIcons = { server: HardDrives, server_and_offsite: CloudCheck, offsite: Cloud };

function WhereIcon({ where }: { where: ListedBackup["location"] }) {
  const Icon = whereIcons[where];
  return (
    <span data-where={where} aria-hidden="true">
      <Icon />
    </span>
  );
}
