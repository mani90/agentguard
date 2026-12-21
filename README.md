# agentguard

**Pure-Go localhost proxy + Validation Scorecard for AI coding agents.**

<!-- release -->
[![Release](https://img.shields.io/github/v/release/mani90/agentguard?sort=semver&logo=github)](https://github.com/mani90/agentguard/releases/latest)
[![Release date](https://img.shields.io/github/release-date/mani90/agentguard)](https://github.com/mani90/agentguard/releases)
[![Downloads](https://img.shields.io/github/downloads/mani90/agentguard/total)](https://github.com/mani90/agentguard/releases)
[![Last commit](https://img.shields.io/github/last-commit/mani90/agentguard)](https://github.com/mani90/agentguard/commits/develop)
[![Commit activity](https://img.shields.io/github/commit-activity/m/mani90/agentguard)](https://github.com/mani90/agentguard/pulse)

<!-- build -->
[![Release workflow](https://github.com/mani90/agentguard/actions/workflows/release.yml/badge.svg)](https://github.com/mani90/agentguard/actions/workflows/release.yml)
[![CI](https://github.com/mani90/agentguard/actions/workflows/ci.yml/badge.svg)](https://github.com/mani90/agentguard/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/mani90/agentguard)](https://goreportcard.com/report/github.com/mani90/agentguard)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/mani90/agentguard/badge)](https://scorecard.dev/viewer/?uri=github.com/mani90/agentguard)

<!-- distribution -->
[![Homebrew](https://img.shields.io/badge/Homebrew-mani90%2Ftap-FBB040?logo=homebrew&logoColor=black)](https://github.com/mani90/homebrew-tap)
[![npm](https://img.shields.io/npm/v/@manik90/agentguard?logo=npm)](https://www.npmjs.com/package/@manik90/agentguard)
[![npm downloads](https://img.shields.io/npm/dm/@manik90/agentguard?logo=npm)](https://www.npmjs.com/package/@manik90/agentguard)
[![npm license](https://img.shields.io/npm/l/@manik90/agentguard?logo=npm)](https://www.npmjs.com/package/@manik90/agentguard)
[![Go version](https://img.shields.io/github/go-mod/go-version/mani90/agentguard?logo=go)](go.mod)
[![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux%20%7C%20Windows-blueviolet)](https://github.com/mani90/agentguard/releases)
[![Architectures](https://img.shields.io/badge/arch-amd64%20%7C%20arm64-informational)](https://github.com/mani90/agentguard/releases)
[![Packages](https://img.shields.io/badge/packages-deb%20%7C%20rpm%20%7C%20apk%20%7C%20arch-red)](https://github.com/mani90/agentguard/releases)

[![Go](https://img.shields.io/badge/Go-1.22+-00ADD8?logo=go)](https://go.dev/)
[![CGO](https://img.shields.io/badge/CGO-disabled-success)](https://github.com/mani90/agentguard)
[![Conventional Commits](https://img.shields.io/badge/Conventional%20Commits-1.0.0-yellow.svg)](https://conventionalcommits.org)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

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

## Install

Homebrew (macOS and Linux):

```bash
brew install mani90/tap/agentguard
# or, to upgrade later: brew upgrade agentguard
```

npm / npx (Node.js 18+), package `@manik90/agentguard` on [npm](https://www.npmjs.com/package/@manik90/agentguard):

```bash
npx @manik90/agentguard --help
# or install it globally
npm install -g @manik90/agentguard
```

Go 1.22+ (binary lands in `$(go env GOPATH)/bin`):

```bash
go install github.com/mani90/agentguard/cmd/agentguard@latest
```

Linux packages: download the `.deb`, `.rpm`, `.apk`, or `.pkg.tar.zst` for your architecture from the [latest release](https://github.com/mani90/agentguard/releases/latest).

Prebuilt archives and raw binaries for macOS, Linux, and Windows (amd64 and arm64) live on the [releases page](https://github.com/mani90/agentguard/releases). Release assets are checksummed in `checksums.txt`, ship with SPDX SBOMs, and carry build provenance you can verify with `gh attestation verify <file> -R mani90/agentguard`.

---

## Quick start

```bash
# Build (pure Go, static binary)
git clone https://github.com/mani90/agentguard.git
cd agentguard
make build
# → bin/agentguard

# Instant historical audit (if you already use Claude Code)
./bin/agentguard report

# Or choose a transcript/directory and time range
./bin/agentguard report --path ~/.claude/projects --agent claude --since 7d

# Or run the sample scorecard
./bin/agentguard report --file testdata/sample_validation.jsonl

# Share an aggregate, privacy-scrubbed scorecard
./bin/agentguard report --share
./bin/agentguard report --share --json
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

Claude's auth header is forwarded to the configured upstream. Alternatively, set `AGENT_FUSE_ANTHROPIC_UPSTREAM_URL` or `AGENT_FUSE_OPENAI_UPSTREAM_URL`, or pass `--anthropic-upstream URL` / `--openai-upstream URL` to `validate`. Precedence is defaults → YAML → environment → CLI flags. Upstreams must be absolute HTTP(S) base URLs without credentials or query parameters.

When OmniRoute returns `X-OmniRoute-Response-Cost`, agentguard records that per-request gateway estimate (including routing aliases) instead of applying a local rate. Otherwise it uses the built-in/custom pricing table; unknown models are flagged and remain unpriced rather than receiving an invented fallback. OmniRoute reports zero for both free and unpriced models, so an unknown model with a zero header remains flagged for review.

Built-in pricing entries also carry each model's context window (200k for Claude, 128k–400k for OpenAI tiers, 128k for Ollama). A custom pricing file may set `context: 200000` per model; windows that are not configured are reported as unavailable rather than guessed.

---

## Commands

| Command | Description |
|---------|-------------|
| `agentguard validate` | Start passive HTTP/SSE proxy on `127.0.0.1:4000` |
| `agentguard top` | Live monitor of captured sessions, spend, burn rate, loop signals, context pressure, and estimated routing savings |
| `agentguard tree` | Reconstruct the parent/child agent tree behind a trace |
| `agentguard report` | Analyze traces → Validation Scorecard |
| `agentguard version` | Print version & build info |

`agentguard top` tails the sanitized JSONL trace (start `validate` first), refreshing every second by default. It shows normalized session spend (including legacy serialized Claude session IDs), observed spend rate over the trailing 60 seconds, token/cache totals, last known tool and error, secret-pattern hit counts, repeated tool/error loop risk, live context pressure, and estimated routing savings, from up to 5,000 recent turns. Context pressure is the latest turn's prompt tokens (including cache reads and writes) plus output tokens against the model's window (high at 75%, critical at 90%); routing savings price cheaper-tier turns (Haiku, GPT-4o mini, o4-mini) against the frontier model they displace, and are labelled as estimates until Phase 2's router records explicit decisions. A model without a known window still shows its token count, without a percentage. Pattern counts are indicators for review, not confirmation that a secret was exposed. The inspector's `LOOP` block breaks repeated-signal risk into its components — `cycle` for repeated tool+target runs, `err` for repeated error-signature runs, and `L` as their weighted composite (the Phase 1 monitor cannot see edit distance yet, so the Phase 2 weights are renormalized over these two signals). `FINDINGS` lists each security/error event newest-first: press `⏎` or `Tab` to give the list focus, walk it with `j`/`k` (the focused row expands to a wrapped detail line), and press `Esc` to return `j`/`k` to the session list. Use `--once` for a single snapshot, `--file PATH` to select a trace, and `--interval 500ms` to change the refresh cadence.

`--interactive` opens a full-screen console when both stdin and stdout are terminals: a live session table beside an inspector pane, with `j`/`k` (or arrows) to move, `g`/`G` for first/last, `1`–`9` to jump to a row, `m` to sort by spend, `t` to show or hide the agent tree, `p` to pause refresh, `r` to reload the trace, `K` to cancel the selected session's live stream, and `q` (or `Ctrl-C`) to exit. Refreshes are incremental, so only newly appended trace lines are parsed. With piped input the navigation keys (`j`/`k`, digits, `m`, `t`, `q`) work as line commands, one per line.

`K` talks to the proxy's loopback control plane. `validate` writes an owner-only `control.token` into the data directory and serves two authenticated routes on the proxy listener:

| Route | Description |
|-------|-------------|
| `GET /__agentguard/control/active` | In-flight requests with their normalized session ID, model, and start time |
| `POST /__agentguard/control/cancel?session=ID` | Cancels every in-flight request for that session and returns how many were stopped |

Send the token in `X-Agentguard-Token` or `Authorization: Bearer <token>`; requests without it get `401`. A cancelled turn is recorded with the error signature `stream cancelled by agentguard`. Use `--control URL` when the proxy listens on a non-default address.

By default, proxy routes accept only `localhost`, `127.0.0.1`, or `[::1]` Host values on the configured port, and reject non-loopback `Origin` headers. If `allow_non_loopback: true` is enabled in `~/.agentguard/config.yaml`, every proxy request must also include the same control token; `validate` prints a warning because this exposes the upstream through the network. Stored error signatures redact credential patterns, home-directory paths, email addresses, bearer tokens, long encoded values, and URL query strings; a stable hash supports repeat matching without storing the raw signature. Tool target paths are stored only as `sha256:` hashes in both live captures and imported transcripts.

ANSI colors are used only for terminal output and can be disabled with `NO_COLOR` (or `TERM=dumb`). Secret-pattern counts are indicators for review, not confirmation that a secret was exposed.

### Agent tree

`agentguard tree` (and the `AGENT TREE` pane in `top --interactive`) reconstructs which agent fanned out which sub-agent. Two signals are combined:

- **Captured metadata.** When the harness sends serialized `metadata.user_id`/`prompt_cache_key` JSON, the proxy records `agent_workspace` and `agent_parent` on each turn, so sibling agents in different working directories stay distinct and an explicit parent link is honoured.
- **Claude Code transcripts.** Sub-agent transcripts at `~/.claude/projects/<project>/<session>/subagents/agent-<id>.jsonl` are read (newest 200) and attached as children of the session that wrote them. Transcripts from unrelated sessions are ignored, and an agent that has not issued its own request yet still appears in the tree.

Sessions with no evidence stay under the launch directory, or are grouped as `unanchored` when nothing correlates. `agentguard tree --json` emits the same hierarchy for scripts.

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
--file PATH              validation.jsonl capture to analyze (explicitly selects proxy trace mode)
--path PATH              Claude JSONL transcript file or directory (defaults to auto-discovery)
--import-claude-logs     optional alias for Claude import; no value auto-discovers
--agent claude           importer selection (other agents are not yet supported)
--since DATE|7d|30d      include turns since this date or duration
--until YYYY-MM-DD       include turns through this date
--project TEXT           only import paths containing this substring
--json                   emit scorecard as JSON
--share                  emit a sanitized aggregate scorecard safe to share
--threshold FLOAT        preventable-spend threshold % (default 20)
```

`report --share` (with text or `--json`) emits a privacy-scrubbed aggregate scorecard suitable for pasting publicly. It contains only aggregate counts and metrics; it never includes transcript paths, project names, session IDs, prompts, tool contents, error text, or secret values. Free-form model names and rendered output are scrubbed for credentials, identifiers, home/absolute paths, email addresses, and query strings, and text share output is plain (no ANSI escapes). In share mode, missing-log and error messages also omit local paths.

Transcript reports analyze turns incrementally rather than retaining every imported turn. Resource limits include 10,000 files/sessions, 100,000 directory entries and message keys/unique secret fingerprints/loop signals, 10,000,000 lines, 512 MiB per file and 1 GiB total, plus bounds on content, identifiers, tool calls, and error signatures. Oversized content and exhausted limits return actionable errors. Turns within each session must be chronological; Claude subagent transcripts are scoped to their own `<parent>:agent:<id>` sessions, and streamed assistant blocks sharing one message ID are merged before scoring. If a single transcript itself has out-of-order timestamps, narrow the import with `--path`; `--project` filters by a substring of the path, not a shell wildcard. Review scorecards locally, especially secret-pattern hits and unknown-model pricing. The CLI report path uses the streaming analyzer. The legacy Go slice-returning importer is separately capped at 100,000 returned turns; use `AnalyzeClaudeLogs` for streaming analysis.

---

## Sample Validation Scorecard

```text
◆  agentguard / report  VALIDATION SCORECARD
PHASE 0  ·  OFFLINE TRACE ANALYSIS
────────────────────────────────────────────────────────────────────────────────────────
CAPTURE
  TURNS              8                   TOTAL SPEND        $0.9955
  TOKENS             input 229,200   cache read 50,000   cache write 1,300   output 4,355
  SESSIONS           3 session(s)  2026-11-30T10:00:01Z → 2026-11-30T10:03:00Z
────────────────────────────────────────────────────────────────────────────────────────
FINDINGS
  LOOP SEQUENCES     2                   LOOP WASTE         $0.2995
  FRONTIER READ      3                   ROUTING SAVE       $0.2921
  SECRET TURNS       1                   COST HEADERS       none
────────────────────────────────────────────────────────────────────────────────────────
DECISION
  PREVENTABLE SPEND  59.43%              THRESHOLD          20%
  VERDICT            ● INSUFFICIENT DATA
  RISK FLAG          secret exposure detected; inspect sanitized counts
```

This checked-in sample is historical and does not meet the current evidence floor. The confirmed A7 rules require at least 50 turns across 3 nonblank sessions, preventable spend of at least $5 API-equivalent, and a preventable percentage at or above the selected threshold (20% by default); there is no 1M-token alternative. Smaller samples report `INSUFFICIENT DATA`. The dollar floor is evaluated against uncapped loop waste plus routing savings, while the displayed preventable percentage is capped at total spend. Sections separate capture totals, waste/routing/security findings, and the verdict. The scorecard uses ANSI color on terminals and plain text when piped or when `NO_COLOR` is set.

---

## Architecture (phased)

| Phase | Name | Status |
|-------|------|--------|
| **0** | Idea Validation & Shadow Profiler (`validate` + `report`) | **Implemented** |
| 1 | Live Monitor (`agentguard top` with full-screen TUI, stream termination) | **Implemented** — monitor, TUI, stream kill, agent tree, context pressure, routing savings, loop sub-scores, and navigable findings |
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

1. Run `report` to auto-discover Claude Code history, or pass `--path <file|directory>`
2. Share anonymized scorecards with `agentguard report --share`
3. Decide whether the later phases are worth building

If you publish a scorecard (HN, Reddit, X, Discussions), link it back — real numbers are the best form of traction.

---

## License

[MIT](LICENSE) © 2026 Mani and contributors
