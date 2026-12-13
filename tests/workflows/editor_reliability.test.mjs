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

async function createProfile(page, origin) {
  await page.goto(origin + "/#profile", { waitUntil: "domcontentloaded" });
  await page.locator("#vault-setup-name").fill("Synthetic Reviewer");
  await page.locator("#vault-setup-create").click();
  await page.locator("#vault-setup-apply").click();
  await page.waitForFunction(() => document.querySelector("#profile-name")?.value === "Synthetic Reviewer");
}

async function visit(page, view) {
  await page.locator('.nav-context-item[data-view="' + view + '"]').click();
  await page.locator("#view-" + view + ".active:not([aria-busy])").waitFor();
}

test("Vault editors retain edits and new entries across navigation and guard reload", { timeout: 90_000 }, (t) =>
  withWorkflow(t, build, browser, async ({ page, origin, step }) => {
    await step("create a synthetic Vault", () => createProfile(page, origin));
    for (const [view, editor, fields] of [
      ["vault", "vault", { company: "Example Company", role: "Analyst", category: "Work" }],
      ["projects", "project", { name: "Sample Project", category: "Research", summary: "Reviewed survey responses." }],
      ["education", "education", { institution: "Example University", degree: "BS" }],
    ]) {
      const firstField = page.locator("#" + editor + "-" + Object.keys(fields)[0]);
      const add = page.locator("#new-" + (editor === "vault" ? "experience" : editor) + "-button");
      const save = page.locator("#save-" + editor + "-button");
      const cancel = page.locator("#cancel-" + editor + "-button");
      const roundTrip = async (value) => {
        await firstField.fill(value);
        await visit(page, "profile");
        await visit(page, view);
        assert.equal(await firstField.inputValue(), value);
      };
      await step(view + " saves a baseline record", async () => {
        await visit(page, view);
        await add.click();
        for (const [key, value] of Object.entries(fields)) await page.locator("#" + editor + "-" + key).fill(value);
        if (view === "vault") {
          await page.locator("#vault-date-range [data-date-start]").fill("2024-01");
          await page.locator("#vault-date-range [data-date-ongoing]").check();
          await page.locator("#vault-proof-point-input").fill("Prepared weekly reports.");
          await page.locator("#add-vault-proof-point").click();
        }
        await save.click();
        await page.locator("#archive-" + editor + "-button").waitFor();
      });
      await step(view + " retains unsaved edits until explicitly saved", async () => {
        await roundTrip("Edited " + editor);
        const dialog = page.waitForEvent("dialog");
        await page.evaluate(() => setTimeout(() => location.reload(), 0));
        const prompt = await dialog;
        assert.equal(prompt.type(), "beforeunload");
        await prompt.dismiss();
        await save.click();
        await page.locator("#" + editor + "-message").filter({ hasText: "Saved " }).waitFor();
        await page.reload({ waitUntil: "domcontentloaded" });
        await page.locator("#view-" + view + ".active:not([aria-busy])").waitFor();
        assert.equal(await firstField.inputValue(), "Edited " + editor);
      });
      await step(view + " retains a new record and Cancel restores the saved record", async () => {
        await add.click();
        await roundTrip("New " + editor);
        await cancel.click();
        assert.equal(await firstField.inputValue(), "Edited " + editor);
      });
    }
  }));

async function setupMaterials(page, origin, companies) {
  await createProfile(page, origin);
  await page.locator("#edit-profile-button").click();
  await page.locator("#profile-email").fill("synthetic@example.invalid");
  await page.locator("#profile-current-location").fill("Example City");
  await page.locator("#save-profile-button").click();
  await page.locator("#profile-message").filter({ hasText: "Profile saved." }).waitFor();
  return page.evaluate(async (companies) => {
    const { api } = await import("/ui/api.js");
    const urls = [];
    for (const company of companies) {
      const slug = company.toLowerCase().replaceAll(" ", "_");
      const result = await api.createJob({
        company, title: "Data Analyst", initial_status: "applied", source_name: slug + ".txt",
        source_text: company + " seeks a Data Analyst to prepare sales reports, study patterns and document trends. Requirements: experience with SQL and clear written communication.",
        source_url: "https://example.test/jobs/" + slug, posting_id: "", idempotency_key: crypto.randomUUID(),
      });
      urls.push(location.origin + "/#application-materials/" + result.job.id);
    }
    return urls;
  }, companies);
}

test("A late material response cannot strand or overwrite the next job", { timeout: 60_000 }, (t) =>
  withWorkflow(t, build, browser, async ({ page, origin, step }) => {
    const [a, b] = await step("create two jobs", () => setupMaterials(page, origin, ["First Labs", "Other Works"]));
    const salutation = page.locator("#cover-letter-salutation");
    const waitForLetter = (company) => page.waitForFunction((name) => {
      const input = document.querySelector("#cover-letter-salutation");
      return !input.disabled && input.value.includes(name);
    }, company);
    await step("load the first job", async () => {
      await page.goto(a);
      await waitForLetter("First Labs");
    });
    await step("go back while the second job is loading", async () => {
      const path = "/api/jobs/" + b.split("/").at(-1) + "/materials/cover-letter";
      const gate = Promise.withResolvers();
      await page.route("**" + path, async (route) => {
        await gate.promise;
        await route.continue();
      }, { times: 1 });
      const response = page.waitForResponse((r) => r.url().endsWith(path));
      try {
        await Promise.all([page.waitForRequest((r) => r.url().endsWith(path)), page.goto(b)]);
        await page.goBack({ waitUntil: "commit" });
        await waitForLetter("First Labs");
      } finally {
        gate.resolve();
        await (await response).finished();
      }
      assert.equal(await salutation.inputValue(), "Dear First Labs Hiring Team:");
      await page.goForward({ waitUntil: "commit" });
      await waitForLetter("Other Works");
    });
  }));

test("A current material editor copies the command and reports actual export outcomes", { timeout: 90_000 }, (t) =>
  withWorkflow(t, build, browser, async ({ page, origin, step }) => {
    const [url] = await step("create a job", () => setupMaterials(page, origin, ["Example Labs"]));
    await step("copy the command through the visible button", async () => {
      await page.goto(url);
      await page.locator("#cover-letter-salutation:enabled").waitFor();
      await page.evaluate(() => {
        Object.defineProperty(navigator, "clipboard", { value: { writeText: async (text) => { window.copied = text; } } });
      });
      await page.locator("#copy-cover-letter-ai-command").click();
      await page.waitForFunction(() => Boolean(window.copied));
      assert.match(await page.evaluate(() => window.copied), /material-context --connection \$connection --job-id [\w-]+ --kind cover_letter --pretty$/);
    });
    await step("prepare a valid letter and request a browser download", async () => {
      await page.locator("#cover-letter-salutation").fill("Dear Hiring Team:");
      await page.locator("#cover-letter-opening").fill("I would like to join your team.");
      await page.locator("#cover-letter-credential").fill("Sample graduate");
      for (const claim of ["Prepared weekly reports.", "Reviewed incoming requests."]) {
        await page.locator("#add-cover-letter-evidence-button").click();
        await page.locator('[data-cover-letter-item-field="claim"]').last().fill(claim);
      }
      const [download] = await Promise.all([
        page.waitForEvent("download"), page.locator('[data-cover-letter-export="txt"]').click(),
      ]);
      assert.match(download.suggestedFilename(), /_Cover_Letter_Example_Labs\.txt$/);
      await page.locator("#material-editor-message").filter({ hasText: "Download requested." }).waitFor();
    });
    await step("cancel, retry after an interruption, then save a renamed file", async () => {
      await page.evaluate(() => {
        let progress;
        window.careerHubDesktop = { ...window.careerHubDesktop, vaultExport: {
          onProgress(callback) {
            progress = callback;
            return () => { progress = null; };
          },
        } };
        document.addEventListener("click", (event) => {
          if (!event.target.download?.endsWith(".txt")) return;
          event.preventDefault();
          const url = event.target.href;
          progress({ url, status: "started" });
          progress({ url: url + "-other", status: "saved", filename: "Other.txt" });
          window.finishSave = (status) => {
            progress({ url, status, filename: status === "saved" ? "Selected name.txt" : "" });
            delete window.finishSave;
          };
        }, true);
      });
      const button = page.locator('[data-cover-letter-export="txt"]');
      const message = page.locator("#material-editor-message");
      for (const [outcome, expected] of [
        ["canceled", "Export canceled."], ["failed", "The export could not be saved."], ["saved", "Selected name.txt"],
      ]) {
        await button.click();
        await page.waitForFunction(() => Boolean(window.finishSave));
        assert.equal(await button.isDisabled(), true);
        assert.doesNotMatch(await message.textContent(), /saved\.|Other.txt/);
        await page.evaluate((status) => window.finishSave(status), outcome);
        await message.filter({ hasText: expected }).waitFor();
        assert.equal(await button.isEnabled(), true);
      }
    });
  }));
