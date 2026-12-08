# Contributing to agentguard

Thanks for your interest in improving agentguard. This project is intentionally small in Phase 0 so the community can audit, extend, and adopt it quickly.

## Development setup

```bash
git clone https://github.com/mani90/agentguard.git
cd agentguard
go mod download
make test
make build
```

Requirements:
- Go 1.22 or later
- `CGO_ENABLED=0` (we ship pure Go only)

## Project principles (non-negotiable)

1. **Pure Go** — no CGO, no C bindings. Prefer stdlib + pure-Go modules.
2. **Fail-open** (Phases 0–2) — never stall the developer workflow on telemetry or classifier errors.
3. **Secrets never stored** — only pattern type + count; never log raw credential values.
4. **Race-safe** — packages should pass `go test -race` when CGO is available for testing.
5. **Minimal surface** — Phase 0 stays focused on measurement and proof. Larger features belong in later phases.

## How to contribute

1. **Open an issue first** for anything larger than a typo or small bugfix. Describe the problem and proposed approach.
2. Fork the repo and create a branch: `git checkout -b feat/short-description`.
3. Make focused changes. Keep PRs small and reviewable.
4. Add or update tests where it makes sense.
5. Run the local checks:

   ```bash
   make test
   CGO_ENABLED=0 go build -o bin/agentguard ./cmd/agentguard
   ./bin/agentguard report --file testdata/sample_validation.jsonl
   ```

6. Open a Pull Request against `main`. Fill in the PR template.

## PR expectations

- Clear description of *what* and *why*
- Tests pass in CI
- No new dependencies unless strongly justified and pure-Go
- Update docs (README / ARCHITECTURE) if behavior changes
- Keep the Phase 0 scope intact unless the issue explicitly expands it

## Code style

- Standard Go formatting (`gofmt` / `goimports`)
- Prefer clarity over cleverness
- Comments explain *why*, not *what*
- Exported identifiers need doc comments

## Releasing

Releases are cut by [`.github/workflows/release.yml`](.github/workflows/release.yml) from a tag:

```bash
git tag v0.2.0            # or v0.2.0-rc.1 for a prerelease
git push origin v0.2.0
```

Tags must match `vMAJOR.MINOR.PATCH` (an optional `-prerelease` suffix is allowed). The workflow refuses anything else, runs the test suite, and then publishes, in order:

1. **GitHub Release** via GoReleaser (`.goreleaser.yaml`) — tar.gz/zip archives, raw binaries for the npm wrapper, `deb`/`rpm`/`apk`/Arch packages, `checksums.txt`, SPDX SBOMs, and signed build provenance. The notes embed the install commands and verification steps.
2. **Homebrew** (`mani90/homebrew-tap`) — only for stable tags. `scripts/update-homebrew-formula.sh` regenerates `Formula/agentguard.rb` from `checksums.txt`.
3. **npm** (`agentguard`, so `npx agentguard` works) — the wrapper in [`npm/`](npm/) is versioned from the tag and published with provenance. Prereleases go to the `next` dist-tag; stable releases to `latest`.

Already-published npm versions are skipped and the Homebrew formula is only committed when it changes, so a failed job can be retried safely. Use **Run workflow** with an existing tag to re-drive the pipeline for that tag.

### One-time setup

- Create the tap repository `mani90/homebrew-tap` (public, with a `Formula/` directory or none — the workflow creates it).
- Claim the npm package name `agentguard` from the publishing account (2FA enabled).
- Add repository secrets:

  | Secret | Purpose |
  | --- | --- |
  | `HOMEBREW_TAP_TOKEN` | Fine-grained PAT with `Contents: Read and write` on the tap repository only; it pushes the formula. |
  | `NPM_TOKEN` | npm automation token for the `agentguard` package (npmjs.com → Access Tokens). |

  `GITHUB_TOKEN` (provided by Actions) covers the GitHub release and attestations; no extra token is needed there.

### Previewing a release locally

```bash
goreleaser check
goreleaser release --snapshot --clean --skip=publish   # writes ./dist
npm --prefix npm test
```

---

## Reporting security issues

Do **not** open a public issue for security vulnerabilities.  
See [SECURITY.md](SECURITY.md) for the private reporting process.

## License

By contributing you agree that your contributions will be licensed under the MIT License.
