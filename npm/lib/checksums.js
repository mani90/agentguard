"use strict";

// goreleaser writes lines such as `<sha256>  agentguard_1.2.3_linux_amd64`.
// Some tools use `<sha256> *agentguard_...` instead, so accept both.
const CHECKSUM_LINE = /^([0-9a-f]{64})\s+\*?(.+)$/i;

function parseChecksums(contents) {
  const checksums = new Map();

  for (const line of contents.split(/\r?\n/)) {
    const match = CHECKSUM_LINE.exec(line.trim());
    if (!match) continue;
    checksums.set(match[2], match[1].toLowerCase());
  }

  return checksums;
}

module.exports = { parseChecksums };
