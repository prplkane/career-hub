import assert from "node:assert/strict";
import test from "node:test";

import { applicationStatusOptions, applicationNextAction, filterApplicationJobs, renderApplicationLedgerRows } from "../src/intake_ui_static/features/applications.js";

function options(html) {
  return [...html.matchAll(/<option value="([^"]+)"([^>]*)>/g)].map(([, value, attrs]) => ({
    value,
    selected: attrs.includes("selected"),
    disabled: attrs.includes("disabled"),
  }));
}

test("the inline stage list never offers the legacy Reviewed status", () => {
  const values = options(applicationStatusOptions("applied")).map((option) => option.value);
  assert.deepEqual(values, ["captured", "preparing", "applied", "interview", "offer", "rejected", "withdrawn", "closed"]);
});

test("a legacy Reviewed record shows it once, selected and disabled", () => {
  const reviewed = options(applicationStatusOptions("reviewed")).filter((option) => option.value === "reviewed");
  assert.deepEqual(reviewed, [{ value: "reviewed", selected: true, disabled: true }]);
});

test("unfinished work uses explicit signals and preserves other scope filters", () => {
  const job = (id, status, extra = {}) => ({
    id, valid: true, company: "Fictional", title: id,
    application: { current_status: status, ...extra },
  });
  const jobs = [
    job("intent", "captured", { decision: "apply" }),
    job("saved", "captured", { decision: "consider" }),
    job("preparing", "preparing"),
    job("applied", "applied", { applied_resume: { recorded: true, resume: null } }),
    job("interview", "interview", { applied_resume: { recorded: true, resume: { id: "r1" } } }),
    job("rejected", "rejected"),
    { ...job("invalid", "preparing"), valid: false },
  ];
  const unfinished = filterApplicationJobs(jobs, { scope: "continue" });
  assert.deepEqual(unfinished.map((row) => row.id), ["intent", "preparing", "applied"]);
  assert.equal(applicationNextAction(jobs[3].application), "Review submitted resume");
  assert.equal(applicationNextAction(jobs[4].application), "");
  assert.deepEqual(filterApplicationJobs(jobs, { scope: "continue", status: "preparing" }).map((row) => row.id), ["preparing"]);
  assert.deepEqual(filterApplicationJobs(jobs, { scope: "closed" }).map((row) => row.id), ["rejected"]);
  assert.match(renderApplicationLedgerRows(unfinished, { scope: "continue" }), /Continue preparation/);
  assert.match(renderApplicationLedgerRows(unfinished, { scope: "continue" }), /Review submitted resume/);
});
