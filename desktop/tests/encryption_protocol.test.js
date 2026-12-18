"use strict";

const assert = require("node:assert/strict");
const { EventEmitter } = require("node:events");
const { PassThrough } = require("node:stream");
const test = require("node:test");

const { SidecarError, SidecarSupervisor, parseMaintenanceLine } = require("../src/sidecar");
const { ENCRYPTION_COMMANDS, encryptionRequestFields } = require("../src/encryption_protocol");

const KEY_ID = `vk_${"a".repeat(32)}`;
const RECOVERY_KEY = Array.from({ length: 9 }, () => "7K2M").join("-");
const FINGERPRINT = "b".repeat(64);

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

function item(overrides = {}) {
  return { path: "backups/pre-encryption-1.zip", kind: "archive", fingerprint: FINGERPRINT,
    files: 3, bytes: 2048, older_log_lines: false, ...overrides };
}

const records = {
  prepared: (o = {}) => ({ event: "data_home_encryption_prepared", protocol_version: 1, key_id: KEY_ID, recovery_key: RECOVERY_KEY, ...o }),
  migrated: (o = {}) => ({ event: "data_home_encryption_migrated", protocol_version: 1, remainder_count: 2, ...o }),
  recovered: (o = {}) => ({ event: "data_home_encryption_recovered", protocol_version: 1, remainder_count: 0, ...o }),
  listed: (o = {}) => ({ event: "data_home_encryption_remainders_listed", protocol_version: 1, offset: 0, next_offset: 1,
    remainder_count: 3, remainder_bytes: 4096, encrypted_backup_count: 1, remainders: [item()], ...o }),
  removed: (o = {}) => ({ event: "data_home_encryption_remainders_removed", protocol_version: 1,
    outcomes: [{ fingerprint: FINGERPRINT, result: "removed" }], remainder_count: 1, error_code: "", ...o }),
};

function parse(record) {
  return parseMaintenanceLine(Buffer.from(JSON.stringify(record)), record.event);
}

function rejects(record, expectedEvent = record.event) {
  assert.throws(() => parseMaintenanceLine(Buffer.from(JSON.stringify(record)), expectedEvent),
    (error) => error instanceof SidecarError && error.code === "DESKTOP_SIDECAR_MAINTENANCE_INVALID");
}

test("encryption results are read only when every fact is in contract", () => {
  assert.deepEqual(parse(records.prepared()), { keyId: KEY_ID, recoveryKey: RECOVERY_KEY });
  assert.deepEqual(parse(records.migrated()), { remainderCount: 2 });
  assert.deepEqual(parse(records.recovered()), { remainderCount: 0 });
  const listing = parse(records.listed());
  assert.equal(listing.nextOffset, 1);
  assert.equal(listing.remainders[0].olderLogLines, false);
  assert.deepEqual(parse(records.listed({ remainders: [item({ path: "" })] })).remainders[0].path, "");
  assert.deepEqual(parse(records.removed()).outcomes, [{ fingerprint: FINGERPRINT, result: "removed" }]);
  const stopped = parse(records.removed({ outcomes: [{ fingerprint: FINGERPRINT, result: "REMAINDER_NOT_OFFERED" }],
    remainder_count: null, error_code: "ENCRYPTION_FILE_UNSEALED" }));
  assert.equal(stopped.remainderCount, null);

  // A record for another command is not this command's answer.
  rejects(records.migrated(), "data_home_encryption_recovered");
  for (const bad of [
    records.prepared({ extra: true }), records.prepared({ key_id: "vk_short" }),
    records.prepared({ key_id: [KEY_ID] }), records.prepared({ recovery_key: [RECOVERY_KEY] }),
    records.prepared({ recovery_key: RECOVERY_KEY.toLowerCase() }), records.prepared({ recovery_key: RECOVERY_KEY.replace("K", "I") }),
    records.prepared({ recovery_key: RECOVERY_KEY.replaceAll("-", " ") }), records.migrated({ remainder_count: -1 }),
    records.migrated({ remainder_count: 1.5 }), records.recovered({ protocol_version: 2 }),
    records.listed({ next_offset: 2 }), records.listed({ offset: 2, next_offset: 1, remainders: [] }),
    records.listed({ next_offset: 4, remainders: [item(), item(), item(), item()] }),
    records.listed({ remainders: [item({ path: "jobs/secret.json" })] }), records.listed({ remainders: [item({ path: "backups/../jobs" })] }),
    records.listed({ remainders: [item({ path: "backups\\a.zip" })] }), records.listed({ remainders: [item({ path: `backups/${"a".repeat(600)}` })] }),
    records.listed({ remainders: [item({ kind: "secret" })] }), records.listed({ remainders: [item({ fingerprint: "B".repeat(64) })] }),
    records.listed({ remainders: [item({ fingerprint: [FINGERPRINT] })] }),
    records.listed({ remainders: [item({ older_log_lines: "no" })] }), records.listed({ remainders: [{ ...item(), note: "x" }] }),
    records.removed({ remainder_count: null }), records.removed({ error_code: "FAILED" }),
    records.removed({ error_code: "private text", remainder_count: null }),
    records.removed({ outcomes: [{ fingerprint: FINGERPRINT, result: "removed" }, { fingerprint: FINGERPRINT, result: "removed" }] }),
    records.removed({ outcomes: [{ fingerprint: FINGERPRINT, result: "deleted ok" }] }),
    records.removed({ outcomes: [{ fingerprint: [FINGERPRINT], result: "removed" }] }),
    records.removed({ outcomes: Array.from({ length: 65 }, (_, i) => ({ fingerprint: i.toString(16).padStart(64, "0"), result: "removed" })) }),
  ]) rejects(bad);
});

test("encryption command fields are only the ones each command takes", () => {
  const { prepare, migrate, recover, remainders, remove } = ENCRYPTION_COMMANDS;
  assert.deepEqual(encryptionRequestFields(prepare.command), {});
  assert.deepEqual(encryptionRequestFields(migrate.command, { recovery_key_saved_for: KEY_ID }), { recovery_key_saved_for: KEY_ID });
  assert.deepEqual(encryptionRequestFields(recover.command), {});
  assert.deepEqual(encryptionRequestFields(recover.command, { confirm_drop_older_log_lines: true }), { confirm_drop_older_log_lines: true });
  assert.deepEqual(encryptionRequestFields(remainders.command, { offset: 35 }), { offset: 35 });
  assert.deepEqual(encryptionRequestFields(remove.command, { remove: [FINGERPRINT] }), { remove: [FINGERPRINT] });
  for (const [command, fields] of [
    [prepare.command, { offset: 0 }], [migrate.command, {}], [migrate.command, { recovery_key_saved_for: "vk_x" }],
    [migrate.command, { recovery_key_saved_for: [KEY_ID] }],
    [recover.command, { confirm_drop_older_log_lines: false }], [recover.command, { offset: 0 }],
    [remainders.command, { offset: -1 }], [remainders.command, { offset: "1" }], [remove.command, { remove: [] }],
    [remove.command, { remove: [FINGERPRINT, FINGERPRINT] }], [remove.command, { remove: ["../x"] }],
    [remove.command, { remove: Array.from({ length: 65 }, (_, i) => i.toString(16).padStart(64, "0")) }],
    ["backup_create", {}], [prepare.command, null],
  ]) assert.equal(encryptionRequestFields(command, fields), null, `${command} ${JSON.stringify(fields)}`);
});

function supervisorAnswering(answer, options = {}) {
  let child;
  const supervisor = new SidecarSupervisor({ shutdownTimeoutMs: 10, terminationTimeoutMs: 10, maintenanceTimeoutMs: 10_000,
    encryptionPrepareTimeoutMs: 10_000, encryptionTimeoutMs: 10_000, ...options,
    spawn() {
      child = new FakeChild((_record, proc) => queueMicrotask(() => answer(proc)));
      return child;
    } });
  return { supervisor, finish: () => child?.finish(4) };
}

function run(supervisor, entry) {
  return supervisor.runMaintenance({ executablePath: "synthetic-sidecar", deploymentRoot: "synthetic-runtime",
    expectedEvent: entry.event, record: { command: entry.command } });
}

test("a removal that stops part way keeps what it removed with its code", async () => {
  const stopped = records.removed({ outcomes: [{ fingerprint: FINGERPRINT, result: "removed" }],
    remainder_count: null, error_code: "ENCRYPTION_FILE_UNSEALED" });
  const { supervisor, finish } = supervisorAnswering((proc) => {
    proc.stdout.write(`${JSON.stringify(stopped)}\n`);
    proc.finish(4);
  });
  try {
    await assert.rejects(run(supervisor, ENCRYPTION_COMMANDS.remove), (error) => {
      assert.equal(error.code, "DESKTOP_SIDECAR_REPORTED_ERROR");
      assert.equal(error.details.reportedCode, "ENCRYPTION_FILE_UNSEALED");
      assert.deepEqual(error.details.removal.outcomes, [{ fingerprint: FINGERPRINT, result: "removed" }]);
      return true;
    });
    assert.equal(supervisor.ownsChild, false);
  } finally {
    finish();
    await supervisor.stop();
  }
});

test("a finished removal and a plain error are told apart", async () => {
  for (const mode of ["finished", "error"]) {
    const { supervisor, finish } = supervisorAnswering((proc) => {
      proc.stdout.write(`${JSON.stringify(mode === "finished" ? records.removed()
        : { event: "error", protocol_version: 1, error_code: "ENCRYPTION_BACKUP_REQUIRED" })}\n`);
      proc.finish(mode === "finished" ? 0 : 4);
    });
    try {
      if (mode === "finished") assert.equal((await run(supervisor, ENCRYPTION_COMMANDS.remove)).remainderCount, 1);
      else await assert.rejects(run(supervisor, ENCRYPTION_COMMANDS.remove), (error) =>
        error.details.reportedCode === "ENCRYPTION_BACKUP_REQUIRED" && error.details.removal === undefined);
    } finally {
      finish();
      await supervisor.stop();
    }
  }
});

test("the recovery key never reaches an error", async () => {
  for (const exitCode of [4, null]) {
    const { supervisor, finish } = supervisorAnswering((proc) => {
      proc.stdout.write(`${JSON.stringify(records.prepared())}\n`);
      if (exitCode !== null) proc.finish(exitCode);
    }, { shutdownTimeoutMs: 20 });
    try {
      await assert.rejects(run(supervisor, ENCRYPTION_COMMANDS.prepare), (error) => {
        assert.ok(error instanceof SidecarError);
        assert.ok(!JSON.stringify({ details: error.details, message: error.message }).includes(RECOVERY_KEY.slice(0, 9)));
        return true;
      });
    } finally {
      finish();
      await supervisor.stop();
    }
  }
});

test("encryption commands wait for their own deadlines", async () => {
  for (const [entry, options] of [
    [ENCRYPTION_COMMANDS.prepare, { encryptionPrepareTimeoutMs: 20 }],
    [ENCRYPTION_COMMANDS.migrate, { encryptionTimeoutMs: 20 }],
  ]) {
    const { supervisor, finish } = supervisorAnswering(() => {}, options);
    const started = Date.now();
    try {
      await assert.rejects(run(supervisor, entry), (error) => error.code === "DESKTOP_SIDECAR_MAINTENANCE_TIMEOUT");
      // Every other deadline is 10 seconds: only the command's own one fired.
      assert.ok(Date.now() - started < 5_000, entry.command);
    } finally {
      finish();
      await supervisor.stop();
    }
  }
  // The short ordinary maintenance deadline does not apply to them.
  const { supervisor, finish } = supervisorAnswering((proc) => {
    setTimeout(() => {
      proc.stdout.write(`${JSON.stringify(records.migrated())}\n`);
      proc.finish(0);
    }, 40);
  }, { maintenanceTimeoutMs: 10 });
  try {
    assert.equal((await run(supervisor, ENCRYPTION_COMMANDS.migrate)).remainderCount, 2);
  } finally {
    finish();
    await supervisor.stop();
  }
});
