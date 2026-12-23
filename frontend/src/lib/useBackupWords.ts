import { useTranslation } from "react-i18next";
import type { ListedBackup } from "@/lib/backups";

// What a Backup is, in the words of the list and its dialog. A Backup that is
// on this server says only that: the label claims an off-site copy only when
// the server has seen the destination hold it (CONTEXT.md, S3), so a row the
// server cannot vouch for reads the same as one with no off-site storage.
export function useBackupWords() {
  const { t } = useTranslation();
  return {
    kind: (b: ListedBackup) => t(`backups.kind.${b.kind}`),
    where: (b: ListedBackup) =>
      t(b.kind === "pre_restore" ? "backups.where.pre_restore" : `backups.where.${b.location}`),
  };
}
