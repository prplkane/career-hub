# Daily applications

## Decision and scope

Keep local preparation as the default. A daily limit counts new, distinct
applications started on the computer's local calendar day. An unanswered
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

## Later options

The first digest is in the app. A user-selected Telegram or email summary
can follow with its own authorization and a separate destination. A local
model or an explicitly connected agent can draft harder answers from the
same bounded evidence through the existing [agent workflows](agent_workflows.md).
Drafting authority must stay independent of delivery authority.
