// Typed client for the CodingAgentCenter server API.

export type Tool = "claude-code" | "opencode" | "codex" | "gemini" | "pi";

export interface ToolInfo {
  name: Tool;
  present: boolean;
  version?: string;
  dataDir?: string;
  running: boolean;
  lastError?: string;
}

export interface Device {
  id: string;
  name: string;
  hostname: string;
  os: string;
  arch: string;
  home: string;
  agentVersion: string;
  tools: ToolInfo[] | null;
  lastSeen: number;
  createdAt: number;
  online: boolean;
  sessionCount: number;
  lastBackup: number;
  backedUp: number;
  stale: number;
  agentBuild?: string;
  update?: "current" | "available" | "blocked" | "manual" | "none";
  updateNote?: string;
}

export interface Session {
  deviceId: string;
  deviceName: string;
  tool: Tool;
  sessionId: string;
  projectPath: string;
  title: string;
  messageCount: number;
  firstAt: number;
  lastAt: number;
  sizeBytes: number;
  fingerprint: string;
  live: boolean;
  present: boolean;
  lastBackupAt: number;
  backupCurrent: boolean;
  snapshotCount: number;
  latestSnapshot?: string;
}

export interface Snapshot {
  id: string;
  deviceId: string;
  deviceName: string;
  tool: Tool;
  sessionId: string;
  projectPath: string;
  title: string;
  messageCount: number;
  sizeBytes: number;
  blobSha: string;
  home: string;
  reason: string;
  createdAt: number;
}

export interface JobLog { at: number; level: "info" | "warn" | "error"; msg: string }
export interface Job {
  id: string;
  kind: "backup" | "restore" | "copy" | "move" | "prune" | "offsite" | "offsite-restore" | "agent-update" | "project-restore" | "env-backup" | "env-restore";
  status: "queued" | "running" | "done" | "failed" | "partial";
  title: string;
  params: unknown;
  result?: Record<string, unknown>;
  error?: string;
  progress: number;
  total: number;
  log: JobLog[];
  createdAt: number;
  updatedAt: number;
}

export interface Stats {
  devices: number;
  online: number;
  sessions: number;
  messages: number;
  snapshots: number;
  storedBytes: number;
  logicalBytes: number;
  lastBackupAt: number;
  unprotected: number;
  outOfDate: number;
  liveSessions: number;
  claudeCount: number;
  openCodeCount: number;
}

export interface Overview {
  stats: Stats;
  devices: Device[];
  activity: { day: string; snapshots: number; bytes: number }[];
  jobs: Job[];
  alerts: Alert[];
}

export interface Alert {
  id: string;
  key: string;
  kind: "job" | "device" | "backup" | "disk";
  severity: "error" | "warning";
  title: string;
  body: string;
  link: string;
  createdAt: number;
  resolvedAt: number;
  resolvedBy?: string;
}

export interface AlertRules {
  jobFailed: boolean;
  deviceOffline: boolean;
  offlineHours: number;
  backupStale: boolean;
  staleHours: number;
  diskLow: boolean;
  diskPercent: number;
  resolved: boolean;
}

export type ChannelKind = "ntfy" | "discord" | "slack" | "telegram" | "webhook" | "email";

export interface AlertChannel {
  id: string;
  kind: ChannelKind;
  name: string;
  enabled: boolean;
  url?: string;
  token?: string;
  chatId?: string;
  host?: string;
  port?: number;
  security?: "starttls" | "tls" | "none";
  username?: string;
  password?: string;
  from?: string;
  to?: string;
  // read-only, from the server
  urlHint?: string;
  hasToken?: boolean;
  hasPassword?: boolean;
  lastSentAt?: number;
  lastError?: string;
  lastErrorAt?: number;
}

export interface Alerts { channels: AlertChannel[]; rules: AlertRules; active: Alert[]; recent: Alert[] }

export interface PathRule { from: string; to: string }
export interface Change { kind: string; before: string; after: string; count: number }
export interface ImportResult {
  dryRun: boolean;
  sessionId: string;
  originalId: string;
  newId: boolean;
  collision: "none" | "identical" | "different";
  projectPath: string;
  projectExists: boolean;
  changes: Change[] | null;
  warnings?: string[];
  skipped: boolean;
  verified: boolean;
  resumeCommand?: string;
  filesWritten: number;
  messagesLoaded: number;
}

export interface RestoreParams {
  snapshotId: string;
  targetDeviceId: string;
  targetProject?: string;
  pathRules?: PathRule[];
  includeMemory: boolean;
}

export type TransferMode = "copy" | "move";
export interface TransferParams {
  mode: TransferMode;
  source: { deviceId: string; tool: Tool; sessionId: string };
  targetDeviceId: string;
  targetProject?: string;
  pathRules?: PathRule[];
  includeMemory: boolean;
  folder?: FolderOptions;
}
export type FolderMode = "git" | "all";
export type FolderIfExists = "skip" | "add-missing";
export interface FolderOptions { mode: FolderMode; ifExists: FolderIfExists }
export interface FolderScan { path: string; mode: FolderMode; git: boolean; files: number; bytes: number; skipped?: string[]; warnings?: string[] }
export interface FolderCheck { path: string; exists: boolean; isDir: boolean; entries: number }
export interface FolderResult { path: string; created: boolean; written: number; existing: number; bytes: number; skipped: boolean; warnings?: string[] }
export interface FolderPlan { sourcePath: string; targetPath: string; source?: FolderScan; sourceError?: string; target?: FolderCheck; targetError?: string }
export interface TransferResult extends ImportResult {
  mode: TransferMode;
  snapshotId: string;
  sourceDeleted: boolean;
  sourceKept?: string;
  removed?: string[];
  kept?: string[];
  targetDeviceId: string;
  folderScan?: FolderScan;
  folder?: FolderResult;
}

export interface TranscriptEntry {
  i: number;
  role: "user" | "assistant" | "tool" | "system";
  kind: "text" | "thinking" | "tool_use" | "tool_result" | "notice";
  text: string;
  tool?: string;
  toolId?: string;
  input?: string;
  summary?: string;
  error?: boolean;
  at?: number;
  fullText?: number;
  fullInput?: number;
}
export interface Transcript { snapshot: Snapshot; latestSnapshotId: string; present: boolean; entries: TranscriptEntry[] }
export interface SearchHit { i: number; role: TranscriptEntry["role"]; kind: TranscriptEntry["kind"]; at: number; snippet: string }
export interface SearchGroup {
  deviceId: string; deviceName: string; tool: Tool; sessionId: string; projectPath: string; title: string;
  snapshotId: string; snapshotAt: number; present: boolean; matches: number; hits: SearchHit[];
}
export interface SearchResult { groups: SearchGroup[]; pending: number; indexed: number; total: number; truncated: boolean }
export type SearchScope = "chat" | "prompts" | "all";

export interface RetentionPolicy { enabled: boolean; keepLast: number; days: number; weeks: number; months: number }
export interface RetentionPreview { delete: number; keep: number; sessions: number; freeBytes: number; orphanSize: number }
export interface Storage {
  backupsBytes: number; indexBytes: number; diskTotal?: number; diskFree?: number;
  devices: { deviceId: string; name: string; bytes: number; snapshots: number }[];
  topSessions: { deviceId: string; deviceName: string; tool: Tool; sessionId: string; projectPath: string; title: string; bytes: number; snapshots: number }[];
  retention: RetentionPolicy; preview?: RetentionPreview; lastCleanup: number;
}

export interface OffsiteConfig {
  enabled: boolean; kind: "s3" | "folder" | ""; endpoint: string; region: string; bucket: string; prefix: string;
  accessKey: string; secretKey?: string; folder: string; everyHours: number; keepDays: number;
}
export interface OffsiteStatus {
  lastAt: number; ok: boolean; error?: string; snapshots: number; sessions: number; objects: number; bytes: number;
  uploaded: number; uploadedBytes: number; removed: number; verified: number; remoteOnly: number; remoteOnlyBytes: number;
  manifests: number; retired: number;
}
export interface Offsite {
  configured: boolean; config?: OffsiteConfig; hasSecret?: boolean; lastRun?: number; nextAt?: number;
  path?: string; sameDisk?: boolean; status: OffsiteStatus;
  folderRoot: { path: string; available?: boolean; sameDisk?: boolean };
  job?: Job;
}
export interface OffsiteTest { ok: boolean; describe: string; existing: boolean; createdAt?: number; sameKey?: boolean; sameDisk?: boolean }

export interface Plan {
  plan: ImportResult;
  pathRules: PathRule[] | null;
  snapshot: Snapshot;
  target: Device;
}

export interface ProjectSettings { enabled: boolean; mode: "git" | "all"; maxMB: number; exclude: string[] }
export interface ProjectBackup {
  id: string; deviceId: string; deviceName: string; projectPath: string; home: string; mode: "git" | "all";
  files: number; bytes: number; sizeBytes: number; blobSha: string; reason: string; createdAt: number;
}
export interface ProjectBackups { backups: ProjectBackup[]; count: number; storedBytes: number; settings: ProjectSettings }
export interface FolderCheck { path: string; exists: boolean; isDir: boolean; entries: number }
export interface ProjectRestorePlan { targetPath: string; backup: ProjectBackup; target?: FolderCheck; targetError?: string }
export interface ProjectRestoreParams { targetDeviceId: string; targetPath?: string; ifExists?: "skip" | "add-missing" }
export interface ServerURL { url: string; label: string; primary?: boolean; current?: boolean }
export interface EnrollCode { code: string; expiresAt: number; server: string; install: string; manual: string; urls?: ServerURL[]; all?: string[]; installAll?: string }
export type EnvKind = "settings" | "instructions" | "skills" | "agents" | "commands" | "plugins" | "hooks" | "mcp" | "themes" | "prompts" | "extensions" | "rules";
export interface EnvItem { name: string; kind: EnvKind; dir?: boolean; files: number; bytes: number; children?: string[] }
export interface EnvBackup {
  id: string; deviceId: string; deviceName: string; tool: Tool; home: string; root: string;
  files: number; bytes: number; sizeBytes: number; items: EnvItem[]; secrets?: string[]; reason: string; createdAt: number;
}
export interface EnvSettings { enabled: boolean }
export interface EnvBackups { backups: EnvBackup[]; count: number; storedBytes: number; settings: EnvSettings }
export interface EnvChange { path: string; item: string; status: "new" | "changed" | "same" }
export interface EnvItemResult { name: string; kind: EnvKind; new: number; changed: number; same: number }
export interface EnvRestoreResult {
  tool: Tool; root: string; mode: EnvMode; dryRun: boolean; items: EnvItemResult[] | null; changes?: EnvChange[];
  written: number; replaced: number; kept: number; replacedDir?: string; running: boolean; rewrites?: string[]; warnings?: string[];
}
export type EnvMode = "add-missing" | "replace";
export interface EnvScan { tool: Tool; root: string; home: string; items: EnvItem[]; files: number; bytes: number; warnings?: string[]; secrets?: string[] }
export interface LiveEnv { deviceId: string; deviceName: string; online: boolean; tools: EnvScan[]; error?: string }
export interface EnvFile { path: string; item: string; kind: EnvKind | ""; size: number; mode: string; dir?: boolean; link?: string; modTime?: number }
export interface EnvListing { scan: EnvScan; files: EnvFile[]; truncated?: boolean }
export interface EnvFileContent extends EnvFile { encoding: "utf-8" | "base64"; content: string; secrets?: string[]; source: "live" | "backup" }
/** Where to browse an agent setup: live on a device, or a stored backup. */
export type EnvSource = { kind: "live"; deviceId: string; tool: Tool } | { kind: "backup"; id: string };
export const envBase = (s: EnvSource) => s.kind === "live"
  ? `/api/devices/${encodeURIComponent(s.deviceId)}/environments/${s.tool}`
  : `/api/environments/${encodeURIComponent(s.id)}`;
export const envFileURL = (s: EnvSource, path: string) => `${envBase(s)}/file?raw=1&path=${encodeURIComponent(path)}`;
export const envArchiveURL = (s: EnvSource, paths: string[] = []) => `${envBase(s)}/archive${paths.length ? "?" + paths.map((p) => "path=" + encodeURIComponent(p)).join("&") : ""}`;
export interface EnvRestoreParams { targetDeviceId: string; items?: string[]; mode: EnvMode }
export interface Settings { autoBackupMinutes: string; publicUrl: string; publicUrls?: ServerURL[]; updateCommand?: string; projects: ProjectSettings; environments: EnvSettings; authEnabled: boolean; dataDir: string; username: string; totpEnabled: boolean; autoUpdateAgents: boolean }
export interface WebSession { id: string; createdAt: number; lastSeen: number; expiresAt: number; ip: string; userAgent: string; current: boolean }
export interface Security { authEnabled: boolean; username: string; totpEnabled: boolean; recoveryRemaining: number; sessions: WebSession[] }
export interface TOTPSetup { secret: string; uri: string; qr: { size: number; path: string } }
export type ApiScope = "read" | "full";
export interface ApiKey { id: string; name: string; prefix: string; scope: ApiScope; createdAt: number; expiresAt: number; lastUsed: number; lastIp: string }
export interface ApiKeys { keys: ApiKey[]; baseUrl: string }
export interface LoginResult { ok: boolean; usedRecoveryCode: boolean; recoveryRemaining: number }

export class ApiError extends Error {
  constructor(public status: number, message: string, public data: Record<string, unknown> | null = null) {
    super(message);
  }
}

async function req<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    headers: { "Content-Type": "application/json", "X-Requested-With": "cac" },
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: "same-origin",
  });
  const text = await res.text();
  const data = text ? JSON.parse(text) : null;
  if (!res.ok) {
    if (res.status === 401 && path !== "/api/login") window.dispatchEvent(new Event("cac:unauthorized"));
    throw new ApiError(res.status, data?.error ?? res.statusText, data);
  }
  return data as T;
}

export const api = {
  auth: () => req<{ required: boolean; loggedIn: boolean; username?: string }>("GET", "/api/auth"),
  login: (username: string, password: string, code?: string) => req<LoginResult>("POST", "/api/login", { username, password, code }),
  security: () => req<Security>("GET", "/api/security"),
  totpSetup: () => req<TOTPSetup>("POST", "/api/security/totp/setup", {}),
  totpEnable: (code: string) => req<{ recoveryCodes: string[]; signedOut: number }>("POST", "/api/security/totp/enable", { code }),
  totpDisable: (password: string, code: string) => req<{ ok: boolean }>("POST", "/api/security/totp/disable", { password, code }),
  newRecoveryCodes: (code: string) => req<{ recoveryCodes: string[] }>("POST", "/api/security/recovery-codes", { code }),
  revokeSession: (id: string) => req<{ ok: boolean }>("DELETE", `/api/security/sessions/${id}`),
  revokeOtherSessions: () => req<{ signedOut: number }>("POST", "/api/security/sessions/revoke-others", {}),
  logout: () => req<{ ok: boolean }>("POST", "/api/logout", {}),
  overview: () => req<Overview>("GET", "/api/overview"),
  devices: () => req<Device[]>("GET", "/api/devices"),
  renameDevice: (id: string, name: string) => req("PATCH", `/api/devices/${id}`, { name }),
  deleteDevice: (id: string) => req("DELETE", `/api/devices/${id}`),
  enrollCode: () => req<EnrollCode>("POST", "/api/enroll-codes", {}),
  sessions: () => req<Session[]>("GET", "/api/sessions"),
  snapshots: (q: Record<string, string> = {}) =>
    req<Snapshot[]>("GET", "/api/snapshots?" + new URLSearchParams(q).toString()),
  backup: (p: { sessions?: { deviceId: string; tool: Tool; sessionId: string }[]; devices?: string[]; force?: boolean }) =>
    req<Job>("POST", "/api/backups", p),
  plan: (p: RestoreParams) => req<Plan>("POST", "/api/restore/plan", p),
  restore: (p: RestoreParams) => req<Job>("POST", "/api/restore", p),
  prepareTransfer: (p: Pick<TransferParams, "mode" | "source">) => req<Snapshot>("POST", "/api/transfer/prepare", p),
  transfer: (p: TransferParams) => req<Job>("POST", "/api/transfer", p),
  folderPlan: (p: TransferParams) => req<FolderPlan>("POST", "/api/transfer/folder-plan", p),
  jobs: () => req<Job[]>("GET", "/api/jobs"),
  storage: () => req<Storage>("GET", "/api/storage"),
  saveRetention: (p: RetentionPolicy) => req<RetentionPolicy>("PUT", "/api/retention", p),
  previewRetention: (p: RetentionPolicy) => req<RetentionPreview>("POST", "/api/retention/preview", p),
  runRetention: () => req<Job>("POST", "/api/retention/run", {}),
  search: (p: { q: string; scope?: SearchScope; tool?: string; device?: string; sort?: string }) =>
    req<SearchResult>("GET", "/api/search?" + new URLSearchParams(Object.entries(p).filter(([, v]) => v) as [string, string][]).toString()),
  transcript: (p: { snapshot?: string; device?: string; tool?: string; session?: string }) =>
    req<Transcript>("GET", "/api/transcript?" + new URLSearchParams(Object.entries(p).filter(([, v]) => v) as [string, string][]).toString()),
  transcriptEntry: (snapshot: string, i: number) => req<TranscriptEntry>("GET", `/api/transcript/entry?snapshot=${encodeURIComponent(snapshot)}&i=${i}`),
  offsite: () => req<Offsite>("GET", "/api/offsite"),
  offsiteTest: (c: OffsiteConfig) => req<OffsiteTest>("POST", "/api/offsite/test", c),
  offsiteConnect: (config: OffsiteConfig, passphrase: string) => req<Offsite>("POST", "/api/offsite/connect", { config, passphrase }),
  offsiteSettings: (p: { enabled: boolean; everyHours: number; keepDays: number }) => req<Offsite>("PUT", "/api/offsite/settings", p),
  offsiteSync: () => req<Job>("POST", "/api/offsite/sync", {}),
  offsiteRestore: () => req<Job>("POST", "/api/offsite/restore", {}),
  offsiteDisconnect: () => req<Offsite>("DELETE", "/api/offsite"),
  alerts: () => req<Alerts>("GET", "/api/alerts"),
  saveAlerts: (c: { channels: AlertChannel[]; rules: AlertRules }) => req<Alerts>("PUT", "/api/alerts", c),
  testAlert: (c: AlertChannel) => req<{ ok: boolean }>("POST", "/api/alerts/test", c),
  dismissAlert: (id: string) => req<Alerts>("POST", `/api/alerts/${id}/dismiss`, {}),
  settings: () => req<Settings>("GET", "/api/settings"),
  updateAgents: (devices: string[] = []) => req<Job>("POST", "/api/agents/update", { devices }),
  saveSettings: (s: { autoBackupMinutes?: number; autoUpdateAgents?: boolean; projects?: Partial<ProjectSettings>; environments?: Partial<EnvSettings> }) => req("PUT", "/api/settings", s),
  apiKeys: () => req<ApiKeys>("GET", "/api/api-keys"),
  newApiKey: (name: string, scope: ApiScope, expiresDays: number) => req<{ key: ApiKey; secret: string }>("POST", "/api/api-keys", { name, scope, expiresDays }),
  deleteApiKey: (id: string) => req<{ ok: boolean }>("DELETE", `/api/api-keys/${encodeURIComponent(id)}`),
  projectBackups: () => req<ProjectBackups>("GET", "/api/project-backups"),
  projectRestorePlan: (id: string, p: ProjectRestoreParams) => req<ProjectRestorePlan>("POST", `/api/project-backups/${encodeURIComponent(id)}/plan`, p),
  projectRestore: (id: string, p: ProjectRestoreParams) => req<Job>("POST", `/api/project-backups/${encodeURIComponent(id)}/restore`, p),
  envBackups: () => req<EnvBackups>("GET", "/api/environments"),
  envLive: () => req<{ devices: LiveEnv[] }>("GET", "/api/environments/live"),
  envFiles: (s: EnvSource) => req<EnvListing>("GET", `${envBase(s)}/files`),
  envFile: (s: EnvSource, path: string) => req<EnvFileContent>("GET", `${envBase(s)}/file?path=${encodeURIComponent(path)}`),
  envBackupNow: (p: { deviceId?: string; tool?: Tool; force?: boolean } = {}) => req<Job>("POST", "/api/environments/backup", p),
  envRestorePlan: (id: string, p: EnvRestoreParams) => req<{ backup: EnvBackup; plan: EnvRestoreResult }>("POST", `/api/environments/${encodeURIComponent(id)}/plan`, p),
  envRestore: (id: string, p: EnvRestoreParams) => req<Job>("POST", `/api/environments/${encodeURIComponent(id)}/restore`, p),
};
