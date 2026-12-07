# Security Policy

## Supported Versions

| Version        | Supported |
|----------------|-----------|
| 0.1.x (Phase 0)| Yes       |
| main branch    | Yes       |

## Reporting a Vulnerability

**Please do not open a public GitHub issue for security vulnerabilities.**

Instead, report privately:

1. Email the repository owner (see GitHub profile) with the subject line  
   `[SECURITY] agentguard …`
2. Or open a private security advisory on GitHub if the repository has that feature enabled.

Include:
- Description of the issue
- Steps to reproduce
- Potential impact
- Any suggested fix (optional)

You should receive an acknowledgement within a few days. We will work with you to understand and address the issue, and will credit reporters who wish to be credited (unless you prefer to remain anonymous).

## Security design notes (Phase 0)

- The proxy is intended to run on **localhost only** (`127.0.0.1`).
- Raw secrets / API keys / tokens are **never written** to the validation JSONL. Only pattern type and count are recorded.
- The binary is pure Go (`CGO_ENABLED=0`) to reduce supply-chain and C-dependency surface.
- Fail-open behavior means a bug in telemetry will not block upstream LLM calls; it may silently drop records.

If you discover a way that secrets can leak into the JSONL or that the proxy can be forced to bind beyond localhost without explicit configuration, that is a high-priority report.
