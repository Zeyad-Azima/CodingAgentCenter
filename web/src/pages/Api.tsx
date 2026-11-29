import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { ApiKeysPanel } from "../components/ApiAccess";
import { Seg, Spinner } from "../components/ui";
import { endpoints, fill, groups, guides, langs, mcpClients, mcpCurl, mcpNotes, mcpTools, sample, type Endpoint, type Lang, type Param } from "../apiDocs";
import { IconCheck, IconChevron, IconCopy, IconSend } from "../icons";
import { copyText, useData } from "../store";

// ---------- small pieces ----------

function CopyBtn({ text, label = "Copy" }: { text: string; label?: string }) {
  const [done, setDone] = useState(false);
  return (
    <button className="btn sm ghost" onClick={() => copyText(text).then(() => { setDone(true); setTimeout(() => setDone(false), 1500); })}>
      {done ? <IconCheck size={13} /> : <IconCopy size={13} />} {done ? "Copied" : label}
    </button>
  );
}

function Code({ text, lang, head, max }: { text: string; lang?: string; head?: ReactNode; max?: boolean }) {
  return (
    <div className="ad-code">
      <div className="ad-code-head">{head ?? <span className="ad-lang">{lang}</span>}<span className="grow" /><CopyBtn text={text} /></div>
      <pre className={max ? "tall" : ""}>{text}</pre>
    </div>
  );
}

/** Inline markdown: `code`, **bold**, *em*, [text](url). Builds elements, never HTML. */
function inline(s: string): ReactNode[] {
  const out: ReactNode[] = [];
  const re = /`([^`]+)`|\*\*([^*]+)\*\*|\*([^*]+)\*|\[([^\]]+)\]\(([^)\s]+)\)/g;
  let last = 0, m: RegExpExecArray | null, k = 0;
  while ((m = re.exec(s))) {
    if (m.index > last) out.push(s.slice(last, m.index));
    if (m[1] !== undefined) out.push(<code key={k++}>{m[1]}</code>);
    else if (m[2] !== undefined) out.push(<b key={k++}>{inline(m[2])}</b>);
    else if (m[3] !== undefined) out.push(<em key={k++}>{m[3]}</em>);
    else if (/^(https?:\/\/|\/|#)/.test(m[5])) out.push(<a key={k++} href={m[5]} target={m[5].startsWith("#") ? undefined : "_blank"} rel="noreferrer">{m[4]}</a>);
    else out.push(m[4]);
    last = re.lastIndex;
  }
  if (last < s.length) out.push(s.slice(last));
  return out;
}

/** Block markdown for the guides: paragraphs, lists, fenced code, tables. */
function Md({ src }: { src: string }) {
  const lines = src.split("\n");
  const blocks: ReactNode[] = [];
  let i = 0, k = 0;
  while (i < lines.length) {
    const l = lines[i];
    if (l.startsWith("```")) {
      const lang = l.slice(3).trim();
      const body: string[] = [];
      for (i++; i < lines.length && !lines[i].startsWith("```"); i++) body.push(lines[i]);
      i++;
      blocks.push(<Code key={k++} lang={lang || "text"} text={body.join("\n")} />);
    } else if (l.startsWith("|")) {
      const rows: string[][] = [];
      for (; i < lines.length && lines[i].startsWith("|"); i++) {
        if (/^\|[\s:-]+\|/.test(lines[i]) && !/[a-z0-9]/i.test(lines[i])) continue;
        rows.push(lines[i].replace(/^\||\|$/g, "").split("|").map((c) => c.trim()));
      }
      blocks.push(
        <div key={k++} className="table-scroll"><table className="data ad-table">
          <thead><tr>{rows[0].map((c, n) => <th key={n}>{inline(c)}</th>)}</tr></thead>
          <tbody>{rows.slice(1).map((r, n) => <tr key={n} className="no-hover">{r.map((c, m) => <td key={m}>{inline(c)}</td>)}</tr>)}</tbody>
        </table></div>,
      );
    } else if (/^(- |\d+\. )/.test(l)) {
      const ordered = /^\d+\. /.test(l);
      const items: string[][] = [];
      for (; i < lines.length && (/^(- |\d+\. )/.test(lines[i]) || (lines[i].startsWith("  ") && items.length)); i++) {
        if (/^(- |\d+\. )/.test(lines[i])) items.push([lines[i].replace(/^(- |\d+\. )/, "")]);
        else items[items.length - 1].push(lines[i].trim());
      }
      const L = ordered ? "ol" : "ul";
      blocks.push(<L key={k++}>{items.map((it, n) => <li key={n}>{inline(it.join(" "))}</li>)}</L>);
    } else if (l.trim() === "") {
      i++;
    } else {
      const para: string[] = [];
      for (; i < lines.length && lines[i].trim() !== "" && !/^(```|\||- |\d+\. )/.test(lines[i]); i++) para.push(lines[i]);
      blocks.push(<p key={k++}>{inline(para.join(" "))}</p>);
    }
  }
  return <div className="ad-md">{blocks}</div>;
}

function MethodTag({ m }: { m: string }) {
  return <span className={`ad-method ${m.toLowerCase()}`}>{m}</span>;
}

function Params({ list }: { list: Param[] }) {
  if (!list.length) return null;
  return (
    <div className="ad-params">
      {list.map((p) => (
        <div key={p.in + p.name} className="ad-param">
          <div className="ad-param-name">
            <code>{p.name}</code>
            {p.type && <span className="ad-type">{p.type}</span>}
            <span className="ad-in">{p.in}</span>
            {p.required && <span className="ad-req">required</span>}
          </div>
          <div className="ad-param-desc">{inline(p.desc)}</div>
        </div>
      ))}
    </div>
  );
}

// ---------- try it ----------

type Defaults = Record<string, string>;

function TryIt({ e, apiKey, defaults, onNeedKey }: { e: Endpoint; apiKey: string; defaults: Defaults; onNeedKey: () => void }) {
  const editable = (e.params ?? []).filter((p) => p.in !== "body" && p.name !== "…");
  const [vals, setVals] = useState<Record<string, string>>(() => {
    const v: Record<string, string> = {};
    for (const p of editable) v[p.name] = defaults[`${e.id}.${p.name}`] ?? defaults[p.name] ?? (p.in === "query" && e.query ? new URLSearchParams(e.query).get(p.name) ?? "" : "");
    return v;
  });
  const [body, setBody] = useState(() => {
    let b = e.body ?? "";
    for (const [k, v] of Object.entries(defaults)) if (!k.includes(".") && v) b = b.replaceAll(`"${sampleIds[k] ?? "\u0000"}"`, JSON.stringify(v));
    return b;
  });
  const [res, setRes] = useState<{ status: number; ms: number; text: string; type: string; href?: string; name?: string } | null>(null);
  const [busy, setBusy] = useState(false);

  const url = useMemo(() => {
    let p = e.path;
    const q = new URLSearchParams();
    for (const prm of editable) {
      const v = vals[prm.name] ?? "";
      if (prm.in === "path") p = p.replace(`{${prm.name}}`, encodeURIComponent(v) || `{${prm.name}}`);
      else if (v !== "") q.set(prm.name, v);
    }
    if (p === "/") p = "";
    const qs = q.toString();
    return "/api/v1" + p + (qs ? "?" + qs : "");
  }, [vals]); // eslint-disable-line react-hooks/exhaustive-deps

  const missing = editable.some((p) => p.required && !vals[p.name]);
  const send = async () => {
    if (!apiKey) { onNeedKey(); return; }
    setBusy(true);
    const t0 = performance.now();
    try {
      const r = await fetch(url, {
        method: e.method,
        headers: { Authorization: `Bearer ${apiKey}`, ...(e.method === "POST" ? { "Content-Type": "application/json" } : {}) },
        body: e.method === "POST" ? body : undefined,
        credentials: "omit", // prove the key alone works
      });
      const type = r.headers.get("Content-Type") ?? "";
      if (r.ok && /gzip|octet-stream/.test(type)) {
        const blob = await r.blob();
        const name = /filename="([^"]+)"/.exec(r.headers.get("Content-Disposition") ?? "")?.[1] ?? "download";
        setRes({ status: r.status, ms: Math.round(performance.now() - t0), text: `${name} · ${(blob.size / 1024).toFixed(1)} KB`, type, href: URL.createObjectURL(blob), name });
        return;
      }
      let text = await r.text();
      if (type.includes("json")) { try { text = JSON.stringify(JSON.parse(text), null, 2); } catch { /* keep raw */ } }
      if (text.length > 200_000) text = text.slice(0, 200_000) + `\n\n… ${(text.length / 1024).toFixed(0)} KB in total; shortened here`;
      setRes({ status: r.status, ms: Math.round(performance.now() - t0), text, type });
    } catch (err) {
      setRes({ status: 0, ms: Math.round(performance.now() - t0), text: (err as Error).message, type: "" });
    } finally { setBusy(false); }
  };

  return (
    <div className="ad-try">
      {editable.length > 0 && (
        <div className="ad-try-grid">
          {editable.map((p) => (
            <label key={p.name} className="ad-try-field">
              <span>{p.name}{p.required && <i>*</i>}</span>
              <input className="input mono" value={vals[p.name] ?? ""} spellCheck={false} placeholder={p.in === "path" ? "required" : "optional"}
                onChange={(ev) => setVals({ ...vals, [p.name]: ev.target.value })} onKeyDown={(ev) => { if (ev.key === "Enter" && !missing) send(); }} />
            </label>
          ))}
        </div>
      )}
      {e.method === "POST" && (
        <label className="ad-try-field">
          <span>Body</span>
          <textarea className="input mono ad-body" value={body} spellCheck={false} rows={Math.min(14, body.split("\n").length + 1)} onChange={(ev) => setBody(ev.target.value)} />
        </label>
      )}
      <div className="ad-try-bar">
        <code className="ad-try-url"><MethodTag m={e.method} /> {url}</code>
        <button className={`btn sm ${e.scope === "full" ? "" : "primary"}`} disabled={busy || missing} onClick={send}>
          {busy ? <Spinner size={13} /> : <IconSend size={13} />} {e.scope === "full" ? "Send (runs for real)" : "Send"}
        </button>
      </div>
      {res && (
        <div className="ad-res">
          <div className="ad-code-head">
            <span className={`ad-status ${res.status >= 200 && res.status < 300 ? "ok" : "err"}`}>{res.status || "network error"}</span>
            <span className="ad-lang">{res.ms} ms</span>
            <span className="grow" />
            <CopyBtn text={res.text} />
          </div>
          {res.href ? <p className="ad-download"><a className="btn sm" href={res.href} download={res.name}>Download {res.text}</a></p> : <pre className="tall">{res.text}</pre>}
        </div>
      )}
    </div>
  );
}

// Sample ids in example bodies, swapped for real ones when known.
const sampleIds: Record<string, string> = { device: "7f3a9c2e41d08b65", session: "0b6e2c1a-5d4f-4e8a-9c3b-2f1d7a6e8b90", snapshot: "917fcfa035005b6f70a7", target: "c41d9e07a2b3f816" };

// ---------- endpoint ----------

function EndpointDoc({ e, base, lang, setLang, apiKey, defaults, onNeedKey }: { e: Endpoint; base: string; lang: Lang; setLang: (l: Lang) => void; apiKey: string; defaults: Defaults; onNeedKey: () => void }) {
  const [tab, setTab] = useState<"example" | "try">("example");
  const [showRes, setShowRes] = useState(false);
  return (
    <article className="ad-ep" id={e.id}>
      <header>
        <div className="ad-ep-line">
          <MethodTag m={e.method} />
          <code className="ad-path">{"/api/v1" + (e.path === "/" ? "" : e.path)}</code>
          {e.scope === "full" ? <span className="badge warn">Full access</span> : <span className="badge neutral">Read only</span>}
        </div>
        <h3>{e.title}</h3>
        <p>{inline(e.summary)}</p>
      </header>
      {e.params && <Params list={e.params} />}
      {e.notes && <ul className="ad-notes">{e.notes.map((n, i) => <li key={i}>{inline(n)}</li>)}</ul>}
      <div className="ad-ep-tabs">
        <Seg<"example" | "try"> label="View" value={tab} onChange={setTab} options={[{ value: "example", label: "Example" }, { value: "try", label: "Try it" }]} />
        {tab === "example" && <Seg<Lang> label="Language" value={lang} onChange={setLang} options={langs} />}
      </div>
      {tab === "example" ? (
        <>
          <Code lang={langs.find((l) => l.value === lang)?.label} text={sample(e, lang, base)} />
          <button className={`ad-res-toggle${showRes ? " open" : ""}`} onClick={() => setShowRes(!showRes)} aria-expanded={showRes}>
            <IconChevron size={13} /> Example response <span>{e.responseType === "markdown" ? "200 OK · text/markdown" : e.responseType === "binary" ? "200 OK · application/gzip" : e.response.includes('"status": "queued"') ? "202 Accepted" : "200 OK"}</span>
          </button>
          {showRes && <Code lang={e.responseType === "markdown" ? "markdown" : e.responseType === "binary" ? "text" : "json"} text={fill(e.response, base)} max />}
        </>
      ) : (
        <TryIt e={e} apiKey={apiKey} defaults={defaults} onNeedKey={onNeedKey} />
      )}
    </article>
  );
}

// ---------- page ----------

function loadLang(): Lang {
  try { const v = localStorage.getItem("cac.apiLang"); if (v === "curl" || v === "js" || v === "python") return v; } catch { /* storage off */ }
  return "curl";
}

export function ApiPage() {
  const { devices, sessions } = useData();
  const [base, setBase] = useState(location.origin + "/api/v1");
  const [lang, setLangState] = useState<Lang>(loadLang);
  const [apiKey, setApiKey] = useState("");
  const [client, setClient] = useState(mcpClients[0].id);
  const [active, setActive] = useState("start");
  const keyInput = useRef<HTMLInputElement>(null);
  const setLang = (l: Lang) => { setLangState(l); try { localStorage.setItem("cac.apiLang", l); } catch { /* storage off */ } };

  // Real ids for "Try it", from what the dashboard already knows.
  const defaults = useMemo<Defaults>(() => {
    const s = sessions?.find((x) => x.latestSnapshot) ?? sessions?.[0];
    const d: Defaults = {};
    if (s) Object.assign(d, { device: s.deviceId, tool: s.tool, session: s.sessionId, snapshot: s.latestSnapshot ?? "", "snapshot-transcript.id": s.latestSnapshot ?? "" });
    const other = devices.find((x) => x.id !== s?.deviceId) ?? devices[0];
    if (other) d.target = other.id;
    for (const id of ["sessions", "search", "snapshots", "jobs"]) { d[`${id}.device`] = ""; d[`${id}.tool`] = ""; }
    d["transcript.snapshot"] = "";
    return d;
  }, [sessions, devices]);

  // Highlight the deepest section whose top has scrolled past the top of the view.
  useEffect(() => {
    const scroller = document.querySelector(".content");
    if (!scroller) return;
    let raf = 0;
    const update = () => {
      raf = 0;
      const top = scroller.getBoundingClientRect().top + 90;
      let cur = "keys";
      for (const el of document.querySelectorAll<HTMLElement>(".ad-main [id]")) if (el.getBoundingClientRect().top <= top) cur = el.id;
      setActive(cur);
    };
    const on = () => { if (!raf) raf = requestAnimationFrame(update); };
    scroller.addEventListener("scroll", on, { passive: true });
    update();
    return () => { scroller.removeEventListener("scroll", on); cancelAnimationFrame(raf); };
  }, []);

  // Keep the highlighted entry visible in a long table of contents.
  // (Adjusts only the list's own scroll, so the page doesn't jump.)
  useEffect(() => {
    const a = document.querySelector<HTMLElement>(".ad-toc a.active");
    const toc = a?.parentElement;
    if (!a || !toc) return;
    if (a.offsetTop < toc.scrollTop) toc.scrollTop = a.offsetTop - 8;
    else if (a.offsetTop + a.offsetHeight > toc.scrollTop + toc.clientHeight) toc.scrollTop = a.offsetTop + a.offsetHeight - toc.clientHeight + 8;
  }, [active]);
  const tocActive = active.startsWith("tool-") ? "mcp-tools" : active === "mcp" ? "mcp-setup" : active;

  const jump = (id: string) => { document.getElementById(id)?.scrollIntoView({ behavior: "smooth", block: "start" }); };
  const needKey = () => { keyInput.current?.focus(); keyInput.current?.scrollIntoView({ behavior: "smooth", block: "center" }); };
  const c = mcpClients.find((x) => x.id === client)!;
  const toc: { id: string; label: string; sub?: boolean }[] = [
    { id: "keys", label: "Keys" },
    ...guides.map((g) => ({ id: g.id, label: g.title })),
    ...groups.filter((g) => g !== "MCP").flatMap((g) => [{ id: `g-${g}`, label: g }, ...endpoints.filter((e) => e.group === g).map((e) => ({ id: e.id, label: e.title, sub: true }))]),
    { id: "mcp-setup", label: "MCP" },
    { id: "mcp-tools", label: "MCP tools", sub: true },
  ];

  return (
    <div className="page api-page">
      <section className="ad-hero">
        <div>
          <h1>API</h1>
          <p>Connect scripts, dashboards and AI assistants to your backed-up sessions and your agents' setups: search and read conversations, browse skills, plugins and settings, and start backups, restores and copies.</p>
        </div>
        <div className="ad-hero-links">
          <div className="ad-base"><span>Base URL</span><code>{base}</code><CopyBtn text={base} /></div>
          <div className="ad-hero-btns">
            <a className="btn sm" href={`${base}/openapi.json`} target="_blank" rel="noreferrer">openapi.json</a>
            <a className="btn sm" href="#mcp-setup" onClick={(ev) => { ev.preventDefault(); jump("mcp-setup"); }}>Set up MCP</a>
          </div>
        </div>
      </section>

      <div className="ad-layout">
        <nav className="ad-toc" aria-label="API reference">
          {toc.map((t) => (
            <a key={t.id} href={`#${t.id}`} className={`${t.sub ? "sub" : ""}${tocActive === t.id ? " active" : ""}`} onClick={(ev) => { ev.preventDefault(); jump(t.id); }}>{t.label}</a>
          ))}
        </nav>

        <div className="ad-main">
          <ApiKeysPanel onBase={setBase} />

          <section className="panel ad-try-key">
            <div>
              <div className="t">Key for "Try it"</div>
              <div className="d">Paste a key to send real requests from this page. It stays in this tab's memory and is gone when you leave the page.</div>
            </div>
            <input ref={keyInput} className="input mono" type="password" autoComplete="off" spellCheck={false} placeholder="cac_…" value={apiKey} onChange={(ev) => setApiKey(ev.target.value.trim())} />
          </section>

          {guides.map((g) => (
            <section key={g.id} id={g.id} className="panel ad-guide">
              <h2>{g.title}</h2>
              <Md src={fill(g.md, base)} />
            </section>
          ))}

          {groups.filter((g) => g !== "MCP").map((g) => (
            <section key={g} id={`g-${g}`} className="panel ad-group">
              <h2>{g}</h2>
              {endpoints.filter((e) => e.group === g).map((e) => (
                <EndpointDoc key={e.id} e={e} base={base} lang={lang} setLang={setLang} apiKey={apiKey} defaults={defaults} onNeedKey={needKey} />
              ))}
            </section>
          ))}

          <section id="mcp-setup" className="panel ad-guide">
            <h2>MCP for AI apps</h2>
            <Md src={mcpNotes} />
            <div className="ad-ep-tabs">
              <Seg label="Client" value={client} onChange={setClient} options={mcpClients.map((m) => ({ value: m.id, label: m.name }))} />
            </div>
            <p className="ad-where">{inline(c.where)}</p>
            <Code lang={c.lang} text={fill(c.text, base, apiKey || "cac_YOUR_KEY")} />
            <p className="ad-where">Check it from a terminal: this lists the tools your key can use.</p>
            <Code lang="bash" text={mcpCurl(base, apiKey || "cac_YOUR_KEY")} />
            {endpoints.filter((e) => e.group === "MCP").map((e) => (
              <EndpointDoc key={e.id} e={e} base={base} lang={lang} setLang={setLang} apiKey={apiKey} defaults={defaults} onNeedKey={needKey} />
            ))}
          </section>

          <section id="mcp-tools" className="panel ad-group">
            <h2>MCP tools</h2>
            {mcpTools.map((t) => (
              <article key={t.name} className="ad-ep" id={`tool-${t.name}`}>
                <header>
                  <div className="ad-ep-line">
                    <code className="ad-path">{t.name}</code>
                    {t.scope === "full" ? <span className="badge warn">Full access</span> : <span className="badge neutral">Read only</span>}
                  </div>
                  <p>{inline(t.summary)}</p>
                </header>
                <Params list={t.args} />
                <div className="ad-tool-io">
                  <Code lang="arguments" text={t.example} />
                  <Code lang="result" text={t.output} max />
                </div>
              </article>
            ))}
          </section>
        </div>
      </div>
    </div>
  );
}
