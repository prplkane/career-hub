"use strict";

const { SidecarError } = require("./sidecar");
const { MAX_REMAINDER_REMOVALS } = require("./encryption_protocol");
const { publicRestore } = require("./restore_protocol");

const CODE_PATTERN = /^[A-Z][A-Z0-9_]{0,127}$/;
const BUSY_PHASES = new Set(["preparing", "key", "migrating", "listing", "review", "removing", "restarting",
  "entering", "confirming", "adopting", "importing", "restoring"]);
// A recovery key the owner may retype: the native side found it malformed or
// it does not open the backup. The backend stays stopped meanwhile.
const RETYPE_CODES = new Set(["ENCRYPTION_RECOVERY_KEY_MALFORMED", "ENCRYPTION_RECOVERY_KEY_INCORRECT"]);
const MAX_TYPED_RECOVERY_KEY = 128;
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
//
// Restoring an encrypted backup on another PC (mode "adopt") takes a backup
// the owner placed in this Home's backups folder and their recovery key:
//
//   entering   the backend is stopped; the loading page asks for the key and
//              the owner's confirmation that the backup replaces this
//              Home's data
//   adopting   the fresh Home becomes the backup's Home, encrypted under its
//              vault key, which is stored for this Windows account
//   importing  the backup's document keys are stored for this account
//   restarting the backend starts on the encrypted Home
//   restoring  the ordinary restore replaces the Home's data with the backup
//
// The typed key goes only into the adopt request and is dropped at once. A
// run that stopped part way leaves the Home encrypted: the owner continues it
// with the same backup (continueRestore), which asks only for the
// confirmation (phase "confirming") and starts at importing. A Home the adopt
// command finds already encrypted moves on to importing the same way.
class DesktopEncryptionFlow {
  constructor({ showScreen, begin, run, end, restore = null, onState = () => {} }) {
    if ([showScreen, begin, run, end, onState].some((fn) => typeof fn !== "function") ||
        (restore !== null && typeof restore !== "function")) {
      throw new TypeError("Encryption flow callbacks are required");
    }
    this._showScreen = showScreen;
    this._begin = begin;
    this._run = run;
    this._end = end;
    this._restore = restore;
    this._archive = null;
    this._continuing = false;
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

  // startAdopt opens the key form for a backup the host chose under backups/;
  // with continueRestore it continues a run that stopped part way.
  startAdopt(request, archive) {
    if (this.busy) throw new Error("DESKTOP_ENCRYPTION_BUSY");
    const continuing = request && typeof request === "object" && !Array.isArray(request) &&
      Object.keys(request).length === 2 && request.confirmWritersStopped === true && request.continueRestore === true;
    if (!(continuing || exactRequest(request, "confirmWritersStopped")) || typeof archive !== "string" || !archive ||
        this._restore === null) {
      throw new Error("DESKTOP_ENCRYPTION_REQUEST_INVALID");
    }
    this._archive = archive;
    this._continuing = continuing;
    this._publish({ mode: "adopt", phase: "preparing", revision: this._state.revision + 1, migrated: false, remainderCount: null,
      encryptedBackupCount: null, removal: null, backendRestarted: false, errorCode: "", restartErrorCode: "" });
    this.settled = this._openAdopt();
    return Object.freeze({ accepted: true });
  }

  async _openAdopt() {
    let stopping = false;
    try {
      await this._showScreen();
      stopping = true;
      await this._begin();
      this._publish({ ...this._state, phase: this._continuing ? "confirming" : "entering" });
      return this._state;
    } catch (error) {
      return this._restart({ errorCode: failureCode(error, "DESKTOP_ENCRYPTION_FAILED") }, stopping);
    }
  }

  // submitKey takes the recovery key the owner typed on the loading page and
  // their confirmation that the backup replaces this Home's data. A continued
  // run takes the confirmation alone.
  submitKey(request) {
    const phase = this._state.phase;
    if (this._state.mode !== "adopt" || !["entering", "confirming"].includes(phase) || this._archive === null) {
      throw new Error("DESKTOP_ENCRYPTION_KEY_NOT_ALLOWED");
    }
    const valid = request && typeof request === "object" && !Array.isArray(request) && request.confirmReplace === true;
    if (phase === "confirming") {
      if (!valid || Object.keys(request).length !== 1) throw new Error("DESKTOP_ENCRYPTION_REQUEST_INVALID");
      this._publish({ ...this._state, phase: "importing", errorCode: "" });
      this.settled = this._adopt(null);
      return Object.freeze({ accepted: true });
    }
    const recoveryKey = valid && Object.keys(request).length === 2 && typeof request.recoveryKey === "string"
      ? request.recoveryKey : null;
    if (recoveryKey === null || recoveryKey.length > MAX_TYPED_RECOVERY_KEY || !/[0-9A-Za-z]/.test(recoveryKey) ||
        !/^[0-9A-Za-z \-]+$/.test(recoveryKey)) {
      throw new Error("DESKTOP_ENCRYPTION_REQUEST_INVALID");
    }
    this._publish({ ...this._state, phase: "adopting", errorCode: "" });
    this.settled = this._adopt(recoveryKey);
    return Object.freeze({ accepted: true });
  }

  async _adopt(recoveryKey) {
    const archive = this._archive;
    let adopted = false;
    try {
      // A continued run has no key: its Home was adopted already.
      if (recoveryKey !== null) {
        try {
          const result = await this._run("adopt", { archive_relative_path: archive, recovery_key: recoveryKey });
          adopted = true;
          this._publish({ ...this._state, migrated: true, remainderCount: result.remainderCount });
        } catch (error) {
          const code = failureCode(error, "DESKTOP_ENCRYPTION_FAILED");
          if (RETYPE_CODES.has(code)) {
            this._publish({ ...this._state, phase: "entering", errorCode: code });
            return this._state;
          }
          // Already encrypted: an earlier run adopted this Home. Importing
          // checks that the backup belongs to it.
          if (code !== "ENCRYPTION_NOT_REQUIRED") throw error;
        }
        this._publish({ ...this._state, phase: "importing" });
      }
      await this._run("importKeys", { archive_relative_path: archive });
    } catch (error) {
      return this._restart({ errorCode: failureCode(error, "DESKTOP_ENCRYPTION_FAILED"), migrated: adopted });
    } finally {
      recoveryKey = null;
    }
    this._archive = null;
    this._publish({ ...this._state, phase: "restarting", migrated: true });
    const restarted = await this._endBackend();
    if (!restarted.backendRestarted) {
      this._publish({ ...this._state, phase: "error", errorCode: "DESKTOP_ENCRYPTION_RESTART_FAILED", ...restarted });
      return this._state;
    }
    this._publish({ ...this._state, phase: "restoring", ...restarted });
    try {
      await this._restore(archive);
      this._publish({ ...this._state, phase: "complete", backendRestarted: true, restartErrorCode: "" });
    } catch (error) {
      const known = error instanceof SidecarError;
      this._publish({ ...this._state, phase: "error", errorCode: failureCode(error, "DESKTOP_RESTORE_FAILED"),
        backendRestarted: known && error.details?.backendRestarted === true,
        restartErrorCode: known ? safeCode(error.details?.restartErrorCode, "") : "" });
    }
    return this._state;
  }

  // cancelAdopt leaves the Home as it is and restarts the backend.
  cancelAdopt() {
    if (this._state.mode !== "adopt" || !["entering", "confirming"].includes(this._state.phase)) {
      throw new Error("DESKTOP_ENCRYPTION_CANCEL_NOT_ALLOWED");
    }
    this.settled = this._restart({ errorCode: "DESKTOP_ENCRYPTION_CANCELLED" });
    return Object.freeze({ accepted: true });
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
    this._archive = null;
    this._publish({ ...this._state, phase: "restarting" });
    const { backendRestarted, restartErrorCode } = stopped ? await this._endBackend()
      : { backendRestarted: false, restartErrorCode: "" };
    const failed = Boolean(outcome.errorCode);
    const review = this._state.mode === "review", adopt = this._state.mode === "adopt";
    this._publish({ ...this._state, phase: failed ? "error" : "complete", migrated: outcome.migrated === true,
      remainderCount: review || adopt ? this._state.remainderCount
        : Number.isSafeInteger(outcome.remainderCount) ? outcome.remainderCount : null,
      errorCode: outcome.errorCode || "", backendRestarted, restartErrorCode });
    return this._state;
  }

  async _endBackend() {
    try {
      await this._end();
      return { backendRestarted: true, restartErrorCode: "" };
    } catch (error) {
      return { backendRestarted: false, restartErrorCode: failureCode(error, "DESKTOP_ENCRYPTION_RESTART_FAILED") };
    }
  }

  _publish(state) {
    // step orders updates within a revision, as a review moves back and forth.
    this._state = Object.freeze({ ...state, step: (this._state?.step || 0) + 1 });
    try { this._onState(this._state); } catch (_error) { /* view unavailable */ }
  }
}

// restoreAdoptedBackup is the last step of a restore from another PC: the
// ordinary restore, on the backend that started on the adopted Home. It
// succeeds only on a complete, committed restore that restarted the backend.
async function restoreAdoptedBackup(supervisor, archive) {
  const result = await supervisor.restoreBackup({ confirmWritersStopped: true, archiveRelativePath: archive });
  const restore = publicRestore(result?.restore);
  if (!restore?.success || !restore.complete || restore.recovery || result?.backendRestarted !== true) {
    throw new SidecarError("DESKTOP_RESTORE_RESULT_INVALID", { backendRestarted: result?.backendRestarted === true });
  }
}

module.exports = { DesktopEncryptionFlow, restoreAdoptedBackup };
