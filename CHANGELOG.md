# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- `agentguard report --share` (text and `--json`): privacy-scrubbed aggregate scorecard safe to share; omits paths/projects/session IDs/prompts and scrubs free-form fields and output for credentials, IDs, and absolute paths, with plain text output
- Claude transcript reporting with auto-discovery, explicit file/directory selection, agent/date/project filters, secret-pattern scanning, and streaming scorecard analysis with bounded importer state and actionable limit errors
- Per-session first-seen secret-fingerprint attribution to the next assistant turn, plus bounded handling of malformed/oversized transcript lines
- Inspector loop sub-scores: `LOOP L n% cycle n% err n%` breaks repeated-signal risk into the components the monitor can observe, names the repeated tool+target or error signature and its run length, and shows the same block in the line inspector
- Navigable `FINDINGS` list in the `top` inspector: security and error events newest-first with timestamps, `⏎`/`Tab` to focus, `j`/`k` to walk them, a wrapped detail line for the selected event, and `Esc` to return to the session list
- Release pipeline (`.github/workflows/release.yml`, `.goreleaser.yaml`): tagged releases publish GitHub archives (macOS, Linux, Windows on amd64/arm64), raw binaries, `deb`/`rpm`/`apk`/Arch packages, checksums, SPDX SBOMs, and build provenance attestations
- Homebrew distribution through the `mani90/homebrew-tap` tap (`brew install mani90/tap/agentguard`), with the formula generated from `checksums.txt` by `scripts/update-homebrew-formula.sh`
- npm package `agentguard` so `npx agentguard` works: a dependency-free wrapper that downloads the matching release binary, verifies its SHA-256, caches it, and execs it
- Context pressure and routing savings: built-in and custom pricing entries now carry context windows; `top` reports per-session context usage, worst-session pressure, and estimated dollars saved versus the frontier baseline; turn records now include `baseline_model` and `saved_usd`
- Parent/child agent tree: `internal/tree` correlates sessions into agent instances, `internal/telemetry` resolves anchors from captured `agent_workspace`/`agent_parent` metadata and Claude Code `<session>/subagents/agent-<id>.jsonl` transcripts, and turns now record `agent_key`, `agent_workspace`, and `agent_parent`
- `agentguard tree` command renders the hierarchy as aligned text or `--json`; `top` prints it in `--once`, the line inspector, and the TUI's `AGENT TREE` pane toggled with `t`
- Full-screen `agentguard top --interactive` TUI (Bubble Tea, alternate screen) with a live session table, inspector pane, active-stream badges, and `j`/`k`, `g`/`G`, `1`–`9`, `m`, `p`, `r`, `K`, `q` controls; piped input keeps the line-command inspector
- Stream termination: `validate` serves an authenticated loopback control plane (`GET /__agentguard/control/active`, `POST /__agentguard/control/cancel`) guarded by an owner-only `control.token`, and `top` cancels a session's in-flight upstream request with `K`; cancelled turns are recorded with the error signature `stream cancelled by agentguard`
- `top --control URL` flag for proxy addresses that differ from the configured one
- Incremental trace tailing: `top` parses only newly appended JSONL lines and resets cleanly when the trace is truncated or rewritten
- Phase 1 `agentguard top` live JSONL monitor with normalized session grouping, session spend, 60-second observed burn rate, last known tool, per-session token/cache totals, secret-pattern hit counts, latest error signature, and repeated-signal loop risk; includes `--once` snapshot mode and opt-in `--interactive` session navigation/inspection with spend sorting. Legacy serialized Claude session IDs are normalized when displayed.
- Configurable Anthropic and OpenAI-compatible upstream base URLs via YAML, environment variables, or `validate` flags; official API endpoints remain the defaults
- Anthropic Claude Sonnet 5 list pricing and per-turn OmniRoute cost-header support for provider-specific routed models
- Initial Phase 0 open-source release preparation

### Fixed
- Live proxy tool target paths are now persisted only as `sha256:` hashes, matching the importer
- Claude transcript import merges streamed assistant content blocks sharing one message ID and scopes subagent transcripts to distinct `parent:agent:<id>` sessions so real directory imports complete chronologically
- Persisted proxy and imported error signatures now redact credentials, private paths, email addresses, bearer tokens, encoded values, and URL query strings while retaining stable hashes for repeat matching
- Proxy Host and Origin validation now rejects non-local origins by default; non-loopback exposure requires a control token on every proxy route
- SSE tee now preserves frames split at arbitrary read boundaries and flushes trailing frames
- Anthropic usage merge no longer zeroes input/cache tokens on `message_delta`; streamed tool inputs are accumulated
- OpenAI `/v1/responses` SSE parsed; cached prompt tokens billed once at the cache rate; `include_usage` injected for streaming chat
- Loop detection is per-session and consecutive; each wasted turn is priced once and excluded from routing savings
- Secret patterns tightened and only newly created content is scanned; Claude Code import reads the nested `message` object
- Pricing lookup is deterministic at separator boundaries; unknown models remain unpriced and are reported for review
- Config is strict, loopback-only by default, size-limited, and has sane HTTP timeouts
- Recorder drains asynchronously and writes `0600` files in a `0700` directory
- Interactive inspector stays open while idle; raw key reads no longer time out and look like EOF
- `Ctrl-C` in the interactive inspector now follows the normal quit path and restores terminal echo/canonical modes
- Interactive inspector header now uses the `agentguard` product name

- Turn recording is serialized so a cancelled stream freeing its handler cannot race the next turn

- `validate` startup panel now prints the `CONTROL` endpoint alongside the listen address

### Changed
- README and `.env.example` now match the shipped `AGENT_FUSE_*` upstream env vars, report flags, confirmed A7 floors, share-safe output, and live/import privacy behavior
- Non-interactive `top` snapshots now use the inspector's colorized header/table style, aligned columns, grouped token/security/error details, and comma-grouped token counts; terminal clears are emitted only for terminal output
- Validation Scorecards now use the same colorized, sectioned layout as `top`, with capture/findings/decision blocks, Go/Hold verdict badges, and comma-grouped token totals
- `version` and `validate` now use branded, color-aware headers and aligned fields; `validate` confirms shutdown and no longer duplicates the proxy's listening log
- CI race job is required; test suite covers SSE splitting, provider parsing, server concurrency, recorder, and config
- `make test` runs both `CGO_ENABLED=0` tests and the race detector


## [0.1.0] - 2026-12-01

### Added
- `agentguard validate` — pure-Go HTTP/SSE reverse proxy on `127.0.0.1:4000`
- `agentguard report` — Validation Scorecard (loop waste, smart-routing savings, secret exposure, Go/No-Go)
- Support for Anthropic `/v1/messages` and OpenAI `/v1/chat/completions` + `/v1/responses`
- Offline import of existing Claude Code session logs (`--import-claude-logs`)
- Secret pattern detection (counts only; raw values never stored)
- Model pricing table and cost calculation
- CI (test + build) and multi-platform release workflow
- Full open-source scaffolding (LICENSE, CONTRIBUTING, CODE_OF_CONDUCT, SECURITY, issue/PR templates)

[Unreleased]: https://github.com/mani90/agentguard/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/mani90/agentguard/releases/tag/v0.1.0
