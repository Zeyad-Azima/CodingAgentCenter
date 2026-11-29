import { useEffect, useRef, useState } from "react";
import { api, type Security, type TOTPSetup, type WebSession } from "../api";
import { ago } from "../format";
import { IconAlert, IconCheck, IconCopy, IconDownload, IconKey, IconLogout, IconMonitor, IconShield, IconX } from "../icons";
import { copyText, useHotkey, useNow, useToast } from "../store";
import { Spinner } from "./ui";

/** "Firefox on Linux" from a user-agent string. */
function describeUA(ua: string): string {
  const b = /Edg\//.test(ua) ? "Edge" : /Firefox\//.test(ua) ? "Firefox" : /Chrome\//.test(ua) ? (/Chromium/.test(ua) ? "Chromium" : "Chrome") : /Safari\//.test(ua) ? "Safari" : /curl\//.test(ua) ? "curl" : "Browser";
  const o = /iPhone|iPad/.test(ua) ? "iOS" : /Android/.test(ua) ? "Android" : /Mac OS X|Macintosh/.test(ua) ? "macOS" : /Windows/.test(ua) ? "Windows" : /Linux|X11/.test(ua) ? "Linux" : "";
  return o ? `${b} on ${o}` : b;
}

export function SecuritySection() {
  const [sec, setSec] = useState<Security | null>(null);
  const [dialog, setDialog] = useState<null | "setup" | "disable" | "regen">(null);
  const toast = useToast();
  const now = useNow(30_000);
  const load = () => api.security().then(setSec).catch(() => {});
  useEffect(() => { load(); }, []);

  if (!sec) return <section className="panel" style={{ height: 180 }} />;

  const revoke = async (s: WebSession) => {
    try {
      await api.revokeSession(s.id);
      if (s.current) { location.reload(); return; }
      toast({ kind: "ok", title: "Signed out", detail: describeUA(s.userAgent) });
      load();
    } catch (e) { toast({ kind: "err", title: "Could not sign out", detail: (e as Error).message }); }
  };
  const revokeOthers = async () => {
    try {
      const r = await api.revokeOtherSessions();
      toast({ kind: "ok", title: r.signedOut ? `Signed out ${r.signedOut} other ${r.signedOut === 1 ? "browser" : "browsers"}` : "No other browsers were signed in" });
      load();
    } catch (e) { toast({ kind: "err", title: "Could not sign out", detail: (e as Error).message }); }
  };
  const others = sec.sessions.filter((s) => !s.current).length;

  return (
    <section className="panel settings">
      <div className="panel-head"><h2>Security</h2></div>

      {!sec.authEnabled ? (
        <div className="setting">
          <div>
            <div className="t">Dashboard login</div>
            <div className="d">No password is set, so anyone who can reach this server can open the dashboard. Run <code>./setup.sh</code> to set a username and password, then turn on two-factor sign-in here.</div>
          </div>
          <span className="badge warn"><IconAlert size={12} /> Open</span>
        </div>
      ) : (
        <>
          <div className="setting">
            <div>
              <div className="t">Account</div>
              <div className="d">Signed in as <b className="mono-name">{sec.username}</b>. The username and password come from <code>CAC_USERNAME</code> and <code>CAC_PASSWORD</code>; change them by running <code>./setup.sh</code> again.</div>
            </div>
            <button className="btn" onClick={() => api.logout().then(() => location.reload())}><IconLogout size={14} /> Sign out</button>
          </div>

          <div className="setting">
            <div>
              <div className="t">
                Two-factor sign-in{" "}
                {sec.totpEnabled ? <span className="badge ok"><IconShield size={11} /> On</span> : <span className="badge neutral">Off</span>}
              </div>
              <div className="d">
                {sec.totpEnabled
                  ? <>Signing in needs your password and a code from your authenticator app. {sec.recoveryRemaining} of 10 recovery codes left.</>
                  : "Ask for a 6-digit code from an authenticator app (1Password, Google Authenticator, Authy, Aegis…) after the password."}
              </div>
              {sec.totpEnabled && sec.recoveryRemaining <= 3 && (
                <div className="note warn" style={{ marginTop: 8 }}><IconAlert size={13} /><span>Only {sec.recoveryRemaining} recovery {sec.recoveryRemaining === 1 ? "code" : "codes"} left. Create a new set so you can't get locked out.</span></div>
              )}
            </div>
            <div className="setting-actions">
              {sec.totpEnabled ? (
                <>
                  <button className="btn" onClick={() => setDialog("regen")}><IconKey size={14} /> New recovery codes</button>
                  <button className="btn danger" onClick={() => setDialog("disable")}>Turn off</button>
                </>
              ) : (
                <button className="btn primary" onClick={() => setDialog("setup")}><IconShield size={14} /> Set up</button>
              )}
            </div>
          </div>

          <div className="setting setting-block">
            <div className="setting-row">
              <div>
                <div className="t">Signed-in browsers</div>
                <div className="d">Each sign-in lasts 30 days. Sign out anything you don't recognise.</div>
              </div>
              {others > 0 && <button className="btn" onClick={revokeOthers}>Sign out all others</button>}
            </div>
            <ul className="sess-list">
              {sec.sessions.map((s) => (
                <li key={s.id}>
                  <IconMonitor size={16} />
                  <div className="sess-main">
                    <div className="sess-name">{describeUA(s.userAgent)} {s.current && <span className="badge live">This browser</span>}</div>
                    <div className="sess-meta">{s.ip || "unknown address"} · signed in {ago(s.createdAt, now)} · active {ago(s.lastSeen, now)}</div>
                  </div>
                  <button className="btn sm ghost" onClick={() => revoke(s)}>{s.current ? "Sign out" : "Revoke"}</button>
                </li>
              ))}
            </ul>
          </div>
        </>
      )}

      {dialog === "setup" && <TOTPSetupDialog onClose={() => { setDialog(null); load(); }} />}
      {dialog === "disable" && <ConfirmCodeDialog mode="disable" onClose={(changed) => { setDialog(null); if (changed) { toast({ kind: "ok", title: "Two-factor sign-in turned off" }); load(); } }} />}
      {dialog === "regen" && <ConfirmCodeDialog mode="regen" onClose={() => { setDialog(null); load(); }} />}
    </section>
  );
}

function Dialog({ title, onClose, children, foot, wide }: { title: string; onClose: () => void; children: React.ReactNode; foot?: React.ReactNode; wide?: boolean }) {
  useHotkey("Escape", onClose);
  return (
    <div className="overlay" onMouseDown={onClose}>
      <div className={`dialog ${wide ? "" : "narrow"}`} role="dialog" aria-label={title} onMouseDown={(e) => e.stopPropagation()}>
        <div className="dialog-head">
          <div style={{ display: "flex", alignItems: "center" }}>
            <h2 style={{ flex: 1 }}>{title}</h2>
            <button className="btn sm ghost icon" aria-label="Close" onClick={onClose}><IconX size={14} /></button>
          </div>
        </div>
        <div className="dialog-body">{children}</div>
        {foot && <div className="dialog-foot">{foot}</div>}
      </div>
    </div>
  );
}

function CodeInput({ value, onChange, onComplete, autoFocus = true, allowRecovery = false }: { value: string; onChange: (v: string) => void; onComplete?: (v: string) => void; autoFocus?: boolean; allowRecovery?: boolean }) {
  const ref = useRef<HTMLInputElement>(null);
  useEffect(() => { if (autoFocus) ref.current?.focus(); }, [autoFocus]);
  return (
    <input ref={ref} className="input otp-input" value={value} inputMode={allowRecovery ? "text" : "numeric"} autoComplete="one-time-code" spellCheck={false}
      placeholder={allowRecovery ? "000000 or recovery code" : "000000"} aria-label="Authentication code"
      onChange={(e) => {
        const raw = e.target.value;
        const v = allowRecovery && /[a-z-]/i.test(raw) ? raw.toLowerCase().replace(/[^a-z0-9-]/g, "").slice(0, 11) : raw.replace(/\D/g, "").slice(0, 6);
        onChange(v);
        if (v.length === 6 && /^\d+$/.test(v)) onComplete?.(v);
      }} />
  );
}

function RecoveryCodes({ codes }: { codes: string[] }) {
  const [copied, setCopied] = useState(false);
  const text = `CodingAgentCenter recovery codes (${new Date().toLocaleDateString()})\nEach code can be used once instead of an authenticator code.\n\n${codes.join("\n")}\n`;
  const download = () => {
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
    a.download = "codingagentcenter-recovery-codes.txt";
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  };
  return (
    <>
      <div className="note warn"><IconAlert size={13} /><span>Save these somewhere safe, like your password manager. They're shown only once. Each one signs you in a single time if you lose your phone.</span></div>
      <ol className="recovery-grid">{codes.map((c) => <li key={c}>{c}</li>)}</ol>
      <div style={{ display: "flex", gap: 8 }}>
        <button className="btn" onClick={() => copyText(text).then(() => { setCopied(true); setTimeout(() => setCopied(false), 1600); })}>
          {copied ? <><IconCheck size={14} /> Copied</> : <><IconCopy size={14} /> Copy all</>}
        </button>
        <button className="btn" onClick={download}><IconDownload size={14} /> Download .txt</button>
      </div>
    </>
  );
}

function TOTPSetupDialog({ onClose }: { onClose: () => void }) {
  const [setup, setSetup] = useState<TOTPSetup | null>(null);
  const [step, setStep] = useState<"scan" | "codes">("scan");
  const [code, setCode] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [codes, setCodes] = useState<string[]>([]);
  const [saved, setSaved] = useState(false);
  const [showKey, setShowKey] = useState(false);
  const toast = useToast();

  useEffect(() => { api.totpSetup().then(setSetup).catch((e) => setErr(e.message)); }, []);

  const verify = async (c = code) => {
    if (busy) return;
    setBusy(true); setErr("");
    try {
      const r = await api.totpEnable(c);
      setCodes(r.recoveryCodes); setStep("codes");
      if (r.signedOut) toast({ kind: "ok", title: `Signed out ${r.signedOut} other ${r.signedOut === 1 ? "browser" : "browsers"}`, detail: "They need the code next time." });
    } catch (e) { setErr((e as Error).message); setCode(""); }
    setBusy(false);
  };

  const close = () => { if (step === "codes" && !saved) return; onClose(); };
  const keyGroups = setup?.secret.match(/.{1,4}/g)?.join(" ") ?? "";

  if (step === "codes") {
    return (
      <Dialog title="Two-factor sign-in is on" onClose={close}
        foot={<>
          <label className="check-label"><input type="checkbox" checked={saved} onChange={(e) => setSaved(e.target.checked)} /> I saved my recovery codes</label>
          <button className="btn primary" disabled={!saved} onClick={onClose}>Done</button>
        </>}>
        <RecoveryCodes codes={codes} />
      </Dialog>
    );
  }

  return (
    <Dialog title="Set up two-factor sign-in" onClose={onClose}
      foot={<>
        <button className="btn ghost" onClick={onClose}>Cancel</button>
        <button className="btn primary" disabled={code.length !== 6 || busy} onClick={() => verify()}>{busy ? <Spinner /> : "Turn on"}</button>
      </>}>
      {!setup && !err && <div className="waiting"><Spinner /> Creating a secret…</div>}
      {setup && (
        <>
          <div className="step">
            <span className="n">1</span>
            <div>
              <div className="t">Scan this with your authenticator app</div>
              <div className="totp-scan">
                <svg className="qr" viewBox={`0 0 ${setup.qr.size} ${setup.qr.size}`} shapeRendering="crispEdges" role="img" aria-label="QR code for your authenticator app">
                  <rect width={setup.qr.size} height={setup.qr.size} fill="#fff" />
                  <path d={setup.qr.path} fill="#0b0d10" />
                </svg>
                <div className="totp-help">
                  <p>Open the app, add an account, and point the camera at the code.</p>
                  {showKey ? (
                    <div className="totp-key">
                      <span>Setup key</span>
                      <code>{keyGroups}</code>
                      <button className="btn sm" onClick={() => copyText(setup.secret).then(() => toast({ kind: "ok", title: "Setup key copied" }))}><IconCopy size={13} /> Copy</button>
                      <small>Time-based, 6 digits, every 30 seconds.</small>
                    </div>
                  ) : (
                    <button className="link" onClick={() => setShowKey(true)}>Can't scan? Enter a key instead</button>
                  )}
                </div>
              </div>
            </div>
          </div>
          <div className="step">
            <span className="n">2</span>
            <div>
              <div className="t">Enter the 6-digit code it shows</div>
              <CodeInput value={code} onChange={setCode} onComplete={(v) => verify(v)} />
            </div>
          </div>
        </>
      )}
      {err && <div className="err-text" role="alert"><IconAlert size={13} /><span>{err}</span></div>}
    </Dialog>
  );
}

function ConfirmCodeDialog({ mode, onClose }: { mode: "disable" | "regen"; onClose: (changed: boolean) => void }) {
  const [pw, setPw] = useState("");
  const [code, setCode] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [codes, setCodes] = useState<string[] | null>(null);
  const disable = mode === "disable";
  const ready = (disable ? !!pw : true) && (code.length === 6 || code.replace(/-/g, "").length === 10);

  const go = async () => {
    setBusy(true); setErr("");
    try {
      if (disable) { await api.totpDisable(pw, code); onClose(true); return; }
      const r = await api.newRecoveryCodes(code);
      setCodes(r.recoveryCodes);
    } catch (e) { setErr((e as Error).message); setCode(""); }
    setBusy(false);
  };

  if (codes) {
    return (
      <Dialog title="New recovery codes" onClose={() => onClose(true)} foot={<button className="btn primary" onClick={() => onClose(true)}>Done</button>}>
        <p className="dialog-lead">Your old recovery codes no longer work.</p>
        <RecoveryCodes codes={codes} />
      </Dialog>
    );
  }

  return (
    <Dialog title={disable ? "Turn off two-factor sign-in?" : "Create new recovery codes"} onClose={() => onClose(false)}
      foot={<>
        <button className="btn ghost" onClick={() => onClose(false)}>Cancel</button>
        <button className={`btn ${disable ? "danger-solid" : "primary"}`} disabled={!ready || busy} onClick={go}>
          {busy ? <Spinner /> : disable ? "Turn off" : "Create codes"}
        </button>
      </>}>
      <p className="dialog-lead">
        {disable
          ? "Signing in will need only your username and password. Confirm with your password and a current code."
          : "This replaces all your existing recovery codes. Confirm with a code from your authenticator app."}
      </p>
      <form className="dialog-form" onSubmit={(e) => { e.preventDefault(); if (ready && !busy) go(); }}>
        {disable && (
          <label className="field">
            <span>Password</span>
            <input className="input" type="password" autoFocus autoComplete="current-password" value={pw} onChange={(e) => setPw(e.target.value)} />
          </label>
        )}
        <label className="field">
          <span>Authenticator code{disable ? " or recovery code" : ""}</span>
          <CodeInput value={code} onChange={setCode} autoFocus={!disable} allowRecovery={disable} />
        </label>
        <button type="submit" hidden />
      </form>
      {err && <div className="err-text" role="alert"><IconAlert size={13} /><span>{err}</span></div>}
    </Dialog>
  );
}
