Here is a complete, all-phase ARCHITECTURE.md covering the entire lifecycle of agentguard—from Phase 0 (Idea Validation & Passive Shadow Telemetry) through Phase 1 (agent-top Live TUI), Phase 2 (token-fuse Loop Circuit-Breaker & Router), and Phase 3 (agent-gate Enterprise Credential & Egress Firewall)—followed by a focused Idea Validation AI Agent Prompt you can run immediately to prove demand and measure real-world pain before writing the full codebase.
Part 1: Complete All-Phase ARCHITECTURE.md
# ARCHITECTURE.md — `agentguard` (All-Phase System Specification: Phases 0–3)

## 1. Vision & Strategic Progression
`agentguard` is a single, zero-CGo Go binary (`CGO_ENABLED=0`) listening on `127.0.0.1:4000` that sits between local AI coding agents (Claude Code, OpenAI Codex CLI, Cursor, OpenClaw, custom MCP runners) and upstream LLM/tool endpoints.

To eliminate build waste and maximize open-source adoption + industry credibility, the architecture evolves cleanly across four incremental phases over the same core HTTP/SSE proxy backbone:

- **Phase 0 — Idea Validation & Shadow Profiler (`agentguard validate`):** Ultra-minimal (~300 LOC) passive HTTP/SSE logger + offline trajectory analyzer that runs against real developer sessions to quantify actual loop frequency, token waste, and secret-exposure events before building UI or routing logic.
- **Phase 1 — Live Terminal Monitor (`agentguard top` / `agent-top`):** Real-time `Bubble Tea` TUI (`htop` for agents) reconstructing parent-child sub-agent trees, context saturation gauges, $/min burn rates, and one-keystroke stream termination.
- **Phase 2 — Semantic Loop Circuit-Breaker & Complexity Router (`agentguard guard` / `token-fuse`):** Active pre-flight task-complexity down-routing (Opus $\rightarrow$ Haiku/Ollama), `429`/`529` failover, and a 3-signal structural loop detector that injects synthetic circuit-breaker interventions.
- **Phase 3 — Zero-Trust Credential & Egress Firewall (`agentguard enforce` / `agent-gate`):** Enterprise capability broker that strips raw `.env`/cloud secrets from agent shells, enforces YAML/OPA domain and command policies, and writes tamper-evident audit logs.

---

## 2. Non-Negotiable Engineering Invariants
1. **Pure Go Only (`CGO_ENABLED=0`):** Zero C bindings. Only Go stdlib + pure-Go modules (`charmbracelet/bubbletea`, `charmbracelet/lipgloss`, `spf13/cobra`, `modernc.org/sqlite`, `gopkg.in/yaml.v3`).
2. **Non-Blocking Data Plane:** Upstream SSE chunks MUST flush immediately (`FlushInterval: -1`). Telemetry, diff hashing, policy checks, and SQLite writes run asynchronously over a bounded `EventBus` (`chan TelemetryEvent`, capacity `4096`) or sub-millisecond pre-flight hooks.
3. **Fail-Open Default (Phases 0–2) / Fail-Closed Security Option (Phase 3):** Classifier or telemetry errors fail open to upstream providers so developer workflows never stall; Phase 3 egress/secret policies explicitly support `fail_closed: true`.
4. **Concurrency Verified:** Every package must pass `go test -race ./...`.

---

## 3. All-Phase Repository Layout

```text
agentguard/
├── ARCHITECTURE.md
├── Makefile
├── .goreleaser.yaml
├── go.mod
├── cmd/
│   └── agentguard/
│       └── main.go                     # Cobra CLI (`validate`, `top`, `guard`, `enforce`, `report`)
├── internal/
│   ├── config/
│   │   ├── config.go                   # Unified YAML config (~/.agentguard/config.yaml) & CLI overrides
│   │   └── pricing.go                  # Prefix-matched model pricing ($ per 1M input/output/cache tokens)
│   ├── telemetry/
│   │   ├── events.go                   # Immutable TelemetryEvent structs & non-blocking EventBus
│   │   ├── store.go                    # Thread-safe live state store & 60s rolling burn-rate engine
│   │   └── sqlite.go                   # Pure-Go SQLite trace store (modernc.org/sqlite)
│   ├── validate/                       # [PHASE 0] Idea Validation & Empirical Proof Engine
│   │   ├── recorder.go                 # Lightweight JSONL turn/tool/error recorder
│   │   └── analyzer.go                 # Offline detector scoring missed loops, down-routable turns & secret leaks
│   ├── proxy/                          # [PHASE 0+] Core Reverse Proxy & SSE Tee
│   │   ├── server.go                   # HTTP/1.1 & HTTP/2 reverse proxy + active context registry
│   │   ├── anthropic.go                # /v1/messages parser (usage, cache tokens, tool_use blocks)
│   │   ├── openai.go                   # /v1/chat/completions & /v1/responses parser + stream_options injector
│   │   └── sse_tee.go                  # Zero-copy io.ReadCloser wrapper teeing SSE frames asynchronously
│   ├── tree/                           # [PHASE 1+] Sub-Agent Hierarchy Engine
│   │   └── correlator.go               # Parent-child linking via trace headers, toolset hash & 750ms fork window
│   ├── tui/                            # [PHASE 1+] Bubble Tea Live Dashboard
│   │   ├── model.go                    # Root TUI model, 100ms ticker, keyboard handlers
│   │   ├── view.go                     # 4-pane Lipgloss layout (KPI Header, Agent Tree, Inspector, Footer)
│   │   └── styles.go                   # Adaptive color palette & CTX%/LOOP gauges
│   ├── breaker/                        # [PHASE 2+] Semantic Loop Circuit-Breaker
│   │   ├── detector.go                 # 3-signal loop scorer (tool cycle, structural diff novelty, stderr repeat)
│   │   ├── diff.go                     # Pure-Go lexical/AST diff novelty calculator (0.0 - 1.0)
│   │   └── synthetic.go                # Valid Anthropic/OpenAI SSE & JSON synthetic intervention responses
│   ├── router/                         # [PHASE 2+] Dynamic Task-Complexity Router
│   │   ├── classifier.go               # Read-only localization vs. code-write/planning classifier
│   │   └── failover.go                 # Model rewriter, escalation on error, & 429/529 provider failover
│   └── gate/                           # [PHASE 3] Zero-Trust Credential & Egress Firewall
│       ├── policy.go                   # Declarative YAML rule evaluator (allowlisted domains, blocked CLI patterns)
│       ├── scrubber.go                 # Outbound request/prompt PII & API-key redactor
│       └── broker.go                   # Ephemeral scoped token injector & hash-chained JSONL audit log
├── testdata/
│   ├── anthropic_stream.sse
│   ├── openai_stream.sse
│   └── loop_trajectory.json
└── benchmarks/
    └── evaluate_savings.py             # Python script generating EB-1A / README empirical ROI charts

4. Phase-by-Phase Subsystem Specifications
Phase 0: Idea Validation & Shadow Profiler (internal/validate/)
 * Goal: Prove with hard numbers on real coding sessions (and public trajectory datasets) how much money is wasted on semantic loops, over-provisioned frontier calls, and exposed secrets before building full TUI/routing engines.
 * How It Works:
   * agentguard validate runs the bare HTTP/SSE proxy (internal/proxy/) and writes sanitized turn metadata to ~/.agentguard/validation.jsonl.
   * agentguard report runs analyzer.go over captured traces (or imported Claude Code/Codex logs) and outputs a Validation Scorecard:
     * Loop Waste Detected: Repeated-error signatures across 3 consecutive turns or any signal across 4 consecutive turns confirm a loop; 3-turn non-error signals remain possible-only. Confirmed repeats are charged once per turn.
     * Down-Routing Opportunity: Read-only grep/read/glob turns sent to Opus/Sonnet that could run on Haiku/local weights ($Y.YY saveable).
     * Security Exposure Events: Number of turns where .env, AWS_, GITHUB_TOKEN, or bearer keys entered context or outbound tool arguments.
   * Go/No-Go Threshold: GO requires at least 50 turns across 3 nonblank sessions, at least $5 of preventable spend, and a preventable-spend percentage at or above the selected threshold (20% by default). Smaller samples report INSUFFICIENT DATA; frequent loop signals are reported separately and never force GO. Phase 2 remains gated on owner confirmation and the real-log scorecard gate.
Phase 1: Live Terminal Monitor (internal/tree/ + internal/tui/)
 * Sub-Agent Correlator: Links spawned sub-agents (Task, Explore, security-audit) to their parent session via traceparent headers, metadata.user_id, or 750ms temporal fork matching.
 * Bubble Tea Dashboard: 100ms refresh displaying indented sub-agent trees, CTX% saturation gauges, live $/min burn rate, and [K] instant stream cancellation (context.CancelFunc).
Phase 2: Semantic Loop Circuit-Breaker & Complexity Router (internal/breaker/ + internal/router/)
 * 3-Signal Loop Score:
   
   * S_{\text{cycle}}: SimHash repetition over (ToolName, TargetPath, Args) across a 4-turn sliding window.
   * S_{\text{diff}}: Pure-Go lexical/AST edit distance ignoring whitespace/comment churn.
   * S_{\text{err}}: Normalized compiler/test stderr hash repetition.
 * Circuit Action: When L \ge 0.85 in guard mode, blocks the upstream API call and returns a synthetic Anthropic/OpenAI response instructing the agent to stop looping and inspect alternative interfaces.
 * Complexity Router: Rewrites read-only localization turns to economy/local models, escalates back to frontier models on error, and fails over automatically on HTTP 429/529.
Phase 3: Zero-Trust Credential & Egress Firewall (internal/gate/)
 * Outbound Secret Scrubber: Scans outgoing LLM prompts and tool payloads for high-entropy secrets/tokens before they leave localhost.
 * Egress & Tool Policy Engine: Evaluates proposed tool_use calls (e.g., Bash commands containing curl/gh api/aws) against ~/.agentguard/policy.yaml, blocking unauthorized mutations or exfiltration domains with a synthetic policy-denial message to the agent.
 * Tamper-Evident Audit Log: Writes SHA-256 hash-chained audit records for enterprise compliance and EB-1A production adoption evidence.

---

### Part 2: Idea Validation AI Agent Prompt

Run this single, self-contained prompt in your AI coding agent (Claude Code or Codex) to build **Phase 0 (`agentguard validate` + `agentguard report`)** in **under 2 hours**, plus an automated **Reddit/GitHub pain-point & trajectory validation harness** so you can validate both **technical ROI** and **market demand** this week.

```text
Read ARCHITECTURE.md carefully. Before we build the full TUI, circuit-breaker, or firewall (Phases 1–3), we are executing Phase 0: Idea Validation.

Your task is to build a minimal, pure-Go (`CGO_ENABLED=0`) validation prototype of `agentguard` plus a validation report generator so I can test the core hypothesis on real coding agent sessions and existing local session logs immediately.

### Step 1: Minimal Go Proxy & Recorder (`Phase 0`)
1. Initialize `go.mod` (`github.com/yourhandle/agentguard`, Go 1.23+, `CGO_ENABLED=0` only).
2. Implement `internal/config/pricing.go` with accurate per-1M token pricing for `claude-opus-4`, `claude-sonnet-4`, `claude-haiku-4`, `gpt-5`, `gpt-4o`, `o3`, `o4-mini`, and local Ollama (`$0.00`).
3. Implement `internal/proxy/sse_tee.go`, `internal/proxy/anthropic.go`, `internal/proxy/openai.go`, and `internal/proxy/server.go`:
   - Listen on `127.0.0.1:4000` with `httputil.ReverseProxy` (`FlushInterval: -1`).
   - Route `/v1/messages*` -> `https://api.anthropic.com` and `/v1/chat/completions*` -> `https://api.openai.com`.
   - Inject `"stream_options": {"include_usage": true}` on OpenAI streaming requests when absent.
   - Extract per-turn: `timestamp`, `session_id`, `model`, `input_tokens`, `cache_read_tokens`, `cache_write_tokens`, `output_tokens`, `tool_names_invoked`, `tool_target_paths`, `error_signatures` (normalized stderr/exit failures in `tool_result`), and `secret_pattern_hits` (regex count of `.env` keys, `AKIA...`, `ghp_...`, `sk-...`—NEVER log the raw secret values, only pattern type and count).
4. Implement `internal/validate/recorder.go` to append sanitized `TurnRecord` JSON lines to `~/.agentguard/validation.jsonl` non-blockingly.

### Step 2: Offline Trajectory Analyzer (`agentguard report`)
Implement `internal/validate/analyzer.go` and wire `cmd/agentguard/main.go` with two subcommands (`validate` and `report`):
1. `agentguard validate`: Starts the proxy on `127.0.0.1:4000` and prints live one-line turn summaries to stdout (`[12:04:01] sonnet-4-6 | tools=[Edit,Bash] | in=42k out=810 | $0.14 | loop_risk=HIGH`).
2. `agentguard report [--file ~/.agentguard/validation.jsonl] [--import-claude-logs]`:
   - Also include a parser that can scan existing local Claude Code session JSONL files (`~/.claude/projects/**/*.jsonl`) if present on the machine so I get instant historical validation data on Day 1 without waiting!
   - Compute and print a clean terminal **Validation Scorecard**:
     a. **Total Spend & Token Breakdown** (Input vs. Cache Read vs. Output).
     b. **Preventable Loop Waste:** Count of sequences where the same tool + target path or identical error signature repeated >= 3 times, and exact dollars spent inside those loops.
     c. **Smart Routing Savings:** Count of read-only turns (`Read`, `Grep`, `Glob`, `LS` only) executed on Opus/Sonnet/GPT-5 and exact dollars saved if routed to Haiku/mini.
     d. **Secret Exposure Audit:** Count of turns where credential patterns appeared in context/tool payloads.
     e. **Automated Go/No-Go Verdict:** Reports INSUFFICIENT DATA below 50 turns or 3 nonblank sessions. GO requires at least $5 preventable spend and a percentage at/above the selected threshold (20% by default); loop/security findings alone do not force GO.

### Step 3: Verification
1. Create realistic fixtures in `testdata/anthropic_stream.sse`, `testdata/openai_stream.sse`, and a sample `testdata/sample_validation.jsonl` containing a simulated 4-turn stuck compiler loop and 3 read-only grep turns.
2. Write unit and integration tests covering the SSE tee, pricing math, secret-pattern counter (verifying raw secrets are never written to disk), and `report` analyzer.
3. Run `CGO_ENABLED=0 go test -race ./...` and `CGO_ENABLED=0 go build -o bin/agentguard ./cmd/agentguard`, then run `./bin/agentguard report --file testdata/sample_validation.jsonl` to show me the sample Validation Scorecard output.

How to Execute Your 48-Hour Validation Sprint
Once your coding agent finishes generating that Phase 0 binary:
 * Hour 1 — Instant Historical Audit (Zero Wait Time): Run ./bin/agentguard report --import-claude-logs against your own existing ~/.claude/projects/ session history to see exact dollar waste and loop frequency from your past coding sessions.
 * Hours 2–24 — Live Proxy Test: Run ./bin/agentguard validate in one terminal and launch Claude Code or Codex with ANTHROPIC_BASE_URL=[http://127.0.0.1:4000](http://127.0.0.1:4000) on a real refactoring or debugging task.
 * Hours 24–48 — External Developer Validation: Post your anonymized Validation Scorecard findings (e.g., "I audited 40 hours of Claude Code & Codex traces—31% of my Opus spend went to 3+ turn compiler death-spirals and read-only grep calls") on Hacker News (Show HN / discussion), r/ClaudeAI, and X with a link to a waitlist/GitHub repo. If developers reply asking for the binary to run report on their own logs, you have validated both product-market pull and verifiable external adopters before writing a single line of TUI or router code.
