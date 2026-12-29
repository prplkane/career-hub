# Career Hub

A local-first desktop app for running a job search from evidence: keep a
verified record of your experience, capture job descriptions, see where you
match and where you don't, and prepare resumes and cover letters that only
claim what you can back up.

[![Download for Windows](https://img.shields.io/github/v/release/prplkane/career-hub?label=Download%20for%20Windows&logo=windows&style=for-the-badge&color=2f6f9f)](https://github.com/prplkane/career-hub/releases/latest)

[![CI](https://github.com/prplkane/career-hub/actions/workflows/ci.yml/badge.svg)](https://github.com/prplkane/career-hub/actions/workflows/ci.yml)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)

Everything runs on your computer. There is no account, no cloud sync and no
telemetry, and the app itself makes no AI API calls. Career records live in
your private Data Home. Optional board reads and email delivery are described
in [Daily applications](docs/guides/daily_applications.md).

## What it does

- **Career Vault.** Import a resume, review each extracted fact, and approve
  only what is accurate. Approved roles, projects, skills and evidence become
  the single source for everything the app writes.
- **Job intake and assessment.** Paste or capture a job description. Career
  Hub normalizes the requirements, checks them against your Vault, and shows
  matched evidence, gaps and eligibility blockers. Matching is deterministic,
  so the same inputs give the same result.
- **Application materials.** Build a job-specific resume plan and cover letter
  from approved evidence, edit them in constrained editors that flag stale or
  unsupported claims, and export DOCX, PDF or plain text.
- **Daily applications.** Limit new starts over a rolling 24 hours or
  a local calendar day. Review outstanding questions by employer. A manual Greenhouse
  check brings matching postings into Job Feed. Submission is manual by
  default, with an optional session setting for approved application emails.
- **[Browser assistant](docs/guides/browser_applications.md).** Ask a trusted
  local agent to inspect job postings, fill matching fields and group open
  questions in Career Hub. Explicitly remember short answers, then edit or
  forget them in the app. Your chosen agent may process data remotely.
- **Application tracking.** A ledger records each application's status,
  materials and history, with explicit backup and restore.
- **Data Home encryption.** Windows-account unlock, a printable recovery key
  and portable encrypted backups protect stored career records. See the
  [encryption and recovery guide](docs/guides/data_home_encryption.md).
- **Demand and gaps.** Across saved jobs, see which skills are asked for most
  and how well your evidence covers them.
- **Email job alerts.** A dedicated Gmail connection brings job-alert emails
  into the same deduplicated feed as manual captures.
- **Capture from the browser.** An extension for Chrome, Edge and Firefox,
  paired once with a one-time code, captures job pages and can fill empty
  application fields with answers you approved. It never submits a form.
- **Works with your own AI tools.** The `career-hub-agent` command line gives a
  coding agent you already use scoped access to prepare materials for one job.
  It can save drafts, but it never submits applications or adds candidate
  facts.

## Install

1. Download `CareerHub-…-Setup.exe` from the
   [latest release](https://github.com/prplkane/career-hub/releases/latest).
2. Run it. Builds are not code-signed yet, so Windows SmartScreen may warn on
   first run: choose **More info → Run anyway**.
3. Stable releases update from **Settings → Check for updates**. If you use
   Dev 0.3.2, use a Dev build with **Export Career Vault** to save your profile.
   Install Stable alongside Dev and import the archive during Stable setup.
4. Optional: to use the browser extension, turn on **Settings → Browser
   extension**, restart Career Hub, then pair the extension once with the code
   from **Settings → Pair browser extension**.

Windows 10 or later (x64) is required. Each release lists SHA-256 checksums in
`SHA256SUMS.txt`.

## How it is built

| Part | Technology | Role |
| --- | --- | --- |
| Desktop host | Electron 44 | Starts and supervises the backend, loads only its loopback origin, installs updates |
| Backend | Go 1.27 | Local HTTP API on `127.0.0.1`, domain logic, document rendering |
| Storage | YAML, Markdown, SQLite ([ncruces/go-sqlite3](https://github.com/ncruces/go-sqlite3), no cgo) | Human-readable records plus SQLite for high-churn data |
| Secrets | Windows DPAPI and Credential Manager | Protects connector credentials and sensitive documents at rest |
| UI | HTML, CSS, JavaScript ES modules | No framework and no build step |
| Browser extension | Manifest V3 | Job and form capture through a paired, revocable credential |

The local API admits only the owner's own clients: the desktop window, the
paired browser extension and the `career-hub-agent` client, each with its own
scoped credential that is never returned over HTTP.

Engineering practices:

- CI on every change: Go formatting, `go vet` for Linux and Windows,
  `govulncheck`, the portable Go suite, desktop and UI tests, a Windows build
  with a startup smoke test, Gitleaks and Trivy.
- Dependencies are pinned, with hash-pinned Python tools and grouped Dependabot
  updates.
- Releases are built by CI from a tagged commit that has passed its checks.
- A repository gate rejects personal data and private paths before they can be
  committed.

## Product scope

Career Hub uses approved candidate facts. Board checks use a public read
API. The app does not crawl arbitrary sites, sign into employer portals,
complete assessments or submit web forms. Optional unattended delivery is
limited to new jobs marked Apply with simple resume-only email instructions,
an approved employer and recipient, and a selected PDF.

Adding a resume offers two paths. **Update Career Vault** runs extraction,
review and explicit approval. **Save for applications** stores the resume as
an immutable Resume Version for reuse without changing the Vault. Processed
imports are workflow artifacts, not application Resume Library items.

## Build from source

Windows x64 with Go 1.27.5 and Node 24.19.0:

```powershell
npm ci --ignore-scripts
npm --prefix desktop ci
npm --prefix desktop run build:go-sidecar
.\scripts\start_career_hub.ps1
```

To build an installer from your current working files, run `npm run build:local`
from the root after installing the desktop dependencies. The Windows Dev installer
is in `desktop/out/local/make/squirrel.windows/x64/`. You can build before
committing, and open a PR here when your change is ready for review.

Development data lives in `%LOCALAPPDATA%\CareerHub\dev`, never in the
checkout. Run the checks:

```powershell
Push-Location backend; go test ./cmd/... ./internal/...; Pop-Location
npm --prefix desktop test
npm run test:fast
python -m unittest discover -s tests -q
```

See [Start Here](START_HERE.md) for the full workflow,
[local development](docs/guides/local_development.md) and the
[documentation index](docs/README.md).

## Repository layout

```text
backend/     Go module: sidecar server, agent client, domain packages
desktop/     Electron host, packaging, desktop tests
src/         Browser UI served by the sidecar, shared read-only catalogs
extension/   Browser extension (Manifest V3)
scripts/     Developer, audit and launch scripts
tests/       Tooling tests and rendered smoke checks
docs/        User and agent guides
```

## Security and license

Report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).
Career Hub is licensed under the [Apache License 2.0](LICENSE).
