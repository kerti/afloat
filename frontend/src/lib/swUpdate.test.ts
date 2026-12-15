import { afterEach, describe, expect, it, vi } from "vitest";
import { checkForUpdatesOnResume, updateCheckIntervalMs } from "./swUpdate";

// #193: an installed PWA resumed from the background never looked for a new
// service worker, so the Update ready prompt never came.
const registration = (installing: unknown = null) => ({
  update: vi.fn(() => Promise.resolve()),
  installing: installing as ServiceWorker | null,
});

function setVisibility(v: DocumentVisibilityState) {
  Object.defineProperty(document, "visibilityState", { value: v, configurable: true });
  document.dispatchEvent(new Event("visibilitychange"));
}

function setOnline(on: boolean) {
  Object.defineProperty(navigator, "onLine", { value: on, configurable: true });
}

let stop: () => void = () => {};
afterEach(() => {
  stop();
  setOnline(true);
  vi.useRealTimers();
});

describe("checkForUpdatesOnResume", () => {
  it("looks for an update when the app comes back into view, not when it leaves", () => {
    const r = registration();
    stop = checkForUpdatesOnResume(r);
    setVisibility("hidden");
    expect(r.update).not.toHaveBeenCalled();
    setVisibility("visible");
    expect(r.update).toHaveBeenCalledTimes(1);
  });

  it("looks hourly while the app stays open", () => {
    vi.useFakeTimers();
    const r = registration();
    stop = checkForUpdatesOnResume(r);
    vi.advanceTimersByTime(updateCheckIntervalMs - 1);
    expect(r.update).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(r.update).toHaveBeenCalledTimes(1);
  });

  it("does not ask while offline or while a new worker is installing", () => {
    const installing = registration({});
    stop = checkForUpdatesOnResume(installing);
    setVisibility("visible");
    expect(installing.update).not.toHaveBeenCalled();
    stop();

    setOnline(false);
    const offline = registration();
    stop = checkForUpdatesOnResume(offline);
    setVisibility("visible");
    expect(offline.update).not.toHaveBeenCalled();
  });

  it("stops looking once stopped", () => {
    const r = registration();
    checkForUpdatesOnResume(r)();
    setVisibility("visible");
    expect(r.update).not.toHaveBeenCalled();
  });
});
