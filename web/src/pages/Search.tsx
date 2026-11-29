import { useEffect, useRef, useState, type ReactNode } from "react";
import { api, ApiError, type SearchGroup, type SearchHit, type SearchResult, type SearchScope } from "../api";
import { Empty, Seg, Select, Spinner, ToolChip } from "../components/ui";
import { ago, dateTime, num, splitHome, toolSpeaker, TOOLS } from "../format";
import { IconAlert, IconArrowRight, IconSearch, IconX } from "../icons";
import { useData, useHotkey, useNow } from "../store";

/** Renders an FTS snippet: \x01 … \x02 wrap the matched words. Never uses innerHTML. */
export function Snippet({ text }: { text: string }) {
  const out: ReactNode[] = [];
  let rest = text.replace(/\*\*/g, "").replace(/\s+/g, " ");
  let k = 0;
  while (rest.length) {
    const a = rest.indexOf("\x01");
    if (a < 0) { out.push(rest); break; }
    const b = rest.indexOf("\x02", a);
    out.push(rest.slice(0, a));
    out.push(<mark key={k++}>{rest.slice(a + 1, b < 0 ? undefined : b)}</mark>);
    rest = b < 0 ? "" : rest.slice(b + 1);
  }
  return <>{out}</>;
}

const roleLabel = (h: Pick<SearchHit, "role" | "kind">, tool: string) =>
  h.kind === "thinking" ? "Thinking" : h.kind === "tool_use" ? "Tool call" : h.kind === "tool_result" ? "Tool output"
    : h.role === "user" ? "You" : toolSpeaker(tool);

export const viewHref = (snapshot: string, i?: number, q?: string) => {
  const p = new URLSearchParams({ snap: snapshot });
  if (i !== undefined) p.set("i", String(i));
  if (q) p.set("q", q);
  return "/view?" + p.toString();
};

function Group({ g, q, nav, now }: { g: SearchGroup; q: string; nav: (p: string) => void; now: number }) {
  const [pre, rest] = splitHome(g.projectPath);
  return (
    <article className="sr-group">
      <header>
        <ToolChip tool={g.tool} />
        <a className="sr-proj" href={viewHref(g.snapshotId, undefined, q)} onClick={(e) => { e.preventDefault(); nav(viewHref(g.snapshotId, undefined, q)); }}>
          <span className="pre">{pre}</span>{rest}
        </a>
        <span className="sr-meta">
          {g.deviceName}{!g.present && <span className="badge neutral" title="No longer on its device; this is the backup">removed</span>}
          <span title={dateTime(g.snapshotAt)}>· {ago(g.snapshotAt, now)}</span>
        </span>
      </header>
      {g.title && <div className="sr-title">{g.title}</div>}
      <ol className="sr-hits">
        {g.hits.map((h) => (
          <li key={h.i}>
            <a href={viewHref(g.snapshotId, h.i, q)} onClick={(e) => { e.preventDefault(); nav(viewHref(g.snapshotId, h.i, q)); }}>
              <span className={`who ${h.role} ${h.kind}`}>{roleLabel(h, g.tool)}</span>
              <span className="snip"><Snippet text={h.snippet} /></span>
              <IconArrowRight size={13} className="go" />
            </a>
          </li>
        ))}
      </ol>
      {g.matches > g.hits.length && (
        <button className="btn sm ghost sr-more" onClick={() => nav(viewHref(g.snapshotId, undefined, q))}>
          {num(g.matches - g.hits.length)} more {g.matches - g.hits.length === 1 ? "match" : "matches"} in this conversation <IconArrowRight size={12} />
        </button>
      )}
    </article>
  );
}

export function SearchPage({ query, setQuery, nav }: { query: URLSearchParams; setQuery: (q: URLSearchParams) => void; nav: (p: string) => void }) {
  const { devices } = useData();
  const now = useNow();
  const [text, setText] = useState(query.get("q") ?? "");
  const [res, setRes] = useState<SearchResult | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const seq = useRef(0);
  const inputRef = useRef<HTMLInputElement>(null);
  const q = query.get("q") ?? "";
  const scope = (query.get("scope") ?? "chat") as SearchScope;
  const tool = query.get("tool") ?? "";
  const device = query.get("device") ?? "";
  const sort = query.get("sort") ?? "";

  const set = (k: string, v: string) => {
    const n = new URLSearchParams(query);
    if (v) n.set(k, v); else n.delete(k);
    setQuery(n);
  };

  useHotkey("/", (e) => { e.preventDefault(); inputRef.current?.focus(); inputRef.current?.select(); });

  // Typing updates the URL after a short pause; the URL drives the search.
  useEffect(() => {
    if (text === q) return;
    const t = window.setTimeout(() => set("q", text.trim() ? text : ""), 220);
    return () => window.clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [text]);

  useEffect(() => {
    const my = ++seq.current;
    setBusy(true);
    setErr("");
    api.search({ q, scope, tool, device, sort })
      .then((r) => { if (my === seq.current) setRes(r); })
      .catch((e: ApiError) => { if (my === seq.current) setErr(e.message); })
      .finally(() => { if (my === seq.current) setBusy(false); });
  }, [q, scope, tool, device, sort]);

  // While the index is catching up, refresh the counts (and results).
  useEffect(() => {
    if (!res?.pending) return;
    const t = window.setTimeout(() => {
      api.search({ q, scope, tool, device, sort }).then(setRes).catch(() => {});
    }, 2500);
    return () => window.clearTimeout(t);
  }, [res, q, scope, tool, device, sort]);

  const groups = res?.groups ?? [];
  const matches = groups.reduce((n, g) => n + g.matches, 0);

  return (
    <div className="page search-page">
      <div className="sr-box">
        <IconSearch size={18} />
        <input ref={inputRef} className="input" autoFocus placeholder="Search every conversation…" value={text} spellCheck={false}
          aria-label="Search conversations" onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => { if (e.key === "Escape") setText(""); }} />
        {busy ? <Spinner size={15} /> : text ? <button className="btn sm ghost icon" aria-label="Clear" onClick={() => { setText(""); inputRef.current?.focus(); }}><IconX size={14} /></button> : <kbd>/</kbd>}
      </div>

      <div className="sr-filters">
        <Seg<SearchScope> label="Search in" value={scope} onChange={(v) => set("scope", v === "chat" ? "" : v)} options={[
          { value: "chat", label: "Conversation" },
          { value: "prompts", label: "My prompts" },
          { value: "all", label: "Everything" },
        ]} />
        <Seg label="Tool" value={tool} onChange={(v) => set("tool", v)} options={[
          { value: "", label: "All tools" },
          ...TOOLS.map((t) => ({ value: t.id, label: t.label })),
        ]} />
        {devices.length > 1 && (
          <Select label="Device" value={device} onChange={(v) => set("device", v)}>
            <option value="">All devices</option>
            {devices.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
          </Select>
        )}
        <span className="grow" />
        {q && <Seg label="Sort" value={sort} onChange={(v) => set("sort", v)} options={[{ value: "", label: "Best match" }, { value: "newest", label: "Newest" }]} />}
      </div>

      <div className="sr-status" aria-live="polite">
        {res && q && !err && (groups.length
          ? <span><b>{num(matches)}{res.truncated ? "+" : ""}</b> {matches === 1 ? "match" : "matches"} in <b>{num(groups.length)}</b> {groups.length === 1 ? "conversation" : "conversations"}</span>
          : <span>No matches{scope !== "all" ? <> · <button className="link" onClick={() => set("scope", "all")}>include tool output</button></> : null}</span>)}
        {res && !q && res.total > 0 && <span>Searching <b>{num(res.indexed)}</b> backed-up {res.indexed === 1 ? "conversation" : "conversations"}</span>}
        {res && res.pending > 0 && <span className="indexing"><Spinner size={12} /> Indexing {num(res.pending)} more…</span>}
      </div>

      {err && <div className="note warn"><IconAlert size={14} /><span>{err}</span></div>}

      {res && res.total === 0 ? (
        <section className="panel"><Empty icon={<IconSearch size={20} />} title="Nothing to search yet">
          Search reads your backups. Back up some sessions and they show up here within a few seconds.
        </Empty></section>
      ) : !q ? (
        <section className="panel sr-tips">
          <h3>Find anything you or the agent said</h3>
          <ul>
            <li><span>Type words in any order:</span> <code>nginx 502 upstream</code></li>
            <li><span>Keep a phrase together with quotes:</span> <code>"bad gateway"</code></li>
            <li><span>The last word matches as you type:</span> <code>docker comp</code> finds <i>compose</i></li>
            <li><span><b>Everything</b> also searches commands and the first part of tool output.</span></li>
          </ul>
        </section>
      ) : (
        <div className="sr-results">
          {groups.map((g) => <Group key={`${g.deviceId}|${g.tool}|${g.sessionId}`} g={g} q={q} nav={nav} now={now} />)}
          {res?.truncated && <p className="sr-cap">Showing the best matches. Add a word or a filter to narrow it down.</p>}
        </div>
      )}
    </div>
  );
}
