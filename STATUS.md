# agentguard — Completion Status

**Phase 0 — Idea Validation & Shadow Profiler: COMPLETE**

- Recorded: 2026-12-04T02:20:51Z (Phase 1 verification refreshed 2026-12-08)
- Binary: `bin/agentguard` (pure Go, `CGO_ENABLED=0`, darwin/arm64)
- Proxy: **not running** — no listener on `127.0.0.1:4000` or `127.0.0.1:4101`, no `agentguard` process.

**Phase 1 — Live Terminal Monitor: COMPLETE**

Implemented: live JSONL tail (incremental), full-screen TUI, stream termination, the parent/child agent tree (`agentguard tree`, `top` output, TUI `t` pane), context pressure, estimated routing savings, loop sub-scores, and a navigable security/error findings list in the inspector.

Open performance note: the data plane adds ~107 µs at 1 KiB request bodies but ~1.5 ms at 256 KiB, above the < 1 ms success criterion for very large prompts.

## Verification

| Check | Command | Result |
|-------|---------|--------|
| Formatting | `gofmt -l ./cmd ./internal` | clean |
| Vet | `CGO_ENABLED=0 go vet ./...` | clean |
| Tests | `CGO_ENABLED=0 go test ./...` | all tested packages pass (command package has no test files) |
| Race | `CGO_ENABLED=1 go test -race ./...` | clean |
| Build | `make build` | `bin/agentguard`, 11 MB |
| Proxy smoke | `validate --addr 127.0.0.1:4101` | `/healthz` ok, `/v1/health` ok, unknown path 404, SIGTERM exit 0 |
| Control plane | `GET /__agentguard/control/active` | 401 without token, live request listed with token |
| Stream kill | `POST .../cancel?session=ID` and TUI `K` | upstream context cancelled, client stream closed, active list empty |
| TUI keys | `j` `k` `1` `m` `t` `p` `r` `K` `q` `Ctrl-C` | all behave as documented; terminal restored on exit |
| Agent tree | `agentguard tree` and `top --once` | real Claude Code capture shows the session with its `subagents/agent-*.jsonl` children; unrelated transcripts ignored; `--json` parses |
| Context pressure | `top --once`, TUI inspector | latest prompt+cache+output against the model window; high at 75%, critical at 90%; unknown windows show tokens without a percentage |
| Routing savings | turn capture and `top` | cheaper-tier turns record `baseline_model`/`saved_usd`; legacy rows fall back to the pricing counterfactual; frontier turns stay at zero |
| Loop sub-scores | TUI inspector, `top` line inspector | `LOOP L n% cycle n% err n%` with the repeated signal named (`Read main.go ×3`); a two-turn repeat scores 50%, three or more 100% |
| Findings navigation | TUI `⏎`/`Tab` then `j`/`k`, `Esc` | security/error events newest-first with timestamps; the focused row expands to a wrapped detail line; `Esc` returns `j`/`k` to the session list; a session without events refuses focus |

## Sample scorecard (current output; 8-turn sample is below the evidence floor)

```text
Turns captured:          8
Total spend (est):       $0.9955
Tokens:                  in=229200 cache_read=50000 cache_write=1300 out=4355

Loop sequences (>=3):    2
Loop waste (est):        $0.2995
Read-only on frontier:   3
Smart-routing save:      $0.2921
Secret exposure turns:   1

Preventable spend:       59.43% (threshold 20%)
Verdict:                 INSUFFICIENT DATA
```

Reproduce: `make test && ./bin/agentguard report --file testdata/sample_validation.jsonl`

## Runtime

```bash
./bin/agentguard validate                      # capture on 127.0.0.1:4000
./bin/agentguard top --interactive             # full-screen console; t toggles the agent tree, ⏎ browses findings, K cancels a live stream
./bin/agentguard tree                          # parent/child agent tree for the latest trace
./bin/agentguard report --import-claude-logs   # audit existing Claude Code sessions
```

## Notes

- Go 1.27.4 was installed at `.toolchain/go` (gitignored) because no system Go was present.
- Bubble Tea v1.2.4 and Lipgloss v1.1.0 are pinned because later releases require Go 1.24; `go.mod` stays at `go 1.22.2`.
- The TUI activates only when stdin and stdout are terminals; piped input uses the line-command inspector.
