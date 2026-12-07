# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- Phase 1 `agentguard top` live JSONL monitor with normalized session grouping, session spend, 60-second observed burn rate, last known tool, per-session token/cache totals, secret-pattern hit counts, latest error signature, and repeated-signal loop risk; includes `--once` snapshot mode and opt-in `--interactive` session navigation/inspection with spend sorting. Legacy serialized Claude session IDs are normalized when displayed.
- Configurable Anthropic and OpenAI-compatible upstream base URLs via YAML, environment variables, or `validate` flags; official API endpoints remain the defaults
- Anthropic Claude Sonnet 5 list pricing and per-turn OmniRoute cost-header support for provider-specific routed models
- Initial Phase 0 open-source release preparation

### Fixed
- SSE tee now preserves frames split at arbitrary read boundaries and flushes trailing frames
- Anthropic usage merge no longer zeroes input/cache tokens on `message_delta`; streamed tool inputs are accumulated
- OpenAI `/v1/responses` SSE parsed; cached prompt tokens billed once at the cache rate; `include_usage` injected for streaming chat
- Loop detection is per-session and consecutive; each wasted turn is priced once and excluded from routing savings
- Secret patterns tightened and only newly created content is scanned; Claude Code import reads the nested `message` object
- Pricing lookup is deterministic (longest prefix) with a documented fallback for unknown models
- Config is strict, loopback-only by default, size-limited, and has sane HTTP timeouts
- Recorder drains asynchronously and writes `0600` files in a `0700` directory
- Interactive inspector stays open while idle; raw key reads no longer time out and look like EOF
- `Ctrl-C` in the interactive inspector now follows the normal quit path and restores terminal echo/canonical modes
- Interactive inspector header now uses the `agentguard` product name

### Changed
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

[Unreleased]: https://github.com/epnmanikandan/agentguard/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/epnmanikandan/agentguard/releases/tag/v0.1.0
