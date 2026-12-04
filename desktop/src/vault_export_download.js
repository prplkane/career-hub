"use strict";

const path = require("node:path");

const VAULT_EXPORT_FILENAME = /^career-vault-export(?:-\d{4}-\d{2}-\d{2})?\.chvault$/;

function observeVaultExportDownloads(session, ownedContents) {
  session.on("will-download", (_event, item, source) => {
    if (!source || source !== ownedContents() || !VAULT_EXPORT_FILENAME.test(item.getFilename())) return;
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
