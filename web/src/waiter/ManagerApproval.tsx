import { useEffect, useMemo, useState } from "react";
import type { Manager } from "../api/types";
import { waiterApi, type Approval } from "./api";
import { useAuth } from "./auth";

/** Manager approval on this device: pick the manager, they type their staff PIN (W-33, W-43). */
export function ManagerApproval(props: { value: Approval | null; onChange: (a: Approval | null) => void }) {
  const auth = useAuth();
  const api = useMemo(() => waiterApi(auth.api), [auth.api]);
  const [managers, setManagers] = useState<Manager[]>([]);
  const [id, setId] = useState("");
  const [pin, setPin] = useState("");
  const isManager = auth.staff?.roles.includes("manager") ?? false;
  const { onChange } = props;
  useEffect(() => {
    if (!isManager) api.managers().then((r) => setManagers(r.managers)).catch(() => undefined);
  }, [api, isManager]);
  useEffect(() => {
    onChange(id && /^\d{6}$/.test(pin) ? { approver_id: id, approver_pin: pin } : null);
  }, [id, pin, onChange]);
  if (isManager) return <p className="small muted">You are a manager: this is approved by you.</p>;
  return (
    <fieldset className="card stack" style={{ margin: 0 }}>
      <legend style={{ fontWeight: 700 }}>Manager approval</legend>
      <div className="field">
        <label htmlFor="mgr">Manager</label>
        <select id="mgr" value={id} onChange={(e) => setId(e.target.value)}>
          <option value="">Choose…</option>
          {managers.map((m) => (
            <option key={m.id} value={m.id}>
              {m.name}
            </option>
          ))}
        </select>
      </div>
      <div className="field">
        <label htmlFor="mpin">Manager’s 6-digit PIN</label>
        <input id="mpin" type="password" inputMode="numeric" maxLength={6} autoComplete="off" value={pin} onChange={(e) => setPin(e.target.value)} />
      </div>
    </fieldset>
  );
}

