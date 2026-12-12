"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");

const { createLoadingProtocolHandler } = require("../src/loading_protocol");

const UI = path.resolve(__dirname, "..", "ui");
const WORKSPACE = path.resolve(__dirname, "..", "..", "src", "intake_ui_static");

test("the startup page uses exact copies of the workspace tokens, fonts and logo", () => {
  const pairs = [["tokens.css", "styles/tokens.css"], ["logo.svg", "favicon.svg"], ["fonts/OFL.txt", "fonts/OFL.txt"],
    ...["IBMPlexSans-Regular", "IBMPlexSans-SemiBold", "IBMPlexMono-Regular", "IBMPlexMono-Bold"]
      .map((name) => [`fonts/${name}.woff2`, `fonts/${name}.woff2`])];
  for (const [copy, source] of pairs) {
    assert.ok(fs.readFileSync(path.join(UI, copy)).equals(fs.readFileSync(path.join(WORKSPACE, source))),
      `desktop/ui/${copy} differs from src/intake_ui_static/${source}; copy it again`);
  }
});

test("startup page styles take every colour from the tokens", () => {
  const css = fs.readFileSync(path.join(UI, "loading.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
  assert.doesNotMatch(css, /#[0-9a-f]{3,8}\b|rgba?\(|hsla?\(/i);
  for (const name of new Set(css.match(/var\(--[a-z0-9-]+\)/g).map((use) => use.slice(4, -1)))) {
    assert.match(fs.readFileSync(path.join(UI, "tokens.css"), "utf8"), new RegExp(`${name}:`), `${name} is not a token`);
  }
});

test("every asset the startup page links is served", async () => {
  const html = fs.readFileSync(path.join(UI, "loading.html"), "utf8");
  const css = fs.readFileSync(path.join(UI, "loading.css"), "utf8");
  const links = [...html.matchAll(/(?:src|href)="([^":]+)"/g), ...css.matchAll(/url\("([^"]+)"\)/g)].map((match) => match[1]);
  assert.ok(links.length >= 8);
  const handler = createLoadingProtocolHandler(UI);
  for (const link of links) {
    const response = await handler({ method: "HEAD", url: new URL(link, "career-hub://app/loading.css").toString() });
    assert.equal(response.status, 200, link);
  }
});
