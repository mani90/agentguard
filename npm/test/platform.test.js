"use strict";

const assert = require("node:assert/strict");
const test = require("node:test");

const {
  cachedBinaryPath,
  releaseBaseUrl,
  resolveTarget,
} = require("../lib/platform");

const VERSION = "1.2.3";

test("maps macOS arm64 to the correct asset", () => {
  assert.deepEqual(resolveTarget({ platform: "darwin", arch: "arm64", version: VERSION }), {
    platform: "darwin",
    arch: "arm64",
    goos: "darwin",
    goarch: "arm64",
    executable: "agentguard",
    assetName: "agentguard_1.2.3_darwin_arm64",
  });
});

test("maps Linux x64 to the correct asset", () => {
  assert.equal(
    resolveTarget({ platform: "linux", arch: "x64", version: VERSION }).assetName,
    "agentguard_1.2.3_linux_amd64",
  );
});

test("maps Windows arm64 to the correct asset", () => {
  const target = resolveTarget({
    platform: "win32",
    arch: "arm64",
    version: VERSION,
  });

  assert.equal(target.assetName, "agentguard_1.2.3_windows_arm64.exe");
  assert.equal(target.executable, "agentguard.exe");
});

test("rejects unsupported platforms", () => {
  assert.throws(
    () => resolveTarget({ platform: "freebsd", arch: "x64", version: VERSION }),
    /unsupported platform/,
  );
});

test("rejects unsupported architectures", () => {
  assert.throws(
    () => resolveTarget({ platform: "linux", arch: "ia32", version: VERSION }),
    /unsupported platform/,
  );
});

test("requires a version", () => {
  assert.throws(() => resolveTarget({ platform: "linux", arch: "x64" }), /version/);
});

test("uses the GitHub release download URL", () => {
  assert.equal(
    releaseBaseUrl(VERSION, {}),
    "https://github.com/mani90/agentguard/releases/download/v1.2.3",
  );
});

test("allows a mirror to replace the download URL", () => {
  assert.equal(
    releaseBaseUrl(VERSION, { baseUrl: "https://mirror.example/agentguard/" }),
    "https://mirror.example/agentguard",
  );
});

test("stores downloads under the platform cache directory", () => {
  const target = resolveTarget({ platform: "linux", arch: "x64", version: VERSION });
  assert.equal(
    cachedBinaryPath(VERSION, target, {
      platform: "linux",
      env: { XDG_CACHE_HOME: "/tmp/cache" },
      home: "/home/dev",
    }),
    "/tmp/cache/agentguard/1.2.3/agentguard",
  );
});

test("uses Library/Caches on macOS", () => {
  const target = resolveTarget({ platform: "darwin", arch: "arm64", version: VERSION });
  assert.equal(
    cachedBinaryPath(VERSION, target, {
      platform: "darwin",
      env: {},
      home: "/Users/dev",
    }),
    "/Users/dev/Library/Caches/agentguard/1.2.3/agentguard",
  );
});
