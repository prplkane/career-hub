"use strict";

const assert = require("node:assert/strict");
const { EventEmitter } = require("node:events");
const { PassThrough } = require("node:stream");
const test = require("node:test");

const { DesktopEncryptionFlow, restoreAdoptedBackup } = require("../src/encryption_flow");
const { SidecarError, SidecarSupervisor } = require("../src/sidecar");

const KEY_ID = `vk_${"c".repeat(32)}`;
const RECOVERY_KEY = Array.from({ length: 9 }, () => "M4X9").join("-");

function harness({ prepareFails, migrateFails, screenFails, restartFails } = {}) {
  const calls = [], states = [];
  const flow = new DesktopEncryptionFlow({
    showScreen: async () => {
      calls.push("screen");
      if (screenFails) throw new Error("view gone");
    },
    begin: async () => { calls.push("begin"); },
    run: async (name, fields) => {
      calls.push([name, fields]);
      if (name === "prepare") {
        if (prepareFails) throw new SidecarError("DESKTOP_SIDECAR_REPORTED_ERROR", { reportedCode: "ENCRYPTION_SEALING_UNAVAILABLE" });
        return { keyId: KEY_ID, recoveryKey: RECOVERY_KEY };
      }
      if (migrateFails) throw new SidecarError("DESKTOP_SIDECAR_REPORTED_ERROR", { reportedCode: "ENCRYPTION_FILE_UNSEALED" });
      return { remainderCount: 2 };
    },
    end: async () => {
      calls.push("end");
      if (restartFails) throw new SidecarError("DESKTOP_SIDECAR_REPORTED_ERROR", { reportedCode: "DATA_HOME_RECOVERY_REQUIRED" });
    },
    onState: (state) => states.push(state),
  });
  return { flow, calls, states };
}

function neverCarriesTheKey(states) {
  assert.doesNotMatch(JSON.stringify(states), new RegExp(RECOVERY_KEY.slice(0, 4)));
}

test("encryption runs prepare, shows the key once, migrates under that key and restarts", async () => {
  const { flow, calls, states } = harness();
  for (const bad of [undefined, {}, { confirmWritersStopped: false }, { confirmWritersStopped: true, dataRoot: "C:\\x" }]) {
    assert.throws(() => flow.start(bad), /DESKTOP_ENCRYPTION_REQUEST_INVALID/);
  }
  flow.start({ confirmWritersStopped: true });
  assert.throws(() => flow.start({ confirmWritersStopped: true }), /DESKTOP_ENCRYPTION_BUSY/);
  await flow.settled;
  assert.equal(flow.getState().phase, "key");
  assert.equal(flow.busy, true);
  // Not before the owner has seen the key.
  assert.throws(() => flow.confirm({ recoveryKeySaved: true }), /DESKTOP_ENCRYPTION_CONFIRM_NOT_ALLOWED/);
  assert.deepEqual(flow.takeKey(), { keyId: KEY_ID, recoveryKey: RECOVERY_KEY });
  assert.throws(() => flow.takeKey(), /DESKTOP_ENCRYPTION_KEY_UNAVAILABLE/);
  for (const bad of [undefined, {}, { recoveryKeySaved: "yes" }, { recoveryKeySaved: true, keyId: KEY_ID }]) {
    assert.throws(() => flow.confirm(bad), /DESKTOP_ENCRYPTION_REQUEST_INVALID/);
  }
  flow.confirm({ recoveryKeySaved: true });
  assert.throws(() => flow.takeKey(), /DESKTOP_ENCRYPTION_KEY_UNAVAILABLE/);
  await flow.settled;
  assert.deepEqual(calls, ["screen", "begin", ["prepare", undefined], ["migrate", { recovery_key_saved_for: KEY_ID }], "end"]);
  const done = flow.getState();
  assert.equal(done.phase, "complete");
  assert.equal(done.migrated, true);
  assert.equal(done.remainderCount, 2);
  assert.equal(done.backendRestarted, true);
  assert.equal(flow.busy, false);
  assert.deepEqual(states.map((state) => state.phase), ["preparing", "key", "migrating", "restarting", "complete"]);
  neverCarriesTheKey(states);
});

test("cancelling at the key leaves the Home plain and restarts", async () => {
  const { flow, calls, states } = harness();
  assert.throws(() => flow.cancel(), /DESKTOP_ENCRYPTION_CANCEL_NOT_ALLOWED/);
  flow.start({ confirmWritersStopped: true });
  await flow.settled;
  flow.takeKey();
  flow.cancel();
  await flow.settled;
  assert.deepEqual(calls, ["screen", "begin", ["prepare", undefined], "end"]);
  assert.equal(flow.getState().phase, "error");
  assert.equal(flow.getState().errorCode, "DESKTOP_ENCRYPTION_CANCELLED");
  assert.equal(flow.getState().backendRestarted, true);
  assert.throws(() => flow.takeKey(), /DESKTOP_ENCRYPTION_KEY_UNAVAILABLE/);
  assert.throws(() => flow.confirm({ recoveryKeySaved: true }), /DESKTOP_ENCRYPTION_CONFIRM_NOT_ALLOWED/);
  neverCarriesTheKey(states);
});

test("a closed window drops the key before anyone saw it", async () => {
  const { flow } = harness();
  flow.start({ confirmWritersStopped: true });
  await flow.settled;
  flow.abandon();
  assert.throws(() => flow.takeKey(), /DESKTOP_ENCRYPTION_KEY_UNAVAILABLE/);
  assert.throws(() => flow.confirm({ recoveryKeySaved: true }), /DESKTOP_ENCRYPTION_CONFIRM_NOT_ALLOWED/);
  flow.cancel();
  await flow.settled;
  assert.equal(flow.getState().errorCode, "DESKTOP_ENCRYPTION_CANCELLED");
});

test("failures report their code and restart only what was stopped", async () => {
  {
    const { flow, calls } = harness({ screenFails: true });
    flow.start({ confirmWritersStopped: true });
    await flow.settled;
    assert.deepEqual(calls, ["screen"]);
    assert.equal(flow.getState().errorCode, "DESKTOP_ENCRYPTION_VIEW_UNAVAILABLE");
    assert.equal(flow.getState().backendRestarted, false);
  }
  {
    const { flow, calls } = harness({ prepareFails: true });
    flow.start({ confirmWritersStopped: true });
    await flow.settled;
    assert.deepEqual(calls, ["screen", "begin", ["prepare", undefined], "end"]);
    assert.equal(flow.getState().errorCode, "ENCRYPTION_SEALING_UNAVAILABLE");
    assert.equal(flow.getState().backendRestarted, true);
  }
  {
    // A migration that stopped part way leaves the Home to startup recovery.
    const { flow } = harness({ migrateFails: true, restartFails: true });
    flow.start({ confirmWritersStopped: true });
    await flow.settled;
    flow.takeKey();
    flow.confirm({ recoveryKeySaved: true });
    await flow.settled;
    const state = flow.getState();
    assert.equal(state.phase, "error");
    assert.equal(state.migrated, false);
    assert.equal(state.errorCode, "ENCRYPTION_FILE_UNSEALED");
    assert.equal(state.restartErrorCode, "DATA_HOME_RECOVERY_REQUIRED");
    assert.equal(state.backendRestarted, false);
  }
});

class FakeChild extends EventEmitter {
  constructor(onRecord) {
    super();
    this.exitCode = null;
    this.signalCode = null;
    this.stdin = new PassThrough();
    this.stdout = new PassThrough();
    this.stderr = new PassThrough();
    this.keepAlive = setInterval(() => {}, 1_000);
    this.stdin.on("data", (chunk) => {
      for (const line of chunk.toString("utf8").trim().split("\n")) {
        if (line) onRecord?.(JSON.parse(line), this);
      }
    });
  }

  finish(code = 0, signal = null) {
    if (this.exitCode !== null || this.signalCode !== null) return;
    clearInterval(this.keepAlive);
    this.exitCode = code;
    this.signalCode = signal;
    this.emit("exit", code, signal);
  }

  kill() {
    this.finish(null, "SIGTERM");
    return true;
  }
}

function goConfiguration() {
  return { appVersion: "0.1.0", channel: "dev", dataRoot: "/tmp/career-hub-data", deploymentRoot: "/tmp/career-hub-sidecar",
    executablePath: "/tmp/career-hub-sidecar/career-hub-sidecar", mode: "go-bootstrap", extensionOrigins: [] };
}

function sessionSupervisor(records, launches, children) {
  return new SidecarSupervisor({ shutdownTimeoutMs: 50, terminationTimeoutMs: 10,
    fetchImpl: async () => ({ ok: true, status: 200, json: async () => ({ status: "ok", protocol_version: 1, app_version: "0.1.0" }) }),
    spawn(executable, args, options) {
      assert.equal(children.filter((child) => child.exitCode === null && child.signalCode === null).length, 0);
      launches.push({ executable, args, cwd: options.cwd });
      const child = new FakeChild((record, proc) => {
        records.push(record);
        queueMicrotask(() => {
          if (record.command === "start") {
            proc.stdout.write(`${JSON.stringify({ app_version: "0.1.0", channel: "dev", event: "ready", port: 41_234, protocol_version: 1 })}\n`);
          } else if (record.command === "shutdown") {
            proc.finish();
          } else if (record.command === "data_home_encryption_prepare") {
            proc.stdout.write(`${JSON.stringify({ event: "data_home_encryption_prepared", protocol_version: 1, key_id: KEY_ID, recovery_key: RECOVERY_KEY })}\n`);
            proc.finish(0);
          } else if (record.command === "data_home_encryption_migrate") {
            proc.stdout.write(`${JSON.stringify({ event: "data_home_encryption_migrated", protocol_version: 1, remainder_count: 1 })}\n`);
            proc.finish(0);
          }
        });
      });
      children.push(child);
      return child;
    } });
}

test("an encryption session stops the backend, runs each command alone and restarts the same runtime", async () => {
  const records = [], launches = [], children = [];
  const supervisor = sessionSupervisor(records, launches, children);
  try {
    await assert.rejects(supervisor.beginEncryption(), { code: "DESKTOP_ENCRYPTION_NOT_READY" });
    await supervisor.start(goConfiguration());
    await assert.rejects(supervisor.runEncryptionCommand("prepare"), { code: "DESKTOP_ENCRYPTION_NOT_READY" });
    await supervisor.beginEncryption();
    assert.equal(supervisor.ownsChild, false);
    assert.equal(supervisor.encryptionInProgress, true);
    // Nothing else may claim the Home during the session.
    await assert.rejects(supervisor.start(goConfiguration()), { code: "DESKTOP_ENCRYPTION_BUSY" });
    await assert.rejects(supervisor.runMaintenance({}), { code: "DESKTOP_ENCRYPTION_BUSY" });
    await assert.rejects(supervisor.createBackup({ confirmWritersStopped: true }), { code: "DESKTOP_ENCRYPTION_BUSY" });
    await assert.rejects(supervisor.beginEncryption(), { code: "DESKTOP_ENCRYPTION_BUSY" });
    for (const [name, fields] of [["unknown", {}], ["migrate", {}], ["prepare", { data_root: "/elsewhere" }], ["toString", {}]]) {
      await assert.rejects(supervisor.runEncryptionCommand(name, fields), { code: "DESKTOP_ENCRYPTION_REQUEST_INVALID" });
    }
    assert.deepEqual(await supervisor.runEncryptionCommand("prepare"), { keyId: KEY_ID, recoveryKey: RECOVERY_KEY });
    assert.equal((await supervisor.runEncryptionCommand("migrate", { recovery_key_saved_for: KEY_ID })).remainderCount, 1);
    await supervisor.endEncryption();
    assert.equal(supervisor.encryptionInProgress, false);
    assert.equal(supervisor.state, "ready");
    assert.equal(launches.length, 4);
    assert.deepEqual(launches[3], launches[0]);
    const prepare = records.find((record) => record.command === "data_home_encryption_prepare");
    assert.deepEqual(prepare, { command: "data_home_encryption_prepare", protocol_version: 1, data_root: "/tmp/career-hub-data",
      resource_root: "/tmp/career-hub-sidecar", channel: "dev", confirm_writers_stopped: true });
    assert.equal(records.find((record) => record.command === "data_home_encryption_migrate").recovery_key_saved_for, KEY_ID);
  } finally {
    for (const child of children) child.finish(4);
    await supervisor.stop();
  }
});

test("quitting during a session cancels the restart", async () => {
  const records = [], launches = [], children = [];
  const supervisor = sessionSupervisor(records, launches, children);
  try {
    await supervisor.start(goConfiguration());
    await supervisor.beginEncryption();
    await supervisor.stop();
    await assert.rejects(supervisor.runEncryptionCommand("prepare"), { code: "DESKTOP_ENCRYPTION_NOT_READY" });
    await assert.rejects(supervisor.endEncryption(), { code: "DESKTOP_ENCRYPTION_CANCELLED" });
    assert.equal(launches.length, 1);
    assert.equal(supervisor.encryptionInProgress, false);
  } finally {
    for (const child of children) child.finish(4);
    await supervisor.stop();
  }
});

function fingerprint(i) {
  return i.toString(16).padStart(64, "0");
}

// reviewHarness serves a remainder list in pages of pageSize and removes on
// request; options make the native side misbehave.
function reviewHarness({ count = 5, pageSize = 2, backups = 1, changeOnPage = -1, stuck = false, stopAfter = -1 } = {}) {
  let items = Array.from({ length: count }, (_, i) => ({ path: `backups/restore-recovery/restore_${i}`, kind: "restore_copy",
    fingerprint: fingerprint(i), files: 1, bytes: 10, olderLogLines: false }));
  const calls = [], states = [];
  let pages = 0, removals = 0;
  const flow = new DesktopEncryptionFlow({
    showScreen: async () => { calls.push("screen"); },
    begin: async () => { calls.push("begin"); },
    run: async (name, fields) => {
      calls.push([name, fields]);
      if (name === "remainders") {
        pages += 1;
        const offset = fields.offset || 0;
        const total = pages === changeOnPage + 1 ? items.length + 1 : items.length;
        const shown = stuck ? [] : items.slice(offset, offset + pageSize);
        return { offset, nextOffset: offset + shown.length, remainderCount: total, remainderBytes: 10 * items.length,
          encryptedBackupCount: backups, remainders: shown };
      }
      removals += 1;
      const outcomes = fields.remove.map((value) => ({ fingerprint: value, result: "removed" }));
      if (removals === stopAfter) {
        const kept = outcomes.slice(0, 1);
        items = items.filter((item) => !kept.some((outcome) => outcome.fingerprint === item.fingerprint));
        throw new SidecarError("DESKTOP_SIDECAR_REPORTED_ERROR", { reportedCode: "ENCRYPTION_FILE_UNSEALED",
          removal: { outcomes: kept, remainderCount: null, errorCode: "ENCRYPTION_FILE_UNSEALED" } });
      }
      items = items.filter((item) => !fields.remove.includes(item.fingerprint));
      return { outcomes, remainderCount: items.length, errorCode: "" };
    },
    end: async () => { calls.push("end"); },
    onState: (state) => states.push(state),
  });
  return { flow, calls, states };
}

test("review reads every page, deletes only offered items and restarts when done", async () => {
  const { flow, calls, states } = reviewHarness();
  flow.startReview({ confirmWritersStopped: true });
  assert.throws(() => flow.startReview({ confirmWritersStopped: true }), /DESKTOP_ENCRYPTION_BUSY/);
  await flow.settled;
  assert.equal(flow.getState().mode, "review");
  assert.equal(flow.getState().phase, "review");
  assert.equal(flow.getState().remainderCount, 5);
  const listing = flow.takeRemainders();
  assert.deepEqual(listing.remainders.map((item) => item.fingerprint), [0, 1, 2, 3, 4].map(fingerprint));
  assert.deepEqual(calls.filter((call) => call[0] === "remainders").map((call) => call[1]), [{}, { offset: 2 }, { offset: 4 }]);
  // Paths stay out of the published state.
  assert.doesNotMatch(JSON.stringify(states), /restore-recovery/);
  for (const bad of [undefined, { fingerprints: [fingerprint(1)] }, { confirmPermanentDeletion: true, fingerprints: [] },
    { confirmPermanentDeletion: true, fingerprints: [fingerprint(9)] }, { confirmPermanentDeletion: false, fingerprints: [fingerprint(1)] },
    { confirmPermanentDeletion: true, fingerprints: [fingerprint(1), fingerprint(1)] }]) {
    assert.throws(() => flow.remove(bad), /DESKTOP_REMAINDERS_REQUEST_INVALID/);
  }
  flow.remove({ confirmPermanentDeletion: true, fingerprints: [fingerprint(1), fingerprint(3)] });
  assert.throws(() => flow.takeRemainders(), /DESKTOP_REMAINDERS_UNAVAILABLE/);
  await flow.settled;
  assert.deepEqual(flow.getState().removal, { requested: 2, removed: 2, notRemoved: 0, errorCode: "" });
  assert.equal(flow.getState().remainderCount, 3);
  assert.deepEqual(flow.takeRemainders().remainders.map((item) => item.fingerprint), [0, 2, 4].map(fingerprint));
  flow.finishReview();
  await flow.settled;
  assert.equal(flow.getState().phase, "complete");
  assert.equal(calls.at(-1), "end");
  assert.equal(flow.busy, false);
});

test("deleting needs an encrypted backup and goes 64 at a time", async () => {
  {
    const { flow, calls } = reviewHarness({ backups: 0 });
    flow.startReview({ confirmWritersStopped: true });
    await flow.settled;
    assert.throws(() => flow.remove({ confirmPermanentDeletion: true, fingerprints: [fingerprint(0)] }), /DESKTOP_REMAINDERS_BACKUP_REQUIRED/);
    assert.equal(calls.some((call) => call[0] === "remove"), false);
  }
  const { flow, calls } = reviewHarness({ count: 130, pageSize: 40 });
  flow.startReview({ confirmWritersStopped: true });
  await flow.settled;
  flow.remove({ confirmPermanentDeletion: true, fingerprints: flow.takeRemainders().remainders.map((item) => item.fingerprint) });
  await flow.settled;
  assert.deepEqual(calls.filter((call) => call[0] === "remove").map((call) => call[1].remove.length), [64, 64, 2]);
  assert.equal(flow.getState().remainderCount, 0);
  assert.equal(flow.getState().removal.removed, 130);
});

test("a deletion that stops part way reports what it removed and lists again", async () => {
  const { flow, calls } = reviewHarness({ count: 70, pageSize: 70, stopAfter: 1 });
  flow.startReview({ confirmWritersStopped: true });
  await flow.settled;
  flow.remove({ confirmPermanentDeletion: true, fingerprints: flow.takeRemainders().remainders.map((item) => item.fingerprint) });
  await flow.settled;
  assert.deepEqual(flow.getState().removal, { requested: 70, removed: 1, notRemoved: 69, errorCode: "ENCRYPTION_FILE_UNSEALED" });
  assert.equal(calls.filter((call) => call[0] === "remove").length, 1, "no further batches after a stop");
  assert.equal(flow.getState().phase, "review");
  assert.equal(flow.getState().remainderCount, 69);
});

test("a listing that changes between pages or never advances is refused", async () => {
  for (const [options, code] of [[{ changeOnPage: 1 }, "DESKTOP_REMAINDERS_CHANGED"], [{ stuck: true }, "DESKTOP_REMAINDERS_PAGING_INVALID"]]) {
    const { flow, calls } = reviewHarness(options);
    flow.startReview({ confirmWritersStopped: true });
    await flow.settled;
    assert.equal(flow.getState().phase, "error");
    assert.equal(flow.getState().errorCode, code);
    assert.equal(calls.at(-1), "end", "the backend restarts");
    // Refused at the page that shows the problem, not after many more scans.
    assert.equal(calls.filter((call) => call[0] === "remainders").length, 2 - (options.stuck ? 1 : 0));
    assert.throws(() => flow.takeRemainders(), /DESKTOP_REMAINDERS_UNAVAILABLE/);
  }
});

test("review reads the real remainder records through the supervisor", async () => {
  const records = [], launches = [], children = [];
  let items = [0, 1, 2].map((i) => ({ kind: i === 1 ? "restore_copy" : "archive", fingerprint: fingerprint(i), files: 1 + i,
    bytes: 100 * (i + 1), older_log_lines: i === 1, path: i === 2 ? "" : `backups/plain_${i}.zip` }));
  let removals = 0;
  const supervisor = sessionSupervisor(records, launches, children);
  // Records built the way the native builders build them: snake_case,
  // next_offset where the next page starts, remainder_count the whole total.
  const answer = (record, proc) => {
    if (record.command === "data_home_encryption_remainders") {
      const offset = record.offset || 0, page = items.slice(offset, offset + 2);
      proc.stdout.write(`${JSON.stringify({ event: "data_home_encryption_remainders_listed", protocol_version: 1,
        remainder_count: items.length, remainder_bytes: items.reduce((n, item) => n + item.bytes, 0), encrypted_backup_count: 1,
        offset, next_offset: offset + page.length, remainders: page })}\n`);
      proc.finish(0);
    } else if (record.command === "data_home_encryption_remainders_remove") {
      removals += 1;
      if (removals === 1) {
        items = items.filter((item) => !record.remove.includes(item.fingerprint));
        proc.stdout.write(`${JSON.stringify({ event: "data_home_encryption_remainders_removed", protocol_version: 1,
          outcomes: record.remove.map((value) => ({ fingerprint: value, result: "removed" })), remainder_count: items.length, error_code: "" })}\n`);
        proc.finish(0);
      } else {
        items = items.filter((item) => item.fingerprint !== record.remove[0]);
        proc.stdout.write(`${JSON.stringify({ event: "data_home_encryption_remainders_removed", protocol_version: 1,
          outcomes: [{ fingerprint: record.remove[0], result: "removed" }, { fingerprint: record.remove[1], result: "ENCRYPTION_REMAINDER_CHANGED" }],
          remainder_count: null, error_code: "ENCRYPTION_NO_ENCRYPTED_BACKUP" })}\n`);
        proc.finish(1);
      }
    }
  };
  const spawn = supervisor._spawn;
  supervisor._spawn = (...args) => {
    const child = spawn(...args);
    child.stdin.on("data", (chunk) => {
      for (const line of chunk.toString("utf8").trim().split("\n")) if (line) queueMicrotask(() => answer(JSON.parse(line), child));
    });
    return child;
  };
  const flow = new DesktopEncryptionFlow({ showScreen: async () => {}, begin: () => supervisor.beginEncryption(),
    run: (name, fields) => supervisor.runEncryptionCommand(name, fields), end: () => supervisor.endEncryption() });
  try {
    await supervisor.start(goConfiguration());
    flow.startReview({ confirmWritersStopped: true });
    await flow.settled;
    assert.equal(flow.getState().phase, "review", flow.getState().errorCode);
    const listing = flow.takeRemainders();
    assert.deepEqual(listing.remainders.map((item) => [item.fingerprint, item.path, item.olderLogLines]),
      [[fingerprint(0), "backups/plain_0.zip", false], [fingerprint(1), "backups/plain_1.zip", true], [fingerprint(2), "", false]]);
    assert.equal(listing.remainderBytes, 600);
    flow.remove({ confirmPermanentDeletion: true, fingerprints: [fingerprint(0)] });
    await flow.settled;
    assert.deepEqual(flow.getState().removal, { requested: 1, removed: 1, notRemoved: 0, errorCode: "" });
    assert.equal(flow.getState().remainderCount, 2);
    flow.remove({ confirmPermanentDeletion: true, fingerprints: [fingerprint(1), fingerprint(2)] });
    await flow.settled;
    assert.deepEqual(flow.getState().removal, { requested: 2, removed: 1, notRemoved: 1, errorCode: "ENCRYPTION_NO_ENCRYPTED_BACKUP" });
    assert.deepEqual(flow.takeRemainders().remainders.map((item) => item.fingerprint), [fingerprint(2)]);
    flow.finishReview();
    await flow.settled;
    assert.equal(flow.getState().phase, "complete");
    assert.equal(supervisor.state, "ready");
  } finally {
    for (const child of children) child.finish(4);
    await supervisor.stop();
  }
});

// A committed restore, as the native side reports it.
function restoreRecord() {
  const stage = () => ({ namespace: "created", copied_files: 1, last_file_publication: "published", temporary_cleanup_confirmed: true });
  const validation = () => ({ ...stage(), snapshot_relative_path: `.career_hub_staging/backups/${"b".repeat(32)}`, validated: true,
    cleanup: { status: "complete", files: 0, removed_files: 0, removed_directories: 1, last_removal: "removed", snapshot_removal: "removed" } });
  return { event: "backup_restore_result", protocol_version: 1, success: true, error_code: "",
    restore_id: "a".repeat(32), staging_relative_path: `.career_hub_staging/restores/${"a".repeat(32)}`,
    recovery_relative_path: `backups/restore-recovery/restore_${"a".repeat(32)}`, initial_validation: validation(), extraction: stage(),
    staged_validated: true, archive_validation: validation(), journal: { namespace: "created", evidence_files: 4, last_evidence_publication: "published",
      evidence_temporary_cleanup_confirmed: true, publication: "published", temporary_cleanup_confirmed: true },
    roots: { completed_moves: 2, last_move: "moved", recovery_directory_may_have_changed: false, complete: true }, final_validation: validation(),
    marker_publication: "not_published", semantic_validated: true, receipt_publication: "published", receipt_temporary_cleanup_confirmed: true,
    journal_removal: "removed", complete: true };
}

test("a restore from another PC sends the real adopt and import records through the supervisor", async () => {
  const records = [], launches = [], children = [], restored = [];
  const typed = "m4x9 k2pq m4x9 k2pq m4x9 k2pq m4x9 k2pq m4x9";
  let adopts = 0;
  const supervisor = sessionSupervisor(records, launches, children);
  const answer = (record, proc) => {
    if (record.command === "data_home_encryption_adopt") {
      adopts += 1;
      // The first key does not open the backup; the second does.
      proc.stdout.write(`${JSON.stringify(adopts === 1
        ? { event: "error", protocol_version: 1, error_code: "ENCRYPTION_RECOVERY_KEY_INCORRECT" }
        : { event: "data_home_encryption_adopted", protocol_version: 1, remainder_count: 2 })}\n`);
      proc.finish(adopts === 1 ? 4 : 0);
    } else if (record.command === "data_home_encryption_import_keys") {
      proc.stdout.write(`${JSON.stringify({ event: "data_home_encryption_keys_imported", protocol_version: 1, imported_count: 1 })}\n`);
      proc.finish(0);
    } else if (record.command === "backup_restore") {
      restored.push(record.archive_relative_path);
      proc.stdout.write(`${JSON.stringify(restoreRecord())}\n`);
      proc.finish(0);
    }
  };
  const spawn = supervisor._spawn;
  supervisor._spawn = (...args) => {
    const child = spawn(...args);
    child.stdin.on("data", (chunk) => {
      for (const line of chunk.toString("utf8").trim().split("\n")) if (line) queueMicrotask(() => answer(JSON.parse(line), child));
    });
    return child;
  };
  const states = [];
  const flow = new DesktopEncryptionFlow({ showScreen: async () => {}, begin: () => supervisor.beginEncryption(),
    run: (name, fields) => supervisor.runEncryptionCommand(name, fields), end: () => supervisor.endEncryption(),
    restore: (archive) => restoreAdoptedBackup(supervisor, archive), onState: (state) => states.push(state) });
  try {
    await supervisor.start(goConfiguration());
    flow.startAdopt({ confirmWritersStopped: true }, "backups/moving.zip");
    await flow.settled;
    flow.submitKey({ recoveryKey: "0000 0000", confirmReplace: true });
    await flow.settled;
    assert.equal(flow.getState().phase, "entering");
    assert.equal(flow.getState().errorCode, "ENCRYPTION_RECOVERY_KEY_INCORRECT");
    assert.equal(supervisor.ownsChild, false, "the backend stays stopped while the owner types again");
    flow.submitKey({ recoveryKey: typed, confirmReplace: true });
    await flow.settled;
    assert.equal(flow.getState().phase, "complete", flow.getState().errorCode);
    assert.equal(flow.getState().remainderCount, 2);
    // The real restore ran on the backend that started on the adopted Home.
    assert.deepEqual(restored, ["backups/moving.zip"]);
    assert.equal(flow.getState().backendRestarted, true);
    const adoptRecords = records.filter((record) => record.command === "data_home_encryption_adopt");
    assert.deepEqual(adoptRecords.at(-1), { command: "data_home_encryption_adopt", protocol_version: 1, data_root: "/tmp/career-hub-data",
      resource_root: "/tmp/career-hub-sidecar", channel: "dev", confirm_writers_stopped: true,
      archive_relative_path: "backups/moving.zip", recovery_key: typed });
    assert.deepEqual(Object.keys(records.find((record) => record.command === "data_home_encryption_import_keys")).sort(),
      ["archive_relative_path", "channel", "command", "confirm_writers_stopped", "data_root", "protocol_version", "resource_root"]);
    assert.doesNotMatch(JSON.stringify(states), /m4x9/i);
    assert.equal(supervisor.state, "ready");
  } finally {
    for (const child of children) child.finish(4);
    await supervisor.stop();
  }
});
