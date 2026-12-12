"use strict";

const assert = require("node:assert/strict");
const { EventEmitter } = require("node:events");
const { PassThrough } = require("node:stream");
const test = require("node:test");

const { DesktopEncryptionFlow } = require("../src/encryption_flow");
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
