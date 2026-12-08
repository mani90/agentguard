"use strict";

const crypto = require("node:crypto");
const fs = require("node:fs");
const http = require("node:http");
const https = require("node:https");
const path = require("node:path");

const pkg = require("../package.json");
const { parseChecksums } = require("./checksums");
const {
  cacheRoot,
  cachedBinaryPath,
  releaseBaseUrl,
  resolveTarget,
} = require("./platform");

const MAX_REDIRECTS = 5;
const REQUEST_TIMEOUT_MS = 60_000;

function note(message) {
  if (process.env.AGENTGUARD_QUIET === "1") return;
  process.stderr.write(`agentguard: ${message}\n`);
}

/**
 * GET a URL. Plain HTTP is only allowed for explicitly configured mirrors.
 */
function get(url, redirects = MAX_REDIRECTS) {
  const client = url.startsWith("http:") ? http : https;
  return new Promise((resolve, reject) => {
    const request = client.get(
      url,
      {
        headers: { "user-agent": `agentguard/npm-${pkg.version}` },
      },
      (response) => {
        const status = response.statusCode || 0;
        const location = response.headers.location;

        if (status >= 300 && status < 400 && location) {
          response.resume();
          if (redirects === 0) {
            reject(new Error(`too many redirects while downloading ${url}`));
            return;
          }
          get(new URL(location, url).toString(), redirects - 1).then(
            resolve,
            reject,
          );
          return;
        }

        if (status !== 200) {
          response.resume();
          reject(new Error(`download failed with HTTP ${status}: ${url}`));
          return;
        }

        resolve(response);
      },
    );

    request.setTimeout(REQUEST_TIMEOUT_MS, () => {
      request.destroy(new Error(`timed out downloading ${url}`));
    });
    request.on("error", reject);
  });
}

async function downloadFile(url, destination) {
  const response = await get(url);

  await new Promise((resolve, reject) => {
    const output = fs.createWriteStream(destination, { mode: 0o600 });
    response.on("error", reject);
    output.on("error", reject);
    output.on("finish", resolve);
    response.pipe(output);
  });
}

async function downloadText(url) {
  const response = await get(url);
  const chunks = [];
  for await (const chunk of response) chunks.push(chunk);
  return Buffer.concat(chunks).toString("utf8");
}

function sha256(file) {
  const hash = crypto.createHash("sha256");
  const buffer = Buffer.allocUnsafe(1024 * 1024);
  const fd = fs.openSync(file, "r");

  try {
    let bytesRead;
    while ((bytesRead = fs.readSync(fd, buffer, 0, buffer.length, null)) > 0) {
      hash.update(buffer.subarray(0, bytesRead));
    }
  } finally {
    fs.closeSync(fd);
  }

  return hash.digest("hex");
}

function isExecutable(file) {
  try {
    if (!fs.statSync(file).isFile()) return false;
    fs.accessSync(file, fs.constants.X_OK);
    return true;
  } catch {
    return false;
  }
}

/**
 * Return a runnable agentguard binary, downloading the release asset for this
 * platform the first time it is needed.
 */
async function ensureBinary(options = {}) {
  const version = options.version || pkg.version;

  if (process.env.AGENTGUARD_BINARY_PATH) {
    const override = path.resolve(process.env.AGENTGUARD_BINARY_PATH);
    if (!isExecutable(override)) {
      throw new Error(
        `AGENTGUARD_BINARY_PATH is not an executable file: ${override}`,
      );
    }
    return override;
  }

  const target = resolveTarget({ ...options, version });
  const destination = cachedBinaryPath(version, target);

  if (isExecutable(destination)) return destination;

  const baseUrl = releaseBaseUrl(version);
  note(`downloading v${version} for ${target.platform}/${target.arch}`);
  note(`  from ${baseUrl}/${target.assetName}`);

  const checksums = parseChecksums(
    await downloadText(`${baseUrl}/checksums.txt`),
  );
  const expected = checksums.get(target.assetName);
  if (!expected) {
    throw new Error(`no SHA-256 checksum was published for ${target.assetName}`);
  }

  const root = cacheRoot();
  fs.mkdirSync(root, { recursive: true });
  const staging = fs.mkdtempSync(path.join(root, ".download-"));

  try {
    const downloaded = path.join(staging, target.assetName);
    await downloadFile(`${baseUrl}/${target.assetName}`, downloaded);

    const actual = sha256(downloaded);
    if (actual !== expected) {
      throw new Error(
        `checksum mismatch for ${target.assetName} ` +
          `(expected ${expected}, got ${actual})`,
      );
    }

    fs.chmodSync(downloaded, 0o755);
    fs.mkdirSync(path.dirname(destination), { recursive: true });

    try {
      fs.renameSync(downloaded, destination);
    } catch (error) {
      // Another process may have installed the same version concurrently.
      if (!isExecutable(destination)) throw error;
    }

    note(`installed to ${destination}`);
    return destination;
  } finally {
    fs.rmSync(staging, { recursive: true, force: true });
  }
}

module.exports = { ensureBinary };
