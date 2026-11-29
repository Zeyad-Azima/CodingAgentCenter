# Features

Everything CodingAgentCenter does, in detail. For setup see the [README](../README.md); for the threat model see [SECURITY.md](../SECURITY.md).

## Discover

Each agent scans the native session stores of five tools, in each tool's own format: Claude Code `~/.claude/projects/*/<id>.jsonl` (plus subagents, tool results, file-history, prompt history, project memory), OpenCode `~/.local/share/opencode/opencode.db` (session tree and every table keyed by `session_id`), Codex CLI rollouts in `~/.codex/sessions`, Gemini CLI chats in `~/.gemini/tmp/<project>/chats`, and Pi sessions in `~/.pi/agent/sessions`. The README's [Supported tools](../README.md#supported-tools) table lists exactly what is read and where restores land. Live sessions are detected from `~/.claude/sessions/<pid>.json`, running processes, and Codex's writer locks.

## Back up

Manual (everything, a device, or selected sessions) or scheduled (default hourly). Unchanged sessions are skipped, and identical bundles are deduplicated by SHA-256.

## Restore anywhere

Pick a snapshot and a target device. The target agent does a **dry run** first, and the dashboard shows the rewrite diff: device, project path, Claude session folder, session ID, plus reference counts. Apply writes, verifies, and returns the resume command.

## Collisions

If the same session ID already exists on the target: an identical copy is skipped; a different one gets a **new ID** (Claude Code, Codex CLI, Gemini CLI and Pi: a new UUID, rewritten everywhere it appears; OpenCode: every session/message/part row re-ID'd consistently). Nothing is ever overwritten.

## Copy

Session drawer → **Copy to…**. Takes a fresh backup of the source, shows the same dry-run rewrite preview, writes and verifies on the target. The source is kept. Works to another device, or to another project path on the same device.

## Move

Session drawer → **Move to…**. Same as copy, then deletes the session from the source, but only after the target verified the copy, and only if the session is unchanged since that backup (the agent re-checks its fingerprint) and not open in its tool. If any check fails the job ends as *partial*: copied, original kept. The pre-move backup stays in Backups. Shared data stays on the source: project memory, `CLAUDE.md`, prompt history lines, the OpenCode project row.

## Project folder

In **Copy to…** / **Move to…**, turn on **Bring the project folder**. The preview shows what will be sent and what is at the target path. *Follow .gitignore* (default for git repos) sends tracked and untracked-but-not-ignored files plus `.git`, so history, branches and uncommitted work travel; *All but dependencies* sends everything except folders like `node_modules`, `.venv` and caches. Nothing on the target is overwritten: a new or empty folder is filled; a folder that already has files is left as it is, or gets only the missing files if you choose. Only folders inside the home folder (not the home folder itself) can be read or written, writes are confined to the target folder (`os.Root`, so even existing symlinks can't redirect them), symlinks that point outside the folder are left out, and a failed unpack is rolled back. A move never deletes the source folder; the job tells you it is still there. The packed folder is removed from the server after the job.

## Storage and cleanup

The Backups page shows where the disk goes (backups, search index and cache, free space), storage per device and the largest sessions. **Cleanup rules** (off by default) keep the newest N backups of each session plus one per day, week and month for as long as you choose; the preview says how many backups it would remove and how much space that frees before you save. Once on, it runs daily, or click **Clean up now**. The latest backup of every session is never deleted, including sessions you moved or deleted, files shared by several backups are kept while any of them remains, and stray files left by interrupted transfers are removed after a day.

## Agent environments

Backups → **Agent environments**. With every backup run (Settings → **Back up agent environments**, on by default), each online agent packs every tool's own setup: settings, instruction files, skills, agents, commands, plugins, hooks, themes and MCP servers. The README's [Agent environments](../README.md#agent-environments) table lists the exact files per tool. The agent decides which files those are; the server only names a tool. Credential files (`.credentials.json`, `auth.json`, `oauth_creds.json`, `google_accounts.json`, `mcp-oauth-tokens.json`, `.env`), dependency and cache folders, and symlinks that leave the tool's folder are never included. A cheap fingerprint skips setups that haven't changed; the scheduler starts a run when one has, even if no conversation changed. Files that look like they hold an API key or token are flagged in the dashboard by file and line, without the value. **Back up now** runs it on demand.

**Restore** picks a copy, a target device and the items to bring (all, or only skills, say). The target agent does a dry run first and the dialog shows, per item, what is new, what differs and what already matches. Home and tool-folder paths in text files are rewritten for the target. *Keep them* (default) adds missing files only; *Replace changed files* also overwrites files that differ, keeping each replaced file under `~/.config/cac-agent/replaced/<time>/<tool>/` on that device. Writes are confined to the tool's folder through `os.Root` and rolled back if one fails. Claude Code's user-scoped MCP servers live in `~/.claude.json` next to a lot of state that must not travel, so only its `mcpServers` key is backed up. A restore merges those servers into the target's file, keeping the ones already there unless replacing, and only while Claude Code is closed, since it rewrites that file itself. Environment copies follow the cleanup rules per device and tool, and go into the off-site copy encrypted; **Bring them back** restores them too. Agents older than this feature report that they need an update.


**Browse.** Every row has **Browse**: a file tree of the setup, live from the device or from any stored copy, with a reader for text files (lines that look like keys are flagged), and downloads of single files, folders or the whole setup as `.tar.gz`. Online devices' setups are listed even before their first backup.

**API and MCP.** `/api/v1/environments/live` and `/api/v1/devices/{device}/environments` ask devices what their agents are set up with right now, no backup needed. `…/{tool}/files`, `…/{tool}/file?path=` and `…/{tool}/archive?path=` list, read and download parts of a setup (a skill folder, the plugins, the MCP servers), packed on the device for that request and deleted from the server once sent. The same three work on stored backups under `/api/v1/environments/{id}/`. Read-only keys can browse; full-access keys can also back up (`POST /environments/backup`) and restore (`POST /environments/{id}/plan` and `/restore`). A restore can take whole items or paths inside them (`skills/review`). MCP clients get `list_agent_environments`, `list_environment_files`, `read_environment_file`, and for full-access keys `backup_agent_environments` and `restore_agent_environment` (with `dry_run`). Devices can be named by id or name. Browsing needs an updated agent; older ones answer with a note to update.
## Project-folder backups

Off by default. Settings → **Back up project folders** also keeps a copy of the folder each session works in, on every backup run. *Follow .gitignore* (default) keeps what git keeps (tracked files, new files that aren't ignored, and `.git`), so history, branches and uncommitted work are included; *All but dependencies* keeps everything except folders like `node_modules`, `.venv` and caches, including ignored files such as `.env`. A cheap scan skips folders that haven't changed since their last copy (git's own bookkeeping, like `.git/index`, doesn't count as a change), folders over the size limit (default 1 GB unpacked) are skipped with a note, and only folders inside the home folder (not the home folder itself) are copied. **Leave out** takes one entry per line: a name or glob like `dist` or `*.log` matches at any depth, a trailing `/` matches folders only, a path like `data/raw` or `./assets` starts at the project root, and an entry starting with `~/` or `/` is a folder on the device (a project inside it is skipped; inside a project it's left out). Name patterns never reach inside `.git`, so they can't break the copied repository. Changing the list makes the next run take a fresh copy. Copies follow the cleanup rules per folder and go into the off-site copy encrypted, and **Bring them back** restores them too. Backups → **Project folders** lists them; **Restore** unpacks a chosen copy into any folder on any online device, never overwriting what is there (leave a non-empty folder as it is, or add only the missing files).

## Off-site copy

Backups → **Off-site copy**: keep an encrypted copy of every backup in an S3-compatible bucket (Amazon S3, Backblaze B2, Cloudflare R2, Wasabi, MinIO, …) or a folder (a NAS share or USB drive mounted with `CAC_OFFSITE_DIR` in `.env`). **Test connection** checks that writing, reading, listing and deleting work. Then choose a passphrase. Everything is encrypted on the server before it leaves, and the destination sees only random file names and sizes. Copies run on a schedule (default daily), send only what isn't there yet, and check two stored backups at random each time. When cleanup removes a backup here, it stays off-site for another N days (default 30). **Recovering:** on a new server, connect to the same destination with the passphrase. The panel lists the sessions that exist only off-site, and **Bring them back** downloads the newest backup of each and checks it against its hash. You can then restore them to any device as usual. Use one server per destination.

## Alerts

Settings → **Notifications**. Open problems are listed at the top of Overview (with a count in the sidebar) and can be sent to **ntfy**, **Telegram**, **Discord**, **Slack**, **email** (SMTP with STARTTLS or TLS) or any **webhook** (JSON). **Send a test** checks a channel before you save it. You choose what is worth a message: a job fails (backup, restore, copy, move, cleanup, off-site copy), a device has been offline for N hours, changes have gone unbacked-up for N hours on an online device, or the backup disk is below N% free. Each problem is announced once when it starts and, if you like, once when it is fixed; a repeat failure stays quiet until it succeeds again, and a dismissed problem stays quiet until it clears. Failed deliveries are retried for about 12 minutes and the channel shows the last error. Links in messages point at `CAC_PUBLIC_URL`.

## Export

Session drawer or the conversation viewer → **Export**, or select several sessions → **Export** for a zip with a folder per device. **Markdown** (renders on GitHub, in Obsidian or any editor) or a self-contained **HTML page** (light and dark, prints cleanly, no scripts or outside files). Choose whether tool calls appear as one line, with full input and output, or not at all, and whether to include the model's thinking. Exports read backups, so they work for sessions on offline devices too.

## Agent updates

After `./setup.sh update`, the Devices page shows which agents run an older build than the server serves, with **Update** per device or **Update all**. With **Keep agents up to date** on (Settings, default), each online agent updates itself when no job is running. The agent downloads the server's build, checks it against the SHA-256 the server sent over its authenticated connection, checks the new binary runs on that machine, swaps it in atomically (the old one stays as `cac-agent.prev`) and restarts in place, so systemd and launchd see no interruption. Agents installed before this feature need one manual run of the install command (the Devices page shows it); after that they update themselves. `cac-agent updates off` refuses updates on a device.

## Read

Session drawer → **Read conversation** (or any snapshot → **Read this snapshot**). Shows the whole conversation from the backup: your prompts, replies, collapsible thinking and tool calls (input, output, errors), with find-in-conversation (`/` or `f`, Enter for next). Works for sessions on offline devices and ones since deleted, because it reads backups. Long conversations load in windows as you scroll.

## Search

**Search** in the sidebar, or type in the command palette and pick *Search all conversations*. Full-text search over the latest backup of every session on every device: words in any order, `"exact phrases"`, the last word matches as a prefix. Scope it to the conversation (default), your prompts only, or everything including commands and the start of tool output; filter by tool and device; sort by best match or newest. Clicking a match opens the conversation at that spot.

## API for other apps

The **API** page in the sidebar: keys, the full reference with curl, JavaScript and Python examples for every route, example responses, MCP setup for Claude Code, Cursor and VS Code, and **Try it** to send real requests. The same reference is in [docs/API.md](docs/API.md). **New key** there makes a key. Each key has a name, *Read only* or *Full access*, and an optional expiry; it's shown once, and the list shows when and from where each was last used, so you can revoke one app at a time. Send it as `Authorization: Bearer cac_…`. **REST** at `/api/v1`: `devices`, `sessions` (filter and page), `sessions/{device}/{tool}/{session}` with its backups, `…/transcript` (JSON, Markdown or HTML; `only=chat` and windows for JSON), `snapshots`, `search` (the same full-text search as the dashboard), `jobs`, `project-backups` and `overview`; full-access keys can also `POST` `backups`, `restore` (with `restore/plan`) and `transfer` (with `transfer/prepare`). `/api/v1/openapi.json` describes every route for Postman, Insomnia or code generators. **MCP** at `/api/v1/mcp` (Streamable HTTP) gives AI apps the tools `search_conversations`, `list_sessions`, `get_transcript`, `list_devices` and `get_job`, plus `start_backup` for full-access keys. Claude Code: `claude mcp add --transport http codingagentcenter <server>/api/v1/mcp --header "Authorization: Bearer cac_…"`.

## Safety

Writes are refused while the tool is running on that project (Codex: while its writer lock is held). Session files (Claude Code, Codex, Gemini, Pi) are created with `O_EXCL` and rolled back on failure. OpenCode imports run in one SQLite transaction and only insert the columns the target schema has. Project memory and `CLAUDE.md` are only *added*, never replaced.

## Path rewriting

The default rule maps the source home to the target home (`/home/alex` → `/Users/alex`). You can also set any project path per restore. Rewrites apply to:

- structured fields (`cwd`, OpenCode `directory`, history `project`),
- the Claude project-folder name (`-home-alex-proj` → `-Users-alex-proj`),
- every path reference inside messages and tool calls. Project-path matches are boundary-aware, so `/home/alex/bAPI` never rewrites `/home/alex/bAPI-server`.

JSON stays valid; numbers and key content are preserved.

## Agent commands

`cac-agent status`, `cac-agent sessions`, `cac-agent run`, `cac-agent install-service`, `cac-agent uninstall-service`, `cac-agent updates on|off`, `cac-agent check`, `cac-agent use-server URL` (switch to another address of the same server), `cac-agent version`.

## Network

By default the server listens on all interfaces (`CAC_BIND=0.0.0.0`). `./setup.sh` (or later `./setup.sh network`) can instead limit it to one address, such as your Tailscale IP, or to `127.0.0.1` when a reverse proxy or Tailscale Serve sits in front. It records every address the server answers on: `CAC_PUBLIC_URL` is the main one, `CAC_PUBLIC_URLS` the others (Tailscale name and IP, each LAN address, `<hostname>.local`, `127.0.0.1`). **Add device** offers one install command that **includes all of them**: it tries each in order (5 s each), checks that the answer really is the installer, and runs the first that works, so the same command works on a machine at home on the LAN or away on Tailscale. You can also pick a single address. Loopback addresses are left out of the combined command, since on another machine they would reach that machine itself. Agents receive the same list from the server and, when the address they use stops answering, try the others and stick with the first that works (`cac-agent check` does the same).

## Installing and updating an agent

The installer downloads the agent for the machine's OS and CPU, **verifies its SHA-256** against the server's `SHA256SUMS`, checks it runs, pairs it with the one-time code (valid for 15 minutes, single use), and registers a `systemd --user` service (Linux) or a launchd agent (macOS).

**Running it on a machine that already has the agent updates it instead.** It finds the installed agent (the one the service runs, then `PATH`, then `~/.local/bin`) and replaces it in place, keeping the old one as `cac-agent.prev`; it skips the download when that's already the server's build. If the machine is still paired with this server it keeps its device and history and the code isn't used; if it was removed from the dashboard, the code pairs it again. Then it restarts the service so the new version is running. Without a code (`curl -fsSL <server>/install.sh | sh`) it only updates.
