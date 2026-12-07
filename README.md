# agentguard

**Pure-Go localhost proxy + Validation Scorecard for AI coding agents.**

[![CI](https://github.com/epnmanikandan/agentguard/actions/workflows/ci.yml/badge.svg)](https://github.com/epnmanikandan/agentguard/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/epnmanikandan/agentguard)](https://goreportcard.com/report/github.com/epnmanikandan/agentguard)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.22+-00ADD8?logo=go)](https://go.dev/)
[![CGO](https://img.shields.io/badge/CGO-disabled-success)](https://github.com/epnmanikandan/agentguard)

> Phase 0 — **Idea Validation & Shadow Profiler**  
> Measure real loop waste, over-provisioned frontier calls, and secret-exposure events *before* building the full TUI, circuit-breaker, or enterprise firewall.

---

## Why this exists

AI coding agents (Claude Code, Codex, Cursor, …) frequently:

- Get stuck in **semantic loops** (same tool + same error ≥ 3×)
- Send **read-only** work (Grep / Read / Glob) to expensive frontier models
- Pull **secrets** (`.env`, API keys, tokens) into context

These behaviors cost real money and create real security exposure.  
`agentguard` sits on the request path, records sanitized telemetry, and produces a **Validation Scorecard** so you can quantify the pain with hard numbers.

---

## Quick start

```bash
# Build (pure Go, static binary)
git clone https://github.com/epnmanikandan/agentguard.git
cd agentguard
make build
# → bin/agentguard

# Instant historical audit (if you already use Claude Code)
./bin/agentguard report --import-claude-logs

# Or run the sample scorecard
./bin/agentguard report --file testdata/sample_validation.jsonl
```

### Live capture

```bash
# Terminal 1 — start the proxy
./bin/agentguard validate

# Terminal 2 — point your agent at it
ANTHROPIC_BASE_URL=http://127.0.0.1:4000 claude
# or
OPENAI_BASE_URL=http://127.0.0.1:4000 codex
```

Sanitized turns are written to `~/.agentguard/validation.jsonl`  
(raw secrets are **never** stored — only pattern type + count).

### Configure provider upstreams

By default, requests are forwarded to Anthropic and OpenAI's official API endpoints. To route through an Anthropic-compatible gateway such as OmniRoute, configure its **gateway root URL** as agentguard's upstream (do not append `/v1` for OmniRoute):

```yaml
# ~/.agentguard/config.yaml
anthropic_upstream_url: "http://127.0.0.1:<omniroute-port>"
# Optional; defaults to https://api.openai.com
openai_upstream_url: "https://api.openai.com"
```

Then point Claude Code at agentguard, not directly at OmniRoute, so agentguard can capture usage:

```bash
ANTHROPIC_BASE_URL=http://127.0.0.1:4000 claude
```

Claude's auth header is forwarded to the configured upstream. Alternatively, set `AGENT_GUARD_ANTHROPIC_UPSTREAM_URL` or `AGENT_GUARD_OPENAI_UPSTREAM_URL`, or pass `--anthropic-upstream URL` / `--openai-upstream URL` to `validate`. Precedence is defaults → YAML → environment → CLI flags. Upstreams must be absolute HTTP(S) base URLs without credentials or query parameters.

When OmniRoute returns `X-OmniRoute-Response-Cost`, agentguard records that per-request gateway estimate (including routing aliases) instead of applying a generic local rate. Otherwise it uses the built-in/custom pricing table; unknown models are flagged and use the documented fallback. OmniRoute reports zero for both free and unpriced models, so an unknown model with a zero header remains flagged for review.

---

## Commands

| Command | Description |
|---------|-------------|
| `agentguard validate` | Start passive HTTP/SSE proxy on `127.0.0.1:4000` |
| `agentguard top` | Live monitor of captured sessions, spend, burn rate, and loop signals |
| `agentguard report` | Analyze traces → Validation Scorecard |
| `agentguard version` | Print version & build info |

`agentguard top` tails the sanitized JSONL trace (start `validate` first), refreshing every second by default. It shows normalized session spend (including legacy serialized Claude session IDs), observed spend rate over the trailing 60 seconds, token/cache totals, last known tool and error, secret-pattern hit counts, and repeated tool/error loop risk, from up to 5,000 recent turns. Pattern counts are indicators for review, not confirmation that a secret was exposed. Use `--once` for a single snapshot, `--file PATH` to select a trace, and `--interval 500ms` to change the refresh cadence. `--interactive` enables a color-accented session inspector: press `j`/`k` to move, a session number to select it, `m` to sort by spend, and `q` to exit immediately when running in a terminal. With piped input, enter each command on its own line. ANSI colors are used only for terminal output and can be disabled with `NO_COLOR` (or `TERM=dumb`). It does not stop agent streams. Parent/child correlation, context pressure, and a full-screen TUI are not implemented.

### `validate` flags

```text
--addr HOST:PORT   listen address (default 127.0.0.1:4000)
--out PATH         JSONL output path (default ~/.agentguard/validation.jsonl)
--anthropic-upstream URL  Anthropic-compatible upstream (overrides env/config)
--openai-upstream URL     OpenAI-compatible upstream (overrides env/config)
--verbose, -v             log each proxied turn
```

### `report` flags

```text
--file PATH              validation.jsonl to analyze
--import-claude-logs     scan ~/.claude/projects/**/*.jsonl
--json                   emit scorecard as JSON
--threshold FLOAT        Go/No-Go threshold % (default 20)
```

---

## Sample Validation Scorecard

```text
◆  agentguard / report  VALIDATION SCORECARD
PHASE 0  ·  OFFLINE TRACE ANALYSIS
────────────────────────────────────────────────────────────────────────────────────────
CAPTURE
  TURNS              8                   TOTAL SPEND        $0.9955
  TOKENS             input 229,200   cache read 50,000   cache write 1,300   output 4,355
────────────────────────────────────────────────────────────────────────────────────────
FINDINGS
  LOOP SEQUENCES     2                   LOOP WASTE         $0.1512
  FRONTIER READ      3                   ROUTING SAVE       $0.2921
  SECRET TURNS       1                   COST HEADERS       none
────────────────────────────────────────────────────────────────────────────────────────
DECISION
  PREVENTABLE SPEND  44.53%              THRESHOLD          20%
  VERDICT            ● GO
  RISK FLAG          secret exposure detected; inspect sanitized counts
```

Sections separate capture totals, waste/routing/security findings, and the Go/No-Go decision. The scorecard uses ANSI color on terminals and plain text when piped or when `NO_COLOR` is set.

---

## Architecture (phased)

| Phase | Name | Status |
|-------|------|--------|
| **0** | Idea Validation & Shadow Profiler (`validate` + `report`) | **Implemented** |
| 1 | Live Monitor (`agentguard top`, JSONL snapshot/tail and `--interactive` session inspector) | In progress — session monitor and inspector implemented; tree/context/full-screen TUI planned |
| 2 | Semantic Loop Circuit-Breaker & Router (`token-fuse`) | Specified |
| 3 | Zero-Trust Credential & Egress Firewall (`agent-gate`) | Specified |

Full design: [ARCHITECTURE.md](ARCHITECTURE.md)

**Invariants**
- Pure Go only (`CGO_ENABLED=0`)
- Non-blocking data plane (SSE flushed immediately)
- Fail-open for Phases 0–2
- Secrets never written in raw form

---

## Development

```bash
make test          # unit tests
make build         # produce bin/agentguard
make report        # sample scorecard
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for PR guidelines, [SECURITY.md](SECURITY.md) for vulnerability reporting, and [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).

---

## Roadmap & traction

Phase 0 is intentionally minimal so the community can:

1. Run `report --import-claude-logs` on real history
2. Share anonymized scorecards
3. Decide whether the later phases are worth building

If you publish a scorecard (HN, Reddit, X, Discussions), link it back — real numbers are the best form of traction.

---

## License

[MIT](LICENSE) © 2026 Mani (epnmanikandan) and contributors
