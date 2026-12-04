# Cursor adapter findings (ADP-008)

Spike for issue #79. Read on 2026-12-04. No code was written.

## Scope and method

- Vocabulary: `AgentAdapter`, `ExecutionEvent`, and the capabilities `SupportsResume`, `SupportsCancel`, `SupportsStreaming`, `SessionScope` from ADP-001 and ADP-002. The PRD sections (§4.4, §12.4-12.7) are not in this repo, so the workflow list comes from ADP-003 to ADP-006 and the issue's acceptance criteria.
- Sources: Cursor's own docs and changelog, found with web search. Cited URLs are below.
- Not used: undocumented APIs, reverse-engineered endpoints, UI automation, and third-party wrappers as evidence of Cursor behaviour.

### Read-access problem (important)

On 2026-12-04, every direct fetch of `cursor.com/docs/...` and `docs.cursor.com/...` pages returned a 308 redirect to `docs.grok.com` (a different vendor's docs host) or to `cursor.com/docs`. This spike did not follow those redirects, because the content behind them is not Cursor's documentation. So the primary Cursor pages (headless reference, output format, parameters, cloud agent endpoints, SDK reference, changelog) were **not read in full**. The findings below rest on search-result excerpts from cursor.com URLs. Each row says what is verified and what is not. Re-check against the live pages before ADP-003 starts.

## Surfaces found

| Surface | Documented? | Notes |
|---|---|---|
| CLI headless / print mode (`cursor-agent -p`, `--print`) | Yes (excerpt) | `--output-format` takes `text`, `json`, `stream-json`. `--stream-partial-output` works only with `stream-json`. Without `--force`, file edits are only proposed. |
| CLI sessions (`ls`, `--resume=<chat-id>`, `resume`) | Yes (excerpt) | Listed on docs.cursor.com/cli. Output of `ls` is a TUI; no machine-readable form is documented. |
| Cloud Agents API (`api.cursor.com/v1/agents`, formerly Background Agents API v0) | Yes (excerpt) | Public beta. Launches and manages agents that work on repositories in Cursor-managed environments. Requires a paid plan. |
| TypeScript Agent SDK (`@cursor/sdk`) | Yes (excerpt) | Public beta. `Agent.create()` and `Agent.resume()` with `local: { cwd }`. `run.cancel()` documented. Requires Node.js 22.13 or later. |
| MCP, rules | Yes (changelog excerpt) | Relevant to agent tooling, not to any Konduite workflow below. |

## Verdicts per workflow

| Workflow | Verdict | Documented mechanism | Reason |
|---|---|---|---|
| Detect the agent | **GO** (presence) / unknown (version) | Binary on PATH: `cursor-agent` (or `agent`, sources differ). | Presence check is simple. Version flag is not verified from a primary page. Pin the binary name in ADP-003 after checking `--help`. |
| Start a task headlessly | **GO** | `cursor-agent -p "<prompt>"` in the project directory with `--output-format`. | Documented. Run with cwd set to the project path. `--force` is needed to apply edits, so without it the CLI only proposes changes, which fits approval-first. Headless use can be blocked by a team admin setting. |
| Stream events | **GO** for transport / **unknown** for schema | `stream-json` emits newline-delimited JSON, one object per event, ending in a result event. | Transport is documented. The event type names and fields are not verified, so the `ExecutionEvent` mapping cannot be written yet. The docs disagree on the default format (`stream-json` on one page, `text` on the reference), so always pass the flag explicitly. |
| Cancel | **NO-GO** (for now) | None documented. | No documented stop command, signal behaviour or timeout for `-p`. Community reports describe `-p` runs that do not exit and worker subprocesses that keep running. Set `SupportsCancel=false` for Cursor until a test shows a clean stop. Signal-and-kill of the process tree is our own OS behaviour, but whether Cursor cleans up its workers is not documented. |
| Resume a session | **GO** (conditional) | `cursor-agent --resume="<chat-id>"`. | Documented by ID. Not verified: that `--resume` works together with `-p` and `stream-json`. Test that combination in ADP-005. |
| Discover sessions | **NO-GO** (CLI) / **GO-candidate** (SDK, beta) | CLI: `cursor-agent ls`, a TUI with no documented scripted output. SDK: `Agent.list` and `Agent.listRuns` (named in an alpha package, not confirmed for `@cursor/sdk`). | The CLI cannot be parsed reliably. Discovery needs the SDK, which means a Node sidecar in the Go runtime. Decide after the SDK's `list` is confirmed on its official page. |

## Cloud Agents API

**NO-GO for the local runtime model.** ADR-008 says agents run on the developer's machine against local checkouts. The Cloud Agents API runs in Cursor-managed environments against repositories. It could back a future cloud adapter, but it is not the Cursor adapter in ADP-003. Beta status and plan requirements also rule it out for the MVP.

## Recommendation for ADP-003 and ADP-005

1. Use the headless CLI (`-p`, `--output-format stream-json`, `--force` only when approval has been given) as the first Cursor path.
2. Declare `SupportsCancel=false` and `SupportsStreaming=true` for Cursor. Revisit cancel after a manual test with SIGINT and a timeout wrapper, and read the official reference again.
3. Declare `SupportsResume=true` only after `--resume` with `-p` is proven. Until then, start new sessions.
4. Do not implement `ListSessions` for Cursor in the MVP. Revisit with the TypeScript SDK if the Node sidecar is accepted.
5. Track the SDK as a second path for cancel and discovery, after its beta leaves and its docs are read directly.

## Gaps to close before building

- Read the primary Cursor pages once the redirect issue is solved (headless, output format, parameters, SDK reference, changelog). Record the date read.
- Confirm the binary name, version flag and event schema with a local `cursor-agent` run.
- Confirm cancel behaviour by experiment, not by forum reports.
- Confirm `--resume` with `-p`.

## Sources (read 2026-12-04, via search excerpts)

- https://cursor.com/docs/cli/headless (redirected; excerpt only)
- https://cursor.com/docs/cli/reference/output-format (redirected; excerpt only)
- https://cursor.com/docs/cli/reference/parameters (redirected; excerpt only)
- https://docs.cursor.com/cli (resume and `ls` commands)
- https://cursor.com/docs/cli/changelog.md (scoping of `ls` and `--resume`; redirected)
- https://cursor.com/docs/cloud-agent/api/endpoints and https://cursor.com/docs/background-agent/api/overview (Cloud Agents and Background Agents API; redirected)
- https://cursor.com/docs/sdk/typescript (Agent SDK resume and cancel; search excerpt only)
- https://forum.cursor.com/t/cursor-agent-p-print-headless-mode-hangs-indefinitely-and-never-returns/150246 (community report, not official)
