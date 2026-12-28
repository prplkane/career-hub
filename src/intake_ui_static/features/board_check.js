import { escapeHtml } from "../ui/primitives.js";

const outcomes = {
  ok: "Check complete. Review matches in Job Feed.",
  partial: "Some imports stopped. Check again later. Previously saved matches will be reused.",
  interrupted: "The last check was interrupted. Check again later.",
  unavailable: "The board could not be verified. Check your token or connection and try again after 15 minutes.",
  incomplete: "Some posts could not be verified. No missing posts were inferred.",
  narrow: "More than 10 jobs matched. Narrow the filters and try again in one minute.",
};

export function initBoardCheck({ loadDiscoveries, run, current, update }) {
  const form = document.getElementById("board-check");
  const message = document.getElementById("board-message");
  const enabled = document.getElementById("board-enabled");
  const forget = document.getElementById("board-forget");
  const result = document.getElementById("board-result");
  const button = document.getElementById("board-run");
  function setBusy(busy) {
    enabled.disabled = forget.disabled = busy;
    button.disabled = busy || Boolean(current().watch?.disabled);
    form.setAttribute("aria-busy", String(busy));
  }
  let initialized = false;
  const fill = (watch) => {
    forget.hidden = enabled.hidden = !watch;
    button.disabled = Boolean(watch?.disabled) || form.getAttribute("aria-busy") === "true";
    enabled.textContent = watch?.disabled ? "Enable board" : "Disable board";
    if (!watch) { result.replaceChildren(); return; }
    if (!initialized) {
      initialized = true;
      for (const [name, value] of Object.entries(watch.filter)) form.elements.namedItem(name).value = value;
    }
    const parts = [
      ["listed",watch.total],["matched",watch.matched],["new",watch.created],["updated",watch.updated],
      ["unchanged",watch.duplicates],["unsupported",watch.skipped],["no longer matched",watch.missing],
      ["KiB",Math.ceil((watch.bytes || 0)/1024)],["ms",watch.millis || 0],
    ];
    result.innerHTML = `<strong translate="no">${escapeHtml(watch.filter.company)}</strong>
      <span> · ${escapeHtml(new Date(watch.attempt*1000).toLocaleString())}</span>
      <p>${watch.disabled ? "Board disabled. Your filter and feed are saved." : outcomes[watch.status] || "Check incomplete."}</p>
      ${watch.success ? `<p><span>Last complete check</span> · ${escapeHtml(new Date(watch.success*1000).toLocaleString())}</p>` : ""}
      <div class="daily-actions">${parts.map(([key,n]) =>
        `<span><strong>${Number(n)}</strong> <span>${key}</span></span>`).join("")}</div>`;
  };
  form.addEventListener("input", () => { initialized = true; });
  form.addEventListener("submit", (event) => {
    event.preventDefault();
    void run(async () => {
      const view = current();
      const retry = Math.max(view.backoff_until || 0, view.next_check || 0);
      message.classList.remove("error");
      if (retry > Date.now()/1000) {
        message.textContent = "Please wait until the next check is available.";
        return;
      }
      const filter = Object.fromEntries(Array.from(new FormData(form), ([k,v]) => [k,v.trim()]));
      setBusy(true);
      message.textContent = "Checking the public board…";
      try {
        await update("check_board",{filter});
        message.textContent = "";
        const w = current().watch;
        if (w.created || w.updated) await loadDiscoveries();
      } finally { setBusy(false); }
    });
  });
  enabled.addEventListener("click", () => void run(async () => {
    setBusy(true);
    try {
      await update(current().watch?.disabled ? "enable_board" : "disable_board");
      message.textContent = "";
    } finally { setBusy(false); }
  }));
  forget.addEventListener("click", () => void run(async () => {
    await update("forget_board");
    form.reset();
    initialized = false;
    message.textContent = "Filter cleared. Existing feed items are unchanged.";
  }));
  document.getElementById("board-open-feed").addEventListener("click", () => {
    document.querySelector('[data-discovery-mode="feed"]').click();
  });
  return { fill };
}
