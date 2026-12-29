import { api } from "../ui/api.js";
import { initBrowserApplications } from "./browser_applications.js";
import { initBoardCheck } from "./board_check.js";
import { escapeHtml } from "../ui/primitives.js";

const byId = (id) => document.getElementById(id);
const text = (value) => escapeHtml(String(value ?? ""));
const confirmAction = (value) => window.confirm(window.CareerHubLocale?.translate(value) || value);
const statuses = {
  starting: "Preparing", review: "Needs you", ready: "Ready for handoff", blocked: "Check this job",
  sending: "Verify delivery", uncertain: "Verify delivery", sent: "Sent · check ledger",
  submitted: "Submitted", skipped: "Set aside",
};
const reasons = {
  cancelled: "Email submission was turned off before sending.",
  capacity: "The queue is full. Complete another card or set it aside, then retry.",
  source: "The saved posting is unavailable or changed. Check the job before retrying.",
  prepare: "Could not start preparation. Review the job and its stage.",
  profile: "Check your profile and application helper settings, then retry preparation.",
  provider: "Public questions were unavailable. Check the form yourself or retry after 15 minutes.",
  resume: "Review the selected PDF. No email was sent.",
  delivery: "Email delivery stopped before the message was accepted. Check the account and submit manually.",
  manual_email: "The posting includes email instructions. Check the draft, attach your resume and send it yourself.",
  local_only: "Only saved text was checked. Public Greenhouse questions are off.",
  check_form: "Check the employer form for questions that were not in the description.",
  browser: "These are the fields seen so far. After saving, ask the agent to resume this form.",
};
const sourceNames = { profile: "Profile", saved: "Saved answer", draft: "Review draft", employer: "On employer site", you: "Your answer" };
const priority = ["uncertain", "sending", "sent", "review", "blocked", "starting", "ready", "submitted", "skipped"];
const pending = (q) => !q.answer || q.source === "draft";
const needsReview = (i) => ["uncertain", "sending", "sent", "review", "blocked"].includes(i.status);

export function digest(view) {
  const count = (test) => view.items.filter(test).length;
  return [
    [`${view.started}/${view.settings.limit}`, view.settings.rolling ? "started in 24h" : "started today"],
    [count(needsReview), "to review"],
    [count((i) => i.status === "ready"), "ready"],
    [count((i) => i.status === "submitted" && i.submitted === view.today), "submitted today"],
  ].map(([n, label]) => `<span><b>${text(n)}</b> <span>${label}</span></span>`).join("");
}

function question(q, n, all, reusable = false) {
  const progress = `<span>Question</span> ${n+1} <span>of</span> ${all.length}`;
  const system = q.action && ["Review the employer's privacy and disclosure steps","Check the posting for additional instructions"].includes(q.prompt);
  const title = `<span class="daily-progress"><span>${progress}</span> <span>${sourceNames[q.source] || "Your answer"}</span></span>
    <strong ${system ? "" : 'translate="no"'}>${text(q.prompt)}</strong>
    ${q.evidence ? `<small class="daily-evidence" translate="no">${text(q.evidence)}</small>` : ""}`;
  if (q.action) return `<label>${title}<span class="daily-check"><input data-answer type="checkbox" ${q.answer ? "checked" : ""}><span>Handled on the employer site</span></span></label>`;
  const field = q.choices?.length
    ? `<select data-answer><option value="">Choose an answer</option>${q.choices.map((c) =>
      `<option translate="no" value="${text(c)}" ${q.answer === c ? "selected" : ""}>${text(c)}</option>`).join("")}</select>`
    : `<textarea data-answer maxlength="4000" rows="${q.answer.length > 100 ? 4 : 2}" translate="no">${text(q.answer)}</textarea>`;
  return `<div class="daily-question"><label>${title}${field}</label>
    <div class="daily-actions"><button type="button" class="text-button" data-act="copy-answer">Copy answer</button>
      ${reusable ? '<button type="button" class="text-button" data-act="remember">Remember answer</button>' : ""}</div>
  </div>`;
}

// Keep the employer's field order, even when a completed group is folded.
// The saved answer array and question numbers always use that same order.
function questionList(questions, rememberable) {
  const automatic = (q) => q && !pending(q) && (q.source === "profile" || q.source === "saved");
  const rows = [];
  for (let n = 0; n < questions.length;) {
    if (!automatic(questions[n])) {
      rows.push(question(questions[n], n, questions, Array.isArray(rememberable) && rememberable.includes(n)));
      n++;
      continue;
    }
    const start = n;
    const fields = [];
    while (automatic(questions[n])) {
      fields.push(question(questions[n], n, questions));
      n++;
    }
    rows.push(`<details class="daily-filled" data-filled="${start}">
      <summary>${fields.length} <span>filled automatically · view or edit</span></summary>
      ${fields.join("")}</details>`);
  }
  return rows.join("");
}

function emailDraft(i) {
  if (!i.recipient) return "";
  return `<section class="daily-email">
    <strong>Application email draft</strong>
    <p translate="no">${text(i.recipient)}</p><p translate="no">${text(i.subject)}</p>
    <pre translate="no">${text(i.body)}</pre>
    <button type="button" class="text-button" data-act="copy">Copy email body</button>
  </section>`;
}

export function card(i, expanded, canSend = false, canBrowse = false, rememberable = []) {
  const questions = i.questions || [];
  const count = questions.length;
  const remaining = questions.filter(pending).length;
  const reviewable = ["ready","review"].includes(i.status);
  const close = ["submitted","skipped"].includes(i.status);
  const uncertain = ["uncertain","sending","sent"].includes(i.status);
  const reason = uncertain
    ? (i.status === "sent" ? "The mail server accepted the message. Check the application ledger before updating it. Do not resend." :
      "Delivery is uncertain. Check Sent and any receipt before updating the ledger. This job will not be resent.")
    : canSend ? "Review the message below. You can check the selected PDF name before confirming." :
      (reasons[i.reason] || (i.greenhouse && reviewable ? "Required public questions only. Other pages may add steps." : ""));
  const btn = (act,label,primary = false) => `<button type="button" class="${primary ? "primary-button" : "secondary-button"} compact-button" data-act="${act}">${label}</button>`;
  const progress = count ? `<span>${count-remaining}/${count} <span>answered</span></span>` : "";
  return `<details class="daily-card" data-job="${text(i.job_id)}" ${expanded ? "open" : ""}>
    <summary>
      <span class="daily-role" translate="no"><strong>${text(i.company)}</strong><span>${text(i.title)}</span></span>
      <span class="daily-state" data-state="${text(i.status)}">${progress}<strong>${statuses[i.status] || "Check this job"}</strong></span>
    </summary>
    <div class="daily-content">
      <div class="daily-actions">
        <small><span>Started</span> ${text(i.day)}</small>
        ${i.url && i.url.startsWith("https://") ? `<a class="table-link" href="${text(i.url)}" target="_blank" rel="noreferrer" data-network-action="external-link">Open posting</a>` : ""}
        <button type="button" class="text-button" data-act="open">Open workspace</button>
      </div>
      ${reason ? `<p>${text(reason)}</p>` : ""}
      ${reviewable ? `<div class="daily-questions">${questionList(questions, rememberable)}</div>
        ${emailDraft(i)}
        <details class="daily-more"><summary>Add questions from another page</summary>
          <label>One prompt per line<textarea rows="3" data-extra maxlength="12000"></textarea></label>
          ${btn("append","Add questions")}
        </details>` : ""}
      <div class="daily-actions">
        ${reviewable && count ? btn("answer","Save answers and continue",true) : ""}
        ${canBrowse && reviewable && i.reason === "browser" ? btn("resume-browser","Copy task to resume") : ""}
        ${canSend ? btn("deliver","Send reviewed email",true) : ""}
        ${i.status === "ready" || i.status === "uncertain" ? btn("confirm","I submitted today") : ""}
        ${i.status === "sent" ? btn("confirm","Record sent email") : ""}
        ${i.status === "uncertain" ? btn("confirmed_unsent","I verified it was not sent") : ""}
        ${i.status === "blocked" ? btn("retry","Retry preparation") : ""}
        ${!close && !uncertain ? btn("skip","Set aside") : ""}
      </div>
      <div class="daily-message" role="status" data-card-message></div>
    </div>
  </details>`;
}

const messages = {
  DAILY_CHANGED: "This job or queue changed. Refresh before continuing.",
  DAILY_AUTHORIZATION: "Check daily starts, the selected PDF, the Gmail address in Profile, the app password and the approved pairs.",
  DAILY_INVALID: "Check the limit and answers. Prompts must be unique and answers must fit the available choices.",
  DAILY_CAPACITY: "The review queue is full. Finish or set aside outstanding work before starting more.",
};

export function initDailyApplications({ openSavedJobWorkspace, refreshLedger, loadDiscoveries }) {
  const panel = byId("daily-applications");
  const form = byId("daily-settings");
  const cards = byId("daily-cards");
  const message = byId("daily-message");
  const delivery = byId("daily-authorize");
  const deliveryMessage = byId("daily-authorization-message");
  const toggle = byId("daily-allow");
  const settingsPanel = byId("interface-settings-panel");
  let view, busy = false, stopped = false, editing = false, resumeLoaded = false;
  let running = false;
  const saved = new Map();

  function report(error, target = message) {
    target.textContent = messages[error?.payload?.error_code] || "Could not verify the daily queue. Refresh to check saved progress.";
    target.classList.add("error");
  }
  function note(value, target = message) {
    target.classList.remove("error");
    target.textContent = value;
  }
  const browser = initBrowserApplications({
    change: async (action, status, includeEmail) => {
      if (action === "disable_browser") {
        // Stopping access takes priority over a slow preparation batch.
        try { view = await post(action); draw(); }
        catch (error) { report(error, status); }
        return;
      }
      await perform(async () => {
        view = await post(action, { include_email:includeEmail });
        draw();
      }, status);
    },
  });
  const board = initBoardCheck({
    loadDiscoveries,
    run: (task) => perform(task, byId("board-message")),
    current: () => view,
    update: async (action, fields) => {
      view = await post(action,fields);
      draw();
    },
  });
  function drawProgress() {
    byId("daily-summary").innerHTML = digest(view);
    byId("daily-pause").hidden = !running && !view.settings.enabled;
    byId("daily-backlog").hidden = !view.queue_full;
    const next = byId("daily-next");
    next.hidden = !view.next_start_at || Boolean(view.queue_full);
    if (!next.hidden) {
      const time = next.querySelector("time");
      const date = new Date(view.next_start_at);
      time.dateTime = date.toISOString();
      time.textContent = date.toLocaleString(document.documentElement.lang || undefined,
        {month:"short",day:"numeric",hour:"2-digit",minute:"2-digit",second:"2-digit"});
    }
  }
  window.addEventListener("careerhub:localechange", () => {
    if (view) drawProgress();
  });
  function draw(focus = "") {
    board.fill(view.watch);
    browser.draw(view);
    drawProgress();
    const c = view.settings;
    if (!editing) {
      byId("daily-limit").value = c.limit;
      byId("daily-window").value = c.rolling ? "rolling" : "calendar";
      byId("daily-titles").value = c.titles;
      byId("daily-exclude").value = c.exclude;
      byId("daily-intro").value = c.introduction;
      byId("daily-enabled").checked = c.enabled;
      byId("daily-greenhouse").checked = c.greenhouse;
      if (resumeLoaded) byId("daily-resume").value = c.resume_id;
    }
    byId("daily-mode").textContent = view.armed ? "Email submission enabled for this session" :
      c.enabled ? "Daily starts on · manual submission" : "Manual starts · manual submission";
    if (delivery.hidden || view.armed) toggle.checked = view.armed;
    byId("daily-authorized").hidden = !view.armed;
    byId("daily-authorized").textContent = view.armed ? [view.sender, ...view.allowlist.map((r) => `${r.company} → ${r.recipient}`)].join("\n") : "";
    const active = cards.contains(document.activeElement) ? document.activeElement : null;
    const activeJob = active?.closest(".daily-card");
    const fieldIndex = activeJob ? Array.from(activeJob.querySelectorAll("[data-answer], [data-extra]")).indexOf(active) : -1;
    const expandedGroups = new Set(Array.from(cards.querySelectorAll(".daily-filled[open]"),
      (group) => JSON.stringify([group.closest(".daily-card").dataset.job, group.dataset.filled])));
    const opened = new Set(Array.from(cards.querySelectorAll(".daily-card[open]"), (el) => el.dataset.job));
    const items = [...view.items].sort((a,b) => priority.indexOf(a.status)-priority.indexOf(b.status));
    if (focus) opened.add(focus);
    if (!opened.size && items.some(needsReview)) opened.add(items.find(needsReview).job_id);
    cards.innerHTML = items.map((item) => card(item,opened.has(item.job_id),view.sendable?.includes(item.job_id),view.browser_enabled,view.rememberable?.[item.job_id])).join("") ||
      '<p class="daily-empty">Mark a saved job Apply below or enter a title match to start your first batch.</p>';
    for (const el of cards.querySelectorAll(".daily-card")) {
      for (const group of el.querySelectorAll(".daily-filled")) {
        group.open = expandedGroups.has(JSON.stringify([el.dataset.job, group.dataset.filled]));
      }
      const draft = saved.get(el.dataset.job);
      if (!draft) continue;
      const item = items.find((i) => i.job_id === el.dataset.job);
      if (draft.digest !== item.digest || draft.prompts.some((p, n) => p !== item.questions[n]?.prompt)) {
        saved.delete(el.dataset.job);
        continue;
      }
      el.querySelectorAll("[data-answer]").forEach((field,n) => {
        if (draft.answers[n] == null) return;
        if (field.type === "checkbox") field.checked = Boolean(draft.answers[n]);
        else field.value = draft.answers[n];
      });
      if (el.querySelector("[data-extra]")) el.querySelector("[data-extra]").value = draft.extra;
      if (draft.extra) el.querySelector(".daily-more").open = true;
    }
    if (!focus && fieldIndex >= 0) {
      const old = Array.from(cards.children).find((el) => el.dataset.job === activeJob.dataset.job);
      const field = active.hasAttribute("data-extra") ? old?.querySelector("[data-extra]") : old?.querySelectorAll("[data-answer]")[fieldIndex];
      field?.focus({ preventScroll:true });
      if (field?.tagName === "TEXTAREA") field.setSelectionRange(active.selectionStart,active.selectionEnd);
    }
  }
  async function loadResumes() {
    if (resumeLoaded || !view) return;
    const { resumes } = await api.listResumeVersions();
    const selector = byId("daily-resume");
    selector.replaceChildren(new Option("Choose a Resume Version",""));
    for (const resume of resumes || []) selector.add(new Option(resume.display_name,resume.id));
    selector.value = view.settings.resume_id;
    resumeLoaded = true;
  }
  const post = (action, fields = {}) => api.dailyApplications({ action, revision:view.revision, ...fields });
  async function perform(task, target = message) {
    if (busy) { note("Finishing the current job. Try again in a moment.",target); return; }
    busy = true;
    panel.setAttribute("aria-busy","true");
    try {
      if (!view) view = await api.dailyApplications();
      await task();
    } catch (error) {
      if (error?.payload?.error_code === "DAILY_CHANGED") {
        // Another client may have appended controls while this card was open.
        // Reconcile the UI only. Never replay a save, confirmation or delivery.
        try { view = await api.dailyApplications(); draw(); } catch { /* show the original failure */ }
      }
      report(error,target);
    }
    finally { busy = false; panel.setAttribute("aria-busy","false"); }
  }
  async function refresh() {
    view = await api.dailyApplications();
    if (view.items.length) view = await post("refresh");
    draw();
  }
  async function run(automatic) {
    stopped = false;
    const before = view;
    // One extra step can resume an interrupted reservation. The backend
    // checks the window on every step, including when another client runs.
    const steps = view.settings.limit + 1;
    running = true;
    if (!automatic) note("Preparing applications…");
    drawProgress();
    try {
      for (let n = 0; n < steps && !stopped && !editing; n++) {
        const result = await post(automatic ? "tick" : "run");
        // A pause or disarm can finish before a slower preparation reply.
        if (result.revision >= view.revision) view = result;
        if (!view.more || stopped || editing) break;
        // Keep counts live without rebuilding hundreds of question forms.
        drawProgress();
        if (view.settings.greenhouse) await new Promise((resolve) => setTimeout(resolve, 1200));
      }
    } finally {
      running = false;
      if (view.revision !== before.revision || view.today !== before.today || view.armed !== before.armed) {
        draw();
        await refreshLedger();
      } else drawProgress();
    }
    if (!automatic && !stopped) note(editing ? "Settings changed. Save or start again to continue." :
      view.queue_full ? "" : view.started >= view.settings.limit ? "Daily limit reached. Unfinished work stays here." :
      view.revision === before.revision ? "No new saved jobs match. Mark a job Apply or adjust your title matches." : "All matching jobs have been prepared or flagged for review.");
  }
  const background = () => {
    if (busy || editing || !view || !delivery.hidden) return;
    if (view.settings.enabled) {
      void perform(() => run(true));
    } else if (panel.open && (view.started || view.items.length)) {
      // Expiring slots change even when automatic preparation is off.
      void perform(async () => {
        const before = view;
        const result = await api.dailyApplications();
        if (result.revision < view.revision) return;
        view = result;
        if (view.revision !== before.revision || view.today !== before.today) draw();
        else if (view.started !== before.started) drawProgress();
        if (before.next_start_at && !view.next_start_at) note("");
      });
    }
  };

  form.addEventListener("input", () => { editing = true; });
  form.addEventListener("submit", (event) => {
    event.preventDefault();
    const start = event.submitter?.id !== "daily-save-settings";
    void perform(async () => {
      const settings = {
        limit: Number(byId("daily-limit").value), rolling: byId("daily-window").value === "rolling",
        titles: byId("daily-titles").value.trim(),
        exclude: byId("daily-exclude").value.trim(), introduction: byId("daily-intro").value.trim(),
        enabled: byId("daily-enabled").checked, greenhouse: byId("daily-greenhouse").checked,
        resume_id: resumeLoaded ? byId("daily-resume").value : view.settings.resume_id,
      };
      if (editing || !start) view = await post("configure",{settings});
      editing = false;
      draw();
      if (start) await run(false);
      else note("Settings saved. Email submission is off.");
    });
  });
  byId("daily-options").addEventListener("toggle", () => {
    if (byId("daily-options").open) void loadResumes().catch((e) => report(e));
  });
  byId("daily-refresh").addEventListener("click", () => void perform(async () => {
    await refresh();
    await refreshLedger();
    note("Queue refreshed.");
  }));
  panel.addEventListener("toggle", () => {
    if (panel.open && !busy) void perform(refresh);
  });
  byId("daily-pause").addEventListener("click", async () => {
    stopped = true;
    try {
      view = await post("pause");
      byId("daily-enabled").checked = false;
      draw();
      note("Daily starts and email submission are off.");
    } catch (error) { report(error); }
  });

  byId("application-ledger-list").addEventListener("click", (event) => {
    const b = event.target.closest("[data-daily-intent]");
    if (!b) return;
    void perform(async () => {
      const marked = b.getAttribute("aria-pressed")==="true";
      if (!marked && view.armed && !confirmAction("Mark this job Apply? It may be sent automatically if it matches your approved email rules.")) return;
      await api.setApplicationDecision(b.dataset.dailyIntent,marked ? "skip" : "apply");
      await refreshLedger();
      note(marked ? "Job excluded from daily starts." : "Job marked Apply.");
    });
  });

  const answers = (el) => Array.from(el.querySelectorAll("[data-answer]"), (f) =>
    f.type === "checkbox" ? (f.checked ? "done" : "") : f.value);
  cards.addEventListener("input", (event) => {
    const el = event.target.closest(".daily-card");
    if (!el) return;
    const i = view.items.find((item) => item.job_id === el.dataset.job);
    const edits = answers(el).map((value, n) => value === (i.questions[n]?.answer || "") ? null : value);
    saved.set(i.job_id,{ digest:i.digest, prompts:i.questions.map((q) => q.prompt),
      answers:edits,extra:el.querySelector("[data-extra]")?.value || "" });
  });
  cards.addEventListener("click", (event) => {
    const b = event.target.closest("[data-act]");
    if (!b) return;
    const el = b.closest(".daily-card");
    const id = el.dataset.job;
    const item = view.items.find((i) => i.job_id === id);
    const action = b.dataset.act;
    if (action === "open") { void openSavedJobWorkspace(id); return; }
    const feedback = el.querySelector("[data-card-message]");
    if (action === "resume-browser") {
      if (saved.has(id)) { note("Save your answers before resuming this form.", feedback); return; }
      void browser.copyTask(id, feedback);
      return;
    }
    if (action === "remember") {
      const field = b.closest(".daily-question").querySelector("[data-answer]");
      const n = Array.from(el.querySelectorAll("[data-answer]")).indexOf(field);
      if (item.questions[n]?.source === "you") void browser.remember(item.questions[n].prompt, field.value, feedback);
      return;
    }
    if (action === "copy" || action === "copy-answer") {
      const value = action === "copy" ? item.body : b.closest(".daily-question").querySelector("[data-answer]").value;
      if (!value) { note("Enter an answer first."); return; }
      const copied = action === "copy" ? "Email body copied." : "Answer copied.";
      const fallback = "Select the text and copy it manually.";
      if (!navigator.clipboard) { note(fallback); return; }
      void navigator.clipboard.writeText(value).then(() => note(copied), () => note(fallback));
      return;
    }
    void perform(async () => {
      const data = { job_id:id };
      if (action === "skip" && !confirmAction("Set this job aside and delete its local answers? The application ledger will stay unchanged.")) return;
      if (action === "confirmed_unsent" && !confirmAction("Have you checked Sent and verified there was no submission? This restores a manual draft and will never resend it.")) return;
      if (action === "deliver") {
        if (saved.has(id)) { note("Save your edits and check the email before sending."); return; }
        if (!resumeLoaded) await loadResumes();
        const selected = Array.from(byId("daily-resume").options).find((option) => option.value === view.settings.resume_id);
        if (!selected) { note("Review the selected PDF. No email was sent."); return; }
        const prompt = window.CareerHubLocale?.translate("Send this email with the selected PDF now?") || "Send this email with the selected PDF now?";
        if (!window.confirm(`${prompt}\n\n${view.sender} → ${item.recipient}\n${selected.text}\n${item.subject}\n\n${item.body}`)) return;
        data.confirmed_delivery = true;
      }
      if (action === "confirm") {
        const question = item.status === "sent"
          ? "Record the accepted email in the ledger using its original date and resume? No email will be sent."
          : "Confirm you submitted this application today. This records it in your ledger and clears local answers. It sends nothing.";
        if (!confirmAction(question)) return;
        data.confirmed_submitted = true;
      }
      if (action === "answer") data.answers = answers(el);
      if (action === "append") {
        data.answers = el.querySelector("[data-extra]").value.split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
        if (!data.answers.length) { note("Enter a question first."); return; }
      }
      view = await post(action,data);
      const current = view.items.find((i) => i.job_id === id);
      const local = saved.get(id);
      saved.delete(id);
      if (action === "append" && local) {
        // Keep unsaved edits local. Appending must never accept a draft.
        saved.set(id,{ digest:current.digest, prompts:current.questions.map((q) => q.prompt),
          answers:local.answers,extra:"" });
      }
      if (action === "answer" && local?.extra) {
        saved.set(id,{ ...local,answers:[] });
      }
      const next = view.items.find((i) => i.status === "review" && i.job_id !== id);
      // The server omits closed cards from earlier days. A successful
      // confirmation can therefore remove the card from this response.
      const submitted = action === "confirm" || current?.status === "submitted";
      const complete = submitted || action === "skip";
      const advance = action === "answer" && current.status === "ready" && !saved.has(id);
      if (advance || complete) el.open = false;
      const focus = (advance || complete) && next ? next.job_id : complete ? "" : id;
      draw(focus);
      if (submitted) await refreshLedger();
      note(submitted ? "Submission recorded." : action === "skip" ? "Job set aside." :
        advance ? "Answers saved. Ready for handoff." : "Queue updated.");
      if (focus) Array.from(cards.children).find((node) => node.dataset.job === focus)?.querySelector("summary")?.focus();
    });
  });

  byId("daily-delivery-settings").addEventListener("click", () => {
    if (!settingsPanel.matches(":popover-open")) byId("open-interface-settings").click();
    requestAnimationFrame(() => byId("daily-delivery").scrollIntoView({ block:"center" }));
  });
  settingsPanel.addEventListener("toggle", () => {
    if (!settingsPanel.matches(":popover-open")) {
      byId("daily-password").value = "";
      byId("daily-confirm").checked = false;
      delivery.hidden = true;
      toggle.checked = Boolean(view?.armed);
    }
  });
  toggle.addEventListener("change", async () => {
    delivery.hidden = !toggle.checked;
    note(toggle.checked ? "Off until you confirm." : "",deliveryMessage);
    if (toggle.checked) return;
    byId("daily-password").value = "";
    if (view?.armed) {
      stopped = true;
      try { view = await post("disarm"); draw(); note("Email submission is off.",deliveryMessage); }
      catch (error) { toggle.checked = true; report(error,deliveryMessage); }
    }
  });
  delivery.addEventListener("submit", (event) => {
    event.preventDefault();
    void perform(async () => {
      const rules = byId("daily-rules").value.trim().split(/\r?\n/).map((line) => {
        const [company,recipient,...extra] = line.split("|").map((s) => s.trim());
        return { company, recipient:extra.length ? "" : recipient };
      });
      const authorization = { sender:byId("daily-sender").value.trim(),password:byId("daily-password").value,
        rules,confirm:byId("daily-confirm").checked };
      byId("daily-password").value = "";
      byId("daily-confirm").checked = false;
      view = await post("arm",{authorization});
      delivery.hidden = true;
      draw();
      note("Enabled for new matches this session. The account is checked on first delivery.",deliveryMessage);
    },deliveryMessage);
  });
  void perform(async () => {
    draw();
    if (view.settings.enabled) await run(true);
    else if (view.items.length) { view = await post("refresh"); draw(); }
  });
  let reading = false;
  const syncBrowser = async () => {
    if (!view?.browser_enabled || busy || reading || !panel.open || document.hidden) return;
    reading = true;
    try {
      const latest = await api.dailyApplications();
      if (!busy && latest.revision > view.revision) {
        view = latest;
        draw();
      }
    } catch (error) { report(error); }
    finally { reading = false; }
  };
  document.addEventListener("visibilitychange", syncBrowser);
  window.setInterval(syncBrowser, 8000);
  window.setInterval(background, 5 * 60 * 1000);
}
