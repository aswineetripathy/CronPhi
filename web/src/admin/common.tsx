import { useCallback, useEffect, useMemo, useState, type DependencyList, type ReactNode } from "react";
import { errorMessage } from "../api/client";
import { ErrorAlert, Modal } from "../components/ui";
import { useAuth } from "../waiter/auth";
import { adminApi } from "./api";

export function useAdmin() {
  const auth = useAuth();
  return useMemo(() => adminApi(auth.api), [auth.api]);
}

/** Loads data for a screen; `reload` re-fetches after a change. */
export function useLoad<T>(fn: () => Promise<T>, deps: DependencyList) {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [n, setN] = useState(0);
  const load = useCallback(fn, deps);
  useEffect(() => {
    let cancelled = false;
    load()
      .then((d) => {
        if (!cancelled) {
          setData(d);
          setError(null);
        }
      })
      .catch((e) => !cancelled && setError(errorMessage(e)));
    return () => {
      cancelled = true;
    };
  }, [load, n]);
  return { data, error, reload: () => setN((x) => x + 1) };
}

/** Runs one change at a time, keeping its error for display. */
export function useAction() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const run = useCallback(async <T,>(fn: () => Promise<T>): Promise<T | undefined> => {
    setBusy(true);
    setError(null);
    try {
      return await fn();
    } catch (e) {
      setError(errorMessage(e));
      return undefined;
    } finally {
      setBusy(false);
    }
  }, []);
  return { busy, error, run, setError };
}

export function Loading({ error }: { error: string | null }) {
  return error ? <ErrorAlert error={error} /> : <p aria-busy="true">Loading…</p>;
}

function CopyButton({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <button
      onClick={() => {
        void navigator.clipboard?.writeText(value).then(() => {
          setCopied(true);
          setTimeout(() => setCopied(false), 2000);
        });
      }}
    >
      {copied ? "Copied" : "Copy"}
      <span className="sr-only"> {label}</span>
    </button>
  );
}

/** One secret line: shown in full, with a copy button. */
export function Secret({ label, value, href }: { label: string; value: string; href?: string }) {
  return (
    <div className="secret">
      <div className="small muted">{label}</div>
      <div className="spread">
        <code data-testid={`secret-${label}`}>{value}</code>
        <span className="row">
          {href && (
            <a className="btn" href={href}>
              Open in authenticator
            </a>
          )}
          <CopyButton value={value} label={label} />
        </span>
      </div>
    </div>
  );
}

/** PINs, authenticator secrets and device tokens are shown once and never again (10.2). */
export function SecretsModal({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  return (
    <Modal title={title} onClose={onClose} closeLabel="Done, I’ve saved them">
      <div className="alert alert-warn">This is the only time these are shown. Hand them over or note them down now.</div>
      {children}
      <button className="btn-primary btn-block" onClick={onClose}>
        Done
      </button>
    </Modal>
  );
}

/** "5" or "12.5" (%) → basis points, or null. */
export function parsePercent(s: string, max = 10_000): number | null {
  const m = /^(\d{1,3})(?:\.(\d{1,2}))?$/.exec(s.trim().replace("%", ""));
  if (!m) return null;
  const bp = Number(m[1]) * 100 + Number((m[2] ?? "").padEnd(2, "0"));
  return bp <= max ? bp : null;
}

export const percentInput = (bp: number) => (bp % 100 === 0 ? String(bp / 100) : (bp / 100).toFixed(2).replace(/0$/, ""));

/** Asks before a change that can't be undone. */
export function Confirm(props: { title: string; children: ReactNode; confirm: string; danger?: boolean; onCancel: () => void; onConfirm: () => Promise<unknown> }) {
  const a = useAction();
  return (
    <Modal title={props.title} onClose={props.onCancel}>
      {props.children}
      <ErrorAlert error={a.error} />
      <div className="row">
        <button onClick={props.onCancel}>Cancel</button>
        <button
          className={props.danger ? "btn-danger grow" : "btn-primary grow"}
          disabled={a.busy}
          onClick={() => void a.run(props.onConfirm)}
        >
          {props.confirm}
        </button>
      </div>
    </Modal>
  );
}
