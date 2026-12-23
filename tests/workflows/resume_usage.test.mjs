import assert from "node:assert/strict";
import { before, after, test } from "node:test";
import { chromium } from "playwright";
import { buildFixture, withWorkflow } from "./fixture.mjs";

let build, browser;
before(async () => {
  build = await buildFixture();
  browser = await chromium.launch({ headless: true });
}, { timeout: 130_000 });
after(async () => { await browser?.close(); });

test("Resume Library traces unique applications and keeps corrected submissions", { timeout: 90_000 }, (t) =>
  withWorkflow(t, build, browser, async ({ page, step, origin }) => {
    let first, second, job;
    await step("create synthetic profile and two immutable resumes", async () => {
      await page.goto(origin + "/#profile", { waitUntil: "domcontentloaded" });
      await page.locator("#vault-setup-name").fill("Synthetic Candidate");
      await page.locator("#vault-setup-create").click();
      await page.waitForFunction(() => !document.querySelector("#vault-setup-apply").disabled);
      await page.locator("#vault-setup-apply").click();
      await page.waitForFunction(() => document.querySelector("#profile-name")?.value === "Synthetic Candidate");
      await page.locator("#edit-profile-button").click();
      await page.locator("#profile-email").fill("synthetic@example.invalid");
      await page.locator("#profile-current-location").fill("Synthetic City");
      await Promise.all([
        page.waitForResponse((r) => r.url().endsWith("/api/vault/profile") && r.request().method() === "PUT" && r.status() === 200),
        page.locator("#save-profile-button").click(),
      ]);

      [first, second, job] = await page.evaluate(async () => {
        const { api } = await import("/ui/api.js");
        const upload = async (name) => (await api.uploadResumeVersion(
          new File([`Synthetic resume: ${name}`], `${name}.txt`, { type: "text/plain" }), name
        )).id;
        const first = await upload("Synthetic first version");
        const second = await upload("Synthetic second version");
        const created = await api.createJob({
          source_text: "Synthetic Systems Engineer. Fictional Systems seeks experience in Python and system testing. Requirements: bachelor's degree and software engineering experience.",
          source_name: "synthetic.txt", company: "Fictional Systems", title: "Systems Engineer",
          source_url: "https://example.test/jobs/systems", posting_id: "",
          initial_status: "captured", idempotency_key: crypto.randomUUID(),
        });
        return [first, second, created.job.id];
      });
      assert.ok(first && second && job);
    });
    const record = (id) => page.locator(`[data-resume-library-record-id="${id}"]`);
    await step("select then submit the first resume", async () => {
      await page.evaluate(async ({ first, job }) => {
        const { api } = await import("/ui/api.js");
        const route = `/api/jobs/${encodeURIComponent(job)}/application`;
        await api.json(route + "/resume-selection", "POST", { resume_id: first });
        await api.saveApplicationStatus(job, { status: "applied", occurredAt: "2026-12-20", note: "" });
      }, { first, job });
      await page.goto(origin + "/#resume-library", { waitUntil: "domcontentloaded" });
      await record(first).getByText("1 application", { exact: true }).waitFor();
      await record(first).getByText("Where used", { exact: true }).click();
      assert.match(await record(first).locator("details").innerText(), /Fictional Systems/);
      assert.match(await record(first).locator("details").innerText(), /Selected.*Submitted/);
      assert.equal(await record(first).locator('[data-resume-library-action="delete"]').count(), 0);
      assert.equal(await record(second).locator('[data-resume-library-action="delete"]').count(), 1);
    });
    await step("correct the submitted resume to the second version, open history", async () => {
      await page.evaluate(async ({ second, job }) => {
        const { api } = await import("/ui/api.js");
        const route = `/api/jobs/${encodeURIComponent(job)}/application`;
        await api.json(route + "/resume-selection", "POST", { resume_id: second });
        await api.json(route + "/submitted-resume", "POST", { resume_id: second });
      }, { second, job });
      await page.reload({ waitUntil: "domcontentloaded" });
      await record(first).getByText("1 application", { exact: true }).waitFor();
      await record(first).getByText("Where used", { exact: true }).click();
      assert.match(await record(first).locator("details").innerText(), /Previously submitted/);
      assert.equal(await record(first).locator('[data-resume-library-action="delete"]').count(), 0);
      await record(second).getByText("1 application", { exact: true }).waitFor();
      await record(second).getByText("Where used", { exact: true }).click();
      assert.match(await record(second).locator("details").innerText(), /Selected.*Submitted/);
      await record(first).locator("[data-resume-usage-job-id]").click();
      await page.waitForFunction(() => location.hash === "#job-library");
      await page.getByRole("heading", { name: "Fictional Systems / Systems Engineer", exact: true }).waitFor();
      await page.goBack();
      await record(first).getByText("1 application", { exact: true }).waitFor();
    });
  }));
