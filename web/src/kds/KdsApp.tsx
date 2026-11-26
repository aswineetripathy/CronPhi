import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { ApiError, createClient, errorMessage } from "../api/client";
import type { Board, Ticket } from "../api/types";
import { TrainingBanner } from "../components/TrainingBanner";
import { ErrorAlert, Modal, Tags, useNow } from "../components/ui";
import { alertTone, getVolume, setVolume, unlockAudio } from "../lib/alert";
import type { PollResult } from "../live/live";
import { useDebounced, useLive } from "../live/useLive";

// The KDS device logs in once with its device token and stays signed in until revoked (section 2).
const TOKEN = "cronphi.kds";

export default function KdsApp() {
  const [token, setToken] = useState(() => localStorage.getItem(TOKEN));
  if (!token) return <Setup onDone={(t) => { localStorage.setItem(TOKEN, t); setToken(t); }} />;
  return <KitchenBoard token={token} onSignOut={() => { localStorage.removeItem(TOKEN); setToken(null); }} />;
}

function Setup({ onDone }: { onDone: (t: string) => void }) {
  const [t, setT] = useState("");
  const [error, setError] = useState<string | null>(null);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    unlockAudio();
    const token = t.trim();
    try {
      await createClient({ auth: () => `Device ${token}` }).get("/api/v1/kds/tickets");
      onDone(token);
    } catch (err) {
      setError(err instanceof ApiError && err.status === 401 ? "That device token isn’t valid (or was revoked)." : errorMessage(err));
    }
  };
  return (
    <main className="page stack kds" style={{ maxWidth: 560 }}>
      <h1>Set up this kitchen screen</h1>
      <p>An admin registers the screen under Devices and gives you its token. You only do this once.</p>
      <form className="card stack" onSubmit={submit}>
        <label htmlFor="tok">Device token</label>
        <input id="tok" value={t} onChange={(e) => setT(e.target.value)} autoComplete="off" required />
        <ErrorAlert error={error} />
        <button className="btn-primary btn-block" type="submit">
          Connect
        </button>
      </form>
    </main>
  );
}

const fmtClock = (ms: number) => {
  const s = Math.max(0, Math.floor(ms / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
};

function KitchenBoard({ token, onSignOut }: { token: string; onSignOut: () => void }) {
  const api = useMemo(() => createClient({ auth: () => `Device ${token}` }), [token]);
  const now = useNow(1000);
  const [board, setBoard] = useState<Board | null>(null);
  const [view, setView] = useState<"board" | "recall">("board");
  const [recallList, setRecallList] = useState<Ticket[]>([]);
  const [recalling, setRecalling] = useState<Ticket | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [flash, setFlash] = useState(false);
  const [busy, setBusy] = useState<string | null>(null);
  const [revoked, setRevoked] = useState(false);
  const [volume, setVol] = useState(getVolume);
  const wasOffline = useRef(false);

  const load = useCallback(async () => {
    try {
      setBoard(await api.get<Board>("/api/v1/kds/tickets"));
      setError(null);
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) setRevoked(true);
      else setError(errorMessage(e));
    }
  }, [api]);
  const loadRecall = useCallback(async () => {
    try {
      setRecallList((await api.get<Board>("/api/v1/kds/tickets?view=recall")).tickets);
    } catch (e) {
      setError(errorMessage(e));
    }
  }, [api]);
  useEffect(() => void load(), [load]);
  useEffect(() => {
    if (view === "recall") void loadRecall();
  }, [view, loadRecall]);
  const reload = useDebounced(load, 150);

  // Heartbeat so waiters can see "Kitchen screen offline" (10.5).
  useEffect(() => {
    const beat = () => void api.post("/api/v1/kds/heartbeat").catch(() => undefined);
    beat();
    const t = setInterval(beat, 15_000);
    return () => clearInterval(t);
  }, [api]);

  // Keep the screen awake (K-10); the lock is dropped when the tab is hidden, so re-acquire it.
  useEffect(() => {
    let lock: { release: () => Promise<void> } | null = null;
    const acquire = async () => {
      try {
        const wl = (navigator as Navigator & { wakeLock?: { request: (t: "screen") => Promise<{ release: () => Promise<void> }> } }).wakeLock;
        if (wl && document.visibilityState === "visible") lock = await wl.request("screen");
      } catch {
        /* not supported or denied */
      }
    };
    void acquire();
    const onVis = () => void acquire();
    document.addEventListener("visibilitychange", onVis);
    return () => {
      document.removeEventListener("visibilitychange", onVis);
      void lock?.release().catch(() => undefined);
    };
  }, []);

  const live = useLive({
    enabled: !revoked,
    protocolAuth: () => `device.${token}`,
    poll: (since) => api.get<PollResult>("/api/v1/events" + (since === null ? "" : `?since=${since}`)),
    since: board?.seq ?? null,
    onEvent: (e) => {
      if (e.type === "order.confirmed") {
        alertTone("info");
        setFlash(true);
        setTimeout(() => setFlash(false), 1200);
      } else if (e.type === "order_item.voided" || e.type === "order.allergy_changed") {
        alertTone("urgent");
      }
      reload();
      if (view === "recall") void loadRecall();
    },
    onResync: reload,
  });

  // K-12: offline bar and alert; on reconnect reload every open ticket from the server.
  useEffect(() => {
    if (live.status === "offline" && !wasOffline.current) {
      wasOffline.current = true;
      alertTone("urgent");
    } else if (live.status === "live" && wasOffline.current) {
      wasOffline.current = false;
      void load();
    }
  }, [live.status, load]);

  const act = async (key: string, fn: () => Promise<unknown>) => {
    setBusy(key);
    setError(null);
    try {
      await fn();
      await load();
    } catch (e) {
      setError(errorMessage(e));
      void load();
    } finally {
      setBusy(null);
    }
  };
  const status = (ids: string[], s: "preparing" | "ready") => api.post("/api/v1/kds/order-items/status", { item_ids: ids, status: s });

  if (revoked) {
    return (
      <main className="page stack kds">
        <div className="alert alert-danger">This kitchen screen was signed out (its device token was revoked).</div>
        <button onClick={onSignOut}>Set up again</button>
      </main>
    );
  }

  const tickets = board?.tickets ?? [];
  const col = (c: Ticket["column"][]) => tickets.filter((t) => c.includes(t.column));
  const roundOf = (id: string | null) => tickets.find((t) => t.order_id === id)?.round_no;

  const card = (t: Ticket, recallMode = false) => {
    const elapsed = now - new Date(t.confirmed_at).getTime();
    const target = t.target_minutes * 60_000;
    const timerClass = t.column === "done" ? "" : elapsed >= target * 1.5 ? "timer-red" : elapsed >= target ? "timer-amber" : "";
    const blocked = t.needs_ack;
    const sent = t.items.filter((i) => i.status === "sent").map((i) => i.id);
    const preparing = t.items.filter((i) => i.status === "preparing").map((i) => i.id);
    return (
      <article key={t.order_id} className={`ticket ${t.column === "voided" ? "ticket-void" : ""}`} aria-label={`Table ${t.table_number} round ${t.round_no}`}>
        <header className="spread">
          <h3>
            {t.table_number} · Round {t.round_no}
            {t.add_on && <span className="tag">ADD-ON</span>}
          </h3>
          <span className={`timer ${timerClass}`} aria-label="Time since confirmed">
            {fmtClock(elapsed)}
          </span>
        </header>
        <div className="small">
          {t.party_size} guests{t.follows_order_id ? ` · follows Round ${roundOf(t.follows_order_id) ?? "earlier"}` : ""}
          {timerClass === "timer-red" && <strong> · LATE</strong>}
        </div>
        {t.allergies && (
          <div className="allergy-band" role="alert">
            <div>
              {t.new_allergy && <strong>NEW ALLERGY · </strong>}
              ALLERGY: {t.allergies}
            </div>
            {t.needs_ack && !recallMode && (
              <button disabled={busy !== null} onClick={() => void act("ack" + t.order_id, () => api.post(`/api/v1/kds/orders/${t.order_id}/ack-allergy`))}>
                Acknowledge allergy
              </button>
            )}
          </div>
        )}
        {t.tags.length > 0 && (
          <div className="kds-diet" aria-label="Dietary preferences for the whole order">
            WHOLE ORDER: <Tags tags={t.tags} />
          </div>
        )}
        <ul className="list-plain">
          {t.items.map((i) => (
            <li key={i.id} className={i.status === "voided" ? "item-void" : ""}>
              <div className="spread">
                <span className="kds-item">
                  {i.status === "voided" && <strong className="void-tag">VOID </strong>}
                  <strong>{i.qty} ×</strong> {i.name}
                </span>
                {!recallMode && i.status === "sent" && (
                  <button disabled={blocked || busy !== null} onClick={() => void act(i.id, () => status([i.id], "preparing"))}>
                    Start
                  </button>
                )}
                {!recallMode && i.status === "preparing" && (
                  <button className="btn-primary" disabled={blocked || busy !== null} onClick={() => void act(i.id, () => status([i.id], "ready"))}>
                    Done
                  </button>
                )}
                {(i.status === "ready" || i.status === "served") && <span className="chip chip-ready">{i.status === "ready" ? "Ready" : "Served"}</span>}
              </div>
              {i.modifiers.length > 0 && <div className="kds-mods">{i.modifiers.join(", ")}</div>}
              {i.tags.length > 0 && (
                <div className="kds-diet">
                  <Tags tags={i.tags} />
                </div>
              )}
              {i.note && <div className="kds-note">“{i.note}”</div>}
              {i.status === "voided" && i.void_reason && <div className="small">Cancelled: {i.void_reason}</div>}
            </li>
          ))}
        </ul>
        {!recallMode && t.column !== "done" && t.column !== "voided" && (
          <footer className="row">
            {sent.length > 0 && (
              <button disabled={blocked || busy !== null} onClick={() => void act("start" + t.order_id, () => status(sent, "preparing"))}>
                Start all
              </button>
            )}
            {sent.length + preparing.length > 0 && (
              <button
                className="btn-primary"
                disabled={blocked || busy !== null}
                onClick={() =>
                  void act("done" + t.order_id, async () => {
                    if (sent.length) await status(sent, "preparing");
                    await status([...sent, ...preparing], "ready");
                  })
                }
              >
                Done all
              </button>
            )}
          </footer>
        )}
        {recallMode && (
          <footer>
            <button className="btn-danger" onClick={() => setRecalling(t)}>
              Recall
            </button>
          </footer>
        )}
      </article>
    );
  };

  return (
    <div className={`kds${flash ? " kds-flash" : ""}`}>
      <TrainingBanner api={api} />
      {live.status !== "live" && (
        <div className="kds-offline" role="alert">
          OFFLINE — orders may be missing
        </div>
      )}
      <nav className="staff-nav" aria-label="Kitchen">
        <strong>Kitchen</strong>
        <button aria-pressed={view === "board"} onClick={() => setView("board")}>
          Orders
        </button>
        <button aria-pressed={view === "recall"} onClick={() => setView("recall")}>
          Recall
        </button>
        <span className="grow" />
        <label className="row small" style={{ margin: 0, fontWeight: 400 }}>
          Volume
          <input
            type="range"
            min={0}
            max={1}
            step={0.1}
            value={volume}
            onChange={(e) => {
              const v = Number(e.target.value);
              setVol(v);
              setVolume(v);
              unlockAudio();
              alertTone("info");
            }}
            style={{ width: 120, minHeight: 0 }}
            aria-label="Alert volume"
          />
        </label>
      </nav>
      <ErrorAlert error={error} />
      {view === "board" ? (
        <main className="kds-columns">
          {(
            [
              ["New", col(["new", "voided"])],
              ["Preparing", col(["preparing"])],
              ["Done (last 10 min)", col(["done"])],
            ] as const
          ).map(([title, list]) => (
            <section key={title} className="kds-col" aria-label={title}>
              <h2>
                {title} ({list.length})
              </h2>
              {list.map((t) => card(t))}
            </section>
          ))}
        </main>
      ) : (
        <main className="page wide stack">
          <h2>Recall a done ticket (last 20)</h2>
          {recallList.length === 0 && <p>No done tickets yet.</p>}
          <div className="kds-recall">{recallList.map((t) => card(t, true))}</div>
        </main>
      )}
      {recalling && (
        <RecallDialog
          ticket={recalling}
          onClose={() => setRecalling(null)}
          onRecall={(reason) =>
            void act("recall", async () => {
              await api.post(`/api/v1/kds/orders/${recalling.order_id}/recall`, { reason });
              setRecalling(null);
              setView("board");
            })
          }
        />
      )}
    </div>
  );
}

const RECALL_REASONS = ["Sent back by guest", "Wrong dish", "Not hot enough"];

function RecallDialog(props: { ticket: Ticket; onClose: () => void; onRecall: (reason: string) => void }) {
  const [reason, setReason] = useState(RECALL_REASONS[0]!);
  return (
    <Modal title={`Recall ${props.ticket.table_number} · Round ${props.ticket.round_no}`} onClose={props.onClose}>
      <p>Its ready and served items go back to Preparing; the waiter and guest are told.</p>
      <div className="row">
        {RECALL_REASONS.map((r) => (
          <button key={r} aria-pressed={reason === r} className={reason === r ? "btn-primary" : ""} onClick={() => setReason(r)}>
            {r}
          </button>
        ))}
      </div>
      <label htmlFor="rr">Reason</label>
      <input id="rr" maxLength={200} value={reason} onChange={(e) => setReason(e.target.value)} />
      <button className="btn-danger btn-block" disabled={!reason.trim()} onClick={() => props.onRecall(reason.trim())}>
        Recall ticket
      </button>
    </Modal>
  );
}
