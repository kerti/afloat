import { readFileSync } from "node:fs";
import path from "node:path";
import { afterEach, expect, it, vi } from "vitest";
import { backupFileMaxBytes, saveFile } from "./backups";

it("agrees with the contract's published Backup file cap", () => {
  const yaml = readFileSync(
    path.resolve(import.meta.dirname, "../../../contract/openapi.yaml"),
    "utf8",
  );
  const match = /^ {4}backup_file_max_bytes: (\d+)$/m.exec(yaml);
  expect(Number(match?.[1])).toBe(backupFileMaxBytes);
});

afterEach(() => vi.useRealTimers());

it("revokes the blob URL seconds after the click, not at once", () => {
  vi.useFakeTimers();
  URL.createObjectURL = vi.fn(() => "blob:fake");
  URL.revokeObjectURL = vi.fn();
  const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});

  saveFile(new Blob(["x"]), "a.json.gz");
  expect(click).toHaveBeenCalledTimes(1);

  vi.advanceTimersByTime(1000);
  expect(URL.revokeObjectURL).not.toHaveBeenCalled();
  vi.advanceTimersByTime(60_000);
  expect(URL.revokeObjectURL).toHaveBeenCalledWith("blob:fake");
  click.mockRestore();
});
