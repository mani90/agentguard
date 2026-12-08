# @manik90/agentguard (npm)

This package makes [agentguard](https://github.com/mani90/agentguard) available
through npm and `npx`. It is a thin wrapper around the native Go binary.

## Usage

```bash
npx @manik90/agentguard@latest --help
npx @manik90/agentguard@latest report --file ~/.agentguard/events.jsonl

# or install it globally
npm install -g @manik90/agentguard
agentguard version
```

Node.js 18 or newer is required. Supported platforms are macOS, Linux, and
Windows on x64 and arm64.

## How it works

On install (and lazily on first run), the wrapper:

1. picks the release asset for your OS and architecture,
2. downloads it from the matching GitHub release,
3. verifies its SHA-256 against the release's `checksums.txt`,
4. caches the binary, and
5. executes it with the arguments you passed.

Nothing is downloaded from npm itself, and the wrapper has no runtime
dependencies.

## Cache locations

- macOS: `~/Library/Caches/agentguard`
- Linux: `$XDG_CACHE_HOME/agentguard` or `~/.cache/agentguard`
- Windows: `%LOCALAPPDATA%\agentguard\Cache`

## Environment variables

| Variable | Purpose |
| --- | --- |
| `AGENTGUARD_BINARY_PATH` | Run this binary instead of downloading one. |
| `AGENTGUARD_CACHE_DIR` | Override the download cache directory. |
| `AGENTGUARD_DOWNLOAD_BASE_URL` | HTTPS mirror containing `checksums.txt` and the release assets. |
| `AGENTGUARD_REPO` | GitHub repository to download from (default `mani90/agentguard`). |
| `AGENTGUARD_SKIP_DOWNLOAD=1` | Skip the postinstall download; the first run still downloads. |
| `AGENTGUARD_QUIET=1` | Suppress download progress messages. |

## Troubleshooting

If your environment blocks access to GitHub, set `AGENTGUARD_DOWNLOAD_BASE_URL`
to an internal HTTPS mirror that serves `checksums.txt` and the release assets,
or install the binary from your package manager and set
`AGENTGUARD_BINARY_PATH`.

## License

MIT. See [LICENSE](https://github.com/mani90/agentguard/blob/main/LICENSE).
