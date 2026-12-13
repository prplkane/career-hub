"use strict";

const path = require("node:path");

const VAULT_EXPORT_FILENAME = /^career-vault-export(?:-\d{4}-\d{2}-\d{2})?\.chvault$/;
// Match the generated download names in materialwrite.savedFilename only.
const MATERIAL_EXPORT_FILENAME = /^[A-Za-z0-9_]{1,80}_(?:Cover_Letter_[A-Za-z0-9_]{1,80}|Resume_[A-Za-z0-9_]{1,80}_[A-Za-z0-9_]{1,80})\.(?:docx|pdf|txt)$/;

function observeVaultExportDownloads(session, ownedContents) {
  session.on("will-download", (_event, item, source) => {
    if (!source || source !== ownedContents()) return;
    const name = item.getFilename();
    if (!VAULT_EXPORT_FILENAME.test(name) && !MATERIAL_EXPORT_FILENAME.test(name)) return;
    const url = item.getURL();
    if (!url.startsWith(`blob:${new URL(source.getURL()).origin}/`)) return;

    const report = (status, filename = "") => {
      if (source === ownedContents()) {
        source.send("career-hub:vault-export:progress", { url, status, filename });
      }
    };
    item.once("done", (_event, state) => {
      if (state === "completed") report("saved", path.basename(item.getSavePath()));
      else report(state === "cancelled" ? "canceled" : "failed");
    });
    report("started");
  });
}

module.exports = { observeVaultExportDownloads };
