#!/usr/bin/env node
"use strict";

const { spawn } = require("node:child_process");
const { ensureBinary } = require("../lib/install");

async function main() {
  let binary;
  try {
    binary = await ensureBinary();
  } catch (error) {
    process.stderr.write(`agentguard: ${error.message}\n`);
    process.stderr.write(
      "agentguard: install a release binary with " +
        "`brew install mani90/tap/agentguard`, or see " +
        "https://github.com/mani90/agentguard#install\n",
    );
    process.exit(1);
  }

  const child = spawn(binary, process.argv.slice(2), { stdio: "inherit" });

  const forward = (signal) => {
    try {
      child.kill(signal);
    } catch {
      // The child already exited.
    }
  };

  const signals =
    process.platform === "win32"
      ? ["SIGINT", "SIGTERM"]
      : ["SIGINT", "SIGTERM", "SIGHUP"];
  for (const signal of signals) process.on(signal, () => forward(signal));

  child.on("error", (error) => {
    process.stderr.write(`agentguard: failed to start the binary: ${error.message}\n`);
    process.exit(1);
  });

  child.on("exit", (code, signal) => {
    if (signal) {
      // Terminate with the same signal so callers see the real exit status.
      process.kill(process.pid, signal);
      return;
    }
    process.exit(code === null ? 1 : code);
  });
}

main();
