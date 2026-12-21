const { execFileSync, spawnSync } = require("child_process");
const fs = require("fs");
const path = require("path");
const https = require("https");
const { createHash } = require("crypto");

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
    }).on("error", reject);
  });
}

async function main() {
  // The package installs the release it was published with, so npm's version
  // and the program's version are the same.
  const tag = "v" + require("../package.json").version;
  const releases = JSON.parse(await get(`https://api.github.com/repos/${repo}/releases/tags/${tag}`));
  const asset = releases.assets.find((a) => a.name === `mrcode_${platform}_${arch}${ext}`);
  const checksums = releases.assets.find((a) => a.name === "checksums.txt");
  if (!asset || !checksums) throw new Error(`Missing release asset or checksums for ${platform}/${arch}`);
  const binDir = __dirname;
  const tmp = path.join(binDir, "mrcode" + ext);
  console.log("Downloading " + asset.name + "...");
  const buf = await get(asset.browser_download_url);
  const lines = (await get(checksums.browser_download_url)).toString().split(/\r?\n/);
  const expected = lines.map((line) => line.trim().split(/\s+/)).find(([, name]) => name?.replace(/^\*/, "") === asset.name)?.[0];
  if (createHash("sha256").update(buf).digest("hex") !== expected) {
    throw new Error("Release checksum verification failed");
  }
  fs.writeFileSync(tmp, buf);
  try {
    if (ext === ".tar.gz") {
      execFileSync("tar", ["xzf", tmp, "-C", binDir, "mrcode"]);
    } else {
      execFileSync("tar", ["xf", tmp, "-C", binDir, "mrcode.exe"]);
    }
  } finally {
    fs.unlinkSync(tmp);
  }
  const bin = path.join(binDir, "mrcode" + (platform === "windows" ? ".exe" : ""));
  fs.chmodSync(bin, 0o755);
  // The phone remote (Nod) is built into mrcode: refuse a build without it.
  const probe = spawnSync(bin, ["nod-daemon", "--version"], { encoding: "utf8" });
  if (probe.error || probe.status !== 0 || !/^mrcode nod /.test(probe.stdout || "")) {
    throw new Error("Installed mrcode has no phone remote built in: " + ((probe.stderr || (probe.error && probe.error.message) || "no output").trim()));
  }
  console.log("Installed mrcode " + tag);
}

main().catch((e) => { console.error(e.message); process.exit(1); });