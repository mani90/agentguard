"use strict";

const { ensureBinary } = require("../lib/install");

if (process.env.AGENTGUARD_SKIP_DOWNLOAD === "1") {
  process.exit(0);
}

ensureBinary().catch((error) => {
  // Never make `npm install` fail: some environments block outbound network
  // access, and the wrapper retries (with a clearer error) on first run.
  process.stderr.write(`agentguard: could not pre-download the binary: ${error.message}\n`);
  process.stderr.write(
    "agentguard: it will be downloaded on first run, or install it with " +
      "Homebrew: brew install mani90/tap/agentguard\n",
  );
});
