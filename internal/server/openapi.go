package server

import (
	"net/http"
	"strings"
)

// handleOpenAPI serves a description of /api/v1 that tools like Postman,
// Insomnia or code generators can import. It holds no data, so it needs no key.
func (s *Server) handleOpenAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write([]byte(strings.Replace(openAPISpec, "{{SERVER}}", jsonEscape(s.publicURL(r)), 1)))
}

func jsonEscape(v string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "<", `<`, ">", `>`).Replace(v)
}

const openAPISpec = `{
  "openapi": "3.1.0",
  "info": {
    "title": "CodingAgentCenter API",
    "version": "1",
    "description": "Read and search the coding-agent sessions (Claude Code, OpenCode, Codex CLI, Gemini CLI and Pi) backed up from your devices, browse each agent's setup (skills, plugins, settings, MCP servers), and start backups, restores and copies. Authenticate with an API key from Settings → API access: Authorization: Bearer cac_…  Read keys can use every GET route; starting jobs needs a key with full access. Times are Unix milliseconds."
  },
  "servers": [{ "url": "{{SERVER}}/api/v1" }],
  "security": [{ "apiKey": [] }],
  "components": {
    "securitySchemes": { "apiKey": { "type": "http", "scheme": "bearer", "description": "An API key (cac_…)" } },
    "parameters": {
      "device": { "name": "device", "in": "query", "schema": { "type": "string" }, "description": "Only this device id" },
      "tool": { "name": "tool", "in": "query", "schema": { "type": "string", "enum": ["claude-code", "opencode", "codex", "gemini", "pi"] } },
      "limit": { "name": "limit", "in": "query", "schema": { "type": "integer", "minimum": 1 } },
      "offset": { "name": "offset", "in": "query", "schema": { "type": "integer", "minimum": 0 } },
      "pDevice": { "name": "device", "in": "path", "required": true, "schema": { "type": "string" } },
      "pTool": { "name": "tool", "in": "path", "required": true, "schema": { "type": "string" } },
      "pSession": { "name": "session", "in": "path", "required": true, "schema": { "type": "string" } },
      "format": { "name": "format", "in": "query", "schema": { "type": "string", "enum": ["json", "md", "html"], "default": "json" } },
      "thinking": { "name": "thinking", "in": "query", "schema": { "type": "boolean" }, "description": "md/html: include the model's thinking" },
      "tools": { "name": "tools", "in": "query", "schema": { "type": "string", "enum": ["brief", "full", "none"] }, "description": "md/html: how tool calls are shown" },
      "only": { "name": "only", "in": "query", "schema": { "type": "string", "enum": ["chat"] }, "description": "json: only what the user and assistant said" },
      "from": { "name": "from", "in": "query", "schema": { "type": "integer", "minimum": 0 }, "description": "json: first entry" },
      "pEnvDevice": { "name": "device", "in": "path", "required": true, "schema": { "type": "string" }, "description": "Device id or name" },
      "pEnvTool": { "name": "tool", "in": "path", "required": true, "schema": { "type": "string", "enum": ["claude-code", "opencode", "codex", "gemini", "pi"] } },
      "pEnvId": { "name": "id", "in": "path", "required": true, "schema": { "type": "string" }, "description": "Environment backup id" },
      "under": { "name": "under", "in": "query", "schema": { "type": "string" }, "description": "Only files under this path, e.g. skills/review" },
      "filePath": { "name": "path", "in": "query", "required": true, "schema": { "type": "string" }, "description": "Relative to the agent's folder, e.g. skills/review/SKILL.md, or MCP servers" },
      "raw": { "name": "raw", "in": "query", "schema": { "type": "boolean" }, "description": "Answer with the file itself instead of JSON" },
      "archivePath": { "name": "path", "in": "query", "schema": { "type": "array", "items": { "type": "string" } }, "style": "form", "explode": true, "description": "Files or folders to include (repeat); none = everything" }
    },
    "responses": {
      "Error": { "description": "Error", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Error" } } } },
      "Job": { "description": "The job that was started", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Job" } } } }
    },
    "schemas": {
      "Error": { "type": "object", "properties": { "error": { "type": "string" } } },
      "Device": { "type": "object", "properties": {
        "id": { "type": "string" }, "name": { "type": "string" }, "hostname": { "type": "string" }, "os": { "type": "string" }, "arch": { "type": "string" },
        "home": { "type": "string" }, "agentVersion": { "type": "string" }, "online": { "type": "boolean" }, "lastSeen": { "type": "integer" },
        "sessionCount": { "type": "integer" }, "backedUp": { "type": "integer" }, "stale": { "type": "integer" }, "lastBackup": { "type": "integer" } } },
      "Session": { "type": "object", "properties": {
        "deviceId": { "type": "string" }, "deviceName": { "type": "string" }, "tool": { "type": "string" }, "sessionId": { "type": "string" },
        "projectPath": { "type": "string" }, "title": { "type": "string" }, "messageCount": { "type": "integer" }, "firstAt": { "type": "integer" },
        "lastAt": { "type": "integer" }, "sizeBytes": { "type": "integer" }, "live": { "type": "boolean" }, "present": { "type": "boolean", "description": "Still on the device" },
        "lastBackupAt": { "type": "integer" }, "backupCurrent": { "type": "boolean" }, "snapshotCount": { "type": "integer" }, "latestSnapshot": { "type": "string" } } },
      "Snapshot": { "type": "object", "description": "One stored backup of one session", "properties": {
        "id": { "type": "string" }, "deviceId": { "type": "string" }, "deviceName": { "type": "string" }, "tool": { "type": "string" }, "sessionId": { "type": "string" },
        "projectPath": { "type": "string" }, "title": { "type": "string" }, "messageCount": { "type": "integer" }, "sizeBytes": { "type": "integer" },
        "reason": { "type": "string" }, "createdAt": { "type": "integer" } } },
      "Entry": { "type": "object", "properties": {
        "i": { "type": "integer" }, "role": { "type": "string", "enum": ["user", "assistant", "tool", "system"] },
        "kind": { "type": "string", "enum": ["text", "thinking", "tool_use", "tool_result", "notice"] },
        "text": { "type": "string" }, "tool": { "type": "string" }, "toolId": { "type": "string" }, "input": { "type": "string" },
        "summary": { "type": "string" }, "error": { "type": "boolean" }, "at": { "type": "integer" } } },
      "Transcript": { "type": "object", "properties": {
        "snapshot": { "$ref": "#/components/schemas/Snapshot" }, "total": { "type": "integer" }, "from": { "type": "integer" },
        "entries": { "type": "array", "items": { "$ref": "#/components/schemas/Entry" } } } },
      "SearchResult": { "type": "object", "properties": {
        "groups": { "type": "array", "items": { "type": "object", "properties": {
          "deviceId": { "type": "string" }, "deviceName": { "type": "string" }, "tool": { "type": "string" }, "sessionId": { "type": "string" },
          "projectPath": { "type": "string" }, "title": { "type": "string" }, "snapshotId": { "type": "string" }, "snapshotAt": { "type": "integer" },
          "present": { "type": "boolean" }, "matches": { "type": "integer" },
          "hits": { "type": "array", "items": { "type": "object", "properties": {
            "i": { "type": "integer", "description": "Entry index in the transcript" }, "role": { "type": "string" }, "kind": { "type": "string" }, "at": { "type": "integer" },
            "snippet": { "type": "string", "description": "Matches are wrapped in \\u0001 … \\u0002" } } } } } } },
        "truncated": { "type": "boolean" }, "pending": { "type": "integer", "description": "Backups still being indexed" },
        "indexed": { "type": "integer" }, "total": { "type": "integer" } } },
      "Job": { "type": "object", "properties": {
        "id": { "type": "string" }, "kind": { "type": "string" }, "status": { "type": "string", "enum": ["queued", "running", "done", "failed", "partial"] },
        "title": { "type": "string" }, "progress": { "type": "integer" }, "total": { "type": "integer" }, "error": { "type": "string" },
        "result": { "type": "object" }, "log": { "type": "array", "items": { "type": "object", "properties": { "at": { "type": "integer" }, "level": { "type": "string" }, "msg": { "type": "string" } } } },
        "createdAt": { "type": "integer" }, "updatedAt": { "type": "integer" } } },
      "SessionRef": { "type": "object", "required": ["deviceId", "tool", "sessionId"], "properties": { "deviceId": { "type": "string" }, "tool": { "type": "string" }, "sessionId": { "type": "string" } } },
      "PathRule": { "type": "object", "properties": { "from": { "type": "string" }, "to": { "type": "string" } } },
      "RestoreParams": { "type": "object", "required": ["snapshotId", "targetDeviceId"], "properties": {
        "snapshotId": { "type": "string" }, "targetDeviceId": { "type": "string" }, "targetProject": { "type": "string", "description": "Project folder on the target; defaults to the same path, rewritten for its home folder" },
        "pathRules": { "type": "array", "items": { "$ref": "#/components/schemas/PathRule" } }, "includeMemory": { "type": "boolean" } } },
      "TransferParams": { "type": "object", "required": ["mode", "source", "targetDeviceId"], "properties": {
        "mode": { "type": "string", "enum": ["copy", "move"] }, "source": { "$ref": "#/components/schemas/SessionRef" }, "targetDeviceId": { "type": "string" },
        "targetProject": { "type": "string" }, "pathRules": { "type": "array", "items": { "$ref": "#/components/schemas/PathRule" } }, "includeMemory": { "type": "boolean" },
        "folder": { "type": "object", "description": "Also bring the project folder", "properties": { "mode": { "type": "string", "enum": ["git", "all"] }, "ifExists": { "type": "string", "enum": ["skip", "add-missing"] } } } } },
      "EnvItem": { "type": "object", "properties": {
        "name": { "type": "string", "description": "settings.json, skills, plugins, MCP servers…" }, "kind": { "type": "string" }, "dir": { "type": "boolean" },
        "files": { "type": "integer" }, "bytes": { "type": "integer" }, "children": { "type": "array", "items": { "type": "string" }, "description": "Each skill, agent, command or plugin in a folder" } } },
      "EnvScan": { "type": "object", "properties": {
        "tool": { "type": "string" }, "root": { "type": "string" }, "home": { "type": "string" }, "items": { "type": "array", "items": { "$ref": "#/components/schemas/EnvItem" } },
        "files": { "type": "integer" }, "bytes": { "type": "integer" }, "warnings": { "type": "array", "items": { "type": "string" } },
        "secrets": { "type": "array", "items": { "type": "string" }, "description": "Lines that look like keys (file and line, never the value)" } } },
      "LiveEnv": { "type": "object", "properties": {
        "deviceId": { "type": "string" }, "deviceName": { "type": "string" }, "online": { "type": "boolean" },
        "tools": { "type": "array", "items": { "$ref": "#/components/schemas/EnvScan" } }, "error": { "type": "string" } } },
      "EnvFile": { "type": "object", "properties": {
        "path": { "type": "string" }, "item": { "type": "string" }, "kind": { "type": "string" }, "size": { "type": "integer" }, "mode": { "type": "string" },
        "dir": { "type": "boolean" }, "link": { "type": "string" }, "modTime": { "type": "integer" } } },
      "EnvListing": { "type": "object", "properties": {
        "scan": { "$ref": "#/components/schemas/EnvScan" }, "files": { "type": "array", "items": { "$ref": "#/components/schemas/EnvFile" } }, "truncated": { "type": "boolean" } } },
      "EnvFileContent": { "allOf": [ { "$ref": "#/components/schemas/EnvFile" }, { "type": "object", "properties": {
        "encoding": { "type": "string", "enum": ["utf-8", "base64"] }, "content": { "type": "string" },
        "secrets": { "type": "array", "items": { "type": "string" } }, "source": { "type": "string", "enum": ["live", "backup"] } } } ] },
      "EnvBackup": { "type": "object", "description": "One stored backup of one agent's setup", "properties": {
        "id": { "type": "string" }, "deviceId": { "type": "string" }, "deviceName": { "type": "string" }, "tool": { "type": "string" }, "home": { "type": "string" }, "root": { "type": "string" },
        "files": { "type": "integer" }, "bytes": { "type": "integer" }, "sizeBytes": { "type": "integer" }, "items": { "type": "array", "items": { "$ref": "#/components/schemas/EnvItem" } },
        "secrets": { "type": "array", "items": { "type": "string" } }, "reason": { "type": "string" }, "createdAt": { "type": "integer" } } },
      "EnvRestoreParams": { "type": "object", "required": ["targetDeviceId"], "properties": {
        "targetDeviceId": { "type": "string", "description": "Device id or name" },
        "items": { "type": "array", "items": { "type": "string" }, "description": "skills, settings.json, MCP servers, or a path inside an item such as skills/review; empty = everything" },
        "mode": { "type": "string", "enum": ["add-missing", "replace"], "default": "add-missing" } } }
    }
  },
  "paths": {
    "/": { "get": { "summary": "Check the key", "operationId": "info", "responses": { "200": { "description": "The API version and the key's name and access" }, "401": { "$ref": "#/components/responses/Error" } } } },
    "/overview": { "get": { "summary": "Totals, devices, activity, recent jobs and alerts", "operationId": "overview", "responses": { "200": { "description": "Overview" } } } },
    "/devices": { "get": { "summary": "List devices", "operationId": "listDevices", "responses": { "200": { "description": "Devices", "content": { "application/json": { "schema": { "type": "array", "items": { "$ref": "#/components/schemas/Device" } } } } } } } },
    "/sessions": { "get": { "summary": "List sessions, most recently active first", "operationId": "listSessions",
      "parameters": [ { "$ref": "#/components/parameters/device" }, { "$ref": "#/components/parameters/tool" },
        { "name": "q", "in": "query", "schema": { "type": "string" }, "description": "Text in the title, project path or session id" },
        { "name": "present", "in": "query", "schema": { "type": "boolean" }, "description": "true: still on the device; false: only in backups" },
        { "$ref": "#/components/parameters/limit" }, { "$ref": "#/components/parameters/offset" } ],
      "responses": { "200": { "description": "A page of sessions", "content": { "application/json": { "schema": { "type": "object", "properties": {
        "sessions": { "type": "array", "items": { "$ref": "#/components/schemas/Session" } }, "total": { "type": "integer" }, "limit": { "type": "integer" }, "offset": { "type": "integer" } } } } } } } } },
    "/sessions/{device}/{tool}/{session}": { "get": { "summary": "One session and its backups", "operationId": "getSession",
      "parameters": [ { "$ref": "#/components/parameters/pDevice" }, { "$ref": "#/components/parameters/pTool" }, { "$ref": "#/components/parameters/pSession" } ],
      "responses": { "200": { "description": "Session", "content": { "application/json": { "schema": { "type": "object", "properties": {
        "session": { "$ref": "#/components/schemas/Session" }, "snapshots": { "type": "array", "items": { "$ref": "#/components/schemas/Snapshot" } } } } } } }, "404": { "$ref": "#/components/responses/Error" } } } },
    "/sessions/{device}/{tool}/{session}/transcript": { "get": { "summary": "A session's conversation, from its latest backup", "operationId": "getSessionTranscript",
      "parameters": [ { "$ref": "#/components/parameters/pDevice" }, { "$ref": "#/components/parameters/pTool" }, { "$ref": "#/components/parameters/pSession" },
        { "name": "snapshot", "in": "query", "schema": { "type": "string" }, "description": "An older backup of this session" },
        { "$ref": "#/components/parameters/format" }, { "$ref": "#/components/parameters/thinking" }, { "$ref": "#/components/parameters/tools" },
        { "$ref": "#/components/parameters/only" }, { "$ref": "#/components/parameters/from" }, { "$ref": "#/components/parameters/limit" } ],
      "responses": { "200": { "description": "The transcript", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Transcript" } }, "text/markdown": {}, "text/html": {} } }, "404": { "$ref": "#/components/responses/Error" } } } },
    "/snapshots": { "get": { "summary": "List backups, newest first", "operationId": "listSnapshots",
      "parameters": [ { "$ref": "#/components/parameters/device" }, { "$ref": "#/components/parameters/tool" },
        { "name": "session", "in": "query", "schema": { "type": "string" } }, { "$ref": "#/components/parameters/limit" } ],
      "responses": { "200": { "description": "Backups", "content": { "application/json": { "schema": { "type": "array", "items": { "$ref": "#/components/schemas/Snapshot" } } } } } } } },
    "/snapshots/{id}/transcript": { "get": { "summary": "The conversation in one backup", "operationId": "getSnapshotTranscript",
      "parameters": [ { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
        { "$ref": "#/components/parameters/format" }, { "$ref": "#/components/parameters/thinking" }, { "$ref": "#/components/parameters/tools" },
        { "$ref": "#/components/parameters/only" }, { "$ref": "#/components/parameters/from" }, { "$ref": "#/components/parameters/limit" } ],
      "responses": { "200": { "description": "The transcript", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Transcript" } }, "text/markdown": {}, "text/html": {} } }, "404": { "$ref": "#/components/responses/Error" } } } },
    "/search": { "get": { "summary": "Full-text search across backed-up conversations", "operationId": "search",
      "parameters": [ { "name": "q", "in": "query", "required": true, "schema": { "type": "string" }, "description": "Words (ANDed); \"a phrase\"; prefix*" },
        { "name": "scope", "in": "query", "schema": { "type": "string", "enum": ["chat", "prompts", "all"], "default": "chat" } },
        { "name": "sort", "in": "query", "schema": { "type": "string", "enum": ["relevance", "newest"], "default": "relevance" } },
        { "$ref": "#/components/parameters/device" }, { "$ref": "#/components/parameters/tool" },
        { "name": "limit", "in": "query", "schema": { "type": "integer", "minimum": 1, "maximum": 60, "default": 60 }, "description": "Sessions to return" } ],
      "responses": { "200": { "description": "Matches grouped by session", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/SearchResult" } } } }, "400": { "$ref": "#/components/responses/Error" } } } },
    "/jobs": { "get": { "summary": "Recent jobs, newest first", "operationId": "listJobs",
      "parameters": [ { "name": "kind", "in": "query", "schema": { "type": "string" }, "description": "backup, restore, transfer, prune, offsite, …" }, { "$ref": "#/components/parameters/limit" } ],
      "responses": { "200": { "description": "Jobs", "content": { "application/json": { "schema": { "type": "array", "items": { "$ref": "#/components/schemas/Job" } } } } } } } },
    "/jobs/{id}": { "get": { "summary": "One job", "operationId": "getJob", "parameters": [ { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } } ],
      "responses": { "200": { "description": "Job", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Job" } } } }, "404": { "$ref": "#/components/responses/Error" } } } },
    "/project-backups": { "get": { "summary": "Stored copies of project folders", "operationId": "listProjectBackups", "responses": { "200": { "description": "Project backups" } } } },
    "/backups": { "post": { "summary": "Start a backup (full access)", "operationId": "startBackup",
      "requestBody": { "content": { "application/json": { "schema": { "type": "object", "properties": {
        "sessions": { "type": "array", "items": { "$ref": "#/components/schemas/SessionRef" }, "description": "Only these; empty = everything" },
        "devices": { "type": "array", "items": { "type": "string" }, "description": "Only these devices" },
        "force": { "type": "boolean", "description": "Back up even when unchanged" } } } } } },
      "responses": { "202": { "$ref": "#/components/responses/Job" }, "403": { "$ref": "#/components/responses/Error" } } } },
    "/restore/plan": { "post": { "summary": "Preview a restore: target paths and what's already there (full access)", "operationId": "planRestore",
      "requestBody": { "required": true, "content": { "application/json": { "schema": { "$ref": "#/components/schemas/RestoreParams" } } } },
      "responses": { "200": { "description": "The plan" }, "409": { "$ref": "#/components/responses/Error" } } } },
    "/restore": { "post": { "summary": "Restore a backup onto a device (full access)", "operationId": "restore",
      "requestBody": { "required": true, "content": { "application/json": { "schema": { "$ref": "#/components/schemas/RestoreParams" } } } },
      "responses": { "202": { "$ref": "#/components/responses/Job" }, "409": { "$ref": "#/components/responses/Error" } } } },
    "/transfer/prepare": { "post": { "summary": "Preview a copy or move: path rewrites (full access)", "operationId": "prepareTransfer",
      "requestBody": { "required": true, "content": { "application/json": { "schema": { "$ref": "#/components/schemas/TransferParams" } } } },
      "responses": { "200": { "description": "The preview" }, "409": { "$ref": "#/components/responses/Error" } } } },
    "/transfer/folder-plan": { "post": { "summary": "Preview the project folder for a copy: what would be sent and what is at the target (full access)", "operationId": "transferFolderPlan",
      "requestBody": { "required": true, "content": { "application/json": { "schema": { "$ref": "#/components/schemas/TransferParams" } } } },
      "responses": { "200": { "description": "The preview" }, "409": { "$ref": "#/components/responses/Error" } } } },
    "/transfer": { "post": { "summary": "Copy or move a session to another device (full access)", "operationId": "transfer",
      "requestBody": { "required": true, "content": { "application/json": { "schema": { "$ref": "#/components/schemas/TransferParams" } } } },
      "responses": { "202": { "$ref": "#/components/responses/Job" }, "409": { "$ref": "#/components/responses/Error" } } } },
    "/environments": { "get": { "summary": "Stored backups of agent setups (skills, plugins, settings…), newest first", "operationId": "listEnvBackups",
      "parameters": [ { "$ref": "#/components/parameters/device" }, { "$ref": "#/components/parameters/tool" }, { "$ref": "#/components/parameters/limit" }, { "$ref": "#/components/parameters/offset" } ],
      "responses": { "200": { "description": "Environment backups", "content": { "application/json": { "schema": { "type": "object", "properties": {
        "backups": { "type": "array", "items": { "$ref": "#/components/schemas/EnvBackup" } }, "limit": { "type": "integer" }, "offset": { "type": "integer" } } } } } } } } },
    "/environments/live": { "get": { "summary": "Every device's agent setups right now (no backup needed)", "operationId": "listLiveEnvs",
      "parameters": [ { "$ref": "#/components/parameters/device" }, { "$ref": "#/components/parameters/tool" } ],
      "responses": { "200": { "description": "Per device", "content": { "application/json": { "schema": { "type": "object", "properties": { "devices": { "type": "array", "items": { "$ref": "#/components/schemas/LiveEnv" } } } } } } } } } },
    "/environments/{id}": { "get": { "summary": "One environment backup", "operationId": "getEnvBackup", "parameters": [ { "$ref": "#/components/parameters/pEnvId" } ],
      "responses": { "200": { "description": "Backup", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/EnvBackup" } } } }, "404": { "$ref": "#/components/responses/Error" } } } },
    "/environments/{id}/files": { "get": { "summary": "The files in an environment backup", "operationId": "listEnvBackupFiles",
      "parameters": [ { "$ref": "#/components/parameters/pEnvId" }, { "$ref": "#/components/parameters/under" } ],
      "responses": { "200": { "description": "Files", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/EnvListing" } } } }, "404": { "$ref": "#/components/responses/Error" } } } },
    "/environments/{id}/file": { "get": { "summary": "One file from an environment backup", "operationId": "getEnvBackupFile",
      "parameters": [ { "$ref": "#/components/parameters/pEnvId" }, { "$ref": "#/components/parameters/filePath" }, { "$ref": "#/components/parameters/raw" } ],
      "responses": { "200": { "description": "The file", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/EnvFileContent" } }, "application/octet-stream": {} } }, "404": { "$ref": "#/components/responses/Error" } } } },
    "/environments/{id}/archive": { "get": { "summary": "A tar.gz of parts of an environment backup", "operationId": "downloadEnvBackup",
      "parameters": [ { "$ref": "#/components/parameters/pEnvId" }, { "$ref": "#/components/parameters/archivePath" } ],
      "responses": { "200": { "description": "tar.gz", "content": { "application/gzip": {} } }, "404": { "$ref": "#/components/responses/Error" } } } },
    "/devices/{device}/environments": { "get": { "summary": "One device's agent setups right now", "operationId": "getLiveEnv",
      "parameters": [ { "$ref": "#/components/parameters/pEnvDevice" }, { "$ref": "#/components/parameters/tool" } ],
      "responses": { "200": { "description": "The device's setups", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/LiveEnv" } } } }, "404": { "$ref": "#/components/responses/Error" } } } },
    "/devices/{device}/environments/{tool}/files": { "get": { "summary": "The files of one agent's setup on a device, live", "operationId": "listLiveEnvFiles",
      "parameters": [ { "$ref": "#/components/parameters/pEnvDevice" }, { "$ref": "#/components/parameters/pEnvTool" }, { "$ref": "#/components/parameters/under" } ],
      "responses": { "200": { "description": "Files", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/EnvListing" } } } }, "409": { "$ref": "#/components/responses/Error" } } } },
    "/devices/{device}/environments/{tool}/file": { "get": { "summary": "One file of an agent's setup, read from the device now", "operationId": "getLiveEnvFile",
      "parameters": [ { "$ref": "#/components/parameters/pEnvDevice" }, { "$ref": "#/components/parameters/pEnvTool" }, { "$ref": "#/components/parameters/filePath" }, { "$ref": "#/components/parameters/raw" } ],
      "responses": { "200": { "description": "The file", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/EnvFileContent" } }, "application/octet-stream": {} } }, "404": { "$ref": "#/components/responses/Error" }, "409": { "$ref": "#/components/responses/Error" } } } },
    "/devices/{device}/environments/{tool}/archive": { "get": { "summary": "A tar.gz of parts of an agent's setup, packed on the device now", "operationId": "downloadLiveEnv",
      "parameters": [ { "$ref": "#/components/parameters/pEnvDevice" }, { "$ref": "#/components/parameters/pEnvTool" }, { "$ref": "#/components/parameters/archivePath" } ],
      "responses": { "200": { "description": "tar.gz", "content": { "application/gzip": {} } }, "404": { "$ref": "#/components/responses/Error" }, "409": { "$ref": "#/components/responses/Error" } } } },
    "/environments/backup": { "post": { "summary": "Back up agent setups (full access)", "operationId": "startEnvBackup",
      "requestBody": { "content": { "application/json": { "schema": { "type": "object", "properties": {
        "deviceId": { "type": "string", "description": "Device id or name; empty = every online device" }, "tool": { "type": "string" }, "force": { "type": "boolean" } } } } } },
      "responses": { "202": { "$ref": "#/components/responses/Job" }, "403": { "$ref": "#/components/responses/Error" } } } },
    "/environments/{id}/plan": { "post": { "summary": "Preview an environment restore (full access)", "operationId": "planEnvRestore", "parameters": [ { "$ref": "#/components/parameters/pEnvId" } ],
      "requestBody": { "required": true, "content": { "application/json": { "schema": { "$ref": "#/components/schemas/EnvRestoreParams" } } } },
      "responses": { "200": { "description": "The plan" }, "409": { "$ref": "#/components/responses/Error" } } } },
    "/environments/{id}/restore": { "post": { "summary": "Restore an environment backup, or parts of it, onto a device (full access)", "operationId": "envRestore", "parameters": [ { "$ref": "#/components/parameters/pEnvId" } ],
      "requestBody": { "required": true, "content": { "application/json": { "schema": { "$ref": "#/components/schemas/EnvRestoreParams" } } } },
      "responses": { "202": { "$ref": "#/components/responses/Job" }, "409": { "$ref": "#/components/responses/Error" } } } },
    "/mcp": { "post": { "summary": "Model Context Protocol (Streamable HTTP, JSON-RPC 2.0)", "operationId": "mcp",
      "description": "Tools: search_conversations, list_sessions, get_transcript, list_devices, get_job, list_agent_environments, list_environment_files, read_environment_file; and start_backup, backup_agent_environments and restore_agent_environment for keys with full access.",
      "requestBody": { "required": true, "content": { "application/json": { "schema": { "type": "object" } } } },
      "responses": { "200": { "description": "JSON-RPC response" }, "202": { "description": "Notification accepted" } } } }
  }
}`
