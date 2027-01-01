const { execFileSync, spawnSync } = require("child_process");
const fs = require("fs");
const path = require("path");
const https = require("https");
const { createHash, X509Certificate, verify } = require("crypto");

const repo = "CULTUREYES-stack/mr-code";
const arch = process.arch === "x64" ? "amd64" : process.arch;
const platform = process.platform === "darwin" ? "darwin" : process.platform === "win32" ? "windows" : "linux";
const ext = platform === "windows" ? ".zip" : ".tar.gz";

function get(url, redirects = 5) {
  return new Promise((resolve, reject) => {
    https.get(url, { headers: { "User-Agent": "mrcode-installer" } }, (res) => {
      if ([301, 302, 303, 307, 308].includes(res.statusCode) && res.headers.location && redirects > 0) {
        res.resume();
        return get(new URL(res.headers.location, url), redirects - 1).then(resolve, reject);
      }
      if (res.statusCode !== 200) {
        res.resume();
        return reject(new Error(`Download failed (HTTP ${res.statusCode})`));
      }
      let data = [];
      res.on("data", (c) => data.push(c));
      res.on("end", () => resolve(Buffer.concat(data)));
      res.on("error", reject);
    }).on("error", reject).setTimeout(60000, function () {
      this.destroy(new Error("Download stopped: nothing came for a minute"));
    });
  });
}

async function main() {
  // The package installs the release it was published with, so npm's version
  // and the program's version are the same.
  const tag = "v" + require("../package.json").version;
  const from = `https://github.com/${repo}/releases/download/${tag}/`;
  const raw = `https://raw.githubusercontent.com/${repo}/main/`;
  const name = `mrcode_${platform}_${arch}${ext}`;
  const binDir = __dirname;
  const tmp = path.join(binDir, "mrcode" + ext);
  const checksums = await get(from + "checksums.txt");
  let signature = null;
  try { signature = await get(from + "checksums.txt.sig"); } catch (e) { signature = null; }
  if (signature) {
    const cert = new X509Certificate(await get(raw + "scripts/release-cert.pem"));
    if (!verify("sha256", checksums, cert.publicKey, signature)) {
      throw new Error("Release checksums signature verification failed");
    }
  } else {
    const pins = (await get(raw + "scripts/checksums.pin")).toString().split(/\r?\n/)
      .map((line) => line.trim())
      .filter((line) => line && !line.startsWith("#"))
      .map((line) => line.split(/\s+/));
    const pinned = pins.find(([version]) => version === tag)?.[1];
    if (!pinned || createHash("sha256").update(checksums).digest("hex") !== pinned.toLowerCase()) {
      throw new Error("Release checksums pin verification failed");
    }
  }
  const lines = checksums.toString().split(/\r?\n/);
  const expected = lines.map((line) => line.trim().split(/\s+/)).find(([, listed]) => listed?.replace(/^\*/, "") === name)?.[0];
  console.log("Downloading " + name + "...");
  const buf = await get(from + name);
  if (createHash("sha256").update(buf).digest("hex") !== expected) {
    throw new Error("Release checksum verification failed");
  }
  fs.writeFileSync(tmp, buf);
  try {
    if (ext === ".tar.gz") {
      execFileSync("tar", ["xzf", tmp, "-C", binDir, "mrcode"]);
    } else {
      // Windows' own tar reads a zip; another one first on PATH may not.
      execFileSync(path.join(process.env.SystemRoot || "C:\\Windows", "System32", "tar.exe"), ["xf", tmp, "-C", binDir, "mrcode.exe"]);
    }
  } finally {
    fs.unlinkSync(tmp);
  }
  const bin = path.join(binDir, "mrcode" + (platform === "windows" ? ".exe" : ""));
  fs.chmodSync(bin, 0o755);
  // macOS stops a program whose signature broke on the way.
  if (platform === "darwin") spawnSync("codesign", ["--force", "--sign", "-", bin]);
  // The phone remote (Nod) is built into mrcode: refuse a build without it.
  const probe = spawnSync(bin, ["nod-daemon", "--version"], { encoding: "utf8" });
  if (probe.error || probe.status !== 0 || !/^mrcode nod /.test(probe.stdout || "")) {
    throw new Error("Installed mrcode has no phone remote built in: " + ((probe.stderr || (probe.error && probe.error.message) || "no output").trim()));
  }
  console.log("Installed mrcode " + tag);
}

main().catch((e) => { console.error(e.message); process.exit(1); });