import assert from "node:assert/strict";
import fs from "node:fs/promises";
import path from "node:path";
import { before, after, test } from "node:test";
import { chromium } from "playwright";
import { buildFixture, withWorkflow } from "./fixture.mjs";

let build, browser;
before(async () => {
  build = await buildFixture();
  browser = await chromium.launch({ headless:true });
}, { timeout: 130_000 });
after(async () => { await browser?.close(); });

test("daily starts, review and later handoff stay separate from submissions", { timeout:120_000 }, (t) =>
  withWorkflow(t,build,browser,async ({page,step,origin,home}) => {
    page.setDefaultNavigationTimeout(30_000);
    let jobs;
    const daily = page.locator("#daily-applications");
    const item = (id) => daily.locator(`[data-job="${id}"]`);
    const idle = () => page.waitForFunction(() => document.querySelector("#daily-applications")?.getAttribute("aria-busy")==="false",null,{timeout:25_000});
    const shot = (file) => page.screenshot({path:path.join(path.dirname(home),file)});
    await step("create profile and saved jobs with synthetic instructions",async () => {
      await page.goto(origin+"/#profile",{waitUntil:"domcontentloaded"});
      assert.match(await page.title(),/Career Hub/);
      await page.locator("#vault-setup-name").fill("Synthetic Candidate");
      await page.locator("#vault-setup-create").click();
      await page.waitForFunction(() => !document.querySelector("#vault-setup-apply").disabled);
      await page.locator("#vault-setup-apply").click();
      await page.waitForFunction(() => document.querySelector("#profile-name")?.value==="Synthetic Candidate");
      await page.locator("#edit-profile-button").click();
      await page.locator("#profile-email").fill("synthetic@example.invalid");
      await page.locator("#profile-current-location").fill("Synthetic City");
      await Promise.all([
        page.waitForResponse((r) => r.url().endsWith("/api/vault/profile") && r.request().method() === "PUT" && r.status() === 200),
        page.locator("#save-profile-button").click(),
      ]);
      jobs = await page.evaluate(async () => {
        const {api} = await import("/ui/api.js");
        const create = async (company,title,suffix,instructions) => {
          const result=await api.createJob({
            source_text:`${company} is recruiting a ${title}. Responsibilities include building and maintaining internal software tools, testing scheduled workflows and working with a small engineering team.\n${instructions}`,
            source_name:`synthetic_${suffix}.txt`,company,title,
            source_url:`https://example.test/jobs/${suffix}`,posting_id:"",
            initial_status:"captured",idempotency_key:crypto.randomUUID(),
          });
          return result.job.id;
        };
        const one=await create("River Labs","Software Engineer","river","Why are you interested in this company?\nWhat date could you start?\nPlease complete a coding assessment.");
        const two=await create("Northwind","Platform Engineer","wind","To apply, send your resume to jobs@example.test.");
        const three=await create("Meadow","Data Analyst","meadow","What is your preferred office?");
        return {one,two,three};
      });
      await page.goto(origin+"/#applications");
      await page.locator(`[data-daily-intent="${jobs.one}"]`).click();
      await page.locator(`[data-daily-intent="${jobs.one}"][aria-pressed=true]`).waitFor();
    });
    await step("reject 101 starts and configure a two-job rolling batch",async () => {
      await daily.locator(":scope > summary").click();
      await idle();
      const limit=page.locator("#daily-limit");
      assert.equal(await limit.inputValue(),"5");
      assert.equal(await page.locator("#daily-window").inputValue(),"rolling");
      await limit.fill("101");
      await page.locator("#daily-start").click();
      assert.equal(await limit.evaluate((el)=>el.validity.rangeOverflow),true);
      assert.equal(await daily.locator(".daily-card").count(),0);
      await limit.fill("100");
      assert.equal(await limit.evaluate((el)=>el.validity.valid),true);
      await limit.fill("2");
      await page.locator("#daily-titles").fill("Platform Engineer");
      await page.locator("#daily-options > summary").click();
      await page.locator("#daily-intro").fill("I build tools that make routine work easier for operations teams.");
      await page.locator("#daily-options > summary").click();
    });
    await step("pause mid-batch, then resume despite a late response from the previous job",async () => {
      const path = "**/api/daily-applications";
      const captured = Promise.withResolvers();
      const release = Promise.withResolvers();
      // The real server saves the first job before the browser sees its reply.
      const delay = async route => {
        if (route.request().postDataJSON()?.action !== "run") return route.fallback();
        const response = await route.fetch();
        captured.resolve(response.status());
        await release.promise;
        await route.fulfill({response});
      };
      await page.route(path,delay);
      try {
        await page.locator("#daily-start").click();
        assert.equal(await captured.promise,200);
        await page.locator("#daily-pause").click();
        await page.locator("#daily-message").filter({hasText:"Daily starts and email submission are off."}).waitFor();
      } finally {
        release.resolve();
      }
      await idle();
      await page.unroute(path,delay);
      assert.equal(await daily.locator(".daily-card").count(),1);
      assert.equal(await page.locator("#daily-pause").isVisible(),false);
      await page.locator("#daily-start").click();
      await idle();
      assert.equal(await daily.locator(".daily-card").count(),2,await daily.innerText());
      assert.equal(await item(jobs.three).count(),0);
      assert.match(await item(jobs.one).innerText(),/Question 1 of 3/);
      assert.equal(await item(jobs.one).locator("[data-answer]").count(),3);
      assert.match(await item(jobs.one).locator("textarea").first().inputValue(),/River Labs/);
      assert.equal(await item(jobs.one).locator('input[type="checkbox"]').isChecked(),false);
      assert.match(await item(jobs.two).textContent(),/jobs@example.test/);
      assert.match(await page.locator("#daily-summary").innerText(),/0 submitted today/);
      await shot("review.png");
    });
    await step("save partial answers, reload, then resolve the remaining personal task",async () => {
      await item(jobs.one).locator("textarea").nth(1).fill("Next month");
      await item(jobs.one).locator(".daily-more > summary").click();
      await item(jobs.one).locator("[data-extra]").fill("Preferred office?\nWhat would you bring to the team?");
      await item(jobs.one).locator("[data-act=append]").click();
      await idle();
      assert.equal(await item(jobs.one).locator("[data-answer]").count(),5);
      assert.equal(await item(jobs.one).locator("[data-answer]").nth(1).inputValue(),"Next month");
      assert.match(await item(jobs.one).innerText(),/Question 5 of 5/);
      assert.equal(await item(jobs.one).getByText("Review draft").count(),2);
      await item(jobs.one).locator("[data-answer]").nth(3).fill("Remote");
      await item(jobs.one).locator("[data-act=answer]").click();
      await idle();
      await page.reload();
      await daily.locator(":scope > summary").click();
      await idle();
      assert.equal(await item(jobs.one).locator("textarea").nth(1).inputValue(),"Next month");
      await item(jobs.one).locator("input[type=checkbox]").check();
      await item(jobs.one).locator("[data-act=answer]").click();
      await idle();
      assert.match(await page.locator("#daily-summary").innerText(),/2 ready/);
      await page.locator("#daily-start").click();
      await idle();
      assert.equal(await daily.locator(".daily-card").count(),2);
      assert.match(await page.locator("#daily-summary").innerText(),/2\/2 started in 24h/);
      const next=page.locator("#daily-next time");
      assert.equal(await next.isVisible(),true);
      const hours=(Date.parse(await next.getAttribute("datetime"))-Date.now())/3600000;
      assert.ok(hours>23.9 && hours<=24);
      assert.equal(await page.locator("#daily-window").inputValue(),"rolling");
    });
    await step("reconcile an externally confirmed application and inspect settings",async () => {
      await page.evaluate(async (id) => {
        const {api} = await import("/ui/api.js");
        const view = await api.dailyApplications();
        await api.saveApplicationStatus(id,{status:"applied",occurredAt:view.today,note:"Synthetic external confirmation"});
      },jobs.two);
      await page.locator("#daily-refresh").click();
      await idle();
      assert.match(await item(jobs.two).innerText(),/Submitted/);
      assert.match(await page.locator("#daily-summary").innerText(),/1 submitted today/);
      page.once("dialog",dialog => dialog.dismiss());
      await item(jobs.one).locator("[data-act=confirm]").click();
      await idle();
      assert.match(await page.locator("#daily-summary").innerText(),/1 submitted today/);
      page.once("dialog",dialog => dialog.accept());
      await item(jobs.one).locator("[data-act=confirm]").click();
      await idle();
      assert.match(await page.locator("#daily-summary").innerText(),/2 submitted today/);
      assert.equal(await item(jobs.one).locator("[data-answer]").count(),0);
      await page.locator("#daily-options > summary").click();
      await page.locator("#daily-delivery-settings").click();
      await page.locator("#interface-settings-panel:popover-open").waitFor();
      assert.equal(await page.locator("#daily-allow").isChecked(),false);
      await page.locator("#daily-allow").check();
      await page.locator("#daily-rules").waitFor();
      assert.equal(await page.locator("#daily-confirm").isChecked(),false);
      await page.keyboard.press("Escape");
      await page.locator("#daily-options > summary").click();
      await page.setViewportSize({width:390,height:844});
      assert.equal(await daily.evaluate(el => el.scrollWidth<=el.clientWidth+1),true);
      await shot("narrow.png");
    });
    await step("opt into startup, finish a third match, pause while keeping the queue",async () => {
      await page.locator("#daily-window").selectOption("calendar");
      await page.locator("#daily-limit").fill("3");
      await page.locator("#daily-titles").fill("Data Analyst");
      await page.locator("#daily-options > summary").click();
      await page.locator("#daily-enabled").check();
      await page.locator("#daily-save-settings").click();
      await idle();
      await page.reload({waitUntil:"domcontentloaded"});
      await item(jobs.three).waitFor({state:"attached",timeout:30_000});
      await daily.locator(":scope > summary").click();
      await idle();
      assert.match(await page.locator("#daily-summary").innerText(),/3\/3 started today/);
      assert.equal(await page.locator("#daily-window").inputValue(),"calendar");
      const midnight=new Date(await page.locator("#daily-next time").getAttribute("datetime"));
      assert.equal(midnight.getHours()+midnight.getMinutes()+midnight.getSeconds(),0);
      assert.equal(await daily.evaluate(el => el.scrollWidth<=el.clientWidth+1),true);
      await page.locator("#daily-pause").click();
      await page.locator("#daily-pause").waitFor({state:"hidden"});
      assert.equal(await page.locator("#daily-enabled").isChecked(),false);
      assert.equal(await daily.locator(".daily-card").count(),3);
      await shot("phone-review.png");
      await item(jobs.three).locator("[data-answer]").fill("Remote preferred");
      const nextLabel = await page.locator("#daily-next time").textContent();
      await page.evaluate(() => window.CareerHubLocale.applyPreference("ru"));
      assert.notEqual(await page.locator("#daily-next time").textContent(),nextLabel);
      await daily.getByText("Ежедневные отклики",{exact:true}).waitFor();
      assert.equal(await item(jobs.three).locator("[data-answer]").inputValue(),"Remote preferred");
      assert.match(await item(jobs.three).innerText(),/What is your preferred office/);
      assert.equal(await daily.evaluate(el => el.scrollWidth<=el.clientWidth+1),true);
      await shot("russian.png");
      await page.evaluate(() => window.CareerHubLocale.applyPreference("en"));
    });
    await step("set aside a carried card when the service omits it from today's results",async () => {
      // Model an older date-only reservation in this isolated test Home.
      const file = path.join(home,"career_vault","daily_applications.json");
      const state = JSON.parse(await fs.readFile(file,"utf8"));
      const carried = state.items.find((i) => i.job_id === jobs.three);
      carried.day = new Date(Date.parse(carried.day) - 86400000).toISOString().slice(0,10);
      delete carried.started_at;
      await fs.writeFile(file,JSON.stringify(state));
      await page.locator("#daily-refresh").click();
      await idle();
      assert.ok((await item(jobs.three).innerText()).includes(carried.day));
      page.once("dialog",dialog => dialog.accept());
      await item(jobs.three).locator("[data-act=skip]").click();
      await idle();
      assert.equal(await item(jobs.three).count(),0);
      assert.match(await page.locator("#daily-message").innerText(),/Job set aside/);
      assert.match(await page.locator("#daily-summary").innerText(),/0 to review/);
    });
  }));

test("watcher validates the board selection and displays a synthetic result", { timeout:60_000 }, (t) =>
  withWorkflow(t,build,browser,async ({page,step,origin}) => {
    page.setDefaultNavigationTimeout(30_000);
    let request;
    await step("use a local fixture in place of any outbound board read",async () => {
      await page.goto(origin+"/#job-feed",{waitUntil:"domcontentloaded"});
      await page.locator('[data-discovery-mode="watchers"]').click();
      const view=await page.evaluate(async () => (await import("/ui/api.js")).api.dailyApplications());
      await page.route("**/api/daily-applications",async (route) => {
        if (route.request().method()!=="POST") return route.continue();
        request=route.request().postDataJSON();
        if (!["check_board","disable_board","enable_board"].includes(request.action)) return route.abort();
        await route.fulfill({json:{ ...view,watch:{filter:request.filter || {},disabled:request.action==="disable_board",attempt:1780000000,status:"ok",total:3,
          matched:2,created:1,updated:0,duplicates:1,skipped:0,missing:0} }});
      });
      const form = page.locator("#board-check");
      await form.locator('[name=company]').fill("Synthetic Labs");
      await form.locator('[name=titles]').fill("Engineer");
      await form.locator('[name=location]').fill("Remote");
      await form.locator('[name=exclude]').fill("Senior");
      await form.locator('[name=token]').fill("https://example.test/path");
      await page.locator("#board-run").click();
      assert.equal(request,undefined);
      await form.locator('[name=token]').fill("synthetic");
      await page.locator("#board-run").click();
      await page.locator("#board-result strong").first().waitFor();
      assert.deepEqual(request,{action:"check_board",revision:view.revision,filter:{company:"Synthetic Labs",
        titles:"Engineer",location:"Remote",exclude:"Senior",token:"synthetic"}});
      assert.match(await page.locator("#board-result").innerText(),/2 matched/);
      await page.locator("#board-enabled").click();
      await page.locator("#board-check[aria-busy=false] #board-run:disabled").waitFor();
      assert.equal(await form.locator('[name=token]').inputValue(),"synthetic");
      await page.locator("#board-enabled").click();
      await page.locator("#board-run:enabled").waitFor();
      await page.locator("#board-open-feed").click();
      await page.locator('[data-discovery-mode="feed"][aria-pressed=true]').waitFor();
    });
  }));
