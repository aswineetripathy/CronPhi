import { useState, type FormEvent } from "react";
import { ApiError, errorMessage } from "../api/client";
import { ErrorAlert } from "../components/ui";
import { unlockAudio } from "../lib/alert";
import { useAuth } from "./auth";

export function Login() {
  const { login } = useAuth();
  const [mode, setMode] = useState<"pin" | "email">("pin");
  const [phone, setPhone] = useState("");
  const [pin, setPin] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [totp, setTotp] = useState("");
  const [needTotp, setNeedTotp] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    unlockAudio();
    setBusy(true);
    setError(null);
    try {
      if (mode === "pin") await login({ phone: phone.trim(), pin });
      else await login({ email: email.trim(), password, ...(totp ? { totp_code: totp } : {}) });
    } catch (err) {
      if (err instanceof ApiError && err.code === "totp_required") setNeedTotp(true);
      setError(errorMessage(err));
      setBusy(false);
    }
  };

  return (
    <main className="page stack staff" style={{ maxWidth: 420 }}>
      <h1>Staff sign in</h1>
      <div className="row" role="tablist">
        <button role="tab" aria-selected={mode === "pin"} className={mode === "pin" ? "btn-primary" : ""} onClick={() => setMode("pin")}>
          Phone + PIN
        </button>
        <button role="tab" aria-selected={mode === "email"} className={mode === "email" ? "btn-primary" : ""} onClick={() => setMode("email")}>
          Email
        </button>
      </div>
      <form className="card stack" onSubmit={submit}>
        {mode === "pin" ? (
          <>
            <div className="field">
              <label htmlFor="phone">Phone</label>
              <input id="phone" type="tel" autoComplete="username" value={phone} onChange={(e) => setPhone(e.target.value)} required />
            </div>
            <div className="field">
              <label htmlFor="spin">6-digit staff PIN</label>
              <input id="spin" type="password" inputMode="numeric" autoComplete="current-password" pattern="[0-9]{6}" maxLength={6} value={pin} onChange={(e) => setPin(e.target.value)} required />
            </div>
          </>
        ) : (
          <>
            <div className="field">
              <label htmlFor="email">Email</label>
              <input id="email" type="email" autoComplete="username" value={email} onChange={(e) => setEmail(e.target.value)} required />
            </div>
            <div className="field">
              <label htmlFor="pw">Password</label>
              <input id="pw" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
            </div>
            {needTotp && (
              <div className="field">
                <label htmlFor="totp">Authenticator code</label>
                <input id="totp" inputMode="numeric" autoComplete="one-time-code" pattern="[0-9]{6}" maxLength={6} value={totp} onChange={(e) => setTotp(e.target.value)} />
              </div>
            )}
          </>
        )}
        <ErrorAlert error={error} />
        <button className="btn-primary btn-block" type="submit" disabled={busy}>
          Sign in
        </button>
      </form>
    </main>
  );
}
