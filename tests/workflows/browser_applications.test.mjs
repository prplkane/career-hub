import assert from "node:assert/strict";
import { execFile, spawnSync } from "node:child_process";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { before, after, test } from "node:test";
import { chromium } from "playwright";
import { buildFixture, withWorkflow } from "./fixture.mjs";

const repo = fileURLToPath(new URL("../../", import.meta.url));
let build, browser, executable;
before(async () => {
  build = await buildFixture();
  executable = path.join(build.root, process.platform === "win32" ? "career-hub-agent.exe" : "career-hub-agent");
  await promisify(execFile)(process.env.CAREER_HUB_GO_EXECUTABLE || "go",
    // Match the desktop compiler flags so the test reuses its Go build cache.
    ["build", "-buildvcs=false", "-trimpath", "-mod=readonly", "-ldflags=-buildid=", "-o", executable, "./cmd/career-hub-agent"], {
      cwd:path.join(repo,"backend"), windowsHide:true, timeout:120_000,
      env:{...process.env, CGO_ENABLED:"0", GOTOOLCHAIN:"local"},
    });
  browser = await chromium.launch({headless:true});
}, {timeout:250_000});
after(async () => { await browser?.close(); });

function client(home) {
  return (command, payload, flags = [], want = "") => {
    const args = [command,"--connection",path.join(home,"session","agent-connection.json"),...flags];
    if (payload) args.push("--stdin");
    const result = spawnSync(executable,args,{windowsHide:true, encoding:"utf8", timeout:45_000,
      input:payload && JSON.stringify(payload)});
    assert.equal(result.stderr, "");
    const value = JSON.parse(result.stdout);
    assert.equal(value.error_code || "", want, command + " returned " + (value.error_code || "success"));
    assert.equal(result.status, want ? 1 : 0);
    return value;
  };
}

const posting = "https://jobs.example.test/jobs/quality-101";
const question = "Which shift do you prefer?";
const sample = `<!doctype html><html lang="en"><meta charset="utf-8"><title>Example Systems • Platform Engineer</title>
<style>body{max-width:720px;margin:0 auto;font:18px/1.5 system-ui;color:#192638}h1{margin-bottom:0}
header{min-height:100vh}small{font-size:15px;color:#546478}label{display:block;margin-block:16px}
input,select,button{display:block;padding:10px;width:100%;font:inherit;box-sizing:border-box}
button{background:#13386b;color:white;border:0;margin:24px 0}</style>
<header><h1>Platform Engineer</h1><strong>Example Systems</strong>
<p>Build and maintain reliable job scheduling tools for a distributed engineering team. Partner with product managers, run deployment reviews and improve our internal platform.</p>
</header><form><small>Synthetic employer form · no submission</small>
<label>Full name<input></label>
<label>Email<input type="email"></label>
<label>${question}<select><option value="">Choose</option><option>Mornings</option><option>Evenings</option></select></label>
<label>Preferred team?<input></label>
<label>Work authorization<input></label>
<label>Existing response<input value="Keep this"></label>
<button>Submit application</button></form></html>`;

test("an imported lead reaches an isolated browser with explicit answer memory and one review card", { timeout:150_000 }, (t) =>
  withWorkflow(t,build,browser,async ({page,step,origin,home}) => {
    const cli = client(home);
    const daily = page.locator("#daily-applications");
    const idle = () => page.waitForFunction(() => document.querySelector("#daily-applications")?.getAttribute("aria-busy")==="false",null,{timeout:25_000});
    const shot = (file) => page.screenshot({path:path.join(path.dirname(home),file)});
    const warnings = [];
    page.on("console", m => { if (m.type()==="warning") warnings.push(m.text().slice(0,140)); });
    await step("create a profile, allow only the name and import a synthetic job alert", async () => {
      await page.goto(origin+"/#profile",{waitUntil:"domcontentloaded"});
      assert.match(await page.title(),/Career Hub/);
      await page.locator("#vault-setup-name").fill("Riley Carter");
      await page.locator("#vault-setup-create").click();
      await page.waitForFunction(() => !document.querySelector("#vault-setup-apply").disabled);
      await page.locator("#vault-setup-apply").click();
      await page.waitForFunction(() => document.querySelector("#profile-name")?.value==="Riley Carter");
      // Materials need a complete contact block. Keep email disabled for
      // browser matching so this also proves a real profile value stays private.
      await page.locator("#edit-profile-button").click();
      await page.locator("#profile-email").fill("riley@example.invalid");
      await page.locator("#profile-current-location").fill("Demo City");
      await Promise.all([
        page.waitForResponse(r=>r.url().endsWith("/api/vault/profile")&&r.request().method()==="PUT"&&r.status()===200),
        page.locator("#save-profile-button").click(),
      ]);
      await page.evaluate(async () => {
        const {api}=await import("/ui/api.js");
        const c=await api.getApplicationHelperConfiguration();
        await api.updateApplicationHelperConfiguration(["full_name"],c.revision);
      });
      await page.goto(origin+"/#job-feed");
      await page.locator('[data-discovery-mode="email"]').click();
      await page.locator(".email-import-fallback > summary").click();
      await page.locator("#email-import-files").setInputFiles(path.join(repo,"tests/fixtures/email_alerts/capture_quality_drift.eml"));
      const [imported]=await Promise.all([
        page.waitForResponse(r=>r.url()===origin+"/api/discoveries/email-imports"),
        page.locator("#email-import-button").click(),
      ]);
      assert.equal(imported.status(),201);
      await page.goto(origin+"/#applications");
      await daily.locator(":scope > summary").click();
      await idle();
      await page.locator("#daily-limit").fill("1");
      await page.locator("#daily-titles").fill("Platform Engineer");
      await page.locator("#daily-options > summary").click();
      await page.locator("#daily-save-settings").click();
      await idle();
      await page.locator("#daily-options > summary").click();
    });

    await step("opt in for the session, check mailbox isolation and remember only an explicit pair", async () => {
      cli("browser-queue",null,[],"AGENT_BROWSER_DISABLED");
      await page.locator("#browser-assistant > summary").click();
      await page.locator("#browser-toggle").click();
      await page.locator("#browser-copy").waitFor();
      cli("browser-queue",null,["--include-email"],"AGENT_BROWSER_EMAIL_DISABLED");
      await page.locator("#browser-toggle").click();
      await page.locator("#browser-email").check();
      await page.locator("#browser-toggle").click();
      await page.locator("#browser-copy").waitFor();
      assert.equal(await page.locator("#browser-email").isDisabled(),true);
      await page.context().grantPermissions(["clipboard-read","clipboard-write"],{origin});
      await page.locator("#browser-copy").click();
      await page.waitForFunction(()=>document.querySelector("#browser-message")?.textContent.startsWith("Task copied"));
      const task=await page.evaluate(()=>navigator.clipboard.readText());
      assert.match(task,/browser-queue --include-email/);
      assert.doesNotMatch(task,/Riley|@example|session_token/);
      assert.equal(cli("browser-queue").items,undefined);
      const leads=cli("browser-queue",null,["--include-email"]);
      assert.equal(leads.items?.length,1);
      assert.equal(leads.items[0].url,posting);
      assert.equal(leads.items[0].source,"email");
      assert.doesNotMatch(JSON.stringify(leads),/message-id|@example|new role matches/i);
      const pair={question,answer:"Mornings"};
      cli("remember-answer",pair,[],"AGENT_MATERIAL_ARGUMENTS_INVALID");
      const receipt=cli("remember-answer",pair,["--confirm-remember"]);
      assert.deepEqual(receipt,{schema_version:1,command:"remember-answer",result:"remembered"});
      assert.equal(cli("remember-answer",pair,["--confirm-remember"]).result,"unchanged");
      cli("remember-answer",{question,answer:"Nights"},["--confirm-remember"],"AGENT_BROWSER_MEMORY_CONFLICT");
      await page.locator("#answer-bank > summary").click();
      await page.locator('[data-memory="edit"]').click();
      await page.locator("[data-value]").fill("Evenings");
      await page.locator('[data-memory="save"]').click();
      await page.locator("#answer-list p").filter({hasText:"Evenings"}).waitFor();
      await shot("browser-session.png");
    });

    // Use a second context without Career Hub's session preload. The test
    // never contacts a job site, accesses mail or submits a form.
    const site = await browser.newContext({ viewport:{width:980,height:800}, serviceWorkers:"block" });
    const network = [];
    try {
      const employer = await site.newPage();
      await site.route("**/*", async (route) => {
        if (route.request().url()===posting && route.request().resourceType()==="document" && !network.length) {
          network.push("posting");
          return route.fulfill({contentType:"text/html",body:sample});
        }
        network.push("unexpected");
        return route.abort();
      });
      let job, plan, request;
      const card=daily.locator(".daily-card");
      await step("read the full posting below the fold, reserve one slot, and verify the page identity",async () => {
        await employer.goto(posting);
        await employer.locator("form").scrollIntoViewIfNeeded();
        assert.ok(await employer.evaluate(()=>window.scrollY>0));
        const start={url:employer.url(),title:await employer.locator("h1").innerText(),
          company:await employer.locator("header strong").innerText(),text:await employer.locator("header").innerText()};
        const result=cli("browser-start",start);
        job=result.job_id;
        assert.equal(result.remaining,0);
        assert.ok(job);
        assert.equal(cli("browser-start",start).job_id,job);
        assert.equal(cli("browser-start",{job_id:job}).job_id,job);
        cli("browser-start",{...start,url:posting+"2"},[],"AGENT_BROWSER_LIMIT");
        const current=cli("browser-queue",null,["--include-email"]);
        assert.equal(current.items.length,1);
        assert.equal(current.items[0].source,"daily");
        const fields=await employer.locator("label").evaluateAll(rows=>rows.map(label=>{
          const input=label.querySelector("input,select");
          const field={label:label.firstChild.textContent,kind:input.type};
          if(input.tagName==="SELECT"){
            field.kind="select";
            field.choices=[...input.options].filter(o=>o.value).map(o=>o.textContent);
          }
          return field;
        }));
        request={job_id:job,url:employer.url(),fields};
        cli("browser-form",{...request,url:posting+"-wrong"},[],"AGENT_BROWSER_JOB_MISMATCH");
        plan=cli("browser-form",request);
        assert.deepEqual(plan.fields.map(f=>f.action),["fill","review","fill","review","on_site","review"]);
        assert.equal(plan.fields[0].source,"profile");
        assert.equal(plan.fields[2].source,"saved");
      });
      await step("apply only the plan to empty controls and verify untouched fields",async () => {
        const controls=employer.locator("input,select");
        for (const f of plan.fields) {
          const field=controls.nth(f.index-1);
          if (f.action!=="fill" || await field.inputValue()) continue;
          if(request.fields[f.index-1].kind==="select") await field.selectOption({label:f.value});
          else await field.fill(f.value);
        }
        assert.deepEqual(await controls.evaluateAll(rows=>rows.map(r=>r.value)),["Riley Carter","","Evenings","","","Keep this"]);
        await employer.screenshot({path:path.join(path.dirname(home),"employer.png")});
        await page.locator("#daily-refresh").click();
        await idle();
        await page.locator("#answer-bank > summary").click();
        await page.locator("#browser-assistant > summary").click();
        await card.locator(".daily-role").filter({hasText:"Example Systems"}).waitFor();
        assert.equal(await card.count(),1);
        const emailField=card.locator(".daily-question").filter({hasText:"Email"});
        assert.equal(await emailField.locator('[data-act="remember"]').count(),0);
      });
      await step("append a later page while editing, save once and resume without automatic memory",async () => {
        const team=card.locator(".daily-question").filter({hasText:"Preferred team?"});
        await team.locator("textarea").fill("Data Platform");
        const next={...request,fields:[{kind:"text",label:"Preferred timezone?"}]};
        cli("browser-form",next);
        cli("browser-form",next);
        await card.locator(".daily-question").filter({hasText:"Preferred timezone?"}).waitFor({timeout:17_000});
        assert.equal(await team.locator("textarea").inputValue(),"Data Platform");
        assert.equal(await card.locator("[data-answer]").count(),7);
        assert.match(await card.innerText(),/Question 7 of 7/);
        await card.locator('[data-act="answer"]').click();
        await idle();
        assert.equal(cli("browser-form",request).fields[3].value,"Data Platform");
        await card.locator('[data-act="resume-browser"]').click();
        await card.locator("[data-card-message]").filter({hasText:"Task copied"}).waitFor();
        const resume=await page.evaluate(()=>navigator.clipboard.readText());
        assert.ok(resume.includes(JSON.stringify(job)));
        assert.doesNotMatch(resume,/--include-email|Riley|Evenings|Data Platform/);
        await page.locator("#answer-bank > summary").click();
        await page.locator("#answer-list article").waitFor();
        assert.equal(await page.locator("#answer-list article").count(),1);
        const positionCard = async () => {
          await card.evaluate(async el=>{
            await Promise.allSettled(document.getAnimations().map(animation=>animation.finished));
            el.scrollIntoView({block:"start",behavior:"instant"});
          });
          await page.waitForFunction(()=>{
            const el=document.querySelector(".daily-card summary");
            const rect=el.getBoundingClientRect();
            return el.contains(document.elementFromPoint(rect.left+28,rect.top+rect.height/2));
          });
        };
        await positionCard();
        await shot("browser-card.png");
        await page.setViewportSize({width:390,height:844});
        await positionCard();
        assert.equal(await daily.evaluate(el=>el.scrollWidth<=el.clientWidth+1),true);
        await shot("browser-mobile.png");
        await page.setViewportSize({width:1280,height:900});
      });
      await step("forget the answer, reject a cached fill and opt in from the card",async () => {
        page.once("dialog",dialog=>dialog.accept());
        await page.locator('[data-memory="forget"]').click();
        await page.locator("#answer-list").getByText(/No saved answers/).waitFor();
        const again=cli("browser-form",request);
        assert.deepEqual(again.fields[2],{index:3,action:"review"});
        assert.equal(again.remaining,0);
        const team=card.locator(".daily-question").filter({hasText:"Preferred team?"});
        page.once("dialog",dialog=>dialog.accept());
        await team.locator('[data-act="remember"]').click();
        await page.locator("#answer-list p").filter({hasText:"Data Platform"}).waitFor();
        assert.deepEqual(network,["posting"]);
        assert.deepEqual(warnings,[]);
      });
      await step("stop access and verify the saved answer survives a reload",async () => {
        await page.locator("#browser-assistant > summary").click();
        await page.locator("#browser-toggle").click();
        await page.locator("#browser-copy").waitFor({state:"hidden"});
        cli("browser-queue",null,[],"AGENT_BROWSER_DISABLED");
        await page.reload();
        await daily.locator(":scope > summary").click();
        await idle();
        await page.locator("#answer-bank > summary").click();
        await page.locator("#answer-list p").filter({hasText:"Data Platform"}).waitFor();
        assert.equal(await card.count(),1);
        assert.match(await page.locator("#daily-summary").innerText(),/1\/1/);
      });
    } finally { await site.close(); }
  }));
