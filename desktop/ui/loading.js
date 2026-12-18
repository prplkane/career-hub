"use strict";

const params = new URLSearchParams(window.location.search);
const state = params.get("state") || "starting";
// Equipment-style label in the header: which job this screen is doing.
document.querySelector("#startup-mode").textContent = ({ backup: "BACKUP", encryption: "ENCRYPTION", restore: "RESTORE",
  error: "ATTENTION" })[state] || "STARTUP";
const errorCode = params.get("error_code") || "";
const message = document.querySelector("#startup-message");
const code = document.querySelector("#startup-code");
const retry = document.querySelector("#retry-startup");
const migrationPanel = document.querySelector("#migration-panel");
const reviewMigration = document.querySelector("#review-migration");
const migrationConfirmation = document.querySelector("#migration-confirmation");
const migrationSummary = document.querySelector("#migration-summary");
const applyMigration = document.querySelector("#apply-migration");
const recoveryPanel = document.querySelector("#recovery-panel");
const reviewRecovery = document.querySelector("#review-recovery");
const recoveryConfirmation = document.querySelector("#recovery-confirmation");
const recoverySummary = document.querySelector("#recovery-summary");
const recoveryNote = document.querySelector("#recovery-note");
const advanceRecovery = document.querySelector("#advance-recovery");
const offlineIndicator = document.querySelector("#offline-indicator");

if (state === "ready") {
  message.textContent = "The local service is ready. Opening Career Hub…";
} else if (state === "error") {
  const migrationRequired = errorCode === "DATA_HOME_MIGRATION_REQUIRED";
  const recoveryRequired = errorCode === "DATA_HOME_RECOVERY_REQUIRED";
  const permissionsUnsafe = errorCode === "DATA_HOME_PERMISSIONS_UNSAFE";
  const homeLocked = errorCode === "DATA_HOME_LOCKED";
  message.textContent = migrationRequired
    ? "This workspace was created by an earlier Career Hub build and needs a reviewed local update before it can open."
    : permissionsUnsafe
      ? "Career Hub stopped because the permissions or owner of your data folder changed, so other accounts on this PC might be able to read it. Nothing was changed or deleted. See “Repairing Data Home permissions” in the private data guide."
      : homeLocked
        ? "Career Hub could not unlock this Data Home with your Windows account. Keep the folder and backups intact. With a verified encrypted backup and its recovery key, you can restore into a fresh Data Home from Settings. See the private data guide for recovery steps."
        : "Career Hub’s local service did not start. Your data was not removed or reset.";
  code.textContent = errorCode;
  code.hidden = errorCode.length === 0;
  migrationPanel.hidden = !migrationRequired || !window.careerHubDesktop;
  recoveryPanel.hidden = true;
  retry.hidden = migrationRequired || !window.careerHubDesktop;

  if (
    recoveryRequired &&
    typeof window.careerHubDesktop?.getDataHomeRecoveryAvailability === "function"
  ) {
    void window.careerHubDesktop
      .getDataHomeRecoveryAvailability()
      .then((result) => {
        if (result?.available !== true) return;
        message.textContent =
          "Career Hub stopped before opening because a local save was interrupted.";
        recoveryPanel.hidden = false;
        retry.hidden = true;
      })
      .catch(() => {});
  }
}

retry.addEventListener("click", async () => {
  retry.disabled = true;
  message.textContent = "Retrying the private local service…";
  code.hidden = true;
  try {
    await window.careerHubDesktop.retryStartup();
  } catch (_error) {
    message.textContent = "Startup retry failed. You can retry again or close the app.";
    retry.disabled = false;
  }
});

function formatBytes(bytes) {
  if (!Number.isSafeInteger(bytes) || bytes <= 0) return "0 bytes";
  const units = ["bytes", "KB", "MB", "GB"];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  return `${value >= 10 || unit === 0 ? Math.round(value) : value.toFixed(1)} ${units[unit]}`;
}

reviewMigration.addEventListener("click", async () => {
  reviewMigration.disabled = true;
  message.textContent = "Checking the existing local document store…";
  code.hidden = true;
  try {
    const plan = await window.careerHubDesktop.planDataHomeMigration();
    const documentText =
      plan.documentCount === 0
        ? "No saved document files need conversion."
        : `${plan.documentCount} saved document${plan.documentCount === 1 ? "" : "s"} (${formatBytes(plan.totalCiphertextBytes)}) will be re-encrypted locally.`;
    migrationSummary.textContent = `Format ${plan.sourceFormatVersion} → ${plan.targetFormatVersion}. ${documentText}`;
    migrationConfirmation.hidden = false;
    reviewMigration.hidden = true;
    message.textContent = "The update plan is ready for your confirmation.";
  } catch (_error) {
    if (document.body.contains(reviewMigration)) {
      message.textContent =
        "Career Hub could not verify the update plan. No migration was applied.";
      reviewMigration.disabled = false;
      code.hidden = false;
    }
  }
});

applyMigration.addEventListener("click", async () => {
  applyMigration.disabled = true;
  message.textContent =
    "Creating a verified recovery copy and updating the local workspace…";
  try {
    await window.careerHubDesktop.applyDataHomeMigration();
    message.textContent = "Update complete. Opening Career Hub…";
  } catch (_error) {
    if (document.body.contains(applyMigration)) {
      message.textContent =
        "The workspace update did not complete. Career Hub retained recovery data and stopped safely.";
      applyMigration.disabled = false;
    }
  }
});

const recoveryStepLabels = Object.freeze({
  applied: "restore the applied status",
  assessment: "restore the saved assessment",
  ledger: "restore the application record",
  terminal: "finish and verify recovery",
});

let recoveryKind = null;
let dropOffered = false;
const restoreRecoveryConfirmation = document.querySelector("#restore-recovery-confirmation");
const restoreRecoveryConfirm = document.querySelector("#restore-recovery-confirm");
const dropLogConfirmation = document.querySelector("#drop-log-confirmation");
const dropLogConfirm = document.querySelector("#drop-log-confirm");
function recoveryConfirmed() {
  if (recoveryKind === "restore") return restoreRecoveryConfirm.checked;
  if (recoveryKind === "encryption") return restoreRecoveryConfirm.checked && (!dropOffered || dropLogConfirm.checked);
  return true;
}
for (const box of [restoreRecoveryConfirm, dropLogConfirm]) {
  box.addEventListener("change", () => { advanceRecovery.disabled = !recoveryConfirmed(); });
}
function renderRecoveryPlan(plan) {
  recoveryKind = plan.recoveryKind;
  dropOffered = plan.recoveryKind === "encryption" && plan.canDropOlderLogLines === true;
  restoreRecoveryConfirm.checked = false;
  restoreRecoveryConfirm.disabled = false;
  dropLogConfirm.checked = false;
  dropLogConfirm.disabled = false;
  restoreRecoveryConfirmation.hidden = !["restore", "encryption"].includes(plan.recoveryKind);
  dropLogConfirmation.hidden = !dropOffered;
  recoveryConfirmation.hidden = false;
  if (plan.recoveryKind === "encryption") {
    document.querySelector("#startup-title").textContent = "Finish encrypting your workspace";
    document.querySelector("#recovery-title").textContent = "Interrupted encryption";
    if (dropOffered) {
      recoverySummary.textContent = "The plain backup made just before encryption is missing.";
      recoveryNote.textContent = "Your intake log was too long to encrypt whole, so its older lines were kept only in that backup. " +
        "To keep them, close Career Hub, put the pre-encryption backup ZIP back in the backups folder and reopen the app. " +
        "Or finish now: everything else is encrypted as planned and the older log lines are lost.";
      advanceRecovery.textContent = "Finish without the older log lines";
    } else {
      recoverySummary.textContent = "Encrypting this workspace was interrupted.";
      recoveryNote.textContent = "Career Hub will continue from where it stopped, using the key saved on this PC. " +
        "Nothing is decrypted or deleted. This can take several minutes; keep the app open until the result is shown.";
      advanceRecovery.textContent = "Finish encryption";
    }
    advanceRecovery.hidden = false;
    advanceRecovery.disabled = true;
    return;
  }
  if (plan.recoveryKind === "restore") {
    document.querySelector("#startup-title").textContent = "Recover your workspace";
    document.querySelector("#recovery-title").textContent = "Interrupted backup restore";
    recoverySummary.textContent = "A backup restore was interrupted.";
    recoveryNote.textContent = "Roll back to the data held before that restore. Career Hub first validates the recovery record and retained files; it will not continue importing the archive. Conflicting or older recovery records require manual review. Keep the app open until the result is shown.";
    advanceRecovery.textContent = "Verify and roll back restore";
    advanceRecovery.hidden = false;
    advanceRecovery.disabled = true;
    return;
  }
  if (plan.recoveryKind === "email_credential") {
    recoverySummary.textContent = "An email connection change was interrupted.";
    recoveryNote.textContent = "Career Hub will check the saved connection and remove only its unused credential if needed. It will not read mail or create a new password. Copies or conflicting records require manual review.";
    advanceRecovery.textContent = "Recover email connection";
    advanceRecovery.hidden = false;
    advanceRecovery.disabled = false;
    return;
  }
  if (plan.disposition === "advance") {
    const label = recoveryStepLabels[plan.nextStep] || "continue recovery";
    recoverySummary.textContent = `Next verified step: ${label}.`;
    recoveryNote.textContent =
      "Only this one step will run. Career Hub will verify the result before offering another step.";
    advanceRecovery.textContent =
      plan.nextStep === "terminal" ? "Finish recovery" : "Continue one step";
    advanceRecovery.hidden = false;
    advanceRecovery.disabled = false;
    return;
  }
  advanceRecovery.hidden = true;
  if (plan.disposition === "schema_required") {
    recoverySummary.textContent = "A local data update is required first.";
    recoveryNote.textContent =
      "No recovery step was run. Update support must be completed before this application can be restored.";
    return;
  }
  recoverySummary.textContent = "Manual review is required.";
  recoveryNote.textContent =
    "The saved files and application record do not agree. Career Hub will not guess, delete, or overwrite them.";
}

reviewRecovery.addEventListener("click", async () => {
  reviewRecovery.disabled = true;
  message.textContent = "Checking the interrupted local save…";
  code.hidden = true;
  try {
    const plan = await window.careerHubDesktop.planDataHomeRecovery();
    renderRecoveryPlan(plan);
    reviewRecovery.hidden = true;
    message.textContent = "Recovery status is ready for review.";
  } catch (_error) {
    if (document.body.contains(reviewRecovery)) {
      message.textContent =
        "Career Hub could not verify the recovery state. No recovery step was run.";
      reviewRecovery.disabled = false;
      code.hidden = false;
    }
  }
});

advanceRecovery.addEventListener("click", async () => {
  if (!recoveryConfirmed()) return;
  advanceRecovery.disabled = true;
  restoreRecoveryConfirm.disabled = true;
  dropLogConfirm.disabled = true;
  message.textContent = recoveryKind === "restore" ? "Validating and rolling back the interrupted restore…"
    : recoveryKind === "encryption" ? "Encrypting the rest of your workspace…" : "Completing one verified recovery step…";
  const request = recoveryKind === "restore" ? { confirmWritersStopped: true }
    : recoveryKind === "encryption" ? { confirmWritersStopped: true, ...(dropOffered ? { confirmDropOlderLogLines: true } : {}) }
      : undefined;
  try {
    const result = await window.careerHubDesktop.advanceDataHomeRecovery(request);
    if (result.settled) {
      message.textContent = "Recovery complete. Opening Career Hub…";
      advanceRecovery.hidden = true;
      return;
    }
    if (result.recoveryKind === "restore") {
      message.textContent = "Restore recovery did not finish cleanly.";
      recoverySummary.textContent = result.facts?.complete && result.facts?.journalRemoval === "removed"
        ? "Rollback was committed, but clean completion was not confirmed."
        : "Rollback is not confirmed. Some files may already have moved.";
      recoveryNote.textContent = (result.facts?.complete
        ? "Do not repeat rollback to clean temporary files. Some validation copies may remain. " : "Keep all retained files. ") +
        "No automatic retry or restart was made. Retry startup to inspect the current state; do not repeat the previous confirmation.";
      if (result.errorCode === "BACKUP_RESTORE_LEGACY_RECOVERY_REQUIRED") {
        message.textContent = "An older restore needs manual recovery.";
        recoverySummary.textContent = "This attempt did not move data or remove the recovery record.";
        recoveryNote.textContent = "This record uses the older Python format and cannot be adopted by the new runtime. Close Career Hub and keep the original workspace and all recovery files. Use the legacy recovery instructions before upgrading; retrying here cannot repair this record.";
      }
      code.textContent = result.errorCode;
      code.hidden = false;
      restoreRecoveryConfirmation.hidden = true;
      advanceRecovery.hidden = true;
      retry.hidden = false;
      retry.disabled = false;
      return;
    }
    if (result.recoveryKind === "encryption") {
      code.textContent = result.errorCode;
      code.hidden = !result.errorCode;
      if (result.plan?.canDropOlderLogLines) {
        renderRecoveryPlan(result.plan);
        message.textContent = "Encryption stopped before changing anything else. Choose how to continue.";
        return;
      }
      message.textContent = "Encryption did not finish.";
      recoverySummary.textContent = "Your workspace is partly encrypted. Nothing was deleted.";
      recoveryNote.textContent = "No automatic retry was made. Retry startup to check the current state; Career Hub will offer to finish again.";
      restoreRecoveryConfirmation.hidden = true;
      dropLogConfirmation.hidden = true;
      advanceRecovery.hidden = true;
      retry.hidden = false;
      retry.disabled = false;
      return;
    }
    if (result.recoveryKind === "email_credential") {
      message.textContent = "Email recovery could not be confirmed.";
      recoverySummary.textContent = result.facts?.cleanupConfirmed
        ? "Credential cleanup was verified. Workspace recovery is not confirmed."
        : "Credential cleanup is not confirmed. Some changes may have completed.";
      recoveryNote.textContent = result.facts?.intentRemoved
        ? "The recovery record was removed, but the operation did not finish cleanly. Retry startup to inspect the current state; do not repeat the previous action."
        : "No automatic retry was made. Retry startup to inspect the current state. If it remains unavailable, close and reopen Career Hub.";
      if (["EMAIL_CREDENTIAL_INTENT_INVALID", "EMAIL_CREDENTIAL_INTENT_SCOPE_CHANGED",
        "EMAIL_CREDENTIAL_INTENT_HOME_CHANGED", "EMAIL_CREDENTIAL_HOME_CHANGED"].includes(result.errorCode)) {
        recoveryNote.textContent = "This recovery record could not be verified for the current workspace. Keep the workspace for manual recovery; repeating this action cannot repair the record.";
      }
      code.textContent = result.errorCode;
      code.hidden = false;
      advanceRecovery.hidden = true;
      retry.hidden = false;
      retry.disabled = false;
      return;
    }
    renderRecoveryPlan(result.plan);
    message.textContent = "Step complete. Review the next step before continuing.";
  } catch (_error) {
    if (document.body.contains(advanceRecovery)) {
      message.textContent =
        "Recovery completion could not be confirmed. Do not repeat the previous action; retry startup to inspect the current state.";
      advanceRecovery.hidden = true;
      restoreRecoveryConfirmation.hidden = true;
      dropLogConfirmation.hidden = true;
      retry.hidden = false;
      retry.disabled = false;
    }
  }
});

function updateConnectivity() {
  offlineIndicator.hidden = navigator.onLine;
}

window.addEventListener("offline", updateConnectivity);
window.addEventListener("online", updateConnectivity);
updateConnectivity();

if (state === "backup") {
  document.querySelector("#startup-title").textContent = "Local backup";
  const panel = document.querySelector("#backup-panel");
  const detail = document.querySelector("#backup-detail");
  const archivePath = document.querySelector("#backup-path");
  const progress = document.querySelector("#backup-progress");
  const returnButton = document.querySelector("#backup-return");
  const bridge = window.careerHubDesktop?.backups;
  panel.hidden = false;
  message.textContent = "Reading backup status…";
  let current = null;
  function renderBackup(next) {
    if (!next || !["idle", "running", "complete", "error"].includes(next.phase) ||
        !Number.isSafeInteger(next.revision) || (current && next.revision < current.revision) ||
        (current && next.revision === current.revision && current.phase !== "running" && next.phase === "running")) return;
    current = next;
    const running = next.phase === "running";
    const published = next.backup?.archivePublication === "published";
    panel.setAttribute("aria-busy", String(running));
    progress.hidden = !running;
    message.textContent = running ? "Stopping the local service, copying and verifying your data, then restarting…"
      : published ? next.phase === "complete" ? "Verified backup saved." : "Backup was published; check the result."
      : next.phase === "idle" ? "No backup has been started in this app session."
      : next.backup?.archivePublication === "unknown" ? "Backup outcome is not confirmed."
      : "Backup was not published.";
    detail.textContent = running ? "Keep Career Hub open. This can take several minutes; no percentage estimate is available."
      : next.phase === "complete" ? "The temporary working copy was removed. The local service is ready. You can return to your workspace."
      : next.phase === "idle" ? "Open Settings in your workspace to create a backup."
      : (next.backup?.snapshotCleanup?.status === "incomplete"
        ? "Temporary-copy cleanup did not finish cleanly. Keep the saved ZIP; do not repeat the backup to retry cleanup. "
        : "No automatic retry was made. Some files may have been retained. ") +
        (next.backendRestarted ? "The local service restarted." : "Return to inspect startup before trying another backup.");
    archivePath.textContent = published ? next.backup.archiveRelativePath : "";
    archivePath.hidden = !published;
    code.textContent = [...new Set([next.backup?.errorCode, next.errorCode, next.restartErrorCode].filter(Boolean))].join(" · ");
    code.hidden = !code.textContent;
    returnButton.hidden = next.canReturn !== true;
    returnButton.disabled = false;
  }
  function unavailable() {
    message.textContent = "Backup status could not be read. Do not start another backup.";
    detail.textContent = "The operation may still be running. Wait for a status update. If it remains unavailable, close and reopen Career Hub and inspect retained files before repeating the backup.";
    progress.hidden = true;
  }
  if (bridge) {
    const unsubscribe = bridge.onState(renderBackup);
    if (typeof unsubscribe === "function") window.addEventListener("beforeunload", unsubscribe, { once: true });
    void bridge.getState().then(renderBackup).catch(unavailable);
    returnButton.addEventListener("click", async () => {
      returnButton.disabled = true;
      try { await bridge.returnToApp(); } catch (_error) {
        detail.textContent = "Career Hub could not reopen the workspace. Close and reopen the app to inspect startup; do not repeat the backup.";
        returnButton.disabled = false;
      }
    });
  } else unavailable();
}

if (state === "encryption") {
  document.querySelector("#startup-title").textContent = "Encrypt your workspace";
  const panel = document.querySelector("#encryption-panel");
  const detail = document.querySelector("#encryption-detail");
  const progress = document.querySelector("#encryption-progress");
  const keyPanel = document.querySelector("#encryption-key-panel");
  const keyText = document.querySelector("#encryption-key");
  const saved = document.querySelector("#encryption-key-saved");
  const confirmButton = document.querySelector("#encryption-confirm");
  const cancelButton = document.querySelector("#encryption-cancel");
  const returnButton = document.querySelector("#encryption-return");
  const bridge = window.careerHubDesktop?.encryption;
  const phases = ["idle", "preparing", "key", "migrating", "listing", "review", "removing", "restarting", "complete", "error",
    "entering", "confirming", "adopting", "importing", "restoring"];
  const adoptPanel = document.querySelector("#adopt-key-panel");
  const adoptInput = document.querySelector("#adopt-key-input");
  const adoptError = document.querySelector("#adopt-key-error");
  const adoptSubmit = document.querySelector("#adopt-submit");
  const adoptCancel = document.querySelector("#adopt-cancel");
  const adoptEntry = document.querySelector("#adopt-key-entry");
  const adoptReplace = document.querySelector("#adopt-replace");
  // A continued restore needs only the replace confirmation, not the key.
  let adoptNeedsKey = true;
  function adoptReady() {
    return adoptReplace.checked && (!adoptNeedsKey || /[0-9A-Za-z]/.test(adoptInput.value));
  }
  // Why the key was not accepted; the owner may type it again.
  const adoptRetype = Object.freeze({
    ENCRYPTION_RECOVERY_KEY_MALFORMED: "That is not a complete recovery key. It has nine groups of four letters and digits; check each group.",
    ENCRYPTION_RECOVERY_KEY_INCORRECT: "This key does not open the backup. Check it against your saved copy, or choose the backup it belongs to.",
  });
  // Why a restore from another PC stopped before this workspace changed.
  const adoptRefusals = Object.freeze({
    ENCRYPTION_ADOPT_HOME_NOT_FRESH: "This workspace already has data or a key of its own. Restoring from another PC needs a new, empty workspace.",
    ENCRYPTION_ADOPT_CHANNEL_MISMATCH: "This backup comes from the other edition of Career Hub (Dev or Stable). Restore it there.",
    ENCRYPTION_ARCHIVE_PLAIN: "This backup is not encrypted. Use “Restore local backup” in Settings instead.",
    ENCRYPTION_ARCHIVE_UNAVAILABLE: "The backup could not be opened. Check it is still in the backups folder.",
    ENCRYPTION_ARCHIVE_INVALID: "The backup is damaged or incomplete. Copy it again from your other PC.",
    ENCRYPTION_ARCHIVE_MISMATCH: "This backup does not belong to this workspace.",
    ENCRYPTION_CREDENTIAL_CONFLICT: "This Windows account already holds a different key for this workspace, so nothing was replaced.",
  });
  const remaindersPanel = document.querySelector("#remainders-panel");
  const remaindersList = document.querySelector("#remainders-list");
  const backupNote = document.querySelector("#remainders-backup-note");
  const selectAll = document.querySelector("#remainders-select-all");
  const deletionConfirm = document.querySelector("#remainders-confirm");
  const deleteButton = document.querySelector("#remainders-delete");
  const doneButton = document.querySelector("#remainders-done");
  const kindLabels = Object.freeze({
    archive: "Plain backup ZIP",
    unrecognised_archive: "Backup ZIP Career Hub cannot read",
    restore_copy: "Data kept from an earlier restore",
    document_copy: "Documents kept from a document update",
    staging: "Unfinished working copy",
    other: "Other plain file",
  });
  let listing = null, listingStep = -1;
  panel.hidden = false;
  message.textContent = "Reading encryption status…";
  let current = null, keyRequested = false;
  function hideKey() {
    keyText.replaceChildren();
    keyPanel.hidden = true;
  }
  async function showKey() {
    if (keyRequested) return;
    keyRequested = true;
    try {
      const key = await bridge.takeKey();
      if (current?.phase !== "key") return;
      // Three rows of three groups, the way it is easiest to copy down.
      keyText.replaceChildren(...key.recoveryKey.split("-").map((group) => {
        const cell = document.createElement("span");
        cell.textContent = group;
        return cell;
      }));
      saved.checked = false;
      confirmButton.disabled = true;
      keyPanel.hidden = false;
      message.textContent = "Save your recovery key before Career Hub encrypts anything.";
      detail.textContent = "";
    } catch (_error) {
      // Shown once: after a reload the key cannot be shown again.
      message.textContent = "The recovery key can’t be shown again.";
      detail.textContent = "Nothing has been encrypted yet. Cancel and start again from Settings to get a new key.";
      keyText.replaceChildren();
      keyPanel.hidden = false;
      document.querySelector("#encryption-key-confirmation").hidden = true;
      keyText.hidden = true;
      confirmButton.hidden = true;
    }
  }
  function formatSize(bytes) {
    if (!Number.isSafeInteger(bytes) || bytes < 1024) return `${bytes} bytes`;
    const units = ["KB", "MB", "GB"];
    let value = bytes / 1024, unit = 0;
    while (value >= 1024 && unit < units.length - 1) { value /= 1024; unit += 1; }
    return `${value >= 10 ? Math.round(value) : value.toFixed(1)} ${units[unit]}`;
  }
  function chosen() {
    return [...remaindersList.querySelectorAll("input[type=checkbox]:checked")].map((box) => box.value);
  }
  function updateDeleteButton() {
    deleteButton.disabled = !listing || listing.encryptedBackupCount < 1 || chosen().length === 0 || !deletionConfirm.checked;
  }
  function hideRemainders() {
    remaindersList.replaceChildren();
    remaindersPanel.hidden = true;
    listing = null;
  }
  async function showRemainders(step) {
    if (listingStep === step) return;
    listingStep = step;
    try {
      const taken = await bridge.takeRemainders();
      if (current?.phase !== "review" || current.step !== step) return;
      listing = taken;
    } catch (_error) {
      message.textContent = "The list could not be read. Choose Done and try again from Settings.";
      return;
    }
    remaindersList.replaceChildren(...listing.remainders.map((item) => {
      const row = document.createElement("li");
      const label = document.createElement("label");
      label.className = "remainders-check";
      const box = document.createElement("input");
      box.type = "checkbox";
      box.value = item.fingerprint;
      box.disabled = listing.encryptedBackupCount < 1;
      box.addEventListener("change", updateDeleteButton);
      const text = document.createElement("span");
      const title = document.createElement("strong");
      title.textContent = kindLabels[item.kind] || "Plain copy";
      const where = document.createElement("code");
      where.textContent = item.path || "(location not shown)";
      const facts = document.createElement("small");
      facts.textContent = `${item.files} file${item.files === 1 ? "" : "s"} · ${formatSize(item.bytes)}` +
        (item.olderLogLines ? " · holds intake log lines kept nowhere else" : "");
      text.append(title, where, facts);
      label.append(box, text);
      row.append(label);
      return row;
    }));
    const none = listing.remainders.length === 0;
    message.textContent = none ? "No plain copies are left in this workspace." : `Plain copies left behind: ${listing.remainders.length} (${formatSize(listing.remainderBytes)}).`;
    const removal = current.removal;
    detail.textContent = removal
      ? `Deleted ${removal.removed} of ${removal.requested}.` + (removal.notRemoved > 0 ? " The rest were kept: they changed or could not be removed." : "")
      : none ? "" : "They were made before encryption and are not encrypted. Delete the ones you no longer need.";
    code.textContent = removal?.errorCode || "";
    code.hidden = !code.textContent;
    backupNote.hidden = none || listing.encryptedBackupCount > 0;
    selectAll.checked = false;
    selectAll.disabled = none || listing.encryptedBackupCount < 1;
    document.querySelector("#remainders-select-all-label").hidden = none;
    document.querySelector("#remainders-confirm-label").hidden = none;
    remaindersList.hidden = none;
    document.querySelector("#encryption-heading").textContent = none ? "Nothing left to delete" : "Choose what to delete";
    deletionConfirm.checked = false;
    deleteButton.hidden = none;
    doneButton.disabled = false;
    remaindersPanel.hidden = false;
    updateDeleteButton();
  }
  function hideAdopt() {
    adoptInput.value = "";
    adoptPanel.hidden = true;
  }
  function showAdopt(errorCode, needsKey) {
    const wasHidden = adoptPanel.hidden;
    adoptNeedsKey = needsKey;
    adoptPanel.hidden = false;
    adoptEntry.hidden = !needsKey;
    adoptError.textContent = adoptRetype[errorCode] || "";
    adoptError.hidden = !adoptError.textContent;
    adoptInput.disabled = false;
    adoptReplace.disabled = false;
    adoptCancel.disabled = false;
    adoptSubmit.textContent = needsKey ? "Restore backup" : "Continue restore";
    adoptSubmit.disabled = !adoptReady();
    message.textContent = needsKey ? "Enter your recovery key." : "Continue the restore with this backup.";
    detail.textContent = "";
    if (needsKey && (wasHidden || errorCode)) adoptInput.focus();
  }
  function renderAdopt(next) {
    document.querySelector("#startup-title").textContent = "Restore from another PC";
    document.querySelector("#startup-mode").textContent = "RESTORE";
    document.querySelector("#encryption-heading").textContent = "Restore status";
    if (next.phase === "entering" || next.phase === "confirming") {
      // The form explains a refused key in words; the code adds nothing.
      code.hidden = true;
      showAdopt(next.errorCode, next.phase === "entering");
      return;
    }
    hideAdopt();
    const text = {
      preparing: ["Stopping the local service…", ""],
      adopting: ["Opening the backup with your key and setting up this workspace for it…",
        "Career Hub saves a plain backup of this workspace, then encrypts it under the backup’s key. Keep the app open."],
      importing: ["Storing the keys for your documents on this PC…", ""],
      restarting: ["Starting the local service on the encrypted workspace…", ""],
      restoring: ["Restoring your backup…", "Every file is checked before it replaces this workspace’s data. This can take several minutes."],
    }[next.phase];
    if (text) {
      [message.textContent, detail.textContent] = text;
    } else if (next.phase === "complete") {
      message.textContent = "Your workspace is restored.";
      detail.textContent = "It is encrypted, and this Windows account opens it without the recovery key. Keep your recovery key: you need it for any other PC.";
    } else if (next.errorCode === "DESKTOP_ENCRYPTION_CANCELLED") {
      message.textContent = "Restore cancelled.";
      detail.textContent = "This workspace was not changed.";
    } else if (adoptRefusals[next.errorCode]) {
      message.textContent = "The backup was not restored.";
      detail.textContent = adoptRefusals[next.errorCode];
    } else {
      message.textContent = next.migrated ? "The workspace is ready for this backup, but the restore did not finish." : "The backup was not restored.";
      detail.textContent = "Return to Career Hub and start “Restore from another PC” again with the same backup. It continues from where it stopped.";
    }
  }
  function render(next) {
    if (!next || !phases.includes(next.phase) || !Number.isSafeInteger(next.revision) || !Number.isSafeInteger(next.step) ||
        (current && (next.revision < current.revision || (next.revision === current.revision && next.step <= current.step)))) return;
    current = next;
    if (next.mode === "review") {
      document.querySelector("#startup-title").textContent = "Plain copies left behind";
      document.querySelector("#encryption-heading").textContent = "Choose what to delete";
    }
    const working = ["preparing", "migrating", "listing", "removing", "restarting", "adopting", "importing", "restoring"].includes(next.phase);
    panel.setAttribute("aria-busy", String(working));
    progress.hidden = !working;
    returnButton.hidden = next.canReturn !== true;
    returnButton.disabled = false;
    code.textContent = [...new Set([next.errorCode, next.restartErrorCode].filter((value) => value && value !== "DESKTOP_ENCRYPTION_CANCELLED"))].join(" · ");
    code.hidden = !code.textContent;
    if (next.mode === "adopt") {
      hideKey();
      hideRemainders();
      renderAdopt(next);
      return;
    }
    hideAdopt();
    if (next.phase === "key") {
      void showKey();
      return;
    }
    hideKey();
    if (next.phase === "review") {
      void showRemainders(next.step);
      return;
    }
    hideRemainders();
    if (next.phase === "listing") {
      message.textContent = "Stopping the local service and looking for plain copies…";
      detail.textContent = "";
      return;
    }
    if (next.phase === "removing") {
      message.textContent = "Deleting the selected copies…";
      detail.textContent = "Keep Career Hub open.";
      return;
    }
    if (next.mode === "review" && next.phase === "complete") {
      message.textContent = "Done.";
      detail.textContent = next.backendRestarted ? "The local service is ready." : "Return to check startup.";
      return;
    }
    if (next.mode === "review" && next.phase === "error") {
      message.textContent = "The review did not finish.";
      detail.textContent = (next.removal ? `Deleted ${next.removal.removed} of ${next.removal.requested} before it stopped. ` : "Nothing was deleted. ") +
        "Return to Career Hub and open the review again from Settings.";
      return;
    }
    if (next.phase === "preparing") {
      message.textContent = "Stopping the local service and creating your vault key…";
      detail.textContent = "Nothing is encrypted until you confirm that you saved your recovery key.";
    } else if (next.phase === "migrating") {
      message.textContent = "Encrypting your workspace…";
      detail.textContent = "Career Hub first verifies a plain backup, then encrypts and checks the managed career files and database. This can take several minutes. Keep the app open while it works.";
    } else if (next.phase === "restarting") {
      message.textContent = "Restarting the local service…";
      detail.textContent = "";
    } else if (next.phase === "complete") {
      message.textContent = "Your workspace is encrypted.";
      detail.textContent = "Create a verified encrypted backup in Settings and keep a copy outside this PC. " + (next.remainderCount > 0
        ? `Review the retained plain copies (${next.remainderCount}) after the backup is verified. `
        : "") + (next.backendRestarted ? "The local service is ready." : "Return to check startup.");
    } else if (next.phase === "error") {
      const cancelled = next.errorCode === "DESKTOP_ENCRYPTION_CANCELLED";
      message.textContent = cancelled ? "Encryption cancelled." : next.migrated ? "Encryption finished, but the local service did not restart." : "Encryption did not finish.";
      detail.textContent = cancelled
        ? "Career data is unchanged. Starting encryption again prepares a new recovery key."
        : "Keep your pre-encryption backup. Return to Career Hub to inspect startup recovery if encryption was interrupted.";
    } else {
      message.textContent = "No encryption has been started in this app session.";
      detail.textContent = "Open Settings in your workspace to encrypt it.";
    }
  }
  function unavailable() {
    message.textContent = "Encryption status could not be read. Do not start encryption again.";
    detail.textContent = "The operation may still be running. Wait for a status update. If it remains unavailable, close and reopen Career Hub.";
    progress.hidden = true;
  }
  if (bridge) {
    const unsubscribe = bridge.onState(render);
    window.addEventListener("beforeunload", () => {
      keyText.replaceChildren();
      adoptInput.value = "";
      if (typeof unsubscribe === "function") unsubscribe();
    }, { once: true });
    void bridge.getState().then(render).catch(unavailable);
    saved.addEventListener("change", () => { confirmButton.disabled = !saved.checked; });
    adoptInput.addEventListener("input", () => { adoptSubmit.disabled = !adoptReady(); });
    adoptReplace.addEventListener("change", () => { adoptSubmit.disabled = !adoptReady(); });
    async function submitAdoptKey() {
      if (adoptSubmit.disabled || !adoptReady()) return;
      const recoveryKey = adoptNeedsKey ? adoptInput.value.trim() : null;
      adoptSubmit.disabled = true;
      adoptCancel.disabled = true;
      adoptInput.disabled = true;
      adoptReplace.disabled = true;
      // The key leaves the page only in this request.
      adoptInput.value = "";
      if (recoveryKey !== null && !/^[0-9A-Za-z \-]{1,128}$/.test(recoveryKey)) {
        showAdopt("ENCRYPTION_RECOVERY_KEY_MALFORMED", true);
        return;
      }
      const request = recoveryKey === null ? { confirmReplace: true } : { recoveryKey, confirmReplace: true };
      try { await bridge.submitKey(request); } catch (_error) {
        message.textContent = "The key could not be checked. Close and reopen Career Hub.";
      }
    }
    adoptSubmit.addEventListener("click", () => { void submitAdoptKey(); });
    adoptInput.addEventListener("keydown", (event) => {
      if (event.key === "Enter") { event.preventDefault(); void submitAdoptKey(); }
    });
    adoptCancel.addEventListener("click", async () => {
      adoptSubmit.disabled = true;
      adoptCancel.disabled = true;
      hideAdopt();
      try { await bridge.cancelAdopt(); } catch (_error) {
        message.textContent = "Cancelling could not be confirmed. Close and reopen Career Hub.";
      }
    });
    deletionConfirm.addEventListener("change", updateDeleteButton);
    selectAll.addEventListener("change", () => {
      for (const box of remaindersList.querySelectorAll("input[type=checkbox]")) box.checked = selectAll.checked && !box.disabled;
      updateDeleteButton();
    });
    deleteButton.addEventListener("click", async () => {
      const fingerprints = chosen();
      if (fingerprints.length === 0 || !deletionConfirm.checked) return;
      deleteButton.disabled = true;
      doneButton.disabled = true;
      try { await bridge.remove({ confirmPermanentDeletion: true, fingerprints }); } catch (_error) {
        message.textContent = "Deleting could not be started. Choose Done and check again from Settings.";
        doneButton.disabled = false;
      }
    });
    doneButton.addEventListener("click", async () => {
      doneButton.disabled = true;
      deleteButton.disabled = true;
      try { await bridge.finishReview(); } catch (_error) {
        message.textContent = "Career Hub could not finish. Close and reopen the app.";
      }
    });
    confirmButton.addEventListener("click", async () => {
      if (!saved.checked) return;
      confirmButton.disabled = true;
      cancelButton.disabled = true;
      hideKey();
      try { await bridge.confirm({ recoveryKeySaved: true }); } catch (_error) {
        message.textContent = "Encryption could not be started. Return to Career Hub to check startup; do not repeat the request.";
      }
    });
    cancelButton.addEventListener("click", async () => {
      confirmButton.disabled = true;
      cancelButton.disabled = true;
      hideKey();
      try { await bridge.cancel(); } catch (_error) {
        message.textContent = "Cancelling could not be confirmed. Close and reopen Career Hub.";
      }
    });
    returnButton.addEventListener("click", async () => {
      returnButton.disabled = true;
      try { await bridge.returnToApp(); } catch (_error) {
        detail.textContent = "Career Hub could not reopen the workspace. Close and reopen the app.";
        returnButton.disabled = false;
      }
    });
  } else unavailable();
}

if (state === "restore") {
  document.querySelector("#startup-title").textContent = "Restore local backup";
  const panel = document.querySelector("#restore-panel"), detail = document.querySelector("#restore-detail");
  const archive = document.querySelector("#restore-path"), progress = document.querySelector("#restore-progress");
  const returnButton = document.querySelector("#restore-return"), bridge = window.careerHubDesktop?.restores;
  panel.hidden = false;
  message.textContent = "Reading restore status…";
  let current = null;
  function renderRestore(next) {
    if (!next || !["idle", "selecting", "ready", "running", "complete", "error"].includes(next.phase) ||
        !Number.isSafeInteger(next.revision) || current && (next.revision < current.revision ||
        next.revision === current.revision && ["complete", "error"].includes(current.phase) && next.phase === "running")) return;
    current = next;
    const running = next.phase === "running";
    const committed = next.restore?.complete === true && next.restore?.journalRemoval === "removed";
    panel.setAttribute("aria-busy", String(running));
    progress.hidden = !running;
    message.textContent = running ? "Stopping the local service, verifying the archive and restoring its data…"
      : next.phase === "complete" ? "Restore verified."
      : next.phase === "error" ? committed ? "Restore committed, but the operation needs attention." : "Restore completion is not confirmed."
      : "No restore is running in this app session.";
    detail.textContent = running ? "Keep Career Hub open. Validation can take several minutes; no percentage estimate is available."
      : next.phase === "complete" ? "The local service restarted. Temporary validation copies were removed; previous data remains in recovery history."
      : next.phase === "error" ? (committed ? "Do not repeat restore to clean temporary files. Some validation copies may remain. " : "") +
        "No automatic retry was made. Keep all recovery files; inspect startup before taking another action."
      : "Choose a local archive from Settings before confirming restoration.";
    archive.textContent = next.restore?.recoveryRelativePath || next.archiveRelativePath || "";
    archive.hidden = !archive.textContent;
    code.textContent = [...new Set([next.restore?.errorCode, next.errorCode, next.restartErrorCode].filter(Boolean))].join(" · ");
    code.hidden = !code.textContent;
    returnButton.textContent = next.backendRestarted ? "Return to Career Hub" : "Inspect startup";
    returnButton.hidden = next.canReturn !== true;
    returnButton.disabled = false;
  }
  function unavailable() {
    message.textContent = "Restore status could not be read. Do not repeat the request.";
    detail.textContent = "The operation may still be running. Keep retained files and wait for a status update; if none arrives, close and reopen Career Hub to inspect recovery.";
    progress.hidden = true;
  }
  if (bridge) {
    const unsubscribe = bridge.onState(renderRestore);
    if (typeof unsubscribe === "function") window.addEventListener("beforeunload", unsubscribe, { once: true });
    void bridge.getState().then(renderRestore).catch(unavailable);
    returnButton.addEventListener("click", async () => {
      returnButton.disabled = true;
      try { await bridge.returnToApp(); } catch (_error) {
        detail.textContent = "Startup inspection could not be opened. Close and reopen the app; do not repeat the restore request.";
        returnButton.disabled = false;
      }
    });
  } else unavailable();
}
