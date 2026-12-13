const { execSync } = require("child_process");
const path = require("path");

const bin = path.join(__dirname, "bin", "mrcode");

// Re-export the binary path so tools can find it.
module.exports = { bin };

// If run directly, forward to the binary.
if (require.main === module) {
  execSync(bin + " " + process.argv.slice(2).join(" "), { stdio: "inherit" });
}
