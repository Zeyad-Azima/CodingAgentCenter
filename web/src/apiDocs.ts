// The API reference, as data. The dashboard's API page renders it, and
// `npm run docs:api` writes docs/API.md from it, so the two never drift.
// Keep this file free of imports and non-erasable TypeScript (it's loaded by
// Node with type stripping).

export type Lang = "curl" | "js" | "python";
export type Scope = "read" | "full";

export interface Param {
  name: string;
  in: "path" | "query" | "body";
  type: string;
  required?: boolean;
  desc: string;
  example?: string;
}

export interface Endpoint {
  id: string;
  group: string;
  method: "GET" | "POST";
  path: string; // under /api/v1
  title: string;
  summary: string;
  scope: Scope;
  params?: Param[];
  body?: string; // example JSON body
  response: string; // example response
  responseType?: "json" | "markdown" | "binary";
  notes?: string[];
  query?: string; // example query string for the samples
}

export interface Guide { id: string; title: string; md: string }

export interface McpTool { name: string; scope: Scope; summary: string; args: Param[]; example: string; output: string }

// Sample values used throughout.
const DEV = "7f3a9c2e41d08b65";
const SESS = "0b6e2c1a-5d4f-4e8a-9c3b-2f1d7a6e8b90";
const SNAP = "917fcfa035005b6f70a7";
const JOB = "3235d65e73b46ae4";

const j = (v: unknown) => JSON.stringify(v, null, 2);

const device = {
  id: DEV, name: "laptop", hostname: "alex-laptop", os: "linux", arch: "amd64", home: "/home/alex", agentVersion: "0.1.0",
  tools: [{ name: "claude-code", present: true, dataDir: "/home/alex/.claude", running: true }, { name: "opencode", present: true, dataDir: "/home/alex/.local/share/opencode", running: false }],
  lastSeen: 1795837922263, createdAt: 1795836754705, online: true, sessionCount: 42, lastBackup: 1795836811328, backedUp: 41, stale: 1,
};
const session = {
  deviceId: DEV, deviceName: "laptop", tool: "claude-code", sessionId: SESS, projectPath: "/home/alex/code/webapp", title: "Fix nginx 502 on the staging proxy",
  messageCount: 86, firstAt: 1795827600000, lastAt: 1795831205000, sizeBytes: 482113, fingerprint: "482113-1795831205000", live: false, present: true,
  lastBackupAt: 1795836811328, backupCurrent: true, snapshotCount: 3, latestSnapshot: SNAP,
};
const snapshot = {
  id: SNAP, deviceId: DEV, deviceName: "laptop", tool: "claude-code", sessionId: SESS, projectPath: "/home/alex/code/webapp", title: "Fix nginx 502 on the staging proxy",
  messageCount: 86, sizeBytes: 118204, blobSha: "f20e4563d6810ffc9077778ace6d77558eb439ce8d0ac35a9d329971e0b00808", fingerprint: "482113-1795831205000",
  home: "/home/alex", reason: "scheduled", createdAt: 1795836811328,
};
const job = {
  id: JOB, kind: "backup", status: "done", title: "Back up laptop", params: { devices: [DEV], reason: "manual" },
  result: { stored: 2, unchanged: 40, failed: 0, offline: 0, bytes: 236408 }, progress: 42, total: 42,
  log: [{ at: 1795837883626, level: "info", msg: "Backing up 42 sessions on laptop" }, { at: 1795837884643, level: "info", msg: "2 stored, 40 unchanged, 0 failed, 0 offline" }],
  createdAt: 1795837883623, updatedAt: 1795837884643,
};
const queued = { ...job, status: "queued", result: undefined, progress: 0, log: [], updatedAt: 1795837883623 };

// ---------- guides ----------

export const guides: Guide[] = [
  {
    id: "start",
    title: "Getting started",
    md: `The API lets other apps read and search the coding-agent sessions (Claude Code, OpenCode, Codex CLI, Gemini CLI and Pi) this server backs up, browse each agent's setup (skills, plugins, settings, MCP servers) on every device, and start backups, restores and copies. It has two parts:

- **REST** at \`{{BASE}}\`: JSON over HTTP, for scripts, dashboards and integrations.
- **MCP** at \`{{BASE}}/mcp\`: tools for AI apps such as Claude Code, Cursor or VS Code.

Three steps:

1. On the dashboard's **API** page, click **New key**. Pick *Read only* unless the app needs to start jobs.
2. Check it:

\`\`\`bash
curl -H "Authorization: Bearer cac_YOUR_KEY" {{BASE}}
\`\`\`

3. Search your conversations:

\`\`\`bash
curl -H "Authorization: Bearer cac_YOUR_KEY" "{{BASE}}/search?q=nginx+502"
\`\`\`

A machine-readable description of every route is at [openapi.json]({{BASE}}/openapi.json). Postman, Insomnia, Bruno and OpenAPI code generators can import it.`,
  },
  {
    id: "auth",
    title: "Authentication and access",
    md: `Send the key in the \`Authorization\` header of every request:

\`\`\`http
Authorization: Bearer cac_EXAMPLE000000000000000000000000000000000
\`\`\`

- **Read only** keys can call every \`GET\` route and MCP's read tools. They can't change anything.
- **Full access** keys can also start backups, restores, and copies or moves between devices. A *move* deletes the session from its source device once the copy is verified.
- A key works only under \`/api/v1\`. It never opens the dashboard, so it can't change settings, manage devices or keys, or read alert and off-site secrets.
- Keys are shown once. The server stores only a SHA-256 fingerprint, so a lost key can't be recovered: revoke it and make a new one.
- Keys can expire (7 days to a year). An expired or revoked key gets \`401\`.
- The API page lists each key's last use (time and address), so you can spot keys nobody uses any more.

Keys travel in a header, never a cookie, so other websites can't use them through your browser. For the same reason, a web page on another site can't call this API from the browser (cross-origin requests aren't allowed); call it from a server, a script or a desktop app instead.

**Use HTTPS** whenever the server is reachable from beyond your own machine or tailnet. API responses contain full conversation text.`,
  },
  {
    id: "conventions",
    title: "Conventions",
    md: `- **JSON** in and out. Send \`Content-Type: application/json\` with a body.
- **Times** are Unix milliseconds (\`1795836811328\` = 2026-11-28 08:13 UTC).
- **Sizes** are bytes.
- **Sessions** are identified by three parts: the device id, the tool (\`claude-code\`, \`opencode\`, \`codex\`, \`gemini\` or \`pi\`) and the session id. They appear in that order in paths: \`/sessions/{device}/{tool}/{session}\`.
- A **snapshot** is one stored backup of one session. Transcripts are read from snapshots, so they work for sessions on offline devices and ones deleted since.
- **Paging:** \`/sessions\` takes \`limit\` and \`offset\` and returns \`total\`. Lists without paging take \`limit\`.
- **Jobs:** routes that start work answer \`202 Accepted\` with a job. Poll \`GET /jobs/{id}\` until \`status\` is \`done\`, \`partial\` or \`failed\`.
- **Stability:** routes and fields under \`/api/v1\` stay compatible. New fields may be added, so ignore ones you don't know.`,
  },
  {
    id: "errors",
    title: "Errors and limits",
    md: `Errors are JSON with a human-readable message:

\`\`\`json
{ "error": "this API key is read-only; this needs a key with full access" }
\`\`\`

| Status | Meaning |
|---|---|
| \`400\` | Bad input: a missing field, an unknown value, a search the engine can't parse. |
| \`401\` | No key, or the key is wrong, expired or revoked. |
| \`403\` | The key is read-only and the route needs full access. |
| \`404\` | No such session, snapshot, job or route. |
| \`409\` | The device the job needs is offline. |
| \`429\` | Too many bad keys from your address. Wait for \`Retry-After\` seconds. |
| \`500\` | Something failed on the server; the message says what. |

Ten requests with a bad key from one address lock that address out of the API for 1 minute, doubling up to 15 minutes. Good keys aren't rate limited.`,
  },
  {
    id: "recipes",
    title: "Recipes",
    md: `**Find a past conversation and read it.** Search, then fetch the session's transcript as Markdown:

\`\`\`bash
KEY=cac_YOUR_KEY
curl -s -H "Authorization: Bearer $KEY" "{{BASE}}/search?q=bad+gateway&limit=1" \\
  | jq -r '.groups[0] | "\\(.deviceId)/\\(.tool)/\\(.sessionId)"' \\
  | xargs -I{} curl -s -H "Authorization: Bearer $KEY" "{{BASE}}/sessions/{}/transcript?format=md"
\`\`\`

**Back up one device and wait for it** (full access):

\`\`\`python
import json, time, urllib.request

BASE, KEY = "{{BASE}}", "cac_YOUR_KEY"

def call(method, path, body=None):
    req = urllib.request.Request(BASE + path, method=method,
        data=json.dumps(body).encode() if body is not None else None,
        headers={"Authorization": "Bearer " + KEY, "Content-Type": "application/json"})
    with urllib.request.urlopen(req) as r:
        return json.load(r)

job = call("POST", "/backups", {"devices": ["${DEV}"]})
while job["status"] in ("queued", "running"):
    time.sleep(1)
    job = call("GET", "/jobs/" + job["id"])
print(job["status"], job.get("result"))
\`\`\`

**Copy a session to another machine** (full access). The same three steps the dashboard uses:

1. \`POST /transfer/prepare\` takes a fresh backup of the source and returns its snapshot.
2. \`POST /restore/plan\` with that \`snapshotId\` and the target shows the path rewrites and any id collision, without writing anything.
3. \`POST /transfer\` does it and returns a job.

**Export every conversation of a project as Markdown:**

\`\`\`js
const BASE = "{{BASE}}", H = { Authorization: "Bearer cac_YOUR_KEY" };
const { sessions } = await (await fetch(\`\${BASE}/sessions?q=/code/webapp&limit=1000\`, { headers: H })).json();
for (const s of sessions.filter((s) => s.latestSnapshot)) {
  const md = await (await fetch(\`\${BASE}/snapshots/\${s.latestSnapshot}/transcript?format=md\`, { headers: H })).text();
  // save md to a file named after s.sessionId
}
\`\`\``,
  },
];

// ---------- endpoints ----------

const deviceParam: Param = { name: "device", in: "query", type: "string", desc: "Only this device id.", example: DEV };
const toolParam: Param = { name: "tool", in: "query", type: "string", desc: "Only this agent: `claude-code`, `opencode`, `codex`, `gemini` or `pi`.", example: "claude-code" };
const sessionPath: Param[] = [
  { name: "device", in: "path", type: "string", required: true, desc: "Device id.", example: DEV },
  { name: "tool", in: "path", type: "string", required: true, desc: "`claude-code`, `opencode`, `codex`, `gemini` or `pi`.", example: "claude-code" },
  { name: "session", in: "path", type: "string", required: true, desc: "Session id.", example: SESS },
];
const transcriptParams: Param[] = [
  { name: "format", in: "query", type: "string", desc: "`json` (default), `md` (Markdown) or `html` (a self-contained page with no scripts).", example: "md" },
  { name: "tools", in: "query", type: "string", desc: "md/html: tool calls as `brief` one-liners (default), `full` with input and output, or `none`." },
  { name: "thinking", in: "query", type: "boolean", desc: "md/html: include the model's thinking. JSON always includes it." },
  { name: "only", in: "query", type: "string", desc: "json: `chat` keeps only what the user and assistant said (no tool calls, results or thinking)." },
  { name: "from", in: "query", type: "integer", desc: "json: index of the first entry to return (default 0)." },
  { name: "limit", in: "query", type: "integer", desc: "json: how many entries to return (default all)." },
];
const transcriptJSON = j({
  snapshot,
  total: 214,
  from: 0,
  entries: [
    { i: 0, role: "user", kind: "text", text: "nginx keeps returning 502 bad gateway on staging", at: 1795827600000 },
    { i: 1, role: "assistant", kind: "thinking", text: "Check whether the upstream is listening first…", at: 1795827603000 },
    { i: 2, role: "assistant", kind: "tool_use", tool: "Bash", toolId: "toolu_01", input: "{\"command\":\"systemctl status gunicorn\"}", summary: "systemctl status gunicorn", at: 1795827604000 },
    { i: 3, role: "tool", kind: "tool_result", tool: "Bash", toolId: "toolu_01", text: "● gunicorn.service - failed (Result: exit-code)", error: false, at: 1795827605000 },
    { i: 4, role: "assistant", kind: "text", text: "The upstream on port 3000 is down: gunicorn failed to start.", at: 1795827606000 },
  ],
});
const transcriptMD = `# Fix nginx 502 on the staging proxy

- **Project:** \`/home/alex/code/webapp\`
- **Device:** laptop
- **Tool:** Claude Code
- **Session:** \`${SESS}\`
- **Backed up:** 2026-11-28 08:13 UTC

## You

nginx keeps returning 502 bad gateway on staging

## Claude

> **Bash** · systemctl status gunicorn

The upstream on port 3000 is down: gunicorn failed to start.
…`;
// Agent environments.
const ENVB = "a81c03f9d2e45b7766c1";
const devicePath: Param = { name: "device", in: "path", type: "string", required: true, desc: "Device id or name.", example: DEV };
const toolPath: Param = { name: "tool", in: "path", type: "string", required: true, desc: "`claude-code`, `opencode`, `codex`, `gemini` or `pi`.", example: "claude-code" };
const envIdParam: Param = { name: "id", in: "path", type: "string", required: true, desc: "Environment backup id.", example: ENVB };
const underParam: Param = { name: "under", in: "query", type: "string", desc: "Only files under this path, e.g. `skills/review` or `plugins`.", example: "skills" };
const filePathParam: Param = { name: "path", in: "query", type: "string", required: true, desc: "Relative to the agent's folder, e.g. `skills/review/SKILL.md`, `settings.json`, or `MCP servers`.", example: "skills/review/SKILL.md" };
const rawParam: Param = { name: "raw", in: "query", type: "boolean", desc: "`1`: answer with the file itself instead of JSON." };
const archivePathParam: Param = { name: "path", in: "query", type: "string", desc: "A file or folder to include, e.g. `skills/review`, `plugins`, `MCP servers`. Repeat for more; leave out for everything.", example: "skills/review" };
const envItems = [
  { name: "settings.json", kind: "settings", files: 1, bytes: 412 },
  { name: "CLAUDE.md", kind: "instructions", files: 1, bytes: 1208 },
  { name: "skills", kind: "skills", dir: true, files: 5, bytes: 9120, children: ["deploy", "review"] },
  { name: "agents", kind: "agents", dir: true, files: 2, bytes: 3011, children: ["planner.md", "reviewer.md"] },
  { name: "plugins", kind: "plugins", dir: true, files: 48, bytes: 220431, children: ["code-review@claude-plugins"] },
  { name: "MCP servers", kind: "mcp", files: 2, bytes: 230, children: ["docs", "github"] },
];
const envLive = { deviceId: DEV, deviceName: "laptop", online: true,
  tools: [{ tool: "claude-code", root: "/home/alex/.claude", home: "/home/alex", items: envItems, files: 58, bytes: 234412, fingerprint: "c1f0…" }] };
const envListing = { scan: { tool: "claude-code", root: "/home/alex/.claude", home: "/home/alex", items: envItems, files: 58, bytes: 234412 },
  files: [
    { path: "skills/deploy/SKILL.md", item: "skills", kind: "skills", size: 2210, mode: "-rw-r--r--", modTime: 1795831205000 },
    { path: "skills/review/SKILL.md", item: "skills", kind: "skills", size: 1874, mode: "-rw-r--r--", modTime: 1795831205000 },
    { path: "skills/review/scripts/check.sh", item: "skills", kind: "skills", size: 96, mode: "-rwxr-xr-x", modTime: 1795831205000 },
  ] };
const envFile = { path: "skills/review/SKILL.md", item: "skills", kind: "skills", size: 1874, mode: "-rw-r--r--", modTime: 1795831205000,
  encoding: "utf-8", content: "---\nname: review\ndescription: Review a diff for bugs before merging\n---\n\nRead the diff, then…", source: "live" };
const envBackup = { id: ENVB, deviceId: DEV, deviceName: "laptop", tool: "claude-code", home: "/home/alex", root: "/home/alex/.claude", files: 58, bytes: 234412,
  sizeBytes: 61208, items: envItems, reason: "scheduled", createdAt: 1795836811328 };
const envRestoreParams: Param[] = [
  { name: "targetDeviceId", in: "body", type: "string", required: true, desc: "Where to restore (id or name). Must be online." },
  { name: "items", in: "body", type: "string[]", desc: "What to restore: items (`skills`, `settings.json`, `MCP servers`) or paths inside them (`skills/review`). Leave out for everything." },
  { name: "mode", in: "body", type: "string", desc: "`add-missing` (default) or `replace`." },
];
const envRestoreBody = j({ targetDeviceId: "c41d9e07a2b3f816", items: ["skills/review"], mode: "add-missing" });
const restoreBody = j({ snapshotId: SNAP, targetDeviceId: "c41d9e07a2b3f816", targetProject: "/Users/alex/code/webapp", includeMemory: true });
const sessionRef = { deviceId: DEV, tool: "claude-code", sessionId: SESS };

export const groups = ["Basics", "Devices", "Sessions", "Search", "Backups", "Agent environments", "Jobs", "Restore and copy", "MCP"];

export const endpoints: Endpoint[] = [
  {
    id: "info", group: "Basics", method: "GET", path: "/", title: "Check your key", scope: "read",
    summary: "The API version, the key's name and access, and where the OpenAPI description and MCP endpoint are. A cheap way to test a key.",
    response: j({ name: "CodingAgentCenter", api: "1", key: { name: "Raycast", scope: "read", expiresAt: 0 }, openapi: "{{ORIGIN}}/api/v1/openapi.json", mcp: "{{ORIGIN}}/api/v1/mcp" }),
  },
  {
    id: "overview", group: "Basics", method: "GET", path: "/overview", title: "Overview", scope: "read",
    summary: "What the dashboard's Overview shows: totals, devices, backups per day for the last 14 days, recent jobs and open problems.",
    response: j({ stats: { devices: 3, online: 2, sessions: 118, messages: 9120, snapshots: 904, storedBytes: 81234567, logicalBytes: 240118223, lastBackupAt: 1795836811328, unprotected: 1, outOfDate: 2 }, devices: [device], activity: [{ day: "2026-11-28", snapshots: 12, bytes: 1402331 }], jobs: [job], alerts: [] }),
  },
  {
    id: "devices", group: "Devices", method: "GET", path: "/devices", title: "List devices", scope: "read",
    summary: "Every enrolled device: OS, whether its agent is online, which agents (Claude Code, OpenCode) it has, and how many of its sessions are backed up.",
    notes: ["`stale` counts sessions that changed since their last backup. `update` (when present) says whether the agent runs an older build than the server."],
    response: j([device]),
  },
  {
    id: "sessions", group: "Sessions", method: "GET", path: "/sessions", title: "List sessions", scope: "read",
    summary: "Sessions on every device, most recently active first. Includes sessions deleted from their device but kept in backups (`present: false`).",
    params: [
      deviceParam, toolParam,
      { name: "q", in: "query", type: "string", desc: "Text in the title, project path or session id. For words inside conversations, use `/search`.", example: "webapp" },
      { name: "present", in: "query", type: "boolean", desc: "`true`: still on the device. `false`: only in backups." },
      { name: "limit", in: "query", type: "integer", desc: "Page size, 1–1000 (default 100).", example: "20" },
      { name: "offset", in: "query", type: "integer", desc: "Skip this many (default 0)." },
    ],
    query: "q=webapp&limit=20",
    response: j({ sessions: [session], total: 1, limit: 20, offset: 0 }),
  },
  {
    id: "session", group: "Sessions", method: "GET", path: "/sessions/{device}/{tool}/{session}", title: "Get a session", scope: "read",
    summary: "One session and all its backups (snapshots), newest first.",
    params: sessionPath,
    response: j({ session, snapshots: [snapshot] }),
  },
  {
    id: "transcript", group: "Sessions", method: "GET", path: "/sessions/{device}/{tool}/{session}/transcript", title: "Read a conversation", scope: "read",
    summary: "The conversation from the session's latest backup: prompts, replies, thinking, tool calls and their output. As JSON entries, Markdown or an HTML page.",
    params: [...sessionPath, { name: "snapshot", in: "query", type: "string", desc: "Read an older backup of this session instead of the latest." }, ...transcriptParams],
    notes: [
      "Entry `kind` is `text`, `thinking`, `tool_use`, `tool_result` or `notice`; `role` is `user`, `assistant`, `tool` or `system`. `i` is the entry's index, which search hits point to.",
      "JSON entries are complete (not shortened). Use `from` and `limit` to read long conversations in windows; `total` is the entry count.",
    ],
    response: transcriptJSON,
  },
  {
    id: "search", group: "Search", method: "GET", path: "/search", title: "Search conversations", scope: "read",
    summary: "Full-text search over the latest backup of every session on every device: the same search as the dashboard. Results are grouped by session with up to 4 snippets each.",
    params: [
      { name: "q", in: "query", type: "string", required: true, desc: "Words in any order (all must match), `\"an exact phrase\"`. The last word also matches as a prefix.", example: "bad gateway" },
      { name: "scope", in: "query", type: "string", desc: "`chat`: what was said (default). `prompts`: only your messages. `all`: also tool calls and the start of tool output." },
      { name: "sort", in: "query", type: "string", desc: "`relevance` (default) or `newest`." },
      deviceParam, toolParam,
      { name: "limit", in: "query", type: "integer", desc: "Sessions to return, 1–60 (default 60).", example: "10" },
    ],
    query: "q=bad+gateway&limit=10",
    notes: [
      "In `snippet`, matched words are wrapped in the control characters U+0001 (start) and U+0002 (end). Replace them with your own highlighting.",
      "`pending` is the number of backups not indexed yet (right after a big backup). `truncated` means more matched than were returned.",
      "Open a hit with the transcript route; the hit's `i` is the entry index.",
    ],
    response: j({
      groups: [{ deviceId: DEV, deviceName: "laptop", tool: "claude-code", sessionId: SESS, projectPath: "/home/alex/code/webapp", title: "Fix nginx 502 on the staging proxy", snapshotId: SNAP, snapshotAt: 1795836811328, present: true, matches: 3,
        hits: [{ i: 0, role: "user", kind: "text", at: 1795827600000, snippet: "nginx keeps returning 502 \u0001bad\u0002 \u0001gateway\u0002 on staging" }] }],
      pending: 0, indexed: 904, total: 118, truncated: false,
    }),
  },
  {
    id: "snapshots", group: "Backups", method: "GET", path: "/snapshots", title: "List backups", scope: "read",
    summary: "Stored backups (snapshots) of sessions, newest first.",
    params: [deviceParam, toolParam, { name: "session", in: "query", type: "string", desc: "Only this session id." }, { name: "limit", in: "query", type: "integer", desc: "1–2000 (default 500).", example: "50" }],
    query: "limit=50",
    response: j([snapshot]),
  },
  {
    id: "snapshot-transcript", group: "Backups", method: "GET", path: "/snapshots/{id}/transcript", title: "Read a backup's conversation", scope: "read",
    summary: "The conversation stored in one backup. Same output and options as the session transcript route.",
    params: [{ name: "id", in: "path", type: "string", required: true, desc: "Snapshot id.", example: SNAP }, ...transcriptParams],
    query: "format=md",
    responseType: "markdown",
    response: transcriptMD,
  },
  {
    id: "project-backups", group: "Backups", method: "GET", path: "/project-backups", title: "List project-folder backups", scope: "read",
    summary: "Stored copies of the project folders sessions work in (when Settings → Back up project folders is on), newest first, with the current settings.",
    response: j({
      backups: [{ id: "43daaa65c6b75ab46cc8", deviceId: DEV, deviceName: "laptop", projectPath: "/home/alex/code/webapp", home: "/home/alex", mode: "git", files: 362, bytes: 2758110, sizeBytes: 1288104, reason: "scheduled", createdAt: 1795836811368 }],
      count: 1, storedBytes: 1288104, settings: { enabled: true, mode: "git", maxMB: 1024, exclude: ["coverage/", "*.log"] },
    }),
  },
  {
    id: "backup", group: "Backups", method: "POST", path: "/backups", title: "Start a backup", scope: "full",
    summary: "Back up everything, some devices, or some sessions. Unchanged sessions are skipped unless `force` is set. Offline devices are skipped and counted.",
    params: [
      { name: "devices", in: "body", type: "string[]", desc: "Only these device ids. Leave out (with `sessions`) for everything." },
      { name: "sessions", in: "body", type: "SessionRef[]", desc: "Only these sessions: `{deviceId, tool, sessionId}`." },
      { name: "force", in: "body", type: "boolean", desc: "Back up even if unchanged." },
    ],
    body: j({ devices: [DEV] }),
    notes: ["Answers `202` with the job. When done, `result` has `stored`, `unchanged`, `failed`, `offline` and `bytes` (and `projects` when project-folder backups are on)."],
    response: j(queued),
  },
  // ---------- agent environments ----------
  {
    id: "env-live", group: "Agent environments", method: "GET", path: "/environments/live", title: "List agent setups (live)", scope: "read",
    summary: "What every device's coding agents are set up with right now: settings, instruction files, skills, agents, commands, plugins, hooks, MCP servers, themes. Asked from the devices directly, so nothing needs to be backed up first. Offline devices are listed with no tools.",
    params: [deviceParam, toolParam],
    notes: [
      "`children` names what's inside a folder: each skill, agent, command or plugin. Credentials, conversations and caches are never listed.",
      "One device: `GET /devices/{device}/environments`. `{device}` and `?device=` take an id or a device name.",
    ],
    response: j({ devices: [envLive] }),
  },
  {
    id: "env-device", group: "Agent environments", method: "GET", path: "/devices/{device}/environments", title: "One device's agent setups (live)", scope: "read",
    summary: "The same as List agent setups, for one device.",
    params: [{ ...devicePath }, toolParam],
    response: j(envLive),
  },
  {
    id: "env-live-files", group: "Agent environments", method: "GET", path: "/devices/{device}/environments/{tool}/files", title: "List an agent's files (live)", scope: "read",
    summary: "Every file of one agent's setup on a device, with sizes. Paths are relative to the agent's folder (`~/.claude`, `~/.codex`…); use them with Get a file and Download.",
    params: [devicePath, toolPath, underParam],
    query: "under=skills",
    notes: ["Claude Code's MCP servers appear as `.cac/claude-mcp-servers.json` (they're cut out of `~/.claude.json`, which also holds account state that is never read)."],
    response: j(envListing),
  },
  {
    id: "env-live-file", group: "Agent environments", method: "GET", path: "/devices/{device}/environments/{tool}/file", title: "Get a file (live)", scope: "read",
    summary: "One file of an agent's setup, read from the device now: a skill's `SKILL.md`, `settings.json`, an agent or command definition. Text comes back as is (`encoding: utf-8`), anything else as base64.",
    params: [devicePath, toolPath, filePathParam, rawParam],
    query: "path=skills/review/SKILL.md",
    notes: [
      "`secrets` lists lines that look like an API key or token (file and line, never the value). The content itself is returned as it is, so treat read keys as able to see settings.",
      "Only files a backup would contain can be read: `.credentials.json`, `auth.json` and other login files, conversations, and anything outside the agent's folder answer `404`.",
      "JSON answers are limited to 2 MB per file; `raw=1` allows 64 MB. For a whole folder use Download.",
    ],
    response: j(envFile),
  },
  {
    id: "env-live-archive", group: "Agent environments", method: "GET", path: "/devices/{device}/environments/{tool}/archive", title: "Download parts of a setup (live)", scope: "read",
    summary: "A `.tar.gz` of the picked parts of an agent's setup, packed on the device now: one skill, all plugins, the settings, or everything. Unpack it into the agent's folder on any machine, or restore it through a backup.",
    params: [devicePath, toolPath, archivePathParam],
    query: "path=skills/review",
    responseType: "binary",
    response: "laptop-claude-code-skills-review.tar.gz\n\n.cac/manifest.json\nskills/review/SKILL.md\nskills/review/scripts/check.sh",
  },
  {
    id: "env-backups", group: "Agent environments", method: "GET", path: "/environments", title: "List environment backups", scope: "read",
    summary: "Stored backups of agent setups, newest first. A backup is stored only when a setup changed.",
    params: [{ ...deviceParam, desc: "Only this device (id or name)." }, toolParam, { name: "limit", in: "query", type: "integer", desc: "1–2000 (default 200)." }, { name: "offset", in: "query", type: "integer", desc: "Skip this many." }],
    response: j({ backups: [envBackup], limit: 200, offset: 0, settings: { enabled: true } }),
  },
  {
    id: "env-backup-get", group: "Agent environments", method: "GET", path: "/environments/{id}", title: "Get an environment backup", scope: "read",
    summary: "One stored environment backup.",
    params: [envIdParam],
    response: j(envBackup),
  },
  {
    id: "env-backup-files", group: "Agent environments", method: "GET", path: "/environments/{id}/files", title: "List a backup's files", scope: "read",
    summary: "Every file in a stored environment backup. Works when the device is offline or gone.",
    params: [envIdParam, underParam],
    response: j(envListing),
  },
  {
    id: "env-backup-file", group: "Agent environments", method: "GET", path: "/environments/{id}/file", title: "Get a file from a backup", scope: "read",
    summary: "One file from a stored environment backup, the same way as Get a file (live).",
    params: [envIdParam, filePathParam, rawParam],
    query: "path=skills/review/SKILL.md",
    response: j({ ...envFile, source: "backup" }),
  },
  {
    id: "env-backup-archive", group: "Agent environments", method: "GET", path: "/environments/{id}/archive", title: "Download parts of a backup", scope: "read",
    summary: "A `.tar.gz` of the picked parts of a stored backup (all of it without `path`).",
    params: [envIdParam, archivePathParam],
    query: "path=skills/review&path=MCP+servers",
    responseType: "binary",
    response: "laptop-claude-code-20261128-0813-skills-review-MCP-servers.tar.gz\n\n.cac/claude-mcp-servers.json\n.cac/manifest.json\nskills/review/SKILL.md\nskills/review/scripts/check.sh",
  },
  {
    id: "env-backup-now", group: "Agent environments", method: "POST", path: "/environments/backup", title: "Back up agent setups", scope: "full",
    summary: "Back up the agent setups of every online device, or one device or agent. Unchanged setups are skipped unless `force` is set. Credentials and conversations are never included.",
    params: [
      { name: "deviceId", in: "body", type: "string", desc: "Only this device (id or name)." },
      { name: "tool", in: "body", type: "string", desc: "Only this agent." },
      { name: "force", in: "body", type: "boolean", desc: "Store a new copy even when unchanged." },
    ],
    body: j({ deviceId: DEV, tool: "claude-code" }),
    notes: ["When done, the job's `result` has `stored`, `unchanged`, `skipped`, `failed` and `bytes`."],
    response: j({ ...queued, kind: "env-backup", title: "Back up Claude Code environment on laptop" }),
  },
  {
    id: "env-restore-plan", group: "Agent environments", method: "POST", path: "/environments/{id}/plan", title: "Preview an environment restore", scope: "full",
    summary: "A dry run on the target device: which files would be new, which differ, which are already the same, and the path rewrites. Nothing is written.",
    params: [envIdParam, ...envRestoreParams],
    body: envRestoreBody,
    response: j({ backup: envBackup, plan: { tool: "claude-code", root: "/Users/alex/.claude", mode: "add-missing", dryRun: true,
      items: [{ name: "skills", kind: "skills", new: 2, changed: 0, same: 0 }],
      changes: [{ path: "skills/review/SKILL.md", item: "skills", status: "new" }, { path: "skills/review/scripts/check.sh", item: "skills", status: "new" }],
      written: 0, replaced: 0, kept: 0, running: false, rewrites: ["/home/alex/.claude → /Users/alex/.claude", "/home/alex → /Users/alex"] } }),
  },
  {
    id: "env-restore", group: "Agent environments", method: "POST", path: "/environments/{id}/restore", title: "Restore an environment backup", scope: "full",
    summary: "Write a backup, or parts of it such as one skill, onto a device. `add-missing` (default) never touches existing files; `replace` overwrites files that differ and keeps the old copies on the device under `~/.config/cac-agent/replaced/`.",
    params: [envIdParam, ...envRestoreParams],
    body: envRestoreBody,
    notes: ["Claude Code's MCP servers are merged into `~/.claude.json` only while Claude Code isn't running there."],
    response: j({ ...queued, kind: "env-restore", title: "Restore Claude Code environment → macbook" }),
  },
  {
    id: "jobs", group: "Jobs", method: "GET", path: "/jobs", title: "List jobs", scope: "read",
    summary: "Recent jobs (backups, restores, copies, moves, cleanups, off-site copies…), newest first, with progress and log.",
    params: [{ name: "kind", in: "query", type: "string", desc: "`backup`, `restore`, `copy`, `move`, `prune`, `offsite`, `offsite-restore`, `project-restore`, `env-backup`, `env-restore`, `agent-update`." }, { name: "limit", in: "query", type: "integer", desc: "1–500 (default 50).", example: "10" }],
    query: "kind=backup&limit=10",
    response: j([job]),
  },
  {
    id: "job", group: "Jobs", method: "GET", path: "/jobs/{id}", title: "Get a job", scope: "read",
    summary: "One job. Poll this after starting work until `status` is `done`, `partial` (finished with something left undone; the log says what) or `failed` (see `error`).",
    params: [{ name: "id", in: "path", type: "string", required: true, desc: "Job id.", example: JOB }],
    response: j(job),
  },
  {
    id: "restore-plan", group: "Restore and copy", method: "POST", path: "/restore/plan", title: "Preview a restore", scope: "full",
    summary: "A dry run on the target device: where the session would go, every path rewrite with counts, and whether the session id is already there. Nothing is written.",
    params: [
      { name: "snapshotId", in: "body", type: "string", required: true, desc: "The backup to restore." },
      { name: "targetDeviceId", in: "body", type: "string", required: true, desc: "Where to restore it. Must be online." },
      { name: "targetProject", in: "body", type: "string", desc: "Project folder on the target. Default: the same path with the home folder swapped." },
      { name: "pathRules", in: "body", type: "{from,to}[]", desc: "Extra path rewrites, applied in order." },
      { name: "includeMemory", in: "body", type: "boolean", desc: "Also add the project's memory files (`CLAUDE.md`, memory). Never replaces existing ones." },
    ],
    body: restoreBody,
    notes: ["`collision` is `none`, `identical` (would be skipped) or `different` (would be restored under a new id)."],
    response: j({
      plan: { dryRun: true, sessionId: SESS, originalId: SESS, newId: false, collision: "none", projectPath: "/Users/alex/code/webapp", projectExists: true,
        changes: [{ kind: "cwd", before: "/home/alex/code/webapp", after: "/Users/alex/code/webapp", count: 86 }, { kind: "project-dir", before: "-home-alex-code-webapp", after: "-Users-alex-code-webapp", count: 1 }, { kind: "path", before: "/home/alex", after: "/Users/alex", count: 212 }],
        skipped: false, verified: false, filesWritten: 0, messagesLoaded: 0 },
      pathRules: [{ from: "/home/alex", to: "/Users/alex" }], snapshot, target: { ...device, id: "c41d9e07a2b3f816", name: "macbook", os: "darwin", arch: "arm64", home: "/Users/alex" },
    }),
  },
  {
    id: "restore", group: "Restore and copy", method: "POST", path: "/restore", title: "Restore a backup", scope: "full",
    summary: "Write a backup onto a device, with the same rewrites as the preview. Never overwrites: an identical session is skipped and a different one with the same id gets a new id. Refused while the session's tool is running in that project.",
    params: [{ name: "…", in: "body", type: "", desc: "Same body as Preview a restore." }],
    body: restoreBody,
    notes: ["When done, the job's `result` has `sessionId`, `verified`, `filesWritten` and `resumeCommand` (for example `cd /Users/alex/code/webapp && claude --resume …`)."],
    response: j({ ...queued, kind: "restore", title: "Restore webapp → macbook" }),
  },
  {
    id: "transfer-prepare", group: "Restore and copy", method: "POST", path: "/transfer/prepare", title: "Prepare a copy or move", scope: "full",
    summary: "Step 1 of a copy or move: takes a fresh backup of the source session (or reuses the latest if unchanged) and returns it. Pass its `id` to Preview a restore to see the rewrites. The source device must be online.",
    params: [
      { name: "mode", in: "body", type: "string", required: true, desc: "`copy` (source kept) or `move` (source deleted after the copy is verified)." },
      { name: "source", in: "body", type: "SessionRef", required: true, desc: "`{deviceId, tool, sessionId}`." },
    ],
    body: j({ mode: "copy", source: sessionRef }),
    response: j({ ...snapshot, reason: "pre-copy" }),
  },
  {
    id: "transfer-folder-plan", group: "Restore and copy", method: "POST", path: "/transfer/folder-plan", title: "Preview the project folder", scope: "full",
    summary: "Optional, for copies that bring the project folder: what would be sent from the source (files, size, what's left out) and what is already at the target path.",
    params: [
      { name: "source", in: "body", type: "SessionRef", required: true, desc: "The session." },
      { name: "targetDeviceId", in: "body", type: "string", required: true, desc: "Where it goes." },
      { name: "targetProject", in: "body", type: "string", desc: "Folder on the target (default: same path, home swapped)." },
      { name: "folder", in: "body", type: "object", desc: "`{mode}`: `git` (follow .gitignore, default) or `all` (all but dependencies)." },
    ],
    body: j({ mode: "copy", source: sessionRef, targetDeviceId: "c41d9e07a2b3f816", folder: { mode: "git" } }),
    response: j({ sourcePath: "/home/alex/code/webapp", targetPath: "/Users/alex/code/webapp", source: { path: "/home/alex/code/webapp", mode: "git", git: true, files: 362, bytes: 2758110, skipped: [".env"] }, target: { path: "/Users/alex/code/webapp", exists: false, isDir: false, entries: 0 } }),
  },
  {
    id: "transfer", group: "Restore and copy", method: "POST", path: "/transfer", title: "Copy or move a session", scope: "full",
    summary: "Copy or move a session to another device or project path. Writes and verifies on the target first. A move then deletes the source, but only if it's unchanged since the backup and not open; otherwise the job ends `partial` with the original kept.",
    params: [
      { name: "mode", in: "body", type: "string", required: true, desc: "`copy` or `move`." },
      { name: "source", in: "body", type: "SessionRef", required: true, desc: "`{deviceId, tool, sessionId}`." },
      { name: "targetDeviceId", in: "body", type: "string", required: true, desc: "Target device (may be the same device with another `targetProject`)." },
      { name: "targetProject", in: "body", type: "string", desc: "Project folder on the target." },
      { name: "pathRules", in: "body", type: "{from,to}[]", desc: "Extra path rewrites." },
      { name: "includeMemory", in: "body", type: "boolean", desc: "Also add project memory files." },
      { name: "folder", in: "body", type: "object", desc: "Also bring the project folder: `{mode: \"git\"|\"all\", ifExists: \"skip\"|\"add-missing\"}`. Nothing on the target is overwritten." },
    ],
    body: j({ mode: "copy", source: sessionRef, targetDeviceId: "c41d9e07a2b3f816", targetProject: "/Users/alex/code/webapp", includeMemory: true, folder: { mode: "git", ifExists: "skip" } }),
    response: j({ ...queued, kind: "copy", title: "Copy webapp · laptop → macbook", total: 4 }),
  },
  {
    id: "mcp", group: "MCP", method: "POST", path: "/mcp", title: "MCP endpoint", scope: "read",
    summary: "Model Context Protocol over Streamable HTTP (JSON-RPC 2.0). Point an MCP client here; see the MCP section for setup and tools. Supports protocol versions 2025-06-18, 2025-03-26 and 2024-11-05.",
    body: j({ jsonrpc: "2.0", id: 1, method: "tools/call", params: { name: "search_conversations", arguments: { query: "bad gateway", limit: 3 } } }),
    notes: ["Stateless: no session id, and answers are plain JSON (no event stream), so `GET` returns `405`. Notifications get `202` with no body."],
    response: j({ jsonrpc: "2.0", id: 1, result: { content: [{ type: "text", text: `1 matching sessions:\n\n1. Fix nginx 502 on the staging proxy\n   session_id=${SESS} device=${DEV} (laptop) tool=claude-code snapshot_id=${SNAP}\n   project: /home/alex/code/webapp · backed up 2026-11-28 08:13 UTC · 3 matches\n   - [user] nginx keeps returning 502 **bad** **gateway** on staging` }], structuredContent: { groups: ["…"] } } }),
  },
];

// ---------- MCP ----------

export const mcpClients: { id: string; name: string; where: string; lang: string; text: string }[] = [
  { id: "claude-code", name: "Claude Code", where: "Run once in a terminal. Add `--scope user` to use it in every project.", lang: "bash",
    text: `claude mcp add --transport http codingagentcenter {{BASE}}/mcp \\\n  --header "Authorization: Bearer {{KEY}}"` },
  { id: "cursor", name: "Cursor", where: "~/.cursor/mcp.json (or .cursor/mcp.json in a project)", lang: "json",
    text: j({ mcpServers: { codingagentcenter: { url: "{{BASE}}/mcp", headers: { Authorization: "Bearer {{KEY}}" } } } }) },
  { id: "vscode", name: "VS Code", where: ".vscode/mcp.json in a workspace, or MCP: Open User Configuration", lang: "json",
    text: j({ servers: { codingagentcenter: { type: "http", url: "{{BASE}}/mcp", headers: { Authorization: "Bearer {{KEY}}" } } } }) },
  { id: "other", name: "Other clients", where: "Any MCP client that supports Streamable HTTP with custom headers. Some call the type \"streamable-http\".", lang: "json",
    text: j({ mcpServers: { codingagentcenter: { type: "http", url: "{{BASE}}/mcp", headers: { Authorization: "Bearer {{KEY}}" } } } }) },
];

export const mcpNotes = `The MCP endpoint gives AI apps tools to search and read your conversation history, so you can ask things like *"how did I fix the nginx 502 last month?"* or *"what did we decide about the auth flow in the webapp project?"*.

It needs a client that can send an \`Authorization\` header. Clients that only connect with an OAuth sign-in can't use API keys yet.

It can also show what each device's agents are set up with (skills, plugins, settings, MCP servers…) and read single files, live from the device or from a backup: *"which skills does my laptop have?"*, *"show me the review skill"*.

Use a **read-only** key unless you want the assistant to change things: \`start_backup\`, \`backup_agent_environments\` and \`restore_agent_environment\` are offered only to full-access keys. No MCP tool copies, moves or deletes sessions.`;

export const mcpTools: McpTool[] = [
  { name: "search_conversations", scope: "read", summary: "Full-text search across every backed-up conversation. Returns matching sessions with ids and snippets (matches in **bold**).",
    args: [
      { name: "query", in: "body", type: "string", required: true, desc: "Words (all must match), \"a phrase\", prefix*." },
      { name: "scope", in: "body", type: "string", desc: "`chat` (default), `prompts` or `all`." },
      { name: "sort", in: "body", type: "string", desc: "`relevance` (default) or `newest`." },
      { name: "device", in: "body", type: "string", desc: "Only this device id." },
      { name: "tool", in: "body", type: "string", desc: "`claude-code`, `opencode`, `codex`, `gemini` or `pi`." },
      { name: "limit", in: "body", type: "integer", desc: "1–30 (default 10)." },
    ],
    example: j({ query: "bad gateway", limit: 3 }),
    output: `1 matching sessions:\n\n1. Fix nginx 502 on the staging proxy\n   session_id=${SESS} device=${DEV} (laptop) tool=claude-code snapshot_id=${SNAP}\n   project: /home/alex/code/webapp · backed up 2026-11-28 08:13 UTC · 3 matches\n   - [user] nginx keeps returning 502 **bad** **gateway** on staging` },
  { name: "list_sessions", scope: "read", summary: "Sessions, most recently active first, optionally filtered by title, project path or session id.",
    args: [
      { name: "query", in: "body", type: "string", desc: "Text in the title, project path or id." },
      { name: "device", in: "body", type: "string", desc: "Only this device id." },
      { name: "tool", in: "body", type: "string", desc: "`claude-code`, `opencode`, `codex`, `gemini` or `pi`." },
      { name: "limit", in: "body", type: "integer", desc: "1–100 (default 20)." },
    ],
    example: j({ query: "webapp", limit: 5 }),
    output: `1 of 1 sessions:\n\n- Fix nginx 502 on the staging proxy\n  session_id=${SESS} device=${DEV} (laptop) tool=claude-code\n  project: /home/alex/code/webapp · 86 messages · last active 2026-11-28 07:20 UTC · backed up 2026-11-28 08:13 UTC` },
  { name: "get_transcript", scope: "read", summary: "A conversation as Markdown, from its latest backup or a given snapshot.",
    args: [
      { name: "session_id", in: "body", type: "string", desc: "The session (or give `snapshot_id`)." },
      { name: "device", in: "body", type: "string", desc: "Narrows `session_id` if the same id exists on several devices." },
      { name: "tool", in: "body", type: "string", desc: "`claude-code`, `opencode`, `codex`, `gemini` or `pi`." },
      { name: "snapshot_id", in: "body", type: "string", desc: "A specific backup." },
      { name: "tools", in: "body", type: "string", desc: "Tool calls: `brief` (default), `full` or `none`." },
      { name: "thinking", in: "body", type: "boolean", desc: "Include the model's thinking (default false)." },
      { name: "max_chars", in: "body", type: "integer", desc: "Cut at this many characters (default 60000), with a note saying so." },
    ],
    example: j({ session_id: SESS, tools: "none" }),
    output: transcriptMD },
  { name: "list_devices", scope: "read", summary: "Devices with id, OS, online state and session counts.", args: [], example: "{}",
    output: `- laptop (id=${DEV}): linux/amd64, online, 42 sessions, 41 backed up\n- macbook (id=c41d9e07a2b3f816): darwin/arm64, offline, last seen 2026-11-27 22:10 UTC, 31 sessions, 31 backed up` },
  { name: "get_job", scope: "read", summary: "A job's status, progress, error and the last 30 log lines.",
    args: [{ name: "job_id", in: "body", type: "string", required: true, desc: "The job id." }], example: j({ job_id: JOB }),
    output: `Back up laptop: done (42/42)\n2026-11-28 08:31 UTC Backing up 42 sessions on laptop\n2026-11-28 08:31 UTC 2 stored, 40 unchanged, 0 failed, 0 offline` },
  { name: "start_backup", scope: "full", summary: "Start a backup of everything, one device, or one session. Returns a job id for `get_job`. Full-access keys only.",
    args: [
      { name: "device", in: "body", type: "string", desc: "Only this device id." },
      { name: "session_id", in: "body", type: "string", desc: "Only this session (needs `device` and `tool`)." },
      { name: "tool", in: "body", type: "string", desc: "The session's agent." },
      { name: "force", in: "body", type: "boolean", desc: "Back up even if unchanged." },
    ],
    example: j({ device: DEV }), output: `Backup started: job_id=${JOB}. Check it with get_job.` },
  { name: "list_agent_environments", scope: "read", summary: "What each device's agents are set up with: settings, instruction files, skills, agents, commands, plugins, hooks, MCP servers. Live from online devices (no backup needed); offline devices show their latest backup. Lists stored backups with their `backup_id`.",
    args: [
      { name: "device", in: "body", type: "string", desc: "Only this device (id or name)." },
      { name: "tool", in: "body", type: "string", desc: "`claude-code`, `opencode`, `codex`, `gemini` or `pi`." },
    ],
    example: j({ device: "laptop" }),
    output: `## laptop (device=${DEV})\n\nClaude Code (tool=claude-code) in /home/alex/.claude, live: 58 files, 228.9 KB\n  - settings.json [settings] 412 B\n  - CLAUDE.md [instructions] 1.2 KB\n  - skills [skills] 5 files: deploy, review\n  - agents [agents] 2 files: planner.md, reviewer.md\n  - plugins [plugins] 48 files: code-review@claude-plugins\n  - MCP servers [mcp] 2 servers: docs, github\n\nStored backups:\n  - backup_id=${ENVB} Claude Code, 2026-11-28 08:13 UTC, 58 files` },
  { name: "list_environment_files", scope: "read", summary: "The files of one agent's setup, live on a device or in a stored backup.",
    args: [
      { name: "device", in: "body", type: "string", desc: "The device (id or name); not needed with `backup_id`." },
      { name: "tool", in: "body", type: "string", desc: "The agent; not needed with `backup_id`." },
      { name: "backup_id", in: "body", type: "string", desc: "Read a stored backup instead." },
      { name: "under", in: "body", type: "string", desc: "Only files under this path, e.g. `skills/review`." },
      { name: "limit", in: "body", type: "integer", desc: "1–5000 (default 300)." },
    ],
    example: j({ device: "laptop", tool: "claude-code", under: "skills" }),
    output: "Claude Code on laptop (live, /home/alex/.claude): 3 of 3 files\n- skills/deploy/SKILL.md (2.2 KB)\n- skills/review/SKILL.md (1.8 KB)\n- skills/review/scripts/check.sh (96 B)" },
  { name: "read_environment_file", scope: "read", summary: "Read one file of an agent's setup (a skill, settings, an agent or command definition), live or from a backup. Lines that look like keys are flagged.",
    args: [
      { name: "path", in: "body", type: "string", required: true, desc: "Relative to the agent's folder, e.g. `skills/review/SKILL.md`, or `MCP servers`." },
      { name: "device", in: "body", type: "string", desc: "The device (id or name); not needed with `backup_id`." },
      { name: "tool", in: "body", type: "string", desc: "The agent; not needed with `backup_id`." },
      { name: "backup_id", in: "body", type: "string", desc: "Read from a stored backup instead." },
      { name: "max_chars", in: "body", type: "integer", desc: "Cut at this many characters (default 60000)." },
    ],
    example: j({ device: "laptop", tool: "claude-code", path: "skills/review/SKILL.md" }),
    output: "skills/review/SKILL.md (1.8 KB, live)\n\n---\nname: review\ndescription: Review a diff for bugs before merging\n---\n\nRead the diff, then…" },
  { name: "backup_agent_environments", scope: "full", summary: "Back up agent setups from every online device, or one device or agent. Returns a job id. Full-access keys only.",
    args: [
      { name: "device", in: "body", type: "string", desc: "Only this device (id or name)." },
      { name: "tool", in: "body", type: "string", desc: "Only this agent." },
      { name: "force", in: "body", type: "boolean", desc: "Store a new copy even when unchanged." },
    ],
    example: j({ device: "laptop" }), output: `Backup started: job_id=${JOB}. Check it with get_job.` },
  { name: "restore_agent_environment", scope: "full", summary: "Restore a stored setup, or parts of it such as one skill, onto a device. `dry_run` shows what would change first. Full-access keys only.",
    args: [
      { name: "backup_id", in: "body", type: "string", required: true, desc: "From `list_agent_environments`." },
      { name: "target_device", in: "body", type: "string", required: true, desc: "Device to restore onto (id or name)." },
      { name: "items", in: "body", type: "string[]", desc: "`skills`, `settings.json`, `MCP servers`, or `skills/review`. Empty = everything." },
      { name: "mode", in: "body", type: "string", desc: "`add-missing` (default) or `replace`." },
      { name: "dry_run", in: "body", type: "boolean", desc: "Only report what would be written." },
    ],
    example: j({ backup_id: ENVB, target_device: "macbook", items: ["skills/review"], dry_run: true }),
    output: "Restoring into /Users/alex/.claude (add missing files only) would:\n- skills: 2 new, 0 different, 0 already the same\n  new skills/review/SKILL.md\n  new skills/review/scripts/check.sh\nPaths rewritten: /home/alex/.claude → /Users/alex/.claude\nPaths rewritten: /home/alex → /Users/alex" },
];

// ---------- code samples ----------

/** The example path with path parameters filled in, plus its query string. */
export function examplePath(e: Endpoint): string {
  let p = e.path;
  for (const prm of e.params ?? []) if (prm.in === "path") p = p.replace(`{${prm.name}}`, prm.example ?? `{${prm.name}}`);
  if (p === "/") p = "";
  return p + (e.query ? `?${e.query}` : "");
}

export function sample(e: Endpoint, lang: Lang, base: string, key = "cac_YOUR_KEY"): string {
  const url = base + examplePath(e);
  const post = e.method === "POST";
  const md = e.responseType === "markdown";
  const bin = e.responseType === "binary";
  if (lang === "curl") {
    const lines = [`curl${post ? " -X POST" : ""}${bin ? " -fOJ" : ""} "${url}"`, `  -H "Authorization: Bearer ${key}"`];
    if (post) lines.push(`  -H "Content-Type: application/json"`, `  -d '${(e.body ?? "{}").replace(/\n\s*/g, " ").replace(/'/g, "'\\''")}'`);
    return lines.join(" \\\n");
  }
  if (lang === "js") {
    const opts = post
      ? `{\n  method: "POST",\n  headers: { Authorization: "Bearer ${key}", "Content-Type": "application/json" },\n  body: JSON.stringify(${(e.body ?? "{}").replace(/\n/g, "\n  ")}),\n}`
      : `{\n  headers: { Authorization: "Bearer ${key}" },\n}`;
    return `const res = await fetch("${url}", ${opts});\nif (!res.ok) throw new Error((await res.json()).error);\nconst data = await res.${md ? "text" : bin ? "blob" : "json"}();`;
  }
  const body = post ? `,\n    data=json.dumps(${(e.body ?? "{}").replace(/\btrue\b/g, "True").replace(/\bfalse\b/g, "False").replace(/\n/g, "\n    ")}).encode()` : "";
  const ct = post ? `, "Content-Type": "application/json"` : "";
  return `import json, urllib.request\n\nreq = urllib.request.Request(\n    "${url}"${post ? ', method="POST"' : ""}${body},\n    headers={"Authorization": "Bearer ${key}"${ct}},\n)\nwith urllib.request.urlopen(req) as r:\n    ${bin ? 'open("environment.tar.gz", "wb").write(r.read())' : `data = ${md ? "r.read().decode()" : "json.load(r)"}`}`;
}

export function mcpCurl(base: string, key = "cac_YOUR_KEY"): string {
  return `curl -X POST "${base}/mcp" \\
  -H "Authorization: Bearer ${key}" \\
  -H "Content-Type: application/json" \\
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'`;
}

export const langs: { value: Lang; label: string }[] = [
  { value: "curl", label: "curl" },
  { value: "js", label: "JavaScript" },
  { value: "python", label: "Python" },
];

export const fill = (s: string, base: string, key = "cac_YOUR_KEY") =>
  s.replaceAll("{{BASE}}", base).replaceAll("{{ORIGIN}}", base.replace(/\/api\/v1$/, "")).replaceAll("{{KEY}}", key);
