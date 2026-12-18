"use strict";

const assert = require("node:assert/strict");
const { EventEmitter } = require("node:events");
const path = require("node:path");
const test = require("node:test");
const { observeVaultExportDownloads } = require("../src/vault_export_download");

function fixture() {
  const session = new EventEmitter();
  const messages = [];
  const source = {
    getURL: () => "http://127.0.0.1:54123/#profile",
    send: (channel, payload) => {
      assert.equal(channel, "career-hub:vault-export:progress");
      messages.push(payload);
    },
  };
  const url = "blob:http://127.0.0.1:54123/synthetic-id";
  const item = Object.assign(new EventEmitter(), {
    getURL: () => url,
    getFilename: () => "career-vault-export-2026-11-24.chvault",
    getSavePath: () => path.join("private", "Renamed copy.chvault"),
  });
  let owned = source;
  observeVaultExportDownloads(session, () => owned);
  return { session, source, item, url, messages, leave: () => { owned = null; } };
}

test("Vault export reports Windows completion, cancellation and interruption", () => {
  for (const [state, status] of [["completed", "saved"], ["cancelled", "canceled"], ["interrupted", "failed"]]) {
    const { session, source, item, url, messages } = fixture();
    session.emit("will-download", {}, item, source);
    assert.deepEqual(messages, [{ url, status: "started", filename: "" }]);
    item.emit("done", {}, state);
    assert.deepEqual(messages[1], { url, status, filename: status === "saved" ? "Renamed copy.chvault" : "" });
  }
});

test("resume and letter downloads report the chosen basename only after completion", () => {
  for (const kind of ["Resume_First_Labs_Data_Analyst", "Cover_Letter_Other_Works"]) {
    for (const ext of ["txt", "pdf", "docx"]) {
      const { session, source, item, url, messages } = fixture();
      item.getFilename = () => "Synthetic_Reviewer_" + kind + "." + ext;
      item.getSavePath = () => path.join("private", "Selected." + ext);
      session.emit("will-download", {}, item, source);
      assert.deepEqual(messages, [{ url, status: "started", filename: "" }]);
      item.emit("done", {}, "completed");
      assert.deepEqual(messages.at(-1), { url, status: "saved", filename: "Selected." + ext });
    }
  }
});

test("Vault export observations belong only to the current app window and its own export blob", () => {
  const { session, source, item, url, messages, leave } = fixture();
  session.emit("will-download", {}, item, { ...source });
  item.getURL = () => "blob:http://127.0.0.1:12345/other";
  session.emit("will-download", {}, item, source);
  item.getURL = () => url;
  item.getFilename = () => "another-download.txt";
  session.emit("will-download", {}, item, source);
  assert.deepEqual(messages, []);
  item.getFilename = () => "career-vault-export.chvault";
  session.emit("will-download", {}, item, source);
  leave();
  item.emit("done", {}, "completed");
  assert.equal(messages.length, 1);
});
