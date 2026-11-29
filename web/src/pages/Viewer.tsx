import { memo, useDeferredValue, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { api, ApiError, type Transcript, type TranscriptEntry } from "../api";
import { CopyButton, Empty, Spinner, ToolChip } from "../components/ui";
import { bytes, dateTime, num, splitHome, toolSpeaker } from "../format";
import { IconDownload,
  IconAlert, IconArrowRight, IconChevron, IconChevronRight, IconCircleCheck, IconCircleX, IconInfo, IconSearch, IconSessions, IconTerminal, IconX,
} from "../icons";
import { useHotkey } from "../store";
import { ExportDialog } from "../components/Export";

// ---------- highlighting ----------

/** Words and "quoted phrases" from a search box, as a case-insensitive regex. */
function termsRegex(q: string): RegExp | null {
  const terms: string[] = [];
  q.split('"').forEach((part, i) => {
    if (i % 2) { if (part.trim()) terms.push(part.trim()); return; }
    part.split(/\s+/).forEach((w) => { const t = w.replace(/\*+$/, ""); if (t.length >= 2) terms.push(t); });
  });
  if (!terms.length) return null;
  terms.sort((a, b) => b.length - a.length);
  return new RegExp("(" + terms.map((t) => t.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|") + ")", "gi");
}

function hl(text: string, re: RegExp | null): ReactNode {
  if (!re || !text) return text;
  const parts = text.split(re);
  if (parts.length === 1) return text;
  return parts.map((p, i) => (i % 2 ? <mark key={i}>{p}</mark> : p));
}

// ---------- light markdown: fences, inline code, bold, headings ----------

function inline(text: string, re: RegExp | null, keyBase: string): ReactNode[] {
  const out: ReactNode[] = [];
  const rx = /(`[^`\n]+`|\*\*[^*\n]+\*\*)/g;
  let last = 0;
  let m: RegExpExecArray | null;
  let k = 0;
  while ((m = rx.exec(text))) {
    if (m.index > last) out.push(<span key={`${keyBase}-${k++}`}>{hl(text.slice(last, m.index), re)}</span>);
    const t = m[0];
    out.push(t.startsWith("`")
      ? <code key={`${keyBase}-${k++}`}>{hl(t.slice(1, -1), re)}</code>
      : <strong key={`${keyBase}-${k++}`}>{hl(t.slice(2, -2), re)}</strong>);
    last = m.index + t.length;
  }
  if (last < text.length) out.push(<span key={`${keyBase}-${k++}`}>{hl(text.slice(last), re)}</span>);
  return out;
}

const Rich = memo(function Rich({ text, re }: { text: string; re: RegExp | null }) {
  const blocks: ReactNode[] = [];
  const fence = /```([\w+.-]*)[^\n]*\n?([\s\S]*?)(?:```|$)/g;
  let last = 0;
  let m: RegExpExecArray | null;
  let k = 0;
  const prose = (s: string) => {
    s.replace(/^\n+|\n+$/g, "").split(/\n{2,}/).forEach((para) => {
      if (!para.trim()) return;
      const h = /^(#{1,4})\s+(.*)$/.exec(para);
      if (h && !para.includes("\n")) blocks.push(<p key={k++} className="h">{inline(h[2], re, `h${k}`)}</p>);
      else blocks.push(<p key={k++}>{inline(para, re, `p${k}`)}</p>);
    });
  };
  while ((m = fence.exec(text))) {
    if (m.index > last) prose(text.slice(last, m.index));
    blocks.push(
      <div key={k++} className="codeblock">
        {m[1] && <span className="lang">{m[1]}</span>}
        <pre><code>{hl(m[2].replace(/\n$/, ""), re)}</code></pre>
      </div>,
    );
    last = m.index + m[0].length;
    if (m[0].length === 0) break;
  }
  if (last < text.length) prose(text.slice(last));
  return <div className="rich">{blocks}</div>;
});

// ---------- items ----------

type Item =
  | { type: "msg"; e: TranscriptEntry }
  | { type: "tool"; use: TranscriptEntry; result?: TranscriptEntry }
  | { type: "notice"; e: TranscriptEntry };

function buildItems(entries: TranscriptEntry[]): Item[] {
  const results = new Map<string, TranscriptEntry>();
  for (const e of entries) if (e.kind === "tool_result" && e.toolId) results.set(e.toolId, e);
  const used = new Set<number>();
  const out: Item[] = [];
  for (const e of entries) {
    if (e.kind === "tool_use") {
      const r = e.toolId ? results.get(e.toolId) : undefined;
      if (r) used.add(r.i);
      out.push({ type: "tool", use: e, result: r });
    } else if (e.kind === "tool_result") {
      if (!used.has(e.i)) out.push({ type: "tool", use: { ...e, kind: "tool_use", input: "", text: "" }, result: e });
    } else if (e.kind === "notice") {
      out.push({ type: "notice", e });
    } else {
      out.push({ type: "msg", e });
    }
  }
  return out;
}

const itemIndexes = (it: Item) => (it.type === "tool" ? [it.use.i, ...(it.result ? [it.result.i] : [])] : [it.e.i]);
const itemText = (it: Item) => (it.type === "tool" ? `${it.use.tool ?? ""} ${it.use.input ?? ""} ${it.result?.text ?? ""}` : it.e.text);
const side = (it: Item) => (it.type === "msg" && it.e.role === "user" ? "user" : it.type === "notice" ? "system" : "assistant");

const time = (ms?: number) => (ms ? new Date(ms).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }) : "");

function ToolRow({ it, re, open, onToggle, snap, onFull }: {
  it: Extract<Item, { type: "tool" }>; re: RegExp | null; open: boolean; onToggle: () => void; snap: string; onFull: (e: TranscriptEntry) => void;
}) {
  const { use, result } = it;
  const [loading, setLoading] = useState(false);
  const label = use.summary || (use.input ?? "").split("\n").find((l) => l.trim() && l.trim() !== "{")?.trim() || "";
  const status = !result ? "pending" : result.error ? "err" : "ok";
  const more = async (e: TranscriptEntry) => {
    setLoading(true);
    try { onFull(await api.transcriptEntry(snap, e.i)); } finally { setLoading(false); }
  };
  return (
    <div className={`tool-row ${status}${open ? " open" : ""}`}>
      <button className="tool-head" onClick={onToggle} aria-expanded={open}>
        <IconChevronRight size={12} className="chev" />
        <IconTerminal size={13} />
        <span className="tname">{use.tool || "tool"}</span>
        <span className="targ">{hl(label, re)}</span>
        {status === "err" ? <IconCircleX size={13} className="st" /> : status === "ok" ? <IconCircleCheck size={13} className="st" /> : null}
      </button>
      {open && (
        <div className="tool-body">
          {use.input && <>
            <div className="lbl">Input{use.fullInput ? ` · first ${bytes(use.input.length)} of ${bytes(use.fullInput)}` : ""}</div>
            <pre>{hl(use.input, re)}</pre>
            {use.fullInput && <button className="btn sm ghost" disabled={loading} onClick={() => more(use)}>{loading ? <Spinner size={12} /> : null} Show all input</button>}
          </>}
          {result && <>
            <div className="lbl">{result.error ? "Error" : "Output"}{result.fullText ? ` · first ${bytes(result.text.length)} of ${bytes(result.fullText)}` : ""}</div>
            <pre className={result.error ? "err" : ""}>{result.text ? hl(result.text, re) : <span className="muted">(no output)</span>}</pre>
            {result.fullText && <button className="btn sm ghost" disabled={loading} onClick={() => more(result)}>{loading ? <Spinner size={12} /> : null} Show all output</button>}
          </>}
        </div>
      )}
    </div>
  );
}

// ---------- page ----------

export function ViewerPage({ query, setQuery, nav, onOpenSession }: {
  query: URLSearchParams;
  setQuery: (q: URLSearchParams) => void;
  nav: (p: string) => void;
  onOpenSession: (s: { deviceId: string; tool: string; sessionId: string }) => void;
}) {
  const snapParam = query.get("snap") ?? "";
  const dev = query.get("device") ?? "", tool = query.get("tool") ?? "", sess = query.get("session") ?? "";
  const target = Number(query.get("i") ?? "-1");
  const [data, setData] = useState<Transcript | null>(null);
  const [exporting, setExporting] = useState(false);
  const [err, setErr] = useState("");
  const [find, setFind] = useState(query.get("q") ?? "");
  const [cur, setCur] = useState(0);
  const [showThinking, setShowThinking] = useState(true);
  const [showTools, setShowTools] = useState(true);
  const [openTools, setOpenTools] = useState<Set<number>>(new Set());
  const [overrides, setOverrides] = useState<Map<number, TranscriptEntry>>(new Map());
  const findRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const jumped = useRef("");
  // Long conversations render a window of items that grows as you scroll.
  const PAGE = 150;
  const [win, setWin] = useState<[number, number]>([0, PAGE * 2]);
  const pendingScroll = useRef<number | null>(null);
  const anchor = useRef<{ h: number; top: number } | null>(null);
  const topRef = useRef<HTMLDivElement>(null);
  const botRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    setData(null); setErr(""); setOverrides(new Map()); setOpenTools(new Set());
    api.transcript(snapParam ? { snapshot: snapParam } : { device: dev, tool, session: sess })
      .then(setData).catch((e: ApiError) => setErr(e.message));
  }, [snapParam, dev, tool, sess]);

  const entries = useMemo(() => (data?.entries ?? []).map((e) => overrides.get(e.i) ?? e), [data, overrides]);
  const items = useMemo(() => buildItems(entries), [entries]);
  const dFind = useDeferredValue(find);
  const re = useMemo(() => termsRegex(dFind), [dFind]);

  const visible = useMemo(() => items.filter((it) =>
    (showTools || it.type !== "tool") && (showThinking || !(it.type === "msg" && it.e.kind === "thinking"))), [items, showTools, showThinking]);

  // Items with a match, for next/previous.
  const hits = useMemo(() => {
    if (!re) return [] as number[];
    const out: number[] = [];
    visible.forEach((it, idx) => { re.lastIndex = 0; if (re.test(itemText(it))) out.push(idx); });
    return out;
  }, [visible, re]);
  const stepped = useRef(false);
  useEffect(() => { setCur(0); stepped.current = false; }, [dFind]);

  useEffect(() => { setWin([0, PAGE * 2]); }, [data, showTools, showThinking]);

  /** Makes sure item idx is rendered, then scrolls to it. */
  const reveal = (idx: number) => {
    setWin(([a, b]) => (idx >= a && idx < b ? [a, b] : [Math.max(0, idx - PAGE), idx + PAGE]));
    pendingScroll.current = idx;
  };
  useLayoutEffect(() => {
    const sc = listRef.current?.closest(".content") as HTMLElement | null;
    if (anchor.current && sc) { sc.scrollTop = anchor.current.top + (sc.scrollHeight - anchor.current.h); anchor.current = null; }
    if (pendingScroll.current !== null) { const i = pendingScroll.current; pendingScroll.current = null; requestAnimationFrame(() => scrollTo(i)); }
  });
  useEffect(() => {
    const sc = listRef.current?.closest(".content");
    if (!sc) return;
    const io = new IntersectionObserver((list) => {
      for (const en of list) {
        if (!en.isIntersecting) continue;
        if (en.target === botRef.current) setWin(([a, b]) => (b < visible.length ? [a, b + PAGE] : [a, b]));
        if (en.target === topRef.current) {
          setWin(([a, b]) => {
            if (a === 0) return [a, b];
            anchor.current = { h: sc.scrollHeight, top: sc.scrollTop };
            return [Math.max(0, a - PAGE), b];
          });
        }
      }
    }, { root: sc, rootMargin: "800px 0px" });
    if (topRef.current) io.observe(topRef.current);
    if (botRef.current) io.observe(botRef.current);
    return () => io.disconnect();
  }, [visible.length, win]);

  const scrollTo = (idx: number, flash = true) => {
    const el = listRef.current?.querySelector<HTMLElement>(`[data-idx="${idx}"]`);
    if (!el) return;
    el.scrollIntoView({ block: "center", behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" });
    if (flash) { el.classList.remove("flash"); void el.offsetWidth; el.classList.add("flash"); }
  };
  const goHit = (n: number) => {
    if (!hits.length) return;
    const k = (n + hits.length) % hits.length;
    setCur(k);
    const it = visible[hits[k]];
    if (it.type === "tool") setOpenTools((s) => new Set(s).add(it.use.i));
    reveal(hits[k]);
  };

  // Deep link (?i=N): open the entry once the transcript has rendered.
  useEffect(() => {
    if (!data || target < 0) return;
    const key = `${data.snapshot.id}:${target}`;
    if (jumped.current === key) return;
    const idx = visible.findIndex((it) => itemIndexes(it).includes(target));
    if (idx < 0) {
      const any = items.find((it) => itemIndexes(it).includes(target));
      if (any?.type === "tool" && !showTools) { setShowTools(true); return; }
      if (any?.type === "msg" && !showThinking) { setShowThinking(true); return; }
      return;
    }
    jumped.current = key;
    const it = visible[idx];
    if (it.type === "tool") setOpenTools((s) => new Set(s).add(it.use.i));
    const h = hits.indexOf(idx);
    if (h >= 0) setCur(h);
    reveal(idx);
  }, [data, target, visible, items, hits, showTools, showThinking]);

  useHotkey("f", (e) => { e.preventDefault(); findRef.current?.focus(); findRef.current?.select(); });
  useHotkey("/", (e) => { e.preventDefault(); findRef.current?.focus(); findRef.current?.select(); });

  const back = () => (history.length > 1 ? history.back() : nav("/sessions"));

  if (err) {
    return (
      <div className="page"><section className="panel"><Empty icon={<IconAlert size={20} />} title="Can't show this conversation"
        action={<button className="btn" onClick={back}>Go back</button>}>{err}</Empty></section></div>
    );
  }
  if (!data) {
    return (
      <div className="page viewer">
        <div className="vw-head"><div className="sk" style={{ width: "40%", height: 18 }} /><div className="sk" style={{ width: "25%" }} /></div>
        <div className="vw-list">{[0, 1, 2, 3].map((i) => <div key={i} className="vw-skel"><div className="sk" style={{ width: 60 }} /><div className="sk" style={{ width: `${80 - i * 12}%` }} /><div className="sk" style={{ width: `${50 + i * 8}%` }} /></div>)}</div>
      </div>
    );
  }

  const s = data.snapshot;
  const [pre, rest] = splitHome(s.projectPath, s.home);
  const agentName = toolSpeaker(s.tool);
  const turns = entries.filter((e) => e.role === "user" && e.kind === "text").length;
  const toolCount = items.filter((it) => it.type === "tool").length;
  const older = data.latestSnapshotId && data.latestSnapshotId !== s.id;
  const allOpen = visible.filter((it) => it.type === "tool").every((it) => it.type === "tool" && openTools.has(it.use.i));

  let prevSide = "";
  return (
    <div className="page viewer">
      <div className="vw-head">
        <div className="vw-crumbs">
          <button className="btn sm ghost" onClick={back}><IconChevron size={13} style={{ transform: "rotate(90deg)" }} /> Back</button>
          <span className="grow" />
          <button className="btn sm" onClick={() => setExporting(true)}><IconDownload size={13} /> Export</button>
          {exporting && <ExportDialog target={{ kind: "one", snapshot: s.id, label: `${s.title || s.sessionId} · backup from ${dateTime(s.createdAt)}` }} onClose={() => setExporting(false)} />}
          {data.present && <button className="btn sm" onClick={() => onOpenSession({ deviceId: s.deviceId, tool: s.tool, sessionId: s.sessionId })}>
            <IconSessions size={13} /> Session details</button>}
        </div>
        <h2 className="vw-title"><span className="pre">{pre}</span>{rest}</h2>
        {s.title && <div className="vw-sub">{s.title}</div>}
        <div className="vw-meta">
          <ToolChip tool={s.tool} />
          <span>{s.deviceName}</span>
          <span>· {num(turns)} {turns === 1 ? "prompt" : "prompts"}{toolCount ? `, ${num(toolCount)} tool calls` : ""}</span>
          <span title={dateTime(s.createdAt)}>· backup from {dateTime(s.createdAt)}</span>
          {!data.present && <span className="badge neutral">removed from {s.deviceName}</span>}
        </div>
        {older && (
          <div className="note info vw-older"><IconInfo size={14} /><span>This is an older backup. </span>
            <button className="link" onClick={() => { const q = new URLSearchParams(query); q.set("snap", data.latestSnapshotId); q.delete("i"); setQuery(q); }}>View the latest <IconArrowRight size={11} /></button>
          </div>
        )}
      </div>

      <div className="vw-bar">
        <div className="search vw-find">
          <IconSearch size={14} />
          <input ref={findRef} className="input" placeholder="Find in conversation" value={find} spellCheck={false} aria-label="Find in conversation"
            onChange={(e) => setFind(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                // The first Enter after typing shows the current match; later ones move on.
                goHit(e.shiftKey ? cur - 1 : stepped.current ? cur + 1 : cur);
                stepped.current = true;
              }
              if (e.key === "Escape") setFind("");
            }} />
          {find && <span className="vw-count">{hits.length ? `${cur + 1} of ${hits.length}` : "0"}</span>}
        </div>
        <button className="btn sm icon" aria-label="Previous match" disabled={!hits.length} onClick={() => goHit(cur - 1)}><IconChevron size={14} style={{ transform: "rotate(180deg)" }} /></button>
        <button className="btn sm icon" aria-label="Next match" disabled={!hits.length} onClick={() => goHit(cur + 1)}><IconChevron size={14} /></button>
        {find && <button className="btn sm ghost icon" aria-label="Clear" onClick={() => setFind("")}><IconX size={13} /></button>}
        <span className="grow" />
        <label className="vw-opt"><input type="checkbox" checked={showThinking} onChange={(e) => setShowThinking(e.target.checked)} /> Thinking</label>
        <label className="vw-opt"><input type="checkbox" checked={showTools} onChange={(e) => setShowTools(e.target.checked)} /> Tool calls</label>
        {showTools && toolCount > 0 && (
          <button className="btn sm ghost" onClick={() => setOpenTools(allOpen ? new Set() : new Set(visible.flatMap((it) => (it.type === "tool" ? [it.use.i] : []))))}>
            {allOpen ? "Collapse tools" : "Expand tools"}
          </button>
        )}
      </div>

      {visible.length === 0 ? (
        <section className="panel"><Empty icon={<IconInfo size={20} />} title="Nothing to show">This backup has no readable messages{!showTools || !showThinking ? " with these filters" : ""}.</Empty></section>
      ) : (
        <div className="vw-list" ref={listRef}>
          {win[0] > 0 && <div ref={topRef} className="vw-more"><button className="btn sm ghost" onClick={() => setWin(([a, b]) => [Math.max(0, a - PAGE), b])}>Show earlier ({num(win[0])})</button></div>}
          {visible.slice(win[0], win[1]).map((it, j) => {
            const idx = win[0] + j;
            if (j === 0) prevSide = win[0] > 0 ? side(visible[win[0] - 1]) : "";
            const sd = side(it);
            const head = sd !== prevSide && sd !== "system";
            prevSide = sd === "system" ? prevSide : sd;
            const isCur = hits.length > 0 && hits[cur] === idx;
            const at = it.type === "tool" ? it.use.at : it.e.at;
            if (it.type === "notice") {
              return (
                <div key={idx} data-idx={idx} className={`vw-item notice${isCur ? " hit-cur" : ""}`}>
                  {it.e.text.length > 160 || it.e.text.includes("\n")
                    ? <details><summary>{it.e.role === "tool" ? "Background output" : "Notice"} · {time(at)}</summary><pre>{hl(it.e.text, re)}</pre></details>
                    : <span>{hl(it.e.text, re)}</span>}
                </div>
              );
            }
            return (
              <div key={idx} data-idx={idx} className={`vw-item ${sd}${head ? " head" : ""}${isCur ? " hit-cur" : ""}`}>
                {head && <div className="who"><span>{sd === "user" ? "You" : agentName}</span><time>{time(at)}</time></div>}
                {it.type === "tool" ? (
                  <ToolRow it={it} re={re} open={openTools.has(it.use.i)} snap={s.id}
                    onToggle={() => setOpenTools((set) => { const n = new Set(set); if (n.has(it.use.i)) n.delete(it.use.i); else n.add(it.use.i); return n; })}
                    onFull={(e) => setOverrides((m) => new Map(m).set(e.i, e))} />
                ) : it.e.kind === "thinking" ? (
                  <details className="thinking"><summary>Thinking</summary><Rich text={it.e.text} re={re} /></details>
                ) : (
                  <div className={`bubble ${sd}`}>
                    <Rich text={it.e.text} re={re} />
                    {it.e.fullText && <div className="muted">Shortened · {bytes(it.e.fullText)} in full.</div>}
                    <span className="bubble-copy"><CopyButton text={it.e.text} label="Copy message" /></span>
                  </div>
                )}
              </div>
            );
          })}
          {win[1] < visible.length
            ? <div ref={botRef} className="vw-more"><button className="btn sm ghost" onClick={() => setWin(([a, b]) => [a, b + PAGE])}>Show more ({num(visible.length - win[1])})</button></div>
            : <div className="vw-end">End of backup · {dateTime(s.createdAt)}</div>}
        </div>
      )}
    </div>
  );
}
