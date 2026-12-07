#!/usr/bin/env node
// npx socivai: runs the CLI's own binary for this machine. On first use the binary is downloaded from the CLI's
// GitHub release of this package's version, checked against the release's checksums.txt, and kept in a cache folder.
// No install script: it works with --ignore-scripts too.
"use strict";

const { createHash } = require("node:crypto");
const { spawnSync, execFileSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

const version = require("../package.json").version;
const repo = "https://github.com/snokelabs/socivai-cli/releases/download/v" + version;
const goos = { darwin: "darwin", linux: "linux", win32: "windows" }[process.platform];
const goarch = { x64: "amd64", arm64: "arm64" }[process.arch];
if (!goos || !goarch) {
  console.error(`socivai: no build for ${process.platform} ${process.arch}. See ${repo.replace("/download/", "/tag/")}`);
  process.exit(1);
}
const archive = `socivai_${version}_${goos}_${goarch}.${goos === "windows" ? "zip" : "tar.gz"}`;
const cache = path.join(process.env.SOCIVAI_CACHE || path.join(os.homedir(), ".cache", "socivai"), version);
const binary = path.join(cache, goos === "windows" ? "socivai.exe" : "socivai");

async function fetchBytes(url) {
  const res = await fetch(url, { redirect: "follow" });
  if (!res.ok) throw new Error(`${url}: ${res.status}`);
  return Buffer.from(await res.arrayBuffer());
}

async function install() {
  const sums = (await fetchBytes(`${repo}/checksums.txt`)).toString("utf8");
  const line = sums.split("\n").find((l) => l.trim().endsWith(" " + archive));
  if (!line) throw new Error(`${archive} isn't in the release's checksums`);
  const want = line.trim().split(/\s+/)[0];
  const bytes = await fetchBytes(`${repo}/${archive}`);
  const got = createHash("sha256").update(bytes).digest("hex");
  if (got !== want) throw new Error(`${archive}: the checksum doesn't match (${got})`);
  fs.mkdirSync(cache, { recursive: true });
  const file = path.join(cache, archive);
  fs.writeFileSync(file, bytes);
  execFileSync("tar", ["-xf", file, "-C", cache], { stdio: "ignore" }); // bsdtar on macOS and Windows reads zip too
  fs.rmSync(file);
  if (goos !== "windows") fs.chmodSync(binary, 0o755);
}

(async () => {
  try {
    if (!fs.existsSync(binary)) await install();
  } catch (err) {
    console.error("socivai: couldn't get the binary: " + err.message);
    process.exit(1);
  }
  const run = spawnSync(binary, process.argv.slice(2), { stdio: "inherit" });
  process.exit(run.status ?? 1);
})();
