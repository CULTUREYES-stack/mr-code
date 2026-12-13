#!/usr/bin/env node
"use strict";

const fs = require("fs");
const path = require("path");
const os = require("os");
const { execSync } = require("child_process");
const https = require("https");
const { promisify } = require("util");

const VERSION = process.env.MRCODE_VERSION || "0.2.3";
const REPO = process.env.MRCODE_REPOSITORY || "CULTUREYES-stack/mr-code";
const INSTALL_DIR = process.env.MRCODE_INSTALL_DIR || path.join(os.homedir(), ".local", "bin");

function platformArch() {
  const plat = os.platform();
  const arch = os.arch();
  if (plat === "darwin") {
    return { os: "darwin", arch: arch === "arm64" ? "arm64" : "amd64" };
  }
  if (plat === "linux") {
    return { os: "linux", arch: arch === "arm64" || arch === "aarch64" ? "arm64" : "amd64" };
  }
  if (plat === "win32") {
    return { os: "windows", arch: arch === "arm64" ? "arm64" : "amd64" };
  }
  throw new Error(`Unsupported platform: ${plat}`);
}

function download(url, dest) {
  return new Promise((resolve, reject) => {
    const file = fs.createWriteStream(dest);
    https.get(url, (res) => {
      if (res.statusCode !== 200) {
        reject(new Error(`Failed to download: ${res.statusCode}`));
        res.resume();
        return;
      }
      res.pipe(file);
      file.on("finish", () => file.close(resolve));
    }).on("error", reject);
  });
}

async function main() {
  const { os: osName, arch } = platformArch();
  const ext = osName === "windows" ? ".exe" : "";
  const archiveName = `mrcode_${osName}_${arch}${ext ? "" : ""}`;
  const url = `https://github.com/${REPO}/releases/download/v${VERSION}/mrcode_${osName}_${arch}${ext ? "" : ".tar.gz"}`;

  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "mrcode-npm-"));
  const archivePath = path.join(tmpDir, "mrcode" + (osName === "windows" ? ".exe" : ".tar.gz"));

  console.log(`Downloading Mr. Code v${VERSION} for ${osName}/${arch}...`);
  await download(url, archivePath);

  if (osName === "windows") {
    fs.copyFileSync(archivePath, path.join(INSTALL_DIR, "mrcode.exe"));
    fs.chmodSync(path.join(INSTALL_DIR, "mrcode.exe"), 0o755);
  } else {
    const { exec } = require("child_process");
    const { promisify } = require("util");
    const execAsync = promisify(exec);
    await execAsync(`tar -xzf "${archivePath}" -C "${tmpDir}"`);
    fs.mkdirSync(INSTALL_DIR, { recursive: true });
    fs.copyFileSync(path.join(tmpDir, "mrcode"), path.join(INSTALL_DIR, "mrcode"));
    fs.chmodSync(path.join(INSTALL_DIR, "mrcode"), 0o755);
    // macOS ad-hoc sign
    if (osName === "darwin") {
      try {
        execSync(`codesign --force --sign - "${path.join(INSTALL_DIR, "mrcode")}"`, { stdio: "ignore" });
      } catch (_) {}
    }
  }

  fs.rmSync(tmpDir, { recursive: true, force: true });

  const binPath = path.join(INSTALL_DIR, "mrcode" + (osName === "windows" ? ".exe" : ""));
  const version = execSync(`"${binPath}" --version`, { encoding: "utf8" }).trim();
  console.log(`Mr. Code ${version} installed to ${INSTALL_DIR}`);
  console.log(`Add ${INSTALL_DIR} to your PATH if it is not already there.`);
}

main().catch((err) => {
  console.error("mrcode npm install failed:", err.message);
  process.exit(1);
});
