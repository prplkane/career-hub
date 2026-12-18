"use strict";

const assert = require("node:assert/strict");
const test = require("node:test");

const { DesktopEncryptionFlow } = require("../src/encryption_flow");
const { encryptionRequestFields, encryptionResult } = require("../src/encryption_protocol");
const { SidecarError } = require("../src/sidecar");

const ARCHIVE = "backups/moving.zip";
const TYPED_KEY = Array.from({ length: 9 }, () => "m4x9").join(" ");

function reported(code) {
  return new SidecarError("DESKTOP_SIDECAR_REPORTED_ERROR", { reportedCode: code });
}

// adoptFails lists the codes the adopt command reports, one per attempt.
function harness({ adoptFails = [], importFails, restoreFails, restartFails } = {}) {
  const calls = [], states = [];
  const failures = [...adoptFails];
  const flow = new DesktopEncryptionFlow({
    showScreen: async () => { calls.push("screen"); },
    begin: async () => { calls.push("begin"); },
    run: async (name, fields) => {
      calls.push([name, fields]);
      if (name === "adopt") {
        const code = failures.shift();
        if (code) throw reported(code);
        return { remainderCount: 1 };
      }
      if (name === "importKeys") {
        if (importFails) throw reported(importFails);
        return { importedCount: 1 };
      }
      throw new Error(`unexpected ${name}`);
    },
    end: async () => {
      calls.push("end");
      if (restartFails) throw reported("DATA_HOME_LOCKED");
    },
    restore: async (archive) => {
      calls.push(["restore", archive]);
      if (restoreFails) throw new SidecarError("DESKTOP_SIDECAR_REPORTED_ERROR", { reportedCode: "BACKUP_DOCUMENT_KEY_UNAVAILABLE", backendRestarted: true });
    },
    onState: (state) => states.push(state),
  });
  return { flow, calls, states };
}

function neverCarriesTheKey(states) {
  assert.doesNotMatch(JSON.stringify(states), /m4x9/i);
}

async function entering(flow) {
  flow.startAdopt({ confirmWritersStopped: true }, ARCHIVE);
  await flow.settled;
  assert.equal(flow.getState().phase, "entering");
}

test("a restore from another PC adopts with the typed key, imports keys, restarts and restores", async () => {
  const { flow, calls, states } = harness();
  for (const bad of [undefined, {}, { confirmWritersStopped: true, archive: ARCHIVE }]) {
    assert.throws(() => flow.startAdopt(bad, ARCHIVE), /DESKTOP_ENCRYPTION_REQUEST_INVALID/);
  }
  assert.throws(() => flow.startAdopt({ confirmWritersStopped: true }, ""), /DESKTOP_ENCRYPTION_REQUEST_INVALID/);
  assert.throws(() => flow.submitKey({ recoveryKey: TYPED_KEY, confirmReplace: true }), /DESKTOP_ENCRYPTION_KEY_NOT_ALLOWED/);
  await entering(flow);
  assert.equal(flow.busy, true);
  for (const bad of [undefined, {}, { recoveryKey: "" }, { recoveryKey: "   " }, { recoveryKey: "a".repeat(129) },
    { recoveryKey: "abcd<script>", confirmReplace: true }, { recoveryKey: TYPED_KEY, archive: ARCHIVE }, { recoveryKey: TYPED_KEY },
    { recoveryKey: TYPED_KEY, confirmReplace: "yes" }, { confirmReplace: true }]) {
    assert.throws(() => flow.submitKey(bad), /DESKTOP_ENCRYPTION_REQUEST_INVALID/);
  }
  flow.submitKey({ recoveryKey: TYPED_KEY, confirmReplace: true });
  assert.throws(() => flow.submitKey({ recoveryKey: TYPED_KEY, confirmReplace: true }), /DESKTOP_ENCRYPTION_KEY_NOT_ALLOWED/);
  await flow.settled;
  assert.deepEqual(calls, ["screen", "begin",
    ["adopt", { archive_relative_path: ARCHIVE, recovery_key: TYPED_KEY }],
    ["importKeys", { archive_relative_path: ARCHIVE }], "end", ["restore", ARCHIVE]]);
  const done = flow.getState();
  assert.equal(done.mode, "adopt");
  assert.equal(done.phase, "complete");
  assert.equal(done.migrated, true);
  assert.equal(done.backendRestarted, true);
  assert.equal(flow.busy, false);
  assert.deepEqual(states.map((state) => state.phase),
    ["preparing", "entering", "adopting", "adopting", "importing", "restarting", "restoring", "complete"]);
  // No state between the restart and the restore lets the page leave.
  assert.ok(states.slice(states.findIndex((s) => s.phase === "restarting")).every((s) => s.phase !== "complete" || s === states.at(-1)));
  neverCarriesTheKey(states);
});

test("a key the backup refuses can be typed again with the backend still stopped", async () => {
  const { flow, calls, states } = harness({ adoptFails: ["ENCRYPTION_RECOVERY_KEY_INCORRECT", "ENCRYPTION_RECOVERY_KEY_MALFORMED"] });
  await entering(flow);
  flow.submitKey({ recoveryKey: TYPED_KEY, confirmReplace: true });
  await flow.settled;
  assert.equal(flow.getState().phase, "entering");
  assert.equal(flow.getState().errorCode, "ENCRYPTION_RECOVERY_KEY_INCORRECT");
  flow.submitKey({ recoveryKey: TYPED_KEY, confirmReplace: true });
  await flow.settled;
  assert.equal(flow.getState().errorCode, "ENCRYPTION_RECOVERY_KEY_MALFORMED");
  flow.submitKey({ recoveryKey: TYPED_KEY, confirmReplace: true });
  await flow.settled;
  assert.equal(flow.getState().phase, "complete");
  assert.equal(calls.filter((call) => call === "end").length, 1);
  assert.equal(calls.filter((call) => Array.isArray(call) && call[0] === "adopt").length, 3);
  neverCarriesTheKey(states);
});

test("cancelling at the key form changes nothing and restarts", async () => {
  const { flow, calls } = harness();
  assert.throws(() => flow.cancelAdopt(), /DESKTOP_ENCRYPTION_CANCEL_NOT_ALLOWED/);
  await entering(flow);
  flow.cancelAdopt();
  await flow.settled;
  assert.deepEqual(calls, ["screen", "begin", "end"]);
  assert.equal(flow.getState().phase, "error");
  assert.equal(flow.getState().errorCode, "DESKTOP_ENCRYPTION_CANCELLED");
  assert.equal(flow.getState().migrated, false);
});

test("a refusal before adoption restarts with its code; nothing was adopted", async () => {
  const { flow, calls } = harness({ adoptFails: ["ENCRYPTION_ADOPT_HOME_NOT_FRESH"] });
  await entering(flow);
  flow.submitKey({ recoveryKey: TYPED_KEY, confirmReplace: true });
  await flow.settled;
  assert.equal(flow.getState().phase, "error");
  assert.equal(flow.getState().errorCode, "ENCRYPTION_ADOPT_HOME_NOT_FRESH");
  assert.equal(flow.getState().migrated, false);
  assert.equal(flow.getState().backendRestarted, true);
  assert.ok(!calls.some((call) => Array.isArray(call) && call[0] === "importKeys"));
});

test("running again on an adopted Home skips straight to importing", async () => {
  const { flow, calls } = harness({ adoptFails: ["ENCRYPTION_NOT_REQUIRED"] });
  await entering(flow);
  flow.submitKey({ recoveryKey: TYPED_KEY, confirmReplace: true });
  await flow.settled;
  assert.equal(flow.getState().phase, "complete");
  assert.deepEqual(calls.slice(-3), [["importKeys", { archive_relative_path: ARCHIVE }], "end", ["restore", ARCHIVE]]);
});

test("a failed import or restore reports that the Home is ready for another run", async () => {
  {
    const { flow } = harness({ importFails: "ENCRYPTION_ARCHIVE_MISMATCH" });
    await entering(flow);
    flow.submitKey({ recoveryKey: TYPED_KEY, confirmReplace: true });
    await flow.settled;
    const state = flow.getState();
    assert.equal(state.phase, "error");
    assert.equal(state.errorCode, "ENCRYPTION_ARCHIVE_MISMATCH");
    assert.equal(state.migrated, true);
    assert.equal(state.backendRestarted, true);
  }
  {
    const { flow, calls } = harness({ restoreFails: true });
    await entering(flow);
    flow.submitKey({ recoveryKey: TYPED_KEY, confirmReplace: true });
    await flow.settled;
    const state = flow.getState();
    assert.equal(state.phase, "error");
    assert.equal(state.errorCode, "BACKUP_DOCUMENT_KEY_UNAVAILABLE");
    assert.equal(state.migrated, true);
    assert.equal(state.backendRestarted, true);
    assert.equal(calls.filter((call) => call === "end").length, 1);
  }
  {
    const { flow, calls } = harness({ restartFails: true });
    await entering(flow);
    flow.submitKey({ recoveryKey: TYPED_KEY, confirmReplace: true });
    await flow.settled;
    const state = flow.getState();
    assert.equal(state.phase, "error");
    assert.equal(state.restartErrorCode, "DATA_HOME_LOCKED");
    assert.equal(state.backendRestarted, false);
    assert.ok(!calls.some((call) => Array.isArray(call) && call[0] === "restore"));
  }
});

test("continuing a restore asks only for the confirmation and starts at importing", async () => {
  const { flow, calls, states } = harness();
  for (const bad of [{ confirmWritersStopped: true, continueRestore: false }, { continueRestore: true },
    { confirmWritersStopped: true, continueRestore: true, recoveryKey: TYPED_KEY }]) {
    assert.throws(() => flow.startAdopt(bad, ARCHIVE), /DESKTOP_ENCRYPTION_REQUEST_INVALID/);
  }
  flow.startAdopt({ confirmWritersStopped: true, continueRestore: true }, ARCHIVE);
  await flow.settled;
  assert.equal(flow.getState().phase, "confirming");
  for (const bad of [{}, { confirmReplace: false }, { recoveryKey: TYPED_KEY, confirmReplace: true }]) {
    assert.throws(() => flow.submitKey(bad), /DESKTOP_ENCRYPTION_REQUEST_INVALID/);
  }
  flow.submitKey({ confirmReplace: true });
  await flow.settled;
  assert.equal(flow.getState().phase, "complete");
  assert.deepEqual(calls, ["screen", "begin", ["importKeys", { archive_relative_path: ARCHIVE }], "end", ["restore", ARCHIVE]]);
  assert.ok(!states.some((state) => state.phase === "adopting"));
  // Cancelling at the confirmation changes nothing.
  const again = harness();
  again.flow.startAdopt({ confirmWritersStopped: true, continueRestore: true }, ARCHIVE);
  await again.flow.settled;
  again.flow.cancelAdopt();
  await again.flow.settled;
  assert.deepEqual(again.calls, ["screen", "begin", "end"]);
});

test("adopt and import requests and results stay in contract", () => {
  const adopt = "data_home_encryption_adopt", importKeys = "data_home_encryption_import_keys";
  assert.deepEqual(encryptionRequestFields(adopt, { archive_relative_path: ARCHIVE, recovery_key: TYPED_KEY }),
    { archive_relative_path: ARCHIVE, recovery_key: TYPED_KEY });
  for (const bad of [
    {}, { archive_relative_path: ARCHIVE }, { recovery_key: TYPED_KEY },
    { archive_relative_path: "moving.zip", recovery_key: TYPED_KEY },
    { archive_relative_path: "backups/../x.zip", recovery_key: TYPED_KEY },
    { archive_relative_path: ARCHIVE, recovery_key: "" },
    { archive_relative_path: ARCHIVE, recovery_key: "--- ---" },
    { archive_relative_path: ARCHIVE, recovery_key: "a".repeat(129) },
    { archive_relative_path: ARCHIVE, recovery_key: "abcd\n" },
    { archive_relative_path: ARCHIVE, recovery_key: TYPED_KEY, extra: true },
  ]) assert.equal(encryptionRequestFields(adopt, bad), null, JSON.stringify(bad));
  assert.deepEqual(encryptionRequestFields(importKeys, { archive_relative_path: ARCHIVE }), { archive_relative_path: ARCHIVE });
  assert.equal(encryptionRequestFields(importKeys, { archive_relative_path: ARCHIVE, recovery_key: TYPED_KEY }), null);
  assert.deepEqual(encryptionResult({ event: "data_home_encryption_adopted", protocol_version: 1, remainder_count: 2 }), { remainderCount: 2 });
  assert.deepEqual(encryptionResult({ event: "data_home_encryption_keys_imported", protocol_version: 1, imported_count: 0 }), { importedCount: 0 });
  assert.equal(encryptionResult({ event: "data_home_encryption_keys_imported", protocol_version: 1, imported_count: -1 }), null);
});
