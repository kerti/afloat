import { readFileSync } from "node:fs";
import path from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Backup, OffsiteBackup } from "@/api/client";
import { backupFileMaxBytes, mergeBackups, saveFile } from "./backups";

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

const local = (name: string, taken_at: string, location: Backup["location"]): Backup => ({
  name,
  kind: "manual",
  taken_at,
  format_version: 1,
  size_bytes: 1,
  location,
});
const remote = (name: string, taken_at: string, current_passphrase = true): OffsiteBackup => ({
  name,
  kind: "scheduled",
  taken_at,
  size_bytes: 1,
  current_passphrase,
});

describe("mergeBackups", () => {
  it("lists a Backup the destination also holds once, as the server's own row", () => {
    const rows = mergeBackups(
      [local("a", "2026-12-17T01:00:00Z", "server")],
      [remote("a", "2026-12-17T01:00:00Z")],
    );
    expect(rows).toEqual([local("a", "2026-12-17T01:00:00Z", "server")]);
  });

  it("adds what only the destination holds, newest first, with its own passphrase flag", () => {
    const rows = mergeBackups(
      [local("b", "2026-12-16T01:00:00Z", "server_and_offsite")],
      [remote("c", "2026-12-17T01:00:00Z", false), remote("a", "2026-12-15T01:00:00Z")],
    );
    expect(rows.map((r) => [r.name, r.location, r.current_passphrase])).toEqual([
      ["c", "offsite", false],
      ["b", "server_and_offsite", undefined],
      ["a", "offsite", true],
    ]);
  });

  it("is the local list when there is no destination", () => {
    expect(mergeBackups([local("a", "2026-12-17T01:00:00Z", "server")])).toHaveLength(1);
  });
});
