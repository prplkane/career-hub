// Settings entry for encrypting a plain Data Home. The workspace's own runtime
// facts say whether it is plain or already encrypted; the desktop host says
// whether it can run encryption now. The whole flow runs on the desktop's own
// startup page, which is the only place the recovery key is shown.
export function initDesktopEncryption(api) {
  const bridge = window.careerHubDesktop?.encryption;
  const root = document.querySelector("#desktop-encryption-settings");
  if (!bridge || !root || typeof api?.getRuntimeInfo !== "function") return;
  const summary = root.querySelector("#desktop-encryption-summary");
  const controls = root.querySelector("#desktop-encryption-controls");
  const confirm = root.querySelector("#desktop-encryption-confirm");
  const start = root.querySelector("#desktop-encryption-start");
  const status = root.querySelector("#desktop-encryption-status");
  const errorCode = root.querySelector("#desktop-encryption-error");
  let current = null, homeEncryption = null, pending = false;

  function render(state) {
    if (state !== undefined) {
      if (!state || typeof state.available !== "boolean" || typeof state.canStart !== "boolean" ||
          !Number.isSafeInteger(state.revision) || (current && state.revision < current.revision)) return;
      current = state;
    }
    if (!current || !["plain", "encrypted"].includes(homeEncryption)) {
      root.hidden = true;
      return;
    }
    root.hidden = !current.available;
    if (homeEncryption === "encrypted") {
      summary.textContent = "This Data Home is encrypted at rest. Its key is kept in Windows Credential Manager; your recovery key opens it anywhere else.";
      controls.hidden = true;
      return;
    }
    controls.hidden = false;
    start.disabled = pending || !current.canStart || !confirm.checked;
    confirm.disabled = pending;
    root.setAttribute("aria-busy", String(pending));
    status.textContent = current.phase === "error" && current.errorCode === "DESKTOP_ENCRYPTION_CANCELLED"
      ? "Encryption was cancelled; nothing changed. You can start again."
      : current.phase === "error" ? "The last encryption attempt did not finish. See the code below."
        : "Save your work before starting. You will need somewhere safe to keep the recovery key.";
    errorCode.textContent = current.phase === "error" && current.errorCode !== "DESKTOP_ENCRYPTION_CANCELLED"
      ? [...new Set([current.errorCode, current.restartErrorCode].filter(Boolean))].join(" · ") : "";
    errorCode.hidden = !errorCode.textContent;
  }

  confirm.addEventListener("change", () => render());
  start.addEventListener("click", async () => {
    if (pending || !current?.canStart || !confirm.checked || homeEncryption !== "plain") return;
    pending = true;
    render();
    status.textContent = "Opening the encryption screen…";
    try {
      await bridge.start({ confirmWritersStopped: true });
    } catch (_error) {
      // Navigation may destroy this invocation after the host accepted it.
      status.textContent = "Encryption request could not be confirmed. Check the desktop screen; do not repeat the request.";
    } finally {
      pending = false;
      confirm.checked = false;
      start.disabled = true;
      root.setAttribute("aria-busy", "false");
    }
  });
  const unsubscribe = bridge.onState(render);
  if (typeof unsubscribe === "function") window.addEventListener("beforeunload", unsubscribe, { once: true });
  void Promise.all([bridge.getState(), api.getRuntimeInfo()]).then(([state, runtime]) => {
    homeEncryption = runtime?.data_home_encryption;
    render(state);
  }).catch(() => {
    // An absent host or unreadable runtime facts must not offer the action.
    root.hidden = true;
  });
}
