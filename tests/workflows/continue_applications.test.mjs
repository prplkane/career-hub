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

test("Continue working finds explicit unfinished applications across ledger pages", { timeout: 90_000 }, (t) =>
  withWorkflow(t, build, browser, async ({ page, step, origin }) => {
    let jobs;
    await step("create synthetic saved, preparing, intention and applied records", async () => {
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
            source_text: `Fictional Systems is recruiting a Synthetic ${name} Engineer. Responsibilities: maintain software, document systems, use Python and test changes.`,
            source_name: `synthetic_${name}.txt`, company: "Fictional Systems", title: `Synthetic ${name} Engineer`,
            source_url: `https://example.test/jobs/${name}`, posting_id: "",
            initial_status: "captured", idempotency_key: crypto.randomUUID(),
          });
          return result.job.id;
        };
        const prepare = await create("Preparing");
        await api.saveApplicationStatus(prepare, { status: "preparing", occurredAt: "2026-12-20", note: "" });
        const intent = await create("Intent");
        await api.setApplicationDecision(intent, "apply");
        const saved = await create("Saved");
        const applied = await create("Applied");
        await api.saveApplicationStatus(applied, { status: "applied", occurredAt: "2026-12-20", note: "" });
        return { prepare, intent, saved, applied };
      });
      assert.equal(new Set(Object.values(jobs)).size, 4);
    });
    // Exercise the actual paginated sidecar endpoint with shorter pages.
    await page.route("**/api/jobs?**", (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === "/api/jobs" && route.request().method() === "GET") {
        url.searchParams.set("limit", "2");
        return route.continue({ url: url.href });
      }
      return route.continue();
    });
    await page.route("**/api/jobs", (route) => {
      if (route.request().method() !== "GET") return route.continue();
      const url = new URL(route.request().url());
      url.searchParams.set("limit", "2");
      return route.continue({ url: url.href });
    });
    const row = (id) => page.locator(`.application-row[data-application-job-id="${id}"]`);
    await step("open Continue working and load the next page", async () => {
      await page.goto(origin + "/#applications", { waitUntil: "domcontentloaded" });
      await page.getByRole("button", { name: "Continue working", exact: true }).click();
      const more = page.getByRole("button", { name: "Load more jobs", exact: true });
      await more.waitFor();
      assert.match(await page.locator("#application-ledger-count").textContent(), /loaded jobs/);
      await more.click();
      await more.waitFor({ state: "hidden" });
      await row(jobs.prepare).getByText("Continue preparation", { exact: true }).waitFor();
      await row(jobs.intent).getByText("Continue preparation", { exact: true }).waitFor();
      await row(jobs.applied).getByText("Review submitted resume", { exact: true }).waitFor();
      assert.equal(await row(jobs.saved).count(), 0);
    });
    await step("open details and close an unfinished application", async () => {
      await row(jobs.prepare).getByRole("button", { name: "Details", exact: true }).click();
      const drawer = page.locator("#job-application-section");
      await drawer.waitFor();
      assert.match(await drawer.locator("#application-detail-title").textContent(), /Synthetic Preparing Engineer/);
      const stage = page.locator("#application-status-select:enabled");
      await stage.selectOption("withdrawn");
      // The drawer loads the resume list and the application concurrently.
      // Complete a real list refresh after editing, regardless of network order.
      const loaded = await page.evaluate(async () => (await import("/features/resume_library.js")).loadResumeLibrary());
      assert.equal(loaded, true);
      assert.equal(await stage.inputValue(), "withdrawn", "a late resume refresh discarded the new stage");
      const [response] = await Promise.all([
        page.waitForResponse((r) => r.url().endsWith("/application/status") && r.request().method() === "POST"),
        page.locator("#save-application-status-button").click(),
      ]);
      assert.equal(response.status(), 200);
      await row(jobs.prepare).waitFor({ state: "detached" });
      if (await drawer.isVisible()) await page.locator("#close-application-drawer").click();
      await page.getByRole("button", { name: "Closed", exact: true }).click();
      await row(jobs.prepare).waitFor();
      assert.equal(await row(jobs.prepare).locator("select").inputValue(), "withdrawn");
      await page.getByRole("button", { name: "Continue working", exact: true }).click();
      assert.equal(await row(jobs.prepare).count(), 0);
    });
  }));
