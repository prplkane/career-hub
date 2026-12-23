import assert from "node:assert/strict";
import test from "node:test";
import { rememberRecentJob, recentJobRows, renderRecentJobs } from "../src/intake_ui_static/features/jobs.js";

const job = (id, title = id) => ({ id, title, valid: true });

test("recent records are distinct, newest first and limited to five", () => {
  let records = [];
  for (const id of ["a", "b", "c", "d", "e", "f", "c"]) records = rememberRecentJob(records, job(id));
  assert.deepEqual(records.map(({ id }) => id), ["c", "f", "e", "d", "b"]);
  assert.equal(rememberRecentJob(records, { id: "bad", valid: false }), records);
});

test("recent rows refresh labels, retain paged records and omit missing or invalid records", () => {
  const records = [job("a"), job("b"), job("c")].reduce(rememberRecentJob, []).reverse();
  const loaded = [job("a", "Updated"), { ...job("b"), valid: false }];
  assert.deepEqual(recentJobRows(records, loaded, true), [{ id: "a", label: "Updated" }, { id: "c", label: "c" }]);
  assert.deepEqual(recentJobRows(records, loaded, false), [{ id: "a", label: "Updated" }]);
  assert.match(renderRecentJobs([{ id: 'a"b', label: "<job>" }]), /data-recent-job-id="a&quot;b"[^>]*>&lt;job&gt;/);
});
