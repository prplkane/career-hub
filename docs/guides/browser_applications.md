# Browser applications

Ask a trusted agent to inspect a posting, fill the fields it can verify,
and collect remaining questions on one Career Hub card. The desktop supplies
a local command client. The agent controls its own browser.

## Start a session

1. Open **Applications → Daily applications**. Pick 1–100 new starts for a
   rolling 24 hours or a calendar day. Mark saved jobs **Apply**, or add
   title matches and save them in **Preparation settings**. New postings,
   including ones from job alerts, need a matching title. Exclusions still
   apply. A saved job marked **Apply** takes priority.
2. To use job alerts, import an `.eml` file or sync your
   [dedicated alert mailbox](email_alert_setup.md) into Job Feed first.
   In **Browser assistant**, check **Include job links from imported
   email** before enabling the session. The agent can request links from
   the 100 most recent inbox or shortlisted email discoveries. Career Hub
   skips alerts that already have saved jobs.
   To change the permission, stop access, adjust the checkbox and enable it
   again. This feature does not connect to a mailbox.
3. Select **Enable for this session**, then **Copy browser task**. Paste into
   a trusted Codex or Claude session with both browser and local executable
   access. Keep Career Hub open. The pasted task includes the executable
   and connection paths when the desktop can verify them. For a checkout
   with repo skills, use `$career-hub-browser-apply` with that connection.
4. For a single job, specify the exact posting. For a batch, ask the agent to
   process the eligible queue. Existing cards come first. The agent should
   work through every reachable page before reporting outstanding steps.
   The daily counter limits new starts. It does not promise a number of
   completed submissions.

The app cannot start a vendor chat or wake a closed session. If either tool
is unavailable, use a session with both tools. A web-only chat cannot run
the local client. To stop future browser requests, select **Stop browser
access**, pause daily starts, or close the app. Stop the agent itself to
interrupt work it has already read. Daily email submission has separate
permissions in [Daily applications](daily_applications.md).

## From posting to review

```mermaid
flowchart TD
  A[Saved job or selected posting] --> C[Read and check the full posting]
  B[Imported job link if enabled] --> C
  C --> D{Existing daily card?}
  D -- Yes --> F[Inspect the form in the agent browser]
  D -- No --> E[Check title, exclusions and remaining starts]
  E -- Eligible --> G[Reserve one start and prepare the job]
  G --> F
  F --> H[Match empty controls to approved facts]
  H -- Known --> I[Fill and verify]
  H -- Missing answer or draft --> J[Review on one employer card]
  H -- Test or declaration --> K[Handle on the employer site]
  I -- More reachable fields --> F
  J -- Save and resume --> F
  I -- Last accessible page --> L[Check and submit yourself]
  K --> L
  L --> M[Record the actual submission in Career Hub]
```

**Evening review.** Check the counts at the top of Daily applications. A
card shows the employer, role and number of questions seen so far. Expand
the automatically filled group to check a value. An unseen conditional
page can add more prompts. The browser cannot certify that every page has
been seen. No form is submitted by these commands.

Review draft motivation answers, enter missing details and choose **Save
answers and continue**. Only check an on-site action after doing it yourself.
Ask the same agent to resume the queue, or use **Copy task to resume** on one
card. A fresh scan uses your saved answers. Resuming a card consumes no new
start, including after a restart or window change. After an actual submission,
use the existing confirmation in Career Hub to update the ledger.

## Remember an answer

> Remember my answer to “Which shift do you prefer?” for future applications.
> My answer is “Evenings”.

Use that request in a connected session, or select **Remember answer** next
to an eligible response and check the exact pair before confirming. Saving
a card alone never creates a reusable answer. **Saved answers** lets you
inspect, edit or forget the entry. Use **Reload saved answers** after an
agent adds one while the list is open. A conflict requires review in the app.

This is the same local, short-answer bank used by the application helper.
It normalizes Unicode, spaces and required markers. Matching tolerates case
and trailing punctuation. It never paraphrases the question or infers
similarity between different prompts. Use Profile and the helper's field
settings for contact details. Personal declarations, secrets, compensation
and company-specific writing do not belong in reusable answers. Future form
plans recheck the bank. A change cannot retract values already entered on
a site, in a draft or in an agent conversation.

## Local client

Use the connection shown under **Settings → Local agent connection**.
Run `career-hub-agent COMMAND --connection PATH` with the flags below.
Use UTF-8 JSON on standard input. Keep values out of shell arguments, logs,
URLs and clipboard history. Never read or share the connection file.

| Command and flags | Input | Result |
| --- | --- | --- |
| `browser-queue [--include-email] [--offset N]` | No stdin | Up to 50 links, available starts and optional next offset. Email links require both app permission and the flag. |
| `browser-start --stdin` | `{"job_id":"saved-id"}` or `{"url":"https://example.test/jobs/1","company":"Example","title":"Platform Engineer","text":"Full posting with responsibilities and requirements."}` | Job ID and local preparation state |
| `browser-form --stdin` | One visible page, as below | Ordered one-based decisions, current card state and remaining starts |
| `remember-answer --confirm-remember --stdin` | `{"question":"Which shift do you prefer?","answer":"Evenings"}` | `remembered` or `unchanged`. A conflicting value cannot overwrite the old answer. |

```json
{
  "job_id": "saved-id",
  "url": "https://example.test/jobs/1",
  "fields": [
    {"label": "Full name", "kind": "text"},
    {"label": "Which shift do you prefer?", "kind": "select", "choices": ["Mornings", "Evenings"]},
    {"label": "Preferred team?", "kind": "text"},
    {"label": "Complete an assessment", "kind": "manual"}
  ]
}
```

Send visible empty field labels in order. Supported kinds are `text`,
`textarea`, `email`, `tel`, `url`, `radio`, `select` and `manual`. Radio and select
fields require their actual choices. Do not send existing responses, markup,
passwords or session links. Up to 48 distinct questions fit on one card.
Fill only `fill` decisions on unchanged, empty fields and verify the result.
Leave `review` for the applicant and `on_site` for personal steps.

**What the client can check.** The agent reports the current URL and controls.
Career Hub checks them against the saved posting, job status and source
digest. It cannot independently inspect a third-party browser. Use public
HTTPS posting links. Common tracking parameters are removed. Known
Greenhouse identities, Lever application pages and Ashby application pages
can match their posting. A different destination, a sign-in redirect,
unrecognized query parameters or changed content can require a manual
handoff. Never substitute a posting URL to force a match.

**Shared data.** The session uses the existing owner-only agent connection.
Only give it to a trusted agent. Other commands on that connection retain
their existing access. The browser commands can return job links, company
and role, approved matching fields and answers for that application.
A chosen provider may process that information remotely. Career Hub never
passes a mailbox password, email body, browser cookie or full answer bank
through these commands. It makes no vendor API calls.

A browser fill can trigger an employer's autosave. Follow site restrictions
and obtain permission for any external disclosure. Do not automate tests,
signatures, declarations, uploads, payments, consent or final submission.
After a timeout, refresh the queue and inspect the card before retrying.
A prepared card is not evidence that an employer received anything.
