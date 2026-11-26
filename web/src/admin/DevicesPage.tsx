import { useState } from "react";
import { ErrorAlert, Modal } from "../components/ui";
import type { Device } from "./api";
import { Confirm, Loading, Secret, SecretsModal, useAction, useAdmin, useLoad } from "./common";

// A-05: kitchen screens and shared waiter/admin devices. A device token is shown once; revoking
// one disconnects it at once.

const KIND: Record<Device["kind"], string> = { kds: "Kitchen screen", waiter: "Waiter device", admin: "Admin device" };

export function DevicesPage() {
  const api = useAdmin();
  const list = useLoad(() => api.devices(), [api]);
  const [adding, setAdding] = useState(false);
  const [token, setToken] = useState<{ device: Device; token: string } | null>(null);
  const [revoke, setRevoke] = useState<Device | null>(null);
  if (!list.data) return <main className="page wide"><Loading error={list.error} /></main>;
  const devices = list.data.devices;
  const active = devices.filter((d) => !d.revoked_at);
  const revoked = devices.filter((d) => d.revoked_at);

  return (
    <main className="page wide stack">
      <div className="spread">
        <h1>Devices</h1>
        <button className="btn-primary" onClick={() => setAdding(true)}>
          Register device
        </button>
      </div>
      <p className="muted">Register each kitchen screen here, then enter its token on the screen at <code>/kds</code>.</p>
      <table className="data">
        <thead>
          <tr>
            <th scope="col">Name</th>
            <th scope="col">Type</th>
            <th scope="col">Registered</th>
            <th scope="col">Last seen</th>
            <th scope="col"><span className="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          {active.length === 0 && (
            <tr>
              <td colSpan={5} className="muted">No devices registered.</td>
            </tr>
          )}
          {active.map((d) => (
            <tr key={d.id}>
              <td><strong>{d.name}</strong></td>
              <td>{KIND[d.kind]}</td>
              <td className="small">{new Date(d.created_at).toLocaleDateString()}</td>
              <td className="small">{d.last_seen_at ? new Date(d.last_seen_at).toLocaleString() : "Never"}</td>
              <td className="actions">
                <button onClick={() => setRevoke(d)}>
                  Revoke<span className="sr-only"> {d.name}</span>
                </button>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {revoked.length > 0 && (
        <details>
          <summary>Revoked devices ({revoked.length})</summary>
          <ul>
            {revoked.map((d) => (
              <li key={d.id} className="small">
                {d.name} ({KIND[d.kind]}), revoked {new Date(d.revoked_at!).toLocaleString()}
              </li>
            ))}
          </ul>
        </details>
      )}
      {adding && (
        <RegisterDialog
          onClose={() => setAdding(false)}
          onDone={(device, t) => {
            setAdding(false);
            setToken({ device, token: t });
            list.reload();
          }}
        />
      )}
      {token && (
        <SecretsModal title={`Token for ${token.device.name}`} onClose={() => setToken(null)}>
          <Secret label="Device token" value={token.token} />
          {token.device.kind === "kds" && <p className="small muted">On the kitchen screen, open /kds and paste this token.</p>}
        </SecretsModal>
      )}
      {revoke && (
        <Confirm
          title={`Revoke ${revoke.name}?`}
          confirm="Revoke"
          danger
          onCancel={() => setRevoke(null)}
          onConfirm={() => api.revokeDevice(revoke.id).then(() => { setRevoke(null); list.reload(); })}
        >
          <p>It is disconnected straight away and can’t be used again. Register it again to give it a new token.</p>
        </Confirm>
      )}
    </main>
  );
}

function RegisterDialog(props: { onClose: () => void; onDone: (d: Device, token: string) => void }) {
  const api = useAdmin();
  const a = useAction();
  const [kind, setKind] = useState<Device["kind"]>("kds");
  const [name, setName] = useState("");
  return (
    <Modal title="Register device" onClose={props.onClose}>
      <div className="field">
        <label htmlFor="dk">Type</label>
        <select id="dk" value={kind} onChange={(e) => setKind(e.target.value as Device["kind"])}>
          {(Object.keys(KIND) as Device["kind"][]).map((k) => (
            <option key={k} value={k}>
              {KIND[k]}
            </option>
          ))}
        </select>
      </div>
      <div className="field">
        <label htmlFor="dn">Name</label>
        <input id="dn" maxLength={80} placeholder="e.g. Kitchen – grill" value={name} onChange={(e) => setName(e.target.value)} />
      </div>
      <ErrorAlert error={a.error} />
      <button
        className="btn-primary btn-block"
        disabled={!name.trim() || a.busy}
        onClick={() => void a.run(async () => {
          const r = await api.registerDevice({ kind, name: name.trim() });
          props.onDone(r.device, r.device_token);
        })}
      >
        Register
      </button>
    </Modal>
  );
}
