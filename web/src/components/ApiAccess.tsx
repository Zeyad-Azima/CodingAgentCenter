import { useEffect, useRef, useState } from "react";
import { api, type ApiKey, type ApiKeys, type ApiScope } from "../api";
import { ago, dateTime } from "../format";
import { IconAlert, IconCheck, IconCopy, IconKey, IconPlus, IconX } from "../icons";
import { copyText, useHotkey, useNow, useToast } from "../store";
import { Seg, Select, Spinner } from "./ui";

/** API page → keys for other apps (REST at /api/v1, MCP at /api/v1/mcp). */
export function ApiKeysPanel({ onBase }: { onBase?: (base: string) => void }) {
  const [data, setData] = useState<ApiKeys | null>(null);
  const [creating, setCreating] = useState(false);
  const [confirm, setConfirm] = useState<string | null>(null);
  const toast = useToast();
  const now = useNow(30_000);
  const load = () => api.apiKeys().then((d) => { setData(d); onBase?.(d.baseUrl); }).catch(() => {});
  useEffect(() => { load(); }, []);

  if (!data) return <section className="panel" style={{ height: 160 }} />;
  const base = data.baseUrl;

  const revoke = async (k: ApiKey) => {
    try {
      await api.deleteApiKey(k.id);
      setConfirm(null);
      toast({ kind: "ok", title: `Revoked “${k.name}”`, detail: "Apps using it are cut off right away." });
      load();
    } catch (e) { toast({ kind: "err", title: "Could not revoke", detail: (e as Error).message }); }
  };

  return (
    <section className="panel settings" id="keys">
      <div className="panel-head"><h2>Keys</h2><span className="sub">{data.keys.length ? `${data.keys.length} ${data.keys.length === 1 ? "key" : "keys"}` : ""}</span></div>
      <div className="setting setting-block">
        <div className="setting-row">
          <div>
            <div className="t">API keys</div>
            <div className="d">One key per app. A key works only on the API at <code>{base}</code>, never on this dashboard, so it can't change settings or make more keys.</div>
          </div>
          <button className="btn primary" onClick={() => setCreating(true)}><IconPlus size={14} /> New key</button>
        </div>
        {data.keys.length === 0 ? (
          <div className="pj-empty"><IconKey size={16} /><span>No keys yet. Make one for each app, so you can revoke them one at a time.</span></div>
        ) : (
          <ul className="sess-list">
            {data.keys.map((k) => {
              const expired = k.expiresAt > 0 && k.expiresAt <= now;
              return (
                <li key={k.id}>
                  <IconKey size={16} />
                  <div className="sess-main">
                    <div className="sess-name">
                      {k.name}
                      {k.scope === "full" ? <span className="badge warn">Full access</span> : <span className="badge neutral">Read only</span>}
                      {expired && <span className="badge err">Expired</span>}
                    </div>
                    <div className="sess-meta">
                      <code>{k.prefix}…</code> · made {ago(k.createdAt, now)} · {k.lastUsed ? `used ${ago(k.lastUsed, now)}${k.lastIp ? ` from ${k.lastIp}` : ""}` : "never used"}
                      {k.expiresAt > 0 && !expired && ` · expires ${dateTime(k.expiresAt)}`}
                    </div>
                  </div>
                  {confirm === k.id ? (
                    <span className="key-confirm">
                      <button className="btn sm ghost" onClick={() => setConfirm(null)}>Keep</button>
                      <button className="btn sm danger" onClick={() => revoke(k)}>Revoke</button>
                    </span>
                  ) : (
                    <button className="btn sm ghost" onClick={() => setConfirm(k.id)}>Revoke</button>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </div>
      {creating && <NewKeyDialog base={base} onClose={() => { setCreating(false); load(); }} />}
    </section>
  );
}

type Tab = "curl" | "claude" | "json";

function Snippets({ base, secret }: { base: string; secret: string }) {
  const [tab, setTab] = useState<Tab>("curl");
  const [copied, setCopied] = useState(false);
  const text = {
    curl: `# Search every backed-up conversation
curl -H "Authorization: Bearer ${secret}" \\
  "${base}/search?q=nginx+502"

# Read one as Markdown
curl -H "Authorization: Bearer ${secret}" \\
  "${base}/sessions/DEVICE/claude-code/SESSION/transcript?format=md"`,
    claude: `claude mcp add --transport http codingagentcenter \\
  ${base}/mcp \\
  --header "Authorization: Bearer ${secret}"`,
    json: JSON.stringify({ mcpServers: { codingagentcenter: { type: "http", url: `${base}/mcp`, headers: { Authorization: `Bearer ${secret}` } } } }, null, 2),
  }[tab];
  const hint = {
    curl: "REST: sessions, transcripts, search, devices and jobs. Keys with full access can also start backups, restores and copies.",
    claude: "Adds the search_conversations, list_sessions, get_transcript, list_devices and get_job tools to Claude Code.",
    json: "For MCP clients configured with JSON, such as Cursor or Claude Desktop. Some call the server type \"streamable-http\".",
  }[tab];
  return (
    <div className="api-snippet">
      <div className="api-snippet-head">
        <Seg<Tab> label="Example" value={tab} onChange={(v) => { setTab(v); setCopied(false); }} options={[
          { value: "curl", label: "curl" },
          { value: "claude", label: "Claude Code (MCP)" },
          { value: "json", label: "MCP config" },
        ]} />
        <span className="grow" />
        <button className="btn sm" onClick={() => copyText(text).then(() => { setCopied(true); setTimeout(() => setCopied(false), 1600); })}>
          {copied ? <IconCheck size={13} /> : <IconCopy size={13} />} {copied ? "Copied" : "Copy"}
        </button>
      </div>
      <pre>{text}</pre>
      <p>{hint}</p>
    </div>
  );
}

function NewKeyDialog({ base, onClose }: { base: string; onClose: () => void }) {
  useHotkey("Escape", onClose);
  const [name, setName] = useState("");
  const [scope, setScope] = useState<ApiScope>("read");
  const [days, setDays] = useState("0");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [made, setMade] = useState<{ key: ApiKey; secret: string } | null>(null);
  const [copied, setCopied] = useState(false);
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => { input.current?.focus(); }, []);

  const create = async () => {
    if (!name.trim() || busy) return;
    setBusy(true); setErr("");
    try { setMade(await api.newApiKey(name.trim(), scope, Number(days))); }
    catch (e) { setErr((e as Error).message); }
    finally { setBusy(false); }
  };

  return (
    <div className="overlay" onMouseDown={made ? undefined : onClose}>
      <div className="dialog" role="dialog" aria-label={made ? "Your new API key" : "New API key"} onMouseDown={(e) => e.stopPropagation()}>
        <div className="dialog-head">
          <div style={{ display: "flex", alignItems: "center" }}>
            <h2 style={{ flex: 1 }}>{made ? "Your new API key" : "New API key"}</h2>
            <button className="btn sm ghost icon" aria-label="Close" onClick={onClose}><IconX size={14} /></button>
          </div>
          {!made && <p>One key per app is easiest: you can see when each was last used and revoke it on its own.</p>}
        </div>
        {made ? (
          <>
            <div className="dialog-body">
              <div className="note warn"><IconAlert size={13} /><span>Copy it now. It's shown only once; the server keeps just a fingerprint of it.</span></div>
              <div className="api-secret">
                <code>{made.secret}</code>
                <button className="btn sm" onClick={() => copyText(made.secret).then(() => { setCopied(true); setTimeout(() => setCopied(false), 1600); })}>
                  {copied ? <IconCheck size={13} /> : <IconCopy size={13} />} {copied ? "Copied" : "Copy"}
                </button>
              </div>
              <Snippets base={base} secret={made.secret} />
            </div>
            <div className="dialog-foot"><button className="btn primary" onClick={onClose}>Done</button></div>
          </>
        ) : (
          <>
            <div className="dialog-body">
              <label className="field"><span>Name</span>
                <input ref={input} className="input" value={name} maxLength={60} placeholder="e.g. Claude Desktop, Raycast, backup script"
                  onChange={(e) => setName(e.target.value)} onKeyDown={(e) => { if (e.key === "Enter") create(); }} />
              </label>
              <div className="field"><span>Access</span>
                <Seg<ApiScope> label="Access" value={scope} onChange={setScope} options={[
                  { value: "read", label: "Read only" },
                  { value: "full", label: "Full access" },
                ]} />
                <small className="field-hint">{scope === "read"
                  ? "List, search and read sessions, backups, devices and jobs. Can't change anything."
                  : "Also start backups, restores and copies or moves between devices. A move deletes the session from its source device."}</small>
              </div>
              <label className="field"><span>Expires</span>
                <Select label="Expires" value={days} onChange={setDays}>
                  <option value="0">Never</option>
                  <option value="7">In 7 days</option>
                  <option value="30">In 30 days</option>
                  <option value="90">In 90 days</option>
                  <option value="365">In a year</option>
                </Select>
              </label>
              {err && <div className="err-text" role="alert">{err}</div>}
            </div>
            <div className="dialog-foot">
              <button className="btn ghost" onClick={onClose}>Cancel</button>
              <button className="btn primary" disabled={!name.trim() || busy} onClick={create}>{busy ? <Spinner /> : <IconKey size={14} />} Create key</button>
            </div>
          </>
        )}
      </div>
    </div>
  );
}
