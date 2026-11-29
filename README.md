<div align="center">

# CodingAgentCenter

**One self-hosted dashboard for every coding-agent conversation on all of your machines.**

Back up, browse, search and move your Claude Code, OpenCode, Codex CLI, Gemini CLI and Pi sessions across Linux and macOS, and pick up where you left off on another device.

[Quick start](#quick-start) · [Features](docs/FEATURES.md) · [API](docs/API.md) · [Security](SECURITY.md)

</div>

![Overview: devices online, protection, backup activity and recent jobs](docs/screenshots/overview.png)

## Why

Coding agents keep their conversations in local files and databases, one format per tool, one copy per machine. Change laptops, reinstall, or start a task on your workstation and want to finish it on the train, and the history stays behind. CodingAgentCenter gathers all of it in one place you host yourself:

- **Every tool, one view.** Sessions from five agents, on every enrolled device, in one searchable list.
- **Real backups.** Hourly snapshots, deduplicated, with cleanup rules and an optional encrypted off-site copy.
- **Restore or move anywhere.** Send a session to another machine and resume it there with the tool's own `--resume`. Project paths and session IDs are rewritten for the target, and you see a dry-run diff before anything is written.
- **Nothing leaves your network.** One Docker container and a small agent per machine. No cloud service, no telemetry.

## Screenshots

<table>
  <tr>
    <td width="50%"><img src="docs/screenshots/sessions.png" alt="Sessions list across devices and tools"><br><sub><b>Sessions</b>: every conversation from every tool and device, with backup status.</sub></td>
    <td width="50%"><img src="docs/screenshots/viewer.png" alt="Conversation viewer"><br><sub><b>Read</b>: the full conversation from a backup, with thinking and tool calls.</sub></td>
  </tr>
  <tr>
    <td><img src="docs/screenshots/search.png" alt="Full-text search across all conversations"><br><sub><b>Search</b>: full-text search across all tools and devices.</sub></td>
    <td><img src="docs/screenshots/copy-dialog.png" alt="Copy a session to another device with a rewrite preview"><br><sub><b>Copy / move</b>: pick a device, review the dry-run rewrite, apply.</sub></td>
  </tr>
  <tr>
    <td><img src="docs/screenshots/devices.png" alt="Devices page"><br><sub><b>Devices</b>: which tools each machine has, agent version, protection.</sub></td>
    <td><img src="docs/screenshots/backups.png" alt="Backups page with storage breakdown"><br><sub><b>Backups</b>: storage per device, cleanup rules, off-site copy.</sub></td>
  </tr>
  <tr>
    <td><img src="docs/screenshots/session-drawer.png" alt="Session details drawer"><br><sub><b>Session details</b>: snapshots, restore, export, copy or move.</sub></td>
    <td><img src="docs/screenshots/api.png" alt="Built-in API reference"><br><sub><b>API</b>: REST and MCP for your own scripts and AI apps, with keys and docs built in.</sub></td>
  </tr>
</table>

<sub>Screenshots use made-up demo sessions.</sub>

## How it works

```
 ┌──────────── your LAN / tailnet ────────────┐
 │  workstation (Linux)      laptop (macOS)   │   cac-agent: one static binary per machine,
 │   cac-agent ──┐          ┌── cac-agent     │   outbound WebSocket only, fixed command set
 │               ▼          ▼                 │
 │          cac-server (Docker)               │   Go + SQLite index + content-addressed
 │          dashboard  :8420                  │   snapshot store, React dashboard embedded
 └────────────────────────────────────────────┘
```

- **`cac-server`** runs in one container: the dashboard, the API, the job runner and the snapshot store. It runs as non-root on distroless, read-only, with no capabilities.
- **`cac-agent`** runs on each machine as a `systemd --user` service or launchd agent. It reads and writes each tool's native session files, connects outbound to the server only, and accepts a fixed set of commands. There's no remote shell.
- A backup is a portable, checksummed bundle of one session. A restore unpacks it on the target, rewrites paths and IDs, writes it with `O_EXCL` (never overwriting), then re-reads it to verify.

## Quick start

You need Docker or Podman on the machine that will host the server.

```sh
git clone https://github.com/Zeyad-Azima/CodingAgentCenter.git
cd CodingAgentCenter
./setup.sh
```

`setup.sh` asks which network interfaces to listen on, the address your machines should use, and a username and password. It writes `.env`, then builds and starts the container. Open the dashboard at the address it prints.

Later: `./setup.sh status | logs | stop | restart | update | network | reset-2fa`. To set it up by hand instead: `cp .env.example .env`, edit it, then `docker compose up -d --build`.

**Add each machine:** in the dashboard, go to **Devices → Add device** and run the one-liner it shows on that machine:

```sh
curl -fsSL http://192.168.1.10:8420/install.sh | sh -s -- K7QD-93XM
```

The installer:
- downloads the agent for the machine's OS and CPU and **checks its SHA-256** against the server's `SHA256SUMS`;
- pairs it with the one-time code (valid 15 minutes, single use);
- installs it as a user service.

Running the same command again later updates the agent in place. Once installed, agents keep themselves up to date with the server's build.

## Supported tools

| Tool | Where the agent finds sessions | Restore lands in | Resume |
|---|---|---|---|
| **Claude Code** | `~/.claude/projects/<folder>/<id>.jsonl` (+ subagents, file history, memory) | the target folder's project directory | `claude --resume <id>` |
| **OpenCode** | `~/.local/share/opencode/opencode.db` (SQLite) | rows inserted in one transaction | `opencode --session <id>` |
| **Codex CLI** | `~/.codex/sessions/YYYY/MM/DD/rollout-…-<id>.jsonl` (+ thread name) | same date folder; Codex adds it to its own index on resume | `codex resume <id>` |
| **Gemini CLI** | `~/.gemini/tmp/<project>/chats/session-…jsonl` (+ logs, tool output, subagents) | the target folder's project directory, created with its `.project_root` marker | `gemini --resume <id>` |
| **Pi** | `~/.pi/agent/sessions/--<folder>--/<time>_<id>.jsonl` | the target folder's session directory | `pi --session <id>` |

Each tool's own location overrides are honoured (`CLAUDE_CONFIG_DIR`, `XDG_DATA_HOME`, `CODEX_HOME`, `GEMINI_CLI_HOME`, `PI_CODING_AGENT_DIR` / `PI_CODING_AGENT_SESSION_DIR`). The agent never writes to another tool's database or registry file: Codex's SQLite index and Gemini's `projects.json` repair themselves from the files on next start. Compressed Codex rollouts (`.jsonl.zst`), and old Gemini hash folders that no registry entry explains, are skipped.

## Features

| | |
|---|---|
| **Back up** | Scheduled (hourly by default) or on demand. Unchanged sessions are skipped and identical bundles are stored once. |
| **Restore anywhere** | Any snapshot to any online device, after a dry run that shows every rewrite. Identical copies are skipped; a different session with the same ID gets a new one. Nothing is overwritten. |
| **Copy and move** | Send a live session to another device or project path. A move deletes the source only after the target has verified the copy, and only if the session hasn't changed and isn't open. You can bring the project folder along too. |
| **Read** | The whole conversation from a backup (prompts, replies, thinking, tool calls), even for sessions on offline devices or since deleted. |
| **Search** | Full-text search over every session on every device, filtered by tool and device. |
| **Export** | Markdown or a self-contained HTML page for one session, or a zip for several. |
| **Agent environments** | Each tool's own setup on every device (settings, instruction files, skills, agents, commands, plugins, hooks and MCP servers), browsable live or from any backup, backed up with every run and restorable onto any device. Credentials and conversations are never included. [More below](#agent-environments). |
| **Project folders** | Optional backups of the folder each session works in (following `.gitignore`, or everything but dependencies), restorable to any device. |
| **Storage and cleanup** | See where the disk goes. Keep N recent backups plus daily, weekly and monthly ones; the latest backup of every session is never deleted. |
| **Off-site copy** | Copies in any S3-compatible bucket or a mounted folder, encrypted on the server with a key derived from your passphrase. The destination sees only random names and sizes. |
| **Alerts** | ntfy, Telegram, Discord, Slack, email or a webhook when a job fails, a device goes quiet, changes go unbacked-up or the disk fills. |
| **API and MCP** | REST at `/api/v1` and an MCP server for AI apps, with per-app keys (read-only or full access). See [docs/API.md](docs/API.md). |
| **Sign-in security** | Password, optional TOTP two-factor with recovery codes, lockouts, and server-side sessions you can revoke. |

Every feature is described in full in [docs/FEATURES.md](docs/FEATURES.md).

## Agent environments

Besides conversations, CodingAgentCenter keeps each tool's own setup from every device, so a new machine can get your skills, plugins, MCP servers and settings in one step. Find it under **Backups → Agent environments**.

![Agent environments on the Backups page](docs/screenshots/environments.png)

| Tool | What is backed up (inside the tool's own folder) |
|---|---|
| **Claude Code** | `settings.json`, `keybindings.json`, `CLAUDE.md`, `rules/`, `skills/`, `agents/`, `commands/`, `plugins/`, `hooks/`, `output-styles/`, and the user-scoped MCP servers from `~/.claude.json` (only that key; nothing else in the file) |
| **OpenCode** | `~/.config/opencode`: `opencode.json(c)`, `tui.json`, `AGENTS.md`, `agent(s)/`, `mode(s)/`, `command(s)/`, `plugin(s)/`, `tool(s)/`, `package.json`, `skill(s)/`, `themes/` |
| **Codex CLI** | `config.toml` (including its MCP servers), `AGENTS.md`, `AGENTS.override.md`, `prompts/`, `skills/`, `rules/` |
| **Gemini CLI** | `settings.json` (including its MCP servers), `GEMINI.md`, `commands/`, `extensions/`, `skills/`, `agents/`, `policies/` |
| **Pi** | `settings.json`, `models.json`, `keybindings.json`, `AGENTS.md`, `SYSTEM.md`, `APPEND_SYSTEM.md`, `prompts/`, `skills/`, `extensions/`, `themes/` |

- **The agent decides what to read.** The list above is built into the agent; the server only names a tool, so it can't ask a device for any other file. Credential files are left out wherever they appear (`.credentials.json`, `auth.json`, `oauth_creds.json`, `google_accounts.json`, `mcp-oauth-tokens.json`, `.env`), as are `node_modules` and cache folders and symlinks that point outside the tool's folder. Sign in to each tool on the new device yourself.
- **Settings can still hold keys.** An API key placed in `settings.json` or an MCP server's `env` travels with it. Backups that look like they contain a key or token are flagged in the dashboard, which names the file and line but never shows the value.
- **Browse** any setup from **Browse** on its row: live from the device (marked *live*, no backup needed) or from any stored copy. Open folders, read a skill or settings file, and download a single file, a folder (one skill, say) or everything as `.tar.gz`. Setups that were never backed up are listed too.

  ![Browsing a Claude Code setup live](docs/screenshots/env-browse.png)

- **Restore** onto any device, in whole or by item (only the skills, say; through the API, even a single skill). A dry run shows what is new, what differs and what already matches before anything is written. Home and tool-folder paths in text files are rewritten for the target. By default only missing files are added; **Replace changed files** also overwrites files that differ, and keeps each replaced file on that device under `~/.config/cac-agent/replaced/<time>/`. Claude Code's MCP servers are merged into `~/.claude.json` (servers already there are kept), and only while Claude Code is closed, because it rewrites that file itself.
- Unchanged setups are skipped by fingerprint. Copies follow the cleanup rules and go into the off-site copy encrypted. Turn it off in Settings → **Back up agent environments**, or run it on demand with **Back up now**.
- **Through the API and MCP**, with an API key: list what each device has right now (each skill, agent, command, plugin and MCP server by name) without a backup, list the files, read one (`GET /api/v1/devices/laptop/environments/claude-code/file?path=skills/review/SKILL.md`), or download any part as a `.tar.gz`. The same works on stored backups, even when the device is offline. Full-access keys can also start environment backups and restore a backup, or just one skill (`"items": ["skills/review"]`), onto another device. AI apps get the same through the MCP tools `list_agent_environments`, `list_environment_files`, `read_environment_file`, `backup_agent_environments` and `restore_agent_environment`. See [docs/API.md](docs/API.md#agent-environments).

![Restoring a Claude Code setup onto another device](docs/screenshots/env-restore.png)

## Path rewriting

The default rule maps the source home to the target home (`/home/alex` → `/Users/alex`), and you can set any project path per restore. Rewrites cover structured fields (`cwd`, OpenCode `directory`, history `project`), each tool's project-folder naming, and every path reference inside messages and tool calls. Project-path matches are boundary-aware, so `/home/alex/api` never rewrites `/home/alex/api-server`. JSON stays valid.

## Security and supply chain

- The server holds the full text of your conversations, which often contain secrets. Run it on a network you trust, set a password, turn on two-factor sign-in, and treat the `/data` volume like a password store.
- Agents connect outbound only, authenticate with a per-device token, and run only a fixed set of commands confined to your home folder.
- Off-site copies are encrypted on the server (AES-256-GCM, keys derived from your passphrase) before they leave.
- **Dependencies are kept minimal and pinned.**
  - Go has two direct dependencies, verified against `sum.golang.org`.
  - The dashboard uses React and Vite: 26 npm packages in total, installed with lifecycle scripts disabled, from releases at least 30 days old, with registry signatures checked.
  - Base images are pinned by digest.

The full threat model and how to report a vulnerability are in [SECURITY.md](SECURITY.md).

## Configuration

`setup.sh` writes these to `.env` (see [.env.example](.env.example)):

| Variable | Purpose |
|---|---|
| `CAC_USERNAME`, `CAC_PASSWORD` | Dashboard sign-in. Leave the password empty only on a network you fully trust. |
| `CAC_PUBLIC_URL` | The main address your machines use to reach the server (shown in install commands). |
| `CAC_PUBLIC_URLS` | Other addresses it answers on (Tailscale, LAN, `.local`), comma-separated. The install command tries each in turn. |
| `CAC_PORT`, `CAC_BIND` | Host port and interface (`0.0.0.0` for all, `127.0.0.1` behind a reverse proxy, or one address). |
| `CAC_OFFSITE_DIR` | Optional host folder (NAS mount, USB drive) for off-site copies. |

## Development

Requirements: Go 1.27+, Node 20+.

```sh
go test ./...                                  # unit tests
CAC_REAL_DATA=1 go test ./internal/adapters/   # round-trip against your real sessions (read-only; writes to temp dirs)
cd web && npm ci && npm run dev                # dashboard on :5173, proxies /api to :8420
cd web && npm run build && cd .. && go run ./cmd/server   # server with the built dashboard on :8420
scripts/build-agents.sh                        # cross-compile agents into ./downloads
```

Layout:

```
cmd/server, cmd/agent      entry points
internal/adapters/         one package per tool: discover, export, import, delete
internal/rewrite/          path and session-ID rewriting
internal/bundle/           the portable session archive
internal/transcript/       parses every tool's format into one conversation model
internal/server/           API, agent hub, jobs, store, search, off-site, alerts
web/                       React dashboard (embedded into the server binary)
```

## License

[PolyForm Strict 1.0.0](LICENSE). You can use CodingAgentCenter for any noncommercial purpose: personal use, hobby projects, research, and use by charities, schools and public institutions. You may not modify it, redistribute it, or sell it. For commercial use, contact the author.

Copyright © 2026 Zeyad Azima.
