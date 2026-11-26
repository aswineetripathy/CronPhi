import { useState, type FormEvent } from "react";
import { NavLink, Navigate, Route, Routes } from "react-router-dom";
import { ApiError, errorMessage } from "../api/client";
import { ErrorAlert } from "../components/ui";
import { AuthProvider, useAuth } from "../waiter/auth";
import { AuditPage } from "./AuditPage";
import { DevicesPage } from "./DevicesPage";
import { MenuAdmin } from "./MenuAdmin";
import { ReportsPage } from "./ReportsPage";
import { SettingsPage } from "./SettingsPage";
import { StaffPage } from "./StaffPage";
import { TablesPage } from "./TablesPage";
import { TrainingPage } from "./TrainingPage";

// Admin console (A-01 … A-07). Admin APIs need the admin role and a sign-in with a second factor
// (10.2), so this signs in with email, password and an authenticator code only.

function Login() {
  const { login } = useAuth();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await login({ email: email.trim(), password, totp_code: code.trim() });
    } catch (err) {
      setError(err instanceof ApiError && err.code === "totp_required" ? "Enter the 6-digit code from your authenticator app." : errorMessage(err));
      setBusy(false);
    }
  };
  return (
    <main className="page stack staff" style={{ maxWidth: 420 }}>
      <h1>Admin sign in</h1>
      <form className="card stack" onSubmit={submit}>
        <div className="field">
          <label htmlFor="ae">Email</label>
          <input id="ae" type="email" autoComplete="username" value={email} onChange={(e) => setEmail(e.target.value)} required />
        </div>
        <div className="field">
          <label htmlFor="ap">Password</label>
          <input id="ap" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
        </div>
        <div className="field">
          <label htmlFor="at">Authenticator code</label>
          <input
            id="at"
            inputMode="numeric"
            autoComplete="one-time-code"
            pattern="[0-9]{6}"
            maxLength={6}
            value={code}
            onChange={(e) => setCode(e.target.value)}
            required
          />
        </div>
        <ErrorAlert error={error} />
        <button className="btn-primary btn-block" type="submit" disabled={busy}>
          Sign in
        </button>
      </form>
    </main>
  );
}

const SECTIONS = [
  ["menu", "Menu"],
  ["tables", "Tables & QR"],
  ["staff", "Staff"],
  ["devices", "Devices"],
  ["reports", "Reports"],
  ["audit", "Audit log"],
  ["settings", "Settings"],
  ["training", "Training"],
] as const;

function Shell() {
  const { staff, mfa, ready, logout } = useAuth();
  if (!ready) return <main className="page"><p aria-busy="true">Loading…</p></main>;
  if (!staff) return <Login />;
  if (!staff.roles.includes("admin") || !mfa) {
    return (
      <main className="page stack staff" style={{ maxWidth: 480 }}>
        <div className="alert alert-warn" role="alert">
          {!staff.roles.includes("admin")
            ? "This account isn’t an admin. Ask the owner for access."
            : "Admin screens need a sign-in with your authenticator code."}
        </div>
        <button onClick={() => void logout()}>Sign out</button>
      </main>
    );
  }
  return (
    <div className="staff admin">
      <nav className="staff-nav" aria-label="Admin">
        <strong className="nav-title">Admin</strong>
        {SECTIONS.map(([path, label]) => (
          <NavLink key={path} className="btn" to={`/admin/${path}`}>
            {label}
          </NavLink>
        ))}
        <span className="grow" />
        <span className="small">{staff.name}</span>
        <button onClick={() => void logout()}>Sign out</button>
      </nav>
      <Routes>
        <Route index element={<Navigate to="/admin/menu" replace />} />
        <Route path="menu" element={<MenuAdmin />} />
        <Route path="tables" element={<TablesPage />} />
        <Route path="staff" element={<StaffPage />} />
        <Route path="devices" element={<DevicesPage />} />
        <Route path="reports" element={<ReportsPage />} />
        <Route path="audit" element={<AuditPage />} />
        <Route path="settings" element={<SettingsPage />} />
        <Route path="training" element={<TrainingPage />} />
        <Route path="*" element={<Navigate to="/admin/menu" replace />} />
      </Routes>
    </div>
  );
}

export default function AdminApp() {
  return (
    <AuthProvider>
      <Shell />
    </AuthProvider>
  );
}
