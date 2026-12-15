#!/usr/bin/env node
// Runs the Mr. Code binary that install.js placed next to this file.
const { spawnSync } = require("child_process");
const path = require("path");
const bin = path.join(__dirname, process.platform === "win32" ? "mrcode.exe" : "mrcode");
const result = spawnSync(bin, process.argv.slice(2), { stdio: "inherit" });
if (result.error) {
  console.error("mrcode could not start: " + result.error.message + ". Reinstall with: npm install -g mrcode");
  process.exit(1);
}
process.exit(result.status === null ? 1 : result.status);
