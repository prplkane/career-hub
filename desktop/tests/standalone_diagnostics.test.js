"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");
const { execFileSync } = require("node:child_process");

const diagnostics = path.resolve(__dirname, "..", "diagnostics");

test("the Windows package includes independently runnable diagnostics", () => {
  const config = fs.readFileSync(path.join(__dirname, "..", "forge.config.js"), "utf8");
  assert.match(config, /extraResource: \[[^\]]*path.join\(desktopRoot, "diagnostics"\)/);
  const launcher = fs.readFileSync(path.join(diagnostics, "Save-CareerHub-Diagnostics.cmd"), "utf8");
  assert.match(launcher, /Save-CareerHub-Diagnostics\.ps1.*-OpenReport/);
  assert.doesNotMatch(launcher, /ExecutionPolicy\s+Bypass/i);
});

test("standalone diagnostics work with an incomplete package and never emit private fixture content", { skip: process.platform !== "win32" }, (t) => {
  const tmp = fs.realpathSync(os.tmpdir());
  const root = fs.realpathSync(fs.mkdtempSync(path.join(tmp, "career-hub-diagnostic-fixture-")));
  assert.equal(path.dirname(root), tmp);
  assert.match(path.basename(root), /^career-hub-diagnostic-fixture-/);
  // The tool is read-only toward the package and Data Home. Its output is disposable.
  t.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const packageRoot = path.join(root, "synthetic-package");
  const destination = path.join(root, "reports");
  const localAppData = path.join(root, "synthetic-private-path");
  const resourceRoot = path.join(packageRoot, "resources");
  const home = path.join(localAppData, "CareerHub", "dev");
  const marker = path.join(home, ".career_hub_data_home.json");
  for (const directory of [destination, home, path.join(resourceRoot, "diagnostics"), path.join(resourceRoot, "career-hub")]) {
    fs.mkdirSync(directory, { recursive: true });
  }
  fs.cpSync(diagnostics, path.join(resourceRoot, "diagnostics"), { recursive: true });
  const secret = "SYNTHETIC-DO-NOT-REPORT-PRIVATE-RECORD";
  fs.writeFileSync(marker, JSON.stringify({ application: "CareerHub", format_version: 3, data_home_id: secret }));
  fs.writeFileSync(path.join(home, "private-record.txt"), secret);
  const metadata = path.join(resourceRoot, "career-hub", "build-metadata.json");
  fs.writeFileSync(metadata, JSON.stringify({ app_version: "0.3.5", channel: "dev", sidecar_runtime: "go", update_feed_url: `https://example.test/${secret}` }));
  fs.writeFileSync(path.join(packageRoot, "career-hub.exe"), "synthetic package bytes");
  const script = path.join(resourceRoot, "diagnostics", "Save-CareerHub-Diagnostics.ps1");
  const run = () => {
    const report = execFileSync("powershell.exe", ["-NoProfile", "-NonInteractive", "-File", script, "-OutputDirectory", destination], {
      env: { ...process.env, LOCALAPPDATA: localAppData }, encoding: "utf8", windowsHide: true, timeout: 30000,
    }).trim();
    assert.equal(path.dirname(report), destination);
    return fs.readFileSync(report, "utf8");
  };
  const populated = run();
  assert.match(populated, /Career Hub version: 0\.3\.5/);
  assert.match(populated, /Sidecar executable: unavailable/);
  assert.match(populated, /Desktop executable: 23 bytes; SHA-256 [0-9a-f]{64}/);
  assert.match(populated, /Default Data Home present: yes/);
  assert.match(populated, /Default Data Home format: 3/);
  assert.ok(!populated.includes(secret));
  assert.ok(!populated.includes(root));
  assert.ok(!populated.includes(localAppData));
  assert.equal(fs.readFileSync(path.join(home, "private-record.txt"), "utf8"), secret);
  fs.writeFileSync(metadata, JSON.stringify({ app_version: secret, channel: secret, sidecar_runtime: secret }));
  const unavailable = run();
  assert.match(unavailable, /Career Hub version: unknown/);
  assert.match(unavailable, /Default Data Home present: unknown/);
  assert.ok(!unavailable.includes(secret));
  assert.equal(fs.readdirSync(destination).length, 2, "report creation must never overwrite a previous report");
});
