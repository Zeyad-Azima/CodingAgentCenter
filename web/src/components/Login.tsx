import { useEffect, useRef, useState } from "react";
import { api, ApiError } from "../api";
import { IconAlert, IconArrowRight, IconKey, IconLogo, IconShield } from "../icons";
import { Spinner } from "./ui";

type Step = "creds" | "code" | "recovered";

export function Login({ onDone }: { onDone: () => void }) {
  const [step, setStep] = useState<Step>("creds");
  const [user, setUser] = useState("");
  const [pw, setPw] = useState("");
  const [code, setCode] = useState("");
  const [recovery, setRecovery] = useState(false);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [left, setLeft] = useState(0);
  const codeRef = useRef<HTMLInputElement>(null);

  useEffect(() => { if (step === "code") codeRef.current?.focus(); }, [step, recovery]);

  const submit = async (withCode?: string) => {
    setBusy(true); setErr("");
    try {
      const r = await api.login(user.trim(), pw, withCode);
      if (r.usedRecoveryCode) { setLeft(r.recoveryRemaining); setStep("recovered"); setBusy(false); return; }
      onDone();
    } catch (e) {
      const ae = e as ApiError;
      if (ae.data?.totpRequired) {
        if (step === "creds") { setStep("code"); setErr(""); } else { setErr(ae.message); setCode(""); }
      } else {
        setErr(ae.message);
        if (step === "code" && ae.status !== 429) { setStep("creds"); setCode(""); }
      }
      setBusy(false);
    }
  };

  const onCode = (v: string) => {
    const clean = recovery ? v.toLowerCase().replace(/[^a-z0-9-]/g, "").slice(0, 11) : v.replace(/\D/g, "").slice(0, 6);
    setCode(clean);
    if (!recovery && clean.length === 6 && !busy) submit(clean);
  };

  return (
    <div className="login">
      <div className="login-card" key={step}>
        <span className="brand-mark login-mark"><IconLogo size={20} style={{ color: "#fff" }} /></span>

        {step === "creds" && (
          <form onSubmit={(e) => { e.preventDefault(); submit(); }}>
            <h1>Sign in to CodingAgentCenter</h1>
            <label className="field">
              <span>Username</span>
              <input className="input" autoFocus autoComplete="username" autoCapitalize="none" spellCheck={false}
                value={user} onChange={(e) => setUser(e.target.value)} />
            </label>
            <label className="field">
              <span>Password</span>
              <input className="input" type="password" autoComplete="current-password" value={pw} onChange={(e) => setPw(e.target.value)} />
            </label>
            {err && <div className="err-text" role="alert"><IconAlert size={13} /><span>{err}</span></div>}
            <button className="btn primary login-btn" disabled={!user.trim() || !pw || busy}>{busy ? <Spinner /> : "Sign in"}</button>
          </form>
        )}

        {step === "code" && (
          <form onSubmit={(e) => { e.preventDefault(); submit(code); }}>
            <h1>{recovery ? "Use a recovery code" : "Two-factor sign-in"}</h1>
            <p>{recovery
              ? "Enter one of the recovery codes you saved when you turned on two-factor sign-in. Each code works once."
              : <>Enter the 6-digit code from your authenticator app for <b>{user.trim()}</b>.</>}</p>
            <input ref={codeRef} className={`input otp-input ${recovery ? "recovery" : ""}`} value={code} onChange={(e) => onCode(e.target.value)}
              inputMode={recovery ? "text" : "numeric"} autoComplete="one-time-code" autoCapitalize="none" spellCheck={false}
              placeholder={recovery ? "xxxxx-xxxxx" : "000000"} aria-label={recovery ? "Recovery code" : "Authentication code"} />
            {err && <div className="err-text" role="alert"><IconAlert size={13} /><span>{err}</span></div>}
            <button className="btn primary login-btn" disabled={busy || (recovery ? code.replace(/-/g, "").length < 10 : code.length !== 6)}>
              {busy ? <Spinner /> : "Verify"}
            </button>
            <div className="login-links">
              <button type="button" className="link" onClick={() => { setRecovery(!recovery); setCode(""); setErr(""); }}>
                {recovery ? <><IconShield size={13} /> Use authenticator code</> : <><IconKey size={13} /> Use a recovery code</>}
              </button>
              <button type="button" className="link" onClick={() => { setStep("creds"); setCode(""); setErr(""); setRecovery(false); }}>Back</button>
            </div>
          </form>
        )}

        {step === "recovered" && (
          <div className="login-form">
            <h1>Signed in with a recovery code</h1>
            <p>
              That code is now used up. You have <b>{left}</b> {left === 1 ? "code" : "codes"} left.
              {left <= 3 ? " Create a new set in Settings → Security soon." : " You can create a new set in Settings → Security."}
            </p>
            <button className="btn primary login-btn" autoFocus onClick={onDone}>Continue <IconArrowRight size={13} /></button>
          </div>
        )}
      </div>
    </div>
  );
}
