import assert from "node:assert/strict";
import test from "node:test";
import { card, digest } from "../src/intake_ui_static/features/daily_applications.js";

const role = {
  job_id:"job_1", title:"Reliability Engineer", company:"Test Company",
  day:"2026-12-27", status:"review", questions:[],
};

test("evening summary separates prior starts, today’s submissions and uncertain deliveries", () => {
  const items = ["sent","uncertain","review","ready","skipped","blocked","submitted"].map((status) => ({...role,status,submitted:role.day}));
  items.push({...role,status:"submitted",submitted:"2026-12-28"});
  const summary = digest({today:"2026-12-28",settings:{limit:3},started:2,items});
  for (const expected of ["2/3 started today","4 to review","1 ready","1 submitted today"]) {
    assert.ok(summary.replace(/<[^>]*>/g,"").includes(expected));
  }
});

test("rolling starts and calendar submissions have separate labels and counts", () => {
  const summary=digest({today:"2026-12-28",settings:{rolling:true,limit:100},started:87,
    items:[{...role,status:"submitted",submitted:"2026-12-28"},{...role,status:"submitted",submitted:"2026-12-27"}]});
  assert.match(summary.replace(/<[^>]*>/g,""),/87\/100 started in 24h.*1 submitted today/);
});

test("employer, choices, answer and draft are text only", () => {
  const unsafe = '"><svg onload=alert(1)></svg>';
  const html = card({...role,job_id:unsafe,company:unsafe,title:unsafe,url:"javascript:alert(1)",
    recipient:unsafe,subject:unsafe,body:unsafe,questions:[
      {prompt:unsafe,source:"draft",answer:"</textarea>"+unsafe,evidence:unsafe},
      {prompt:"Location",choices:[unsafe],answer:unsafe,source:"saved"},
      {prompt:"Test",source:"employer",answer:"",action:true},
    ]},true);
  assert.doesNotMatch(html,/<svg|javascript:|data-act="deliver"|data-act="confirm"/);
  assert.match(html,/&lt;svg/);
  assert.match(html,/1\/3/);
  assert.match(html,/type="checkbox"/);
});

test("collapse only consecutive automatic fields and preserve original form order", () => {
  const html = card({...role,questions:[
    {prompt:"First name",source:"profile",answer:"Example"},
    {prompt:"Office",source:"saved",answer:"Remote"},
    {prompt:"Why Example?",source:"draft",answer:"A draft for review"},
    {prompt:"Email",source:"profile",answer:"test@example.test"},
    {prompt:"Start date?",source:"you",answer:""},
  ]},true);
  assert.equal((html.match(/class="daily-filled"/g)||[]).length,2);
  assert.match(html,/2 <span>filled automatically/);
  assert.ok(html.indexOf("Office") < html.indexOf("Why Example?"));
  assert.ok(html.indexOf("Why Example?") < html.indexOf(">Email<"));
  assert.ok(html.indexOf("</details>") < html.indexOf("Why Example?"));
  assert.match(html,/Question<\/span> 5 <span>of<\/span> 5/);
});

test("no action to resend an uncertain or already accepted message", () => {
  for (const status of ["uncertain","sent","sending","submitted","skipped"]) {
    const html=card({...role,status},true);
    assert.doesNotMatch(html,/data-act="(?:deliver|retry|answer)"/);
  }
  assert.match(card({...role,status:"uncertain"},true),/data-act="confirmed_unsent"/);
  assert.doesNotMatch(card({...role,status:"sent"},true),/data-act="confirmed_unsent"/);
  const ready={...role,status:"ready",recipient:"jobs@example.test",subject:"Application",body:"Hello"};
  assert.doesNotMatch(card(ready,true),/data-act="deliver"/);
  assert.match(card(ready,true,true),/data-act="deliver"/);
});
