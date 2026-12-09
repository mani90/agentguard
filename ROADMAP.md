# agentguard Roadmap

Single pure-Go (`CGO_ENABLED=0`) local HTTP/SSE proxy that sits between AI coding agents and upstream LLM APIs.

Progressive modes on the same binary:

| Mode | Command | Capability |
|------|---------|------------|
| **VALIDATE** | `agentguard validate` + `report` | Passive measurement & empirical proof |
| **OBSERVE** | `agentguard top` | Session-level JSONL monitor, observed burn rate, agent tree, TUI inspector |
| **GUARD** | `agentguard guard` | Semantic loop circuit-breaker + KV-safe router |
| **ENFORCE** | `agentguard enforce` | Zero-trust secret scrubber + egress/tool policy + audit |

---

## Current Status (December 2026)

### ✅ Phase 0 — Idea Validation & Shadow Profiler (SHIPPED)

**Commands**
- `agentguard validate` — passive proxy on `127.0.0.1:4000`, records sanitized turns
- `agentguard report` — Validation Scorecard (loops, routing savings, secret exposure, Go/No-Go)
- `agentguard version`

**Delivered**
- Pure-Go reverse proxy (Anthropic `/v1/messages*`, OpenAI `/v1/chat/completions*` + `/v1/responses*`)
- Zero-copy SSE tee + non-blocking recording
- Secret pattern detection (counts only — raw values never stored)
- Offline analyzer + Claude Code log importer (`--import-claude-logs`)
- Model pricing table & cost calculation
- Open-source scaffolding (LICENSE, CI, release workflow, CONTRIBUTING, SECURITY, etc.)

**Goal of Phase 0**  
Prove with hard numbers that preventable loop waste, frontier over-provisioning, and secret exposure are real and material *before* investing in the active layers.

---

## Phase 1: Live Terminal Monitor (`agentguard top`) — Complete

**Target command:** `agentguard top`

### Goals
- Real-time visibility into multi-agent sessions
- Reconstruct parent → child sub-agent trees
- Surface live cost, context pressure, and loop risk

### Planned work
- [x] `internal/tree` — correlate parent/child agents from captured `agent_workspace`/`agent_parent` metadata and Claude Code `subagents/agent-*.jsonl` transcripts; rendered by `agentguard tree` (text/JSON), `top --once`, and the `t`-toggled `AGENT TREE` pane in the interactive TUI
- [x] `internal/monitor` + `agentguard top` — standard-library live JSONL tail with normalized session IDs (including legacy serialized Claude metadata), session spend, observed 60 s burn rate, last known tool, and repeated tool/error loop risk; `--once` supports snapshots
- [x] Interactive full-screen TUI (Bubble Tea alt-screen) with live session table, inspector pane, sort/pause/reload controls, and `K` stream kill through the proxy control plane; piped input still falls back to the line-command inspector
- [x] Context pressure and dollars-saved metrics — pricing entries carry per-model context windows; `top` reports each session's latest prompt+output usage against its window, the worst-session pressure, and the counterfactual saving from cheaper-tier turns; turns record `baseline_model` and `saved_usd` so Phase 2's router can replace the estimate with explicit routing outcomes
- [x] Plain-text session inspector fields: token/cache totals, secret-pattern hit counts, and last captured error signature
- [x] Stream termination — authenticated loopback control plane on the proxy (`/__agentguard/control/active`, `/__agentguard/control/cancel`) that cancels the in-flight upstream request by normalised session ID; owner-only `control.token` in the data directory
- [x] Interactive inspector pane with loop sub-scores and navigable findings — the `LOOP` block scores the repeated-signal components the monitor can observe (`cycle` from repeated tool+target runs, `err` from repeated error-signature runs, and their weighted `L` composite), and `FINDINGS` lists each security/error event newest-first; `⏎`/`Tab` gives the list focus, `j`/`k` walk the events, the focused row expands to a wrapped detail line, and `Esc` returns `j`/`k` to the session list. The line-command inspector prints the same scores and the newest three events.

### Success criteria
- Accurate tree for Claude Code multi-agent sessions
- < 1 ms added latency on the data plane
- Usable on a typical laptop without noticeable CPU/memory impact

**Status:** Complete — all planned work is implemented. Success criteria: the agent tree matches real Claude Code multi-agent captures (including `subagents/agent-*.jsonl` children), and the monitor runs at low CPU/memory. The data plane adds ~107 µs at 1 KiB request bodies but ~1.5 ms at 256 KiB, above the < 1 ms budget for very large prompts (see `internal/proxy/*_bench_test.go`); the loop composite renormalizes the Phase 2 weights over the two signals the monitor can observe, so the guard's full three-signal score will differ.

---

## Phase 2: Semantic Loop Circuit-Breaker & KV-Safe Router (`token-fuse`)

**Target command:** `agentguard guard`

### Goals
- Detect semantic loops before more tokens are spent
- Down-route read-only sub-agents without breaking KV-cache prefixes
- Transparent 429/529 failover

### Planned work

**Loop detection (3-signal)**
- [ ] \( S_{\text{cycle}} \) — SimHash of (tool, path, args) over 4-turn window
- [ ] \( S_{\text{diff}} \) — pure-Go lexical/AST edit-distance novelty (ignore whitespace/comment churn)
- [ ] \( S_{\text{err}} \) — normalized compiler/test error signature repetition
- [ ] Composite \( L = 0.35 S_{\text{cycle}} + 0.40 S_{\text{diff}} + 0.25 S_{\text{err}} \)
- [ ] Context-bloat detector (same unmodified file re-read ≥ 3×)

**Circuit action**
- [ ] When \( L \ge 0.85 \) in guard mode → short-circuit upstream call
- [ ] Return schema-valid synthetic Anthropic/OpenAI response instructing the agent to stop, summarize root cause, and try alternatives

**Router**
- [ ] Session-level model affinity (never swap mid-turn / mid-prefix)
- [ ] Route newly spawned read-only toolsets (Read/Grep/Glob/LS) to economy or local Ollama models
- [ ] Automatic escalation on error or rising loop score
- [ ] Transparent retry on HTTP 429 / 529 against configured fallback providers

**Status:** Specified — implementation after Phase 1 core is usable

---

## Phase 3: Zero-Trust Credential & Egress Firewall (`agent-gate`)

**Target command:** `agentguard enforce`

### Goals
- Prevent secrets from leaving localhost in prompts or tool arguments
- Enforce declarative tool & egress policy
- Produce tamper-evident audit evidence

### Planned work
- [ ] Outbound secret scrubber (regex + high-entropy patterns)
  - Observe / Guard modes → alert
  - Enforce mode → redact or block
- [ ] Tool & command policy engine driven by `~/.agentguard/policy.yaml`
  - Protected paths (`~/.ssh`, `~/.aws`, `.env`, …)
  - Blocked command patterns (`curl`, `gh api`, unrestricted `aws`, …)
  - Allow-listed egress domains
- [ ] Structured policy-denial tool response returned to the agent
- [ ] Local SQLite trace store (`modernc.org/sqlite`)
- [ ] SHA-256 hash-chained JSONL audit log (`~/.agentguard/audit.jsonl`)

**Status:** Specified — last major capability layer

---

## Cross-Cutting & Tooling

| Item | Status | Notes |
|------|--------|-------|
| `agentguard setup` | Planned | One-command shell exports / config |
| `agentguard --demo` | Planned | Offline replay of bundled fixtures (zero API cost) |
| `--headless` / daemon mode | Planned | For CI and long-running capture |
| Config (`config.yaml`) | Ready | Strict YAML: listen addr, data dir, JSONL path, verbose, fail-open, loopback opt-in, custom pricing, body limit |
| Policy (`policy.yaml`) | Planned | Phase 3 |
| Multi-platform release binaries | Ready | GitHub Actions on `v*` tags |
| CI (test + build + race) | Ready | `.github/workflows/ci.yml` |

---

## Non-Goals (for now)

- Cloud-hosted control plane or telemetry
- Full OPA/Rego policy language (start with simple YAML)
- Supporting every possible agent framework on day one (Claude Code first, then Codex/Cursor)
- Replacing the agents themselves — agentguard remains a transparent local proxy

---

## Guiding Principles (unchanged)

1. **Pure Go only** — `CGO_ENABLED=0`, static binaries
2. **Fail-open** by default (Phases 0–2); configurable fail-closed in Phase 3
3. **Secrets never stored raw** — pattern type + count only
4. **Non-blocking data plane** — SSE flushed immediately
5. **Local-first** — everything stays on `127.0.0.1` + local disk
6. **Measure before you enforce** — Phase 0 evidence drives later investment

---

## How to track progress

- Issues and PRs are labeled by phase (`phase-0`, `phase-1`, …)
- This file is updated when a phase moves from “Specified” → “In progress” → “Shipped”
- Public Validation Scorecards and adoption signals from Phase 0 will determine the exact ordering and depth of Phases 1–3

---

*Last updated: 2026-12-01*
