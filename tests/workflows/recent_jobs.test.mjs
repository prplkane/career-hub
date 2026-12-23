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

test("recent job and application records reopen in the current session", { timeout: 90_000 }, (t) =>
  withWorkflow(t, build, browser, async ({ page, step, origin }) => {
    let jobs;
    await step("create a complete synthetic profile and two jobs", async () => {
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
      jobs = await page.evaluate(async () => {
        const { api } = await import("/ui/api.js");
        const create = async (name) => {
          const result = await api.createJob({
            source_text: `Fictional Systems is recruiting a Synthetic ${name} Engineer. Responsibilities: maintain software and document systems. Requirements: experience in Python and testing.`,
            source_name: `synthetic_${name}.txt`, company: "Fictional Systems", title: `Synthetic ${name} Engineer`,
            source_url: `https://example.test/jobs/${name}`, posting_id: "",
            initial_status: "captured", idempotency_key: crypto.randomUUID(),
          });
          return result.job.id;
        };
        return { alpha: await create("Alpha"), beta: await create("Beta") };
      });
    });
    await step("explicit job selections are remembered and reopen", async () => {
      await page.goto(origin + "/#job-library", { waitUntil: "domcontentloaded" });
      const recent = page.locator("#recent-jobs");
      await page.locator("#job-draft-select-input:enabled").waitFor();
      assert.equal(await recent.isVisible(), false);
      for (const name of ["Alpha", "Beta"]) {
        const combobox = page.locator("#job-draft-select-input");
        await combobox.fill(name);
        await page.getByRole("option", { name: new RegExp(`Synthetic ${name} Engineer`) }).click();
        await page.getByRole("heading", { name: `Fictional Systems / Synthetic ${name} Engineer`, exact: true }).waitFor();
      }
      await recent.locator("summary").click();
      assert.deepEqual(await recent.locator("button").allTextContents(), [
        "Fictional Systems / Synthetic Beta Engineer", "Fictional Systems / Synthetic Alpha Engineer",
      ]);
      await recent.getByRole("button", { name: /Synthetic Alpha Engineer/ }).click();
      await page.getByRole("heading", { name: "Fictional Systems / Synthetic Alpha Engineer", exact: true }).waitFor();
      assert.equal(await recent.locator("button").first().textContent(), "Fictional Systems / Synthetic Alpha Engineer");
    });
    await step("recent application rows reopen the drawer", async () => {
      await page.getByRole("button", { name: "Applications", exact: true }).click();
      const recent = page.locator("#recent-applications");
      for (const id of [jobs.alpha, jobs.beta]) {
        await page.locator(`.application-row[data-application-job-id="${id}"]`).getByRole("button", { name: "Details", exact: true }).click();
        await page.locator("#job-application-section").waitFor();
        await page.locator("#application-status-select:enabled").waitFor();
        await page.locator("#close-application-drawer").click();
      }
      await recent.locator("summary").click();
      assert.match(await recent.locator("button").first().textContent(), /Synthetic Beta Engineer/);
      await recent.getByRole("button", { name: /Synthetic Alpha Engineer/ }).click();
      await page.locator("#job-application-section").waitFor();
      assert.match(await page.locator("#application-detail-title").textContent(), /Synthetic Alpha Engineer/);
      await page.locator("#close-application-drawer").click();
      assert.equal(await recent.locator("button").count(), 2);
      await page.reload({ waitUntil: "domcontentloaded" });
      await page.locator(`.application-row[data-application-job-id="${jobs.alpha}"]`).waitFor();
      assert.equal(await recent.isVisible(), false);
    });
  }));
