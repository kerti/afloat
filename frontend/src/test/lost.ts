import { act, fireEvent } from "@testing-library/react";
import { vi } from "vitest";
import { http, HttpResponse } from "msw";

// The texts for an answer that never came (#425, #435), as the maintainer
// approved them: spelled out here, so a catalogue edit cannot move them unseen.
export const unsure = {
  "en-GB":
    "Afloat's answer never arrived, so this change may or may not have gone through. Check before you try again.",
  "id-ID":
    "Jawaban dari Afloat tidak sampai, jadi belum pasti perubahannya sudah tersimpan. Periksa dulu sebelum mencoba lagi.",
};
export const unsureSend = {
  "en-GB":
    "Afloat's answer never arrived, so the mail may or may not have been sent. Check your inbox before you try again.",
  "id-ID":
    "Jawaban dari Afloat tidak sampai, jadi belum pasti emailnya sudah terkirim. Periksa kotak masuk Anda sebelum mencoba lagi.",
};
export const unsureTake = {
  "en-GB":
    "Afloat's answer never arrived, so the Backup may or may not have been taken. It's safe to try again.",
  "id-ID":
    "Jawaban dari Afloat tidak sampai, jadi belum pasti cadangannya sudah dibuat. Anda bisa mencoba lagi dengan aman.",
};

export const silent = () => new Promise<never>(() => {});

// The three ways an answer is lost: a dropped connection, a page that is not
// Afloat's, and no answer until the client's own limit.
export type How = "dropped" | "proxy" | "limit";
export const lost: Record<How, () => Response | Promise<never>> = {
  dropped: () => HttpResponse.error(),
  proxy: () => new HttpResponse("<html>504</html>", { status: 504 }),
  limit: silent,
};
export const lostRoute = (method: "post" | "put" | "patch" | "delete", path: string, how: How) =>
  http[method](path, lost[how]);

// Clicks, and for "limit" lets the whole limit pass on a fake clock. The clock
// keeps moving by itself afterwards, so waits still work. A file that uses this
// restores the real timers after each test.
export async function press(button: HTMLElement, how: How, limit: number) {
  if (how !== "limit") {
    fireEvent.click(button);
    return;
  }
  vi.useFakeTimers({ shouldAdvanceTime: true });
  fireEvent.click(button);
  await act(() => vi.advanceTimersByTimeAsync(limit));
}
