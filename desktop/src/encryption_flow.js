"use strict";

const { SidecarError } = require("./sidecar");
const { MAX_REMAINDER_REMOVALS } = require("./encryption_protocol");

const CODE_PATTERN = /^[A-Z][A-Z0-9_]{0,127}$/;
const BUSY_PHASES = new Set(["preparing", "key", "migrating", "listing", "review", "removing", "restarting"]);
// Pages of one listing; each is its own child process and its own scan.
const MAX_LISTING_PAGES = 1_000;
const FINGERPRINT_PATTERN = /^[0-9a-f]{64}$/;

function safeCode(value, fallback) {
  return typeof value === "string" && CODE_PATTERN.test(value) ? value : fallback;
}

function failureCode(error, fallback) {
  return error instanceof SidecarError ? safeCode(error.details?.reportedCode || error.code, fallback) : fallback;
}

function exactRequest(request, field) {
  return request && typeof request === "object" && !Array.isArray(request) &&
    Object.keys(request).length === 1 && request[field] === true;
}

// Encrypting a plain Data Home, as one owner-driven session on the desktop's
// own loading page:
//
//   preparing  the backend stops and the native side creates the vault key
//   key        the recovery key waits, in this process only, to be shown once
//   migrating  after the owner confirms saving it, the Home is encrypted
//   restarting the backend starts again (also after cancel or a failure)
//
// The recovery key never enters the published state, an error or a URL: the
// loading page takes it once with takeKey, and it is dropped on confirm,
// cancel or abandon. A migration that fails part way is left to ordinary
// startup, which refuses the Home until its recovery finishes it.
//
// Reviewing what an encryption left in plain (mode "review") is a second
// session of the same kind: the backend stops, the whole remainder list is
// read page by page, the owner deletes what they choose, and the backend
// restarts when they are done. The listing, with its paths, goes only to the
// loading page; the published state carries counts.
class DesktopEncryptionFlow {
  constructor({ showScreen, begin, run, end, onState = () => {} }) {
    if ([showScreen, begin, run, end, onState].some((fn) => typeof fn !== "function")) {
      throw new TypeError("Encryption flow callbacks are required");
    }
    this._showScreen = showScreen;
    this._begin = begin;
    this._run = run;
    this._end = end;
    this._onState = onState;
    this._key = null;
    this._keyShown = false;
    this._listing = null;
    this._state = Object.freeze({ mode: "encrypt", phase: "idle", revision: 0, step: 0, migrated: false, remainderCount: null,
      encryptedBackupCount: null, removal: null, backendRestarted: false, errorCode: "", restartErrorCode: "" });
    this.settled = Promise.resolve(this._state);
  }

  get busy() { return BUSY_PHASES.has(this._state.phase); }
  getState() { return this._state; }

  start(request) {
    if (this.busy) throw new Error("DESKTOP_ENCRYPTION_BUSY");
    // The renderer may confirm quiescence; it cannot choose roots or paths.
    if (!exactRequest(request, "confirmWritersStopped")) throw new Error("DESKTOP_ENCRYPTION_REQUEST_INVALID");
    this._publish({ mode: "encrypt", phase: "preparing", revision: this._state.revision + 1, migrated: false, remainderCount: null,
      encryptedBackupCount: null, removal: null, backendRestarted: false, errorCode: "", restartErrorCode: "" });
    this.settled = this._prepare();
    return Object.freeze({ accepted: true });
  }

  async _prepare() {
    let stopping = false, begun = false;
    try {
      await this._showScreen();
      stopping = true;
      await this._begin();
      begun = true;
      const prepared = await this._run("prepare");
      this._key = Object.freeze({ keyId: prepared.keyId, recoveryKey: prepared.recoveryKey });
      this._keyShown = false;
      this._publish({ ...this._state, phase: "key" });
      return this._state;
    } catch (error) {
      const errorCode = failureCode(error, begun ? "DESKTOP_ENCRYPTION_FAILED" : "DESKTOP_ENCRYPTION_VIEW_UNAVAILABLE");
      // Before the backend was asked to stop there is nothing to restart.
      return this._restart({ errorCode }, stopping);
    }
  }

  // takeKey hands the recovery key to the loading page, once.
  takeKey() {
    if (this._state.phase !== "key" || this._key === null || this._keyShown) {
      throw new Error("DESKTOP_ENCRYPTION_KEY_UNAVAILABLE");
    }
    this._keyShown = true;
    return this._key;
  }

  confirm(request) {
    if (this._state.phase !== "key" || this._key === null || !this._keyShown) {
      throw new Error("DESKTOP_ENCRYPTION_CONFIRM_NOT_ALLOWED");
    }
    if (!exactRequest(request, "recoveryKeySaved")) throw new Error("DESKTOP_ENCRYPTION_REQUEST_INVALID");
    const { keyId } = this._key;
    this._key = null;
    this._publish({ ...this._state, phase: "migrating" });
    this.settled = this._migrate(keyId);
    return Object.freeze({ accepted: true });
  }

  async _migrate(keyId) {
    try {
      const migrated = await this._run("migrate", { recovery_key_saved_for: keyId });
      return this._restart({ migrated: true, remainderCount: migrated.remainderCount });
    } catch (error) {
      return this._restart({ errorCode: failureCode(error, "DESKTOP_ENCRYPTION_FAILED") });
    }
  }

  // cancel leaves the Home plain: nothing was encrypted yet.
  cancel() {
    if (this._state.phase !== "key") throw new Error("DESKTOP_ENCRYPTION_CANCEL_NOT_ALLOWED");
    this._key = null;
    this.settled = this._restart({ errorCode: "DESKTOP_ENCRYPTION_CANCELLED" });
    return Object.freeze({ accepted: true });
  }

  // abandon drops the recovery key when the window or app goes away.
  abandon() {
    this._key = null;
  }

  startReview(request) {
    if (this.busy) throw new Error("DESKTOP_ENCRYPTION_BUSY");
    if (!exactRequest(request, "confirmWritersStopped")) throw new Error("DESKTOP_ENCRYPTION_REQUEST_INVALID");
    this._publish({ mode: "review", phase: "listing", revision: this._state.revision + 1, migrated: false, remainderCount: null,
      encryptedBackupCount: null, removal: null, backendRestarted: false, errorCode: "", restartErrorCode: "" });
    this.settled = this._openReview();
    return Object.freeze({ accepted: true });
  }

  async _openReview() {
    let stopping = false;
    try {
      await this._showScreen();
      stopping = true;
      await this._begin();
      await this._relist();
      return this._state;
    } catch (error) {
      return this._restart({ errorCode: failureCode(error, "DESKTOP_ENCRYPTION_FAILED") }, stopping);
    }
  }

  // _relist reads every page of the listing. Each page is a fresh scan, so
  // the listing is refused if its total changes between pages.
  async _relist() {
    this._listing = null;
    const items = [];
    let offset = 0, first = null;
    for (let page = 0; page < MAX_LISTING_PAGES; page += 1) {
      const listed = await this._run("remainders", offset === 0 ? {} : { offset });
      if (first === null) first = listed;
      else if (listed.remainderCount !== first.remainderCount) throw new SidecarError("DESKTOP_REMAINDERS_CHANGED");
      if (listed.offset !== offset) throw new SidecarError("DESKTOP_REMAINDERS_PAGING_INVALID");
      items.push(...listed.remainders);
      if (listed.nextOffset >= listed.remainderCount) {
        if (items.length !== first.remainderCount || new Set(items.map((item) => item.fingerprint)).size !== items.length) {
          throw new SidecarError("DESKTOP_REMAINDERS_CHANGED");
        }
        this._listing = Object.freeze({ remainders: Object.freeze(items), remainderBytes: first.remainderBytes,
          encryptedBackupCount: first.encryptedBackupCount });
        this._publish({ ...this._state, phase: "review", remainderCount: items.length,
          encryptedBackupCount: first.encryptedBackupCount });
        return;
      }
      // A page that shows nothing would never reach the end.
      if (listed.nextOffset <= offset) throw new SidecarError("DESKTOP_REMAINDERS_PAGING_INVALID");
      offset = listed.nextOffset;
    }
    throw new SidecarError("DESKTOP_REMAINDERS_PAGING_INVALID");
  }

  // takeRemainders hands the current listing to the loading page.
  takeRemainders() {
    if (this._state.phase !== "review" || this._listing === null) throw new Error("DESKTOP_REMAINDERS_UNAVAILABLE");
    return this._listing;
  }

  // remove deletes the remainders the owner chose from the current listing,
  // up to MAX_REMAINDER_REMOVALS per child. It needs a verified encrypted
  // backup, which the native side checks again before deleting anything.
  remove(request) {
    if (this._state.phase !== "review" || this._listing === null) throw new Error("DESKTOP_REMAINDERS_REMOVE_NOT_ALLOWED");
    const chosen = request && typeof request === "object" && !Array.isArray(request) &&
      Object.keys(request).length === 2 && request.confirmPermanentDeletion === true && Array.isArray(request.fingerprints)
      ? request.fingerprints : null;
    const offered = new Set(this._listing.remainders.map((item) => item.fingerprint));
    if (!chosen || chosen.length === 0 || new Set(chosen).size !== chosen.length ||
        !chosen.every((value) => typeof value === "string" && FINGERPRINT_PATTERN.test(value) && offered.has(value))) {
      throw new Error("DESKTOP_REMAINDERS_REQUEST_INVALID");
    }
    if (this._listing.encryptedBackupCount < 1) throw new Error("DESKTOP_REMAINDERS_BACKUP_REQUIRED");
    this._listing = null;
    this._publish({ ...this._state, phase: "removing", removal: null });
    this.settled = this._remove([...chosen]);
    return Object.freeze({ accepted: true });
  }

  async _remove(chosen) {
    const outcomes = [];
    let errorCode = "";
    try {
      for (let start = 0; start < chosen.length; start += MAX_REMAINDER_REMOVALS) {
        const removed = await this._run("remove", { remove: chosen.slice(start, start + MAX_REMAINDER_REMOVALS) });
        outcomes.push(...removed.outcomes);
      }
    } catch (error) {
      errorCode = failureCode(error, "DESKTOP_ENCRYPTION_FAILED");
      if (error instanceof SidecarError) outcomes.push(...(error.details?.removal?.outcomes || []));
    }
    const removed = outcomes.filter((outcome) => outcome.result === "removed").length;
    const removal = Object.freeze({ requested: chosen.length, removed, notRemoved: chosen.length - removed, errorCode });
    this._publish({ ...this._state, removal });
    try {
      await this._relist();
      return this._state;
    } catch (error) {
      return this._restart({ errorCode: failureCode(error, "DESKTOP_ENCRYPTION_FAILED") });
    }
  }

  // finishReview ends the review and restarts the backend.
  finishReview() {
    if (this._state.phase !== "review") throw new Error("DESKTOP_REMAINDERS_FINISH_NOT_ALLOWED");
    this._listing = null;
    this.settled = this._restart({});
    return Object.freeze({ accepted: true });
  }

  async _restart(outcome, stopped = true) {
    this._key = null;
    this._listing = null;
    this._publish({ ...this._state, phase: "restarting" });
    let backendRestarted = false, restartErrorCode = "";
    if (stopped) {
      try {
        await this._end();
        backendRestarted = true;
      } catch (error) {
        restartErrorCode = failureCode(error, "DESKTOP_ENCRYPTION_RESTART_FAILED");
      }
    }
    const failed = Boolean(outcome.errorCode);
    const review = this._state.mode === "review";
    this._publish({ ...this._state, phase: failed ? "error" : "complete", migrated: outcome.migrated === true,
      remainderCount: review ? this._state.remainderCount : Number.isSafeInteger(outcome.remainderCount) ? outcome.remainderCount : null,
      errorCode: outcome.errorCode || "", backendRestarted, restartErrorCode });
    return this._state;
  }

  _publish(state) {
    // step orders updates within a revision, as a review moves back and forth.
    this._state = Object.freeze({ ...state, step: (this._state?.step || 0) + 1 });
    try { this._onState(this._state); } catch (_error) { /* view unavailable */ }
  }
}

module.exports = { DesktopEncryptionFlow };
