import { useState } from "react";
import { ApiError, type Tool } from "../api";
import { IconAlert, IconDownload, IconX } from "../icons";
import { useHotkey, useToast } from "../store";
import { Seg, Spinner, Toggle } from "./ui";

export type ExportTarget =
  | { kind: "one"; label: string; snapshot: string }
  | { kind: "many"; sessions: { deviceId: string; tool: Tool; sessionId: string }[] };

type Format = "md" | "html";
type Tools = "brief" | "full" | "none";

const PREFS = "cac.export";
function loadPrefs(): { format: Format; tools: Tools; thinking: boolean } {
  try { return { format: "md", tools: "brief", thinking: false, ...JSON.parse(localStorage.getItem(PREFS) ?? "{}") }; }
  catch { return { format: "md", tools: "brief", thinking: false }; }
}

function save(blob: Blob, name: string) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 5000);
}

function filename(res: Response, fallback: string) {
  return /filename="([^"]+)"/.exec(res.headers.get("Content-Disposition") ?? "")?.[1] ?? fallback;
}

export function ExportDialog({ target, onClose }: { target: ExportTarget; onClose: () => void }) {
  const [p, setP] = useState(loadPrefs);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const toast = useToast();
  useHotkey("Escape", onClose);
  const set = (q: Partial<typeof p>) => { const n = { ...p, ...q }; setP(n); localStorage.setItem(PREFS, JSON.stringify(n)); };
  const many = target.kind === "many";

  const go = async () => {
    setBusy(true); setErr("");
    try {
      let res: Response;
      if (target.kind === "one") {
        const q = new URLSearchParams({ snapshot: target.snapshot, format: p.format, tools: p.tools, thinking: p.thinking ? "1" : "0" });
        res = await fetch("/api/export?" + q, { credentials: "same-origin", headers: { "X-Requested-With": "cac" } });
      } else {
        res = await fetch("/api/export/zip", {
          method: "POST", credentials: "same-origin",
          headers: { "Content-Type": "application/json", "X-Requested-With": "cac" },
          body: JSON.stringify({ sessions: target.sessions, format: p.format, tools: p.tools, thinking: p.thinking }),
        });
      }
      if (!res.ok) {
        const data = await res.json().catch(() => null);
        throw new ApiError(res.status, data?.error ?? res.statusText);
      }
      const blob = await res.blob();
      save(blob, filename(res, many ? "conversations.zip" : `conversation.${p.format}`));
      const missing = Number(res.headers.get("X-Export-Missing") ?? 0);
      toast({ kind: "ok", title: "Export downloaded", detail: missing ? `${missing} ${missing === 1 ? "session has" : "sessions have"} no backup yet and ${missing === 1 ? "was" : "were"} left out.` : undefined });
      onClose();
    } catch (e) { setErr((e as Error).message); }
    finally { setBusy(false); }
  };

  return (
    <div className="overlay" onMouseDown={onClose}>
      <div className="dialog narrow" role="dialog" aria-label="Export" onMouseDown={(e) => e.stopPropagation()}>
        <div className="dialog-head">
          <div style={{ display: "flex", alignItems: "center" }}>
            <h2 style={{ flex: 1 }}>{many ? `Export ${target.sessions.length} conversations` : "Export conversation"}</h2>
            <button className="btn sm ghost icon" aria-label="Close" onClick={onClose}><IconX size={14} /></button>
          </div>
          <p>{many ? "One file per conversation, in a zip with a folder per device. Uses the latest backup of each." : target.label}</p>
        </div>
        <div className="dialog-body ex-body">
          <div className="ex-row">
            <span className="ex-label">Format</span>
            <Seg<Format> label="Format" value={p.format} onChange={(v) => set({ format: v })} options={[{ value: "md", label: "Markdown" }, { value: "html", label: "HTML page" }]} />
          </div>
          <p className="ex-help">{p.format === "md" ? "Plain text that reads well anywhere and renders on GitHub, in Obsidian or in any editor." : "One self-contained page that opens in any browser and prints cleanly. Light and dark, no scripts."}</p>
          <div className="ex-row">
            <span className="ex-label">Tool calls</span>
            <Seg<Tools> label="Tool calls" value={p.tools} onChange={(v) => set({ tools: v })} options={[{ value: "brief", label: "One line each" }, { value: "full", label: "With input and output" }, { value: "none", label: "Leave out" }]} />
          </div>
          <label className="ex-row ex-toggle">
            <span className="ex-label">Include thinking</span>
            <Toggle checked={p.thinking} onChange={(v) => set({ thinking: v })} label="Include thinking" />
          </label>
          <div className="note warn ex-warn"><IconAlert size={14} /><span>Exports are plain files: anything in the conversation, like keys or passwords that were pasted in, ends up in them.</span></div>
          {err && <div className="err-text" role="alert">{err}</div>}
        </div>
        <div className="dialog-foot">
          <button className="btn ghost" onClick={onClose}>Cancel</button>
          <button className="btn primary" onClick={go} disabled={busy}>{busy ? <Spinner /> : <IconDownload size={14} />} Download</button>
        </div>
      </div>
    </div>
  );
}
