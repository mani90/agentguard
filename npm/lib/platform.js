"use strict";

const os = require("node:os");
const path = require("node:path");

const DEFAULT_REPO = "mani90/agentguard";

const GOOS_BY_PLATFORM = {
  darwin: "darwin",
  linux: "linux",
  win32: "windows",
};

const GOARCH_BY_ARCH = {
  x64: "amd64",
  arm64: "arm64",
};

/**
 * Map a Node.js platform/arch pair to the matching release asset.
 */
function resolveTarget({
  platform = process.platform,
  arch = process.arch,
  version,
} = {}) {
  if (!version) throw new Error("a release version is required");

  const goos = GOOS_BY_PLATFORM[platform];
  const goarch = GOARCH_BY_ARCH[arch];

  if (!goos || !goarch) {
    throw new Error(
      `unsupported platform "${platform}/${arch}" ` +
        "(agentguard supports macOS, Linux, and Windows on x64 or arm64)",
    );
  }

  const extension = platform === "win32" ? ".exe" : "";

  return {
    platform,
    arch,
    goos,
    goarch,
    executable: `agentguard${extension}`,
    assetName: `agentguard_${version}_${goos}_${goarch}${extension}`,
  };
}

function releaseBaseUrl(
  version,
  {
    repo = process.env.AGENTGUARD_REPO || DEFAULT_REPO,
    baseUrl = process.env.AGENTGUARD_DOWNLOAD_BASE_URL,
  } = {},
) {
  if (baseUrl) return baseUrl.replace(/\/+$/, "");
  return `https://github.com/${repo}/releases/download/v${version}`;
}

function cacheRoot({
  platform = process.platform,
  env = process.env,
  home = os.homedir(),
} = {}) {
  if (env.AGENTGUARD_CACHE_DIR) return path.resolve(env.AGENTGUARD_CACHE_DIR);

  if (platform === "win32") {
    return path.join(
      env.LOCALAPPDATA || path.join(home, "AppData", "Local"),
      "agentguard",
      "Cache",
    );
  }

  if (platform === "darwin") {
    return path.join(home, "Library", "Caches", "agentguard");
  }

  return path.join(env.XDG_CACHE_HOME || path.join(home, ".cache"), "agentguard");
}

function cachedBinaryPath(version, target, options) {
  return path.join(cacheRoot(options), version, target.executable);
}

module.exports = {
  DEFAULT_REPO,
  cacheRoot,
  cachedBinaryPath,
  releaseBaseUrl,
  resolveTarget,
};
