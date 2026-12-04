"use strict";

const { execFileSync } = require("node:child_process");
const { verifyGoSidecarPackageInput } = require("../src/package_manifest");

function verifyPackageSource({
  projectRoot, artifactRoot, appVersion, platform, channel, updateFeedUrl, sidecarRuntime, localBuild,
}) {
  if (localBuild && (channel !== "dev" || updateFeedUrl !== null || sidecarRuntime !== "go")) {
    throw new Error("Local installers require the Dev channel with updates disabled");
  }
  const git = (args) => execFileSync("git", args, { cwd: projectRoot, encoding: "utf8" });
  const dirty = git(["status", "--porcelain"]).length > 0;
  if (dirty && !localBuild) {
    throw new Error("Go packages require a clean source checkout");
  }
  const manifest = verifyGoSidecarPackageInput({
    projectRoot, artifactRoot, appVersion, platform,
    expectedSourceCommit: git(["rev-parse", "HEAD"]).trim(), requireClean: !localBuild,
  });
  if (manifest.source_tree_dirty !== dirty) {
    throw new Error("Rebuild the sidecar from the current working tree");
  }
}

module.exports = { verifyPackageSource };
