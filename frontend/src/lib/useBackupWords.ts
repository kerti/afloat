import { useTranslation } from "react-i18next";
import type { Backup } from "@/api/client";

// What a Backup is, in the words of the list and its dialog.
export function useBackupWords() {
  const { t } = useTranslation();
  return {
    kind: (b: Backup) => t(`backups.kind.${b.kind}`),
    where: (b: Backup) =>
      t(b.kind === "pre_restore" ? "backups.where.pre_restore" : `backups.where.${b.location}`),
  };
}
