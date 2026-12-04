"use strict";

const { execFileSync } = require("node:child_process");
const path = require("node:path");

if (process.platform !== "win32" || process.arch !== "x64") {
  throw new Error("Local installers require Windows x64");
}

const desktopRoot = path.resolve(__dirname, "..");
const forge = require.resolve("@electron-forge/cli/dist/electron-forge.js");
const env = { ...process.env, CAREER_HUB_LOCAL_BUILD: "1", CAREER_HUB_UPDATE_FEED_URL: "" };
if (!env.CAREER_HUB_GO_EXECUTABLE?.trim()) {
  // Let Go select the toolchain pinned by this checkout's go.mod.
  const goRoot = execFileSync("go", ["env", "GOROOT"], {
    cwd: path.join(desktopRoot, "..", "backend"), encoding: "utf8",
  }).trim();
  env.CAREER_HUB_GO_EXECUTABLE = path.join(goRoot, "bin", "go.exe");
}

for (const args of [
  [path.join(__dirname, "build-go-sidecar.cjs"), "--allow-dirty"],
  [path.join(__dirname, "prepare-package.cjs"), "dev"],
  [forge, "make", "--platform=win32", "--arch=x64"],
]) {
  execFileSync(process.execPath, args, { cwd: desktopRoot, env, stdio: "inherit" });
}
