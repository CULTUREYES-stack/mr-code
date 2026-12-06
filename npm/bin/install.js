const { execSync } = require("child_process");
const fs = require("fs");
const path = require("path");
const https = require("https");

const repo = "CULTUREYES-stack/mr-code";
const arch = process.arch === "arm64" ? "arm64" : "x64";
const platform = process.platform === "darwin" ? "darwin" : process.platform === "win32" ? "windows" : "linux";
const ext = platform === "windows" ? ".zip" : ".tar.gz";

function get(url) {
  return new Promise((resolve, reject) => {
    https.get(url, (res) => {
      if (res.statusCode === 302) return get(res.headers.location).then(resolve, reject);
      let data = [];
      res.on("data", (c) => data.push(c));
      res.on("end", () => resolve(Buffer.concat(data)));
      res.on("error", reject);
    }).on("error", reject);
  });
}

async function main() {
  const releases = JSON.parse(await get(`https://api.github.com/repos/${repo}/releases/latest`));
  const tag = releases.tag_name;
  const asset = releases.assets.find((a) => a.name.includes(platform) && a.name.includes(arch));
  if (!asset) { console.error("No binary for " + platform + "/" + arch); process.exit(1); }
  const binDir = path.join(__dirname, "bin");
  fs.mkdirSync(binDir, { recursive: true });
  const tmp = path.join(binDir, "mrcode" + ext);
  console.log("Downloading " + asset.name + "...");
  const buf = await get(asset.browser_download_url);
  fs.writeFileSync(tmp, buf);
  if (ext === ".tar.gz") {
    execSync(`tar xzf "${tmp}" -C "${binDir}" mrcode`);
  } else {
    execSync(`powershell -Command "Expand-Archive -Force '${tmp}' '${binDir}'"`);
  }
  fs.unlinkSync(tmp);
  const bin = path.join(binDir, "mrcode" + (platform === "windows" ? ".exe" : ""));
  fs.chmodSync(bin, 0o755);
  console.log("Installed mrcode " + tag);
}

main().catch((e) => { console.error(e.message); process.exit(1); });