"use strict";
const assert = require("node:assert/strict");
const test = require("node:test");

function element() {
  return { hidden: true, disabled: false, checked: false, textContent: "", listeners: {}, attributes: {},
    addEventListener(name, fn) { this.listeners[name] = fn; }, setAttribute(name, value) { this.attributes[name] = value; } };
}
const tick = () => new Promise(resolve => setImmediate(resolve));

function hostState(overrides = {}) {
  return { phase: "idle", revision: 0, migrated: false, remainderCount: null, backendRestarted: false,
    errorCode: "", restartErrorCode: "", available: true, canStart: true, canReturn: false, ...overrides };
}

async function harness(t, { encryption, state = hostState(), runtimeFails = false } = {}) {
  const root = element(), summary = element(), controls = element(), confirm = element(), start = element(),
    review = element(), status = element(), errorCode = element();
  root.querySelector = selector => ({ "#desktop-encryption-summary": summary, "#desktop-encryption-controls": controls,
    "#desktop-encryption-confirm": confirm, "#desktop-encryption-start": start, "#desktop-encryption-review": review, "#desktop-encryption-status": status,
    "#desktop-encryption-error": errorCode })[selector];
  const requests = [];
  let listener = null;
  const previous = [global.window, global.document];
  global.window = { addEventListener() {}, careerHubDesktop: { encryption: {
    async getState() { return state; },
    onState(fn) { listener = fn; return () => {}; },
    async start(request) { requests.push(["start", request]); return { accepted: true }; },
    async review(request) { requests.push(["review", request]); return { accepted: true }; },
  } } };
  global.document = { querySelector: selector => selector === "#desktop-encryption-settings" ? root : null };
  t.after(() => { global.window = previous[0]; global.document = previous[1]; });
  const { initDesktopEncryption } = await import("../../src/intake_ui_static/features/desktop_encryption.js");
  initDesktopEncryption({ async getRuntimeInfo() {
    if (runtimeFails) throw new Error("unavailable");
    return { data_home_encryption: encryption };
  } });
  await tick();
  return { root, summary, controls, confirm, start, review, status, errorCode, requests, publish: (next) => listener(next) };
}

test("a plain workspace offers encryption once writers are confirmed stopped", async t => {
  const h = await harness(t, { encryption: "plain" });
  assert.equal(h.root.hidden, false);
  assert.equal(h.controls.hidden, false);
  assert.equal(h.review.hidden, true);
  assert.equal(h.start.disabled, true, "needs the writers-stopped confirmation");
  h.confirm.checked = true;
  h.confirm.listeners.change();
  assert.equal(h.start.disabled, false);
  await h.review.listeners.click();
  await h.start.listeners.click();
  assert.deepEqual(h.requests, [["start", { confirmWritersStopped: true }]]);
  assert.equal(h.confirm.checked, false);
});

test("an encrypted workspace says so and offers only the review of plain copies", async t => {
  const h = await harness(t, { encryption: "encrypted" });
  assert.equal(h.root.hidden, false);
  assert.equal(h.start.hidden, true);
  assert.equal(h.review.hidden, false);
  assert.match(h.summary.textContent, /is encrypted at rest/);
  assert.equal(h.review.disabled, true, "needs the writers-stopped confirmation");
  h.confirm.checked = true;
  h.confirm.listeners.change();
  assert.equal(h.review.disabled, false);
  await h.start.listeners.click();
  await h.review.listeners.click();
  assert.deepEqual(h.requests, [["review", { confirmWritersStopped: true }]]);
  h.publish(hostState({ revision: 2, mode: "review", phase: "error", errorCode: "DESKTOP_REMAINDERS_CHANGED" }));
  assert.match(h.status.textContent, /last review did not finish/);
  assert.equal(h.errorCode.textContent, "DESKTOP_REMAINDERS_CHANGED");
});

test("unknown facts or an unavailable host hide the section", async t => {
  for (const options of [{ encryption: "maybe" }, { encryption: "plain", runtimeFails: true },
    { encryption: "plain", state: hostState({ available: false }) }]) {
    const h = await harness(t, options);
    assert.equal(h.root.hidden, true, JSON.stringify(options));
  }
});

test("a cancelled attempt reads as nothing changed; a failed one shows its code", async t => {
  const h = await harness(t, { encryption: "plain" });
  h.publish(hostState({ revision: 2, phase: "error", errorCode: "DESKTOP_ENCRYPTION_CANCELLED" }));
  assert.match(h.status.textContent, /nothing changed/);
  assert.equal(h.errorCode.hidden, true);
  h.publish(hostState({ revision: 3, phase: "error", errorCode: "ENCRYPTION_FILE_UNSEALED" }));
  assert.equal(h.errorCode.textContent, "ENCRYPTION_FILE_UNSEALED");
  assert.equal(h.errorCode.hidden, false);
  // An older revision never replaces a newer one.
  h.publish(hostState({ revision: 1, phase: "idle" }));
  assert.equal(h.errorCode.textContent, "ENCRYPTION_FILE_UNSEALED");
});
