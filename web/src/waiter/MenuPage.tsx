import { useCallback, useEffect, useMemo, useState } from "react";
import { errorMessage } from "../api/client";
import type { Menu } from "../api/types";
import { ErrorAlert } from "../components/ui";
import { useDebounced, useLive } from "../live/useLive";
import { waiterApi } from "./api";
import { useAuth } from "./auth";

/** Mark items 86'd / available again; guests' menus and carts update live (W-34, C-11). */
export function MenuPage() {
  const auth = useAuth();
  const api = useMemo(() => waiterApi(auth.api), [auth.api]);
  const [menu, setMenu] = useState<Menu | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const load = useCallback(async () => {
    try {
      setMenu(await api.menu());
    } catch (e) {
      setError(errorMessage(e));
    }
  }, [api]);
  useEffect(() => void load(), [load]);
  const reload = useDebounced(load, 200);
  useLive({
    enabled: true,
    protocolAuth: auth.protocolAuth,
    poll: api.poll,
    since: null,
    onEvent: (e) => e.type.startsWith("menu") && reload(),
    onResync: reload,
    onAuthExpired: auth.refresh,
  });

  const toggle = async (id: string, available: boolean) => {
    setBusy(id);
    setError(null);
    try {
      await api.setAvailability(id, available);
      await load();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(null);
    }
  };

  return (
    <main className="page stack">
      <h1>Menu availability</h1>
      <ErrorAlert error={error} />
      {menu?.categories.map((c) => (
        <section key={c.id} className="card">
          <h2>{c.name}</h2>
          <ul className="list-plain">
            {c.items.map((it) => (
              <li key={it.id} className="toggle-row">
                <span>
                  {it.name} — <strong>{it.available ? "Available" : "86'd (not available)"}</strong>
                </span>
                <button
                  className={it.available ? "btn-danger" : "btn-primary"}
                  disabled={busy === it.id}
                  onClick={() => void toggle(it.id, !it.available)}
                  aria-label={it.available ? `Mark ${it.name} not available` : `Mark ${it.name} available`}
                >
                  {it.available ? "86 it" : "Available again"}
                </button>
              </li>
            ))}
          </ul>
        </section>
      ))}
    </main>
  );
}
