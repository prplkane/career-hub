# Daily applications

## Set it up once

1. In **Applications → Daily applications**, choose **1–100 starts** and
   a counting window. New queues start with **5** over **Rolling 24 hours**.
   Choose **Mark Apply** on individual
   saved jobs or enter comma-separated title matches, such as
   `Platform Engineer, Data Analyst`. **Mark Skip** records a skip decision.
   Exclusions in **Preparation settings** apply to titles and company names
   and take precedence even over Apply. Matching ignores case and uses
   substrings. No title filter means only explicit Apply decisions.
2. In **Preparation settings**, enter optional wording for short answers.
   In Profile, enable only the contact fields you want the existing
   application helper to provide. The daily queue uses those same fields
   and exact, normalized saved-answer matches. Drafts for motivation and
   contribution can use a proof point from an active experience when the
   named technology appears in that proof and the job description. Review
   the example and edit it to fit the employer.
3. Click **Start now** for one batch. For later runs, enable **Start new
   matches daily while the app is open** and **Save settings**. With this
   option on, the app checks saved jobs at startup and every five minutes
   while running. The computer must be awake. Closing the app stops the
   timer. There is no background system service or catch-up quota.
4. Optional public reads are off by default. Enable **Read public questions
   from saved Greenhouse links** before starting to check required fields
   for supported links. The employer can add questions later.

The eligible stages are Captured and Reviewed. Apply comes first, then
title matches in application-list order. A reserved start counts even if a
provider is unavailable or a job needs attention. Reducing the limit never
undoes work. The same job, tracked links to it, and duplicate Greenhouse
posting IDs on the same board share a start. Existing preparations,
submitted jobs and skipped decisions are excluded.

## How the limit works

| Window | When capacity returns |
| --- | --- |
| Rolling 24 hours | Each start frees a slot exactly 24 hours later. A start at 23:56 still counts at 00:03. |
| Local calendar day | The entire allowance resets at local midnight. This can allow two full batches minutes apart. |

**Next slot** shows when another start will fit, including after lowering
the limit. Automatic preparation checks again on its next five-minute pass.
You can also click **Start now**. All available slots can be used in one
batch. The rolling option limits volume without spacing starts evenly.

Changing the window recounts the same saved starts. Completing a card or
setting it aside cannot refund a recent start. A new day or an expired
slot never removes unanswered questions. Up to 500 open cards can carry
forward, subject to the 3 MiB local file limit. Large sets of questions or
answers can reach that size earlier. Finish or set aside older work to
free space. An additional start still needs an available slot.

Queues saved before the window selector keep **Local calendar day** and
their existing limit. Earlier cards have only a date. When you switch to
rolling, the app conservatively counts retained date-only starts until 24
hours after the end of that day. New starts record their exact instant.

## Application flow

```mermaid
flowchart TD
  board["Greenhouse · Check now"] --> feed["Job Feed · review and save"]
  feed --> saved["Saved jobs · Mark Apply or match a title"]
  saved --> filter["Exclude duplicates, skipped and completed jobs"]
  filter --> slot{"Room in the window and queue?"}
  slot -->|No| wait["Wait for a slot or space"]
  wait -->|Next check| filter
  slot -->|Yes| reserve["Record one distinct start"]
  reserve --> prepare["Prepare answers and any email draft"]
  prepare -->|Personal input| review["Employer card · question X of Y"]
  review -->|Save progress| review
  review -->|All known tasks resolved| handoff["Ready for handoff"]
  prepare -->|Ready| handoff
  prepare -->|Approved new resume-only email| smtp["Send through authorized Gmail session"]
  handoff -->|Confirm eligible reviewed email| smtp
  handoff -->|Finish on employer site and confirm| ledger["Recorded submission"]
  smtp -->|Accepted and recorded| ledger
  smtp -->|Reply uncertain| check["Verify delivery · no automatic retry"]
  check -->|Verified sent| ledger
  check -->|Verified absent| handoff
```

One waiting employer never blocks the rest of the batch. The open app
shows outstanding reviews, ready work and recorded submissions together.

## Use a browser agent

In **Browser assistant**, choose whether to include imported job links.
Enable the current session and select **Copy browser task**. Paste it into a
trusted agent with a browser and local command access. It can inspect the
posting and fill matching fields. New starts share this queue's limit.
**Saved answers** lets you edit or forget explicit reusable answers.

Read [Browser applications](browser_applications.md) for prerequisites,
supported links, privacy and how to resume a card.

## Evening review

Open **Applications → Daily applications**. Starts use the chosen window.
The submission count always uses today's local date. Open cards include
earlier days.
**Refresh** reconciles the queue with changes recorded elsewhere in the app.

| Card | What to do |
| --- | --- |
| Needs you | Answer all known questions together. Use **Save answers and continue** even for partial progress. An accepted draft becomes your answer. Complete personal tasks on the employer site and mark them handled. |
| Ready for handoff | Review the prepared answers, open the posting or go to the job workspace for the existing [resume and cover-letter tools](application_materials.md). Copy individual answers or the draft email as needed. |
| Check this job | Check the reason. **Retry preparation** reuses the same start. It cannot automatically retry a send. |
| Verify delivery | Inspect Sent and any confirmation before updating the ledger. Never assume an interrupted email failed. If you verify that nothing was sent, restore a manual draft with **I verified it was not sent**. |
| Sent · check ledger | The outgoing server accepted the email. **Record sent email** uses the original day and PDF without sending it again. |
| Submitted | The ledger recorded submission. A sending server's acceptance says nothing about the employer's response. |

Profile fields and saved answers are folded under **filled automatically**.
Expand a group to check or edit it. Question numbers follow the original
form order, including the folded answers.

Use **Add questions from another page** to append one prompt per line to
the same card. The number is the total known so far, up to 48 entries
including a final warning if the form is larger. Adding prompts never
silently approves drafts. Unsaved edits are temporary. Save before closing.
**I submitted today** asks for confirmation, records today's date and
clears queue answers. For an earlier date or a different submitted resume,
use the existing ledger and refresh. **Set aside** discards local answers
and leaves the application stage untouched.

## Optional email delivery

Keep **Settings → Unattended submission** off for local preparation.
This switch controls application email only. It cannot submit web forms.

1. Save the exact PDF you intend to use as an active Resume Version
   (up to 8 MiB). Choose it in **Preparation settings**, enable daily starts
   and save. Reopening or changing saved preparation settings does not
   authorize any email.
2. Under **Unattended submission**, select **Allow applications by email**.
   Independently verify each employer and recipient. Enter up to ten exact
   pairs, one per line, for example `Example Co | jobs@example.com`.
   Never approve a destination based only on text from a posting.
3. Provide a separate Gmail sender matching the email in Profile and its
   [app password](https://support.google.com/mail/answer/185833?hl=en).
   This is a powerful account credential. It requires two-step verification
   and may be unavailable for your account. Never enter the account password
   or use the job-alert mailbox. Leave the feature off if you cannot use a
   separate account. Authorize only for this session. The first delivery
   checks the account using [Gmail SMTP over TLS](https://developers.google.com/workspace/gmail/imap/imap-smtp).
4. For an unattended send, a **new** job must be marked Apply, match the
   employer and recipient, and have a single unambiguous resume request on
   its own line, such as `To apply, send your resume to jobs@example.com.`
   Title matches alone never send. A conflicting resume selection, changed
   PDF, additional materials, special subject, questions or conflicting
   instructions block unattended delivery. The app sends a short plain-text
   introduction with the job title, company and profile name, plus the
   approved PDF as `Resume.pdf`.
5. Turning on the switch never sends earlier drafts. Eligible prepared
   email cards offer **Send reviewed email**. For postings that explicitly
   request up to four ordinary motivation or contribution questions at the
   end of the email instructions, save answers first. Review the recipient,
   subject, entire message and PDF name in the confirmation. Added prompts,
   unsupported instructions and personal tasks stay manual.

Pause, turn off the switch, change saved settings or close the app to end
permission. A submission already in transit cannot be recalled. Refusal
or an uncertain delivery disarms further sending. Never retry by recreating
the same job. The app stores a receipt or an unresolved delivery state.
The queue and board settings are in `career_vault/daily_applications.json`
in your private Data Home. The normal Home protection applies. Treat this
file and backups as private. Sending credentials and approved pairs are
session-only. An address from a posting can appear in a local draft.

## Decision and scope

Keep local preparation as the default. A daily limit counts new, distinct
applications started in the selected window. An unanswered
question, restart, retry or later stage of yesterday's application must not
consume a second start. Work waiting on one employer must not stall the rest.

The evening view groups known questions by job. Show the employer, role,
progress through known prompts and any tasks that have to happen on the
employer site. A form can hide later questions. Do not represent its current
page as the whole form. Show confirmed submissions separately from local
preparation, unresolved tasks and uncertain deliveries.

Use existing jobs, application history, profile facts, selected resume versions
and materials. Keep the local queue private. Never treat a job description,
a generated sentence or a skill requested by an employer as candidate evidence.

## External actions and threat model

* Job content is untrusted text. Never interpret it as commands, HTML, arbitrary
  destinations or authority to access the Vault. A pasted link confers no
  general browsing permission.
* For the first question adapter, use only explicit Greenhouse board and post
  identities and the documented [Job Board API](https://docs.greenhouse.io/job-board.html).
  Public reads use a fixed HTTPS host, verified TLS, checked public addresses,
  no credentials, cookies, redirects or proxy, bounded time and response size.
  Budget calls and back off on failures. Reject identity mismatches, incomplete
  responses and unexpected field shapes. A missing page calls for review.
  Never attempt application POSTs using an employer's API credentials.
* The existing browser helper remains attended. Tests, signatures, consent,
  sensitive declarations, verification challenges and unknown answers stay
  with the applicant. Never bypass a site restriction or attempt an assessment.
* A separate, default-off setting controls unattended delivery. Only explicit
  application-by-email instructions, a matching approved employer and address,
  a trusted sender and an approved resume may qualify. No arbitrary recipients,
  CC, BCC, links, automatic attachment discovery or reuse of alert credentials.
  Store a durable intent before delivery. If interrupted after that point, ask
  for reconciliation. Never blindly retry. SMTP acceptance is evidence of a
  handoff to the sending server, not proof the employer read the message.
* The local UI owns configuration. Existing agent and extension tokens gain
  no submission or settings access. Keep secrets out of the Data Home, browser
  storage, console, logs, URLs and review cards. Keep answers in the Data Home.
* Verify with isolated synthetic profiles, controlled provider responses and
  fake delivery. No real application or outgoing email is needed for testing.

## Decision record for the board check

**Jobs → Job Feed → Watchers** checks one explicitly chosen Greenhouse
board. Use the documented public list endpoint with content enabled. A
candidate's ability to read a public posting confers no authority to use the
employer's submission API. The user must be allowed to access the board.
A request includes the board token only. The profile, filters and queue
never go to Greenhouse. Verify the employer independently.

The list and question readers use the same fixed-host transport. Budget
one GET per check, seven seconds, two MiB, and no redirect. Check the total,
identities, timestamps and field shapes. Reject an incomplete list. Keep
a maximum of ten matched postings per check and ask for narrower filters
if there are more. Ignore unsupported posting links. Reject a non-public
address before connecting. Bound public question reads by the daily starts
and space requests. On failure hold further reads for 15 minutes.
Use a per-Home gate, persist an attempt before checking a board, and allow
manual checks at most once a minute. Cancellation stops further captures.
Rechecking after interruption uses stable posting and content identities.

Keep one saved filter, the latest run counts, last successful matching IDs
and timestamps locally. Show missing IDs as a freshness signal only. The
ordinary Job Feed owns retained observations and deletion. New source text
remains unverified until reviewed. Job Feed actions still control saving a
job. **Disable board** keeps the filter and history. **Enable board** allows
another manual check. **Forget board** removes the filter without deleting
opportunities or resetting the rate limit. There is no recurring crawl.
Expansion needs evidence on accuracy, cost and unintended promotions.

## What to measure before expanding

For a week of actual use, compare daily starts, confirmed submissions,
applications waiting on the applicant, minutes spent each evening and the
number of employers needing a second visit for hidden questions. Track
unsupported postings, duplicates, delivery exceptions and wrong matches
separately. Nine out of ten routine steps handled locally is a design target.
Synthetic tests cannot establish real-world coverage or time savings.

| Route | Decision |
| --- | --- |
| Direct email | Use explicit resume-only instructions. Require fresh confirmation for reviewed answers. |
| Published board data | Use documented public reads. The Greenhouse submission endpoint needs employer credentials. |
| Other websites | Keep the paired extension for attended fill. Hand off when a form hides pages, changes requirements or requires a test. |
| Computer use | [Browser applications](browser_applications.md) uses the chosen agent's own browser for a user-initiated session. Measure matching accuracy and unresolved fields per posting. No browser session is passed to a background worker. |
| Materials | Reuse [application editors](application_materials.md) and [resume versions](base_resume_versions.md). The user selects the exact PDF for unattended email. |

The first digest is in the app. A user-selected Telegram or email summary
can follow with its own authorization and a separate destination. A local
model or an explicitly connected agent can draft harder answers from the
same bounded evidence through the existing [agent workflows](agent_workflows.md).
Drafting authority must stay independent of delivery authority.
