"use strict";

const { SidecarError } = require("./sidecar");

const CODE_PATTERN = /^[A-Z][A-Z0-9_]{0,127}$/;
const BUSY_PHASES = new Set(["preparing", "key", "migrating", "restarting"]);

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
    this._state = Object.freeze({ phase: "idle", revision: 0, migrated: false, remainderCount: null,
      backendRestarted: false, errorCode: "", restartErrorCode: "" });
    this.settled = Promise.resolve(this._state);
  }

  get busy() { return BUSY_PHASES.has(this._state.phase); }
  getState() { return this._state; }

  start(request) {
    if (this.busy) throw new Error("DESKTOP_ENCRYPTION_BUSY");
    // The renderer may confirm quiescence; it cannot choose roots or paths.
    if (!exactRequest(request, "confirmWritersStopped")) throw new Error("DESKTOP_ENCRYPTION_REQUEST_INVALID");
    this._publish({ phase: "preparing", revision: this._state.revision + 1, migrated: false, remainderCount: null,
      backendRestarted: false, errorCode: "", restartErrorCode: "" });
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

  async _restart(outcome, stopped = true) {
    this._key = null;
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
    this._publish({ ...this._state, phase: failed ? "error" : "complete", migrated: outcome.migrated === true,
      remainderCount: Number.isSafeInteger(outcome.remainderCount) ? outcome.remainderCount : null,
      errorCode: outcome.errorCode || "", backendRestarted, restartErrorCode });
    return this._state;
  }

  _publish(state) {
    this._state = Object.freeze(state);
    try { this._onState(this._state); } catch (_error) { /* view unavailable */ }
  }
}

module.exports = { DesktopEncryptionFlow };
