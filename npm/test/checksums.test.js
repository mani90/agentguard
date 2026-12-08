"use strict";

const assert = require("node:assert/strict");
const test = require("node:test");

const { parseChecksums } = require("../lib/checksums");

const DIGEST = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef";

test("parses goreleaser checksums", () => {
  const checksums = parseChecksums(
    [
      DIGEST + "  agentguard_1.2.3_linux_amd64",
      DIGEST + "  agentguard_1.2.3_linux_amd64.tar.gz",
      "",
    ].join("\n"),
  );

  assert.equal(checksums.get("agentguard_1.2.3_linux_amd64"), DIGEST);
  assert.equal(checksums.get("agentguard_1.2.3_linux_amd64.tar.gz"), DIGEST);
});

test("parses star-prefixed checksums", () => {
  const checksums = parseChecksums(DIGEST + " *agentguard_1.2.3_darwin_arm64");

  assert.equal(checksums.get("agentguard_1.2.3_darwin_arm64"), DIGEST);
});

test("handles CRLF line endings", () => {
  const checksums = parseChecksums(
    DIGEST + "  agentguard_1.2.3_windows_amd64.exe\r\n" +
      DIGEST + "  agentguard_1.2.3_windows_amd64.zip\r\n",
  );

  assert.equal(checksums.get("agentguard_1.2.3_windows_amd64.exe"), DIGEST);
  assert.equal(checksums.get("agentguard_1.2.3_windows_amd64.zip"), DIGEST);
});

test("lowercases uppercase digests", () => {
  const checksums = parseChecksums(
    DIGEST.toUpperCase() + "  agentguard_1.2.3_darwin_amd64",
  );

  assert.equal(checksums.get("agentguard_1.2.3_darwin_amd64"), DIGEST);
});

test("ignores malformed lines", () => {
  const checksums = parseChecksums(
    [
      "not a checksum",
      "deadbeef  agentguard_1.2.3_linux_amd64",
      DIGEST + "  agentguard_1.2.3_darwin_arm64",
    ].join("\n"),
  );

  assert.equal(checksums.size, 1);
  assert.equal(checksums.get("agentguard_1.2.3_darwin_arm64"), DIGEST);
});
