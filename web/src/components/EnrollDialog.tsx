import { useEffect, useRef, useState } from "react";
import { api, type EnrollCode } from "../api";
import { IconCircleCheck, IconX } from "../icons";
import { useData, useHotkey } from "../store";
import { CopyButton, Spinner } from "./ui";

const ALL = "*";

export function EnrollDialog({ onClose }: { onClose: () => void }) {
  const { devices } = useData();
  const [code, setCode] = useState<EnrollCode | null>(null);
  const [err, setErr] = useState("");
  const [left, setLeft] = useState(0);
  const [url, setUrl] = useState("");
  const startCount = useRef<number | null>(null);
  useHotkey("Escape", onClose);

  const issue = () => {
    setErr("");
    api.enrollCode().then((c) => { setCode(c); setUrl((u) => u || ((c.all?.length ?? 0) > 1 ? ALL : c.server)); startCount.current = devices.length; }).catch((e) => setErr(e.message));
  };
  useEffect(issue, []); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (!code) return;
    const t = window.setInterval(() => setLeft(Math.max(0, code.expiresAt - Date.now())), 1000);
    setLeft(code.expiresAt - Date.now());
    return () => window.clearInterval(t);
  }, [code]);

  const urls = code?.urls?.length ? code.urls : code ? [{ url: code.server, label: "", primary: true }] : [];
  const all = code?.all ?? [];
  const multi = all.length > 1;
  const base = url || code?.server || "";
  const isAll = base === ALL && multi;
  const install = !code ? "" : isAll ? code.installAll ?? "" : `curl -fsSL ${base}/install.sh | sh -s -- ${code.code}`;
  const manual = code ? `cac-agent enroll --server ${isAll ? all[0] : base} --code ${code.code} && cac-agent install-service` : "";
  const joined = startCount.current !== null && devices.length > startCount.current ? devices[devices.length - 1] : null;
  const mm = Math.floor(left / 60000), ss = Math.floor((left % 60000) / 1000).toString().padStart(2, "0");

  return (
    <div className="overlay" onMouseDown={onClose}>
      <div className="dialog" role="dialog" aria-label="Add a device" onMouseDown={(e) => e.stopPropagation()}>
        <div className="dialog-head">
          <div style={{ display: "flex", alignItems: "center" }}>
            <h2 style={{ flex: 1 }}>Add a device</h2>
            <button className="btn sm ghost icon" aria-label="Close" onClick={onClose}><IconX size={14} /></button>
          </div>
          <p>Run this on the Linux or macOS machine you want to connect. It installs the agent to <code>~/.local/bin</code>, pairs it with this code and starts it at login. If the agent is already there, it updates it in place and keeps its pairing.</p>
        </div>
        <div className="dialog-body">
          {err && <div className="err-text">{err}</div>}
          {!code && !err && <div className="waiting"><Spinner /> Issuing a one-time code…</div>}
          {code && (
            <>
              <div className="code-big" aria-label="Enrollment code">{code.code}</div>
              {urls.length > 1 && (
                <div className="step">
                  <span className="n">1</span>
                  <div>
                    <div className="t">Server address</div>
                    <div className="addr-list" role="radiogroup" aria-label="Server address">
                      {multi && (
                        <button type="button" role="radio" aria-checked={isAll} className={`addr${isAll ? " on" : ""}`} onClick={() => setUrl(ALL)}>
                          <span className="addr-dot" aria-hidden />
                          <span className="addr-all">All addresses <span>· uses the first that answers</span></span>
                          <span className="addr-label">{all.length} addresses · recommended</span>
                        </button>
                      )}
                      {urls.map((u) => (
                        <button key={u.url} type="button" role="radio" aria-checked={base === u.url} className={`addr${base === u.url ? " on" : ""}`} onClick={() => setUrl(u.url)}>
                          <span className="addr-dot" aria-hidden />
                          <code>{u.url}</code>
                          <span className="addr-label">{u.label}{u.primary ? " · main" : ""}{u.current ? " · this browser" : ""}</span>
                        </button>
                      ))}
                    </div>
                  </div>
                </div>
              )}
              <div className="step">
                <span className="n">{urls.length > 1 ? 2 : 1}</span>
                <div>
                  <div className="t">Install, or update and pair</div>
                  <div className="codeline"><span>{install}</span><CopyButton text={install} label="Copy install command" /></div>
                </div>
              </div>
              <div className="step">
                <span className="n">{urls.length > 1 ? 3 : 2}</span>
                <div>
                  <div className="t">Or pair an agent you installed yourself</div>
                  <div className="codeline"><span>{manual}</span><CopyButton text={manual} label="Copy enroll command" /></div>
                </div>
              </div>
              {joined ? (
                <div className="note ok" style={{ fontSize: 13 }}><IconCircleCheck size={15} /><span><b>{joined.name}</b> joined. Its sessions will appear in a few seconds.</span></div>
              ) : left > 0 ? (
                <div className="waiting"><Spinner /> Waiting for the device… code expires in {mm}:{ss}</div>
              ) : (
                <div className="waiting">Code expired. <button className="btn sm" onClick={issue}>Issue a new code</button></div>
              )}
            </>
          )}
        </div>
        <div className="dialog-foot">
          <button className={`btn ${joined ? "primary" : ""}`} onClick={onClose}>{joined ? "Done" : "Close"}</button>
        </div>
      </div>
    </div>
  );
}
