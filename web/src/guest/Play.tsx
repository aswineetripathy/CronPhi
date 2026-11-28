import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { Link, Navigate } from "react-router-dom";
import { ApiError, errorMessage } from "../api/client";
import type { GuestSession, OrderItem } from "../api/types";
import { getStoredSession } from "../lib/device";
import { ErrorAlert } from "../components/ui";
import { guest } from "./api";
import { PinPad } from "./PinPad";
import { useSession } from "./Session";

// "Play Game While You Wait" (Play Game PRD): the /play hub. The PWA keeps the top bar (back to
// the order, live order status, food alerts) and hosts the Godot game in a same-origin iframe,
// loaded only now (G-03). The game itself talks to the game server; this page hands it a ticket.

/** The bridge the game page reads (window.cronphiGame, via Godot's JavaScriptBridge). */
interface GameBridge {
  ticket: string;
  nickname: string;
  table: string;
  loader: (m: { type: string; current?: number; total?: number; message?: string; missing?: string[] }) => void;
  notify: (json: string) => void;
  setGameCallback: (cb: (json: string) => void) => void;
  requestTicket: () => void;
}

declare global {
  interface Window {
    cronphiGame?: GameBridge;
  }
}

/** "/play": the hub for the table this phone is at. */
export function PlayRedirect() {
  const stored = getStoredSession();
  return <Navigate to={stored ? `/s/${stored.id}/play` : "/"} replace />;
}

const nickKey = (sid: string) => `cronphi.nickname.${sid}`;

type Step =
  | { kind: "nickname" }
  | { kind: "checking" }
  | { kind: "unsupported" }
  | { kind: "unavailable"; message: string }
  | { kind: "loading"; entry: string; progress: number | null; failed: string | null }
  | { kind: "playing"; entry: string };

function waiting(items: OrderItem[]) {
  return items.filter((i) => i.status === "sent" || i.status === "preparing" || i.status === "ready");
}

function tableItems(data: GuestSession): OrderItem[] {
  return data.rounds.flatMap((r) => r.items).filter((i) => i.status !== "voided");
}

function plural(n: number, one: string, many: string) {
  return `${n} ${n === 1 ? one : many}`;
}

/** G-12: the live order status, e.g. "2 items preparing · 1 ready". */
export function orderStatus(items: OrderItem[]): string {
  if (items.length === 0) return "No orders yet";
  const n = (s: OrderItem["status"]) => items.filter((i) => i.status === s).reduce((t, i) => t + i.qty, 0);
  const parts: string[] = [];
  if (n("ready")) parts.push(`${plural(n("ready"), "item", "items")} ready`);
  if (n("preparing")) parts.push(`${plural(n("preparing"), "item", "items")} preparing`);
  if (n("sent")) parts.push(`${plural(n("sent"), "item", "items")} sent to the kitchen`);
  return parts.length ? parts.join(" · ") : "All served";
}

/** The phone can run the games: WebAssembly and WebGL 2 (PRD 7.3), checked before downloading. */
function canRunGames(): boolean {
  try {
    if (typeof WebAssembly !== "object") return false;
    return !!document.createElement("canvas").getContext("webgl2");
  } catch {
    return false;
  }
}

/** "/s/:sid/play": the game hub, after the table PIN for a phone that hasn't entered it yet. */
export function PlayHub() {
  const { data } = useSession();
  return data.verified ? <GameHub /> : <PinToPlay />;
}

/** Playing needs a PIN-verified phone (PRD 7.2): ask for the table PIN here, no order needed. */
function PinToPlay() {
  const { sessionId, data, reload } = useSession();
  const [busy, setBusy] = useState(false);
  const [pin, setPin] = useState<{ error: string | null; attemptsLeft: number | null; lockedUntil: string | null } | null>({
    error: null,
    attemptsLeft: null,
    lockedUntil: null,
  });
  const [error, setError] = useState<string | null>(null);
  const submit = async (p: string) => {
    setBusy(true);
    try {
      await guest.verify(sessionId, p);
      reload(); // the session comes back verified and the game hub takes over
      return;
    } catch (e) {
      if (e instanceof ApiError && e.code === "pin_incorrect") {
        setPin({ error: e.message, attemptsLeft: Number(e.details.attempts_left ?? 0), lockedUntil: null });
      } else if (e instanceof ApiError && e.code === "pin_locked") {
        setPin({ error: e.message, attemptsLeft: 0, lockedUntil: String(e.details.locked_until ?? "") || null });
      } else {
        setPin(null);
        setError(errorMessage(e));
      }
    }
    setBusy(false);
  };
  return (
    <div className="g-play">
      <header className="g-playbar">
        <Link className="btn g-back" to={`/s/${sessionId}`}>
          ← Back to the menu
        </Link>
      </header>
      <main className="page stack">
        <h1>Play with table {data.session.table_number}.</h1>
        <p className="muted">Enter the table PIN to play. Ask your waiter, or a friend at the table, for it.</p>
        <ErrorAlert error={error} />
        {!pin && (
          <button className="btn-primary btn-block" onClick={() => setPin({ error: null, attemptsLeft: null, lockedUntil: null })}>
            Enter the table PIN
          </button>
        )}
        {pin && (
          <PinPad
            busy={busy}
            error={pin.error}
            attemptsLeft={pin.attemptsLeft}
            lockedUntil={pin.lockedUntil}
            onClose={() => setPin(null)}
            onSubmit={(p) => void submit(p)}
          />
        )}
      </main>
    </div>
  );
}

function GameHub() {
  const { sessionId, data } = useSession();
  const [step, setStep] = useState<Step>(() =>
    sessionStorage.getItem(nickKey(sessionId)) ? { kind: "checking" } : { kind: "nickname" },
  );
  const [nickname, setNickname] = useState(
    () => sessionStorage.getItem(nickKey(sessionId)) ?? (data.guest_name.trim() || `Guest ${data.session.table_number}`).slice(0, 12),
  );
  const [nickError, setNickError] = useState<string | null>(null);
  const [frameKey, setFrameKey] = useState(0);
  const bridge = useRef<GameBridge | null>(null);
  const gameCallback = useRef<((json: string) => void) | null>(null);
  const items = tableItems(data);

  const ticketFor = useCallback(async (nick: string) => {
    const t = await guest.gameTicket(sessionId, nick);
    if (bridge.current) {
      bridge.current.ticket = t.ticket;
      bridge.current.nickname = t.nickname;
      bridge.current.table = t.table;
    }
    return t;
  }, [sessionId]);

  // Checks, then the ticket, then the game build (G-03, G-13, PRD 7.3).
  const start = useCallback(async () => {
    setStep({ kind: "checking" });
    if (!canRunGames()) {
      setStep({ kind: "unsupported" });
      return;
    }
    try {
      const [health, current] = await Promise.all([fetch("/games/healthz", { cache: "no-store" }), fetch("/games/current.json", { cache: "no-cache" })]);
      if (!health.ok || !current.ok) throw new Error("down");
      const build = (await current.json()) as { entry: string };
      const t = await guest.gameTicket(sessionId, nickname);
      bridge.current = {
        ticket: t.ticket,
        nickname: t.nickname,
        table: t.table,
        loader: (m) => {
          if (m.type === "progress" && m.total) {
            const pct = Math.min(100, Math.round(((m.current ?? 0) / m.total) * 100));
            setStep((s) => (s.kind === "loading" ? { ...s, progress: pct } : s));
          } else if (m.type === "started") {
            setStep({ kind: "playing", entry: build.entry });
          } else if (m.type === "unsupported") {
            setStep({ kind: "unsupported" });
          } else if (m.type === "failed") {
            setStep((s) => (s.kind === "loading" ? { ...s, failed: m.message ?? "The download stopped" } : s));
          }
        },
        notify: () => undefined,
        setGameCallback: (cb) => {
          gameCallback.current = cb;
        },
        requestTicket: () => {
          void ticketFor(t.nickname)
            .then(() => gameCallback.current?.(JSON.stringify({ type: "ticket" })))
            .catch(() => undefined);
        },
      };
      window.cronphiGame = bridge.current;
      setStep({ kind: "loading", entry: build.entry, progress: null, failed: null });
    } catch (e) {
      if (e instanceof ApiError && e.code === "games_off") setStep({ kind: "unavailable", message: e.message });
      else if (e instanceof ApiError && e.status === 400) {
        setNickError(e.message === "One or more fields are invalid" ? "Choose another nickname" : fieldMessage(e) ?? e.message);
        setStep({ kind: "nickname" });
      } else setStep({ kind: "unavailable", message: "Games are unavailable right now" });
    }
  }, [sessionId, nickname, ticketFor]);

  useEffect(() => {
    if (step.kind === "checking" && !bridge.current) void start();
  }, []); // once, when the nickname was already chosen this session

  // Tickets last two hours; refresh well before (PRD 6.2).
  useEffect(() => {
    if (!bridge.current) return;
    const t = setInterval(() => void ticketFor(bridge.current!.nickname).catch(() => undefined), 90 * 60 * 1000);
    return () => clearInterval(t);
  }, [ticketFor, step.kind]);

  useEffect(
    () => () => {
      if (window.cronphiGame === bridge.current) delete window.cronphiGame;
    },
    [],
  );

  const alert = useFoodAlert(items);

  return (
    <div className="g-play">
      <header className="g-playbar">
        <Link className="btn g-back" to={`/s/${sessionId}/orders`}>
          ← Back to my order
        </Link>
        <span className="g-status" role="status">
          {orderStatus(items)}
        </span>
      </header>
      {alert && (
        <div className={"g-food" + (alert === "here" ? " here" : "")} role="alert">
          {alert === "ready" ? "Your food is ready — it's on its way" : "Your food is here. Enjoy!"}
        </div>
      )}
      {step.kind === "loading" || step.kind === "playing" ? (
        <div className="g-stage">
          <iframe key={frameKey} className="g-frame" src={step.entry} title="Games" allow="autoplay" />
          {step.kind === "loading" && (
            <div className="g-loading">
              <div className="card stack">
                {step.failed ? (
                  <>
                    <h2>The download stopped</h2>
                    <p className="muted">Your order isn't affected. Files already downloaded are kept.</p>
                    <button
                      className="btn-primary btn-block"
                      onClick={() => {
                        setStep({ ...step, failed: null, progress: null });
                        setFrameKey((k) => k + 1);
                      }}
                    >
                      Retry
                    </button>
                  </>
                ) : (
                  <>
                    <h2>Getting the games…</h2>
                    <div
                      className="g-progress"
                      role="progressbar"
                      aria-label="Downloading the games"
                      aria-valuemin={0}
                      aria-valuemax={100}
                      aria-valuenow={step.progress ?? undefined}
                    >
                      <span style={{ width: `${step.progress ?? 4}%` }} />
                    </div>
                    <p className="small muted">{step.progress === null ? "Starting…" : `${step.progress}%`} · only the first time</p>
                  </>
                )}
              </div>
            </div>
          )}
        </div>
      ) : (
        <main className="page stack">
          {step.kind === "nickname" && (
            <NicknameForm
              value={nickname}
              error={nickError}
              onChange={(v) => {
                setNickname(v);
                setNickError(null);
              }}
              onSubmit={() => {
                const n = nickname.trim().replace(/\s+/g, " ");
                if (n.length < 2 || n.length > 12) {
                  setNickError("Nicknames are 2–12 characters");
                  return;
                }
                setNickname(n);
                sessionStorage.setItem(nickKey(sessionId), n); // remembered for the session (G-10)
                void start();
              }}
            />
          )}
          {step.kind === "checking" && (
            <>
              <h1>Play while you wait.</h1>
              <p aria-busy="true" className="muted">
                Checking the games…
              </p>
            </>
          )}
          {step.kind === "unsupported" && (
            <>
              <h1>Play while you wait.</h1>
              <div className="card stack">
                <p style={{ margin: 0, fontWeight: 700 }}>This phone's browser can't run the games.</p>
                <p className="small muted" style={{ margin: 0 }}>
                  Your order isn't affected.
                </p>
              </div>
            </>
          )}
          {step.kind === "unavailable" && (
            <>
              <h1>Play while you wait.</h1>
              <div className="card stack">
                <p style={{ margin: 0, fontWeight: 700 }}>{step.message}</p>
                <p className="small muted" style={{ margin: 0 }}>
                  Your order isn't affected.
                </p>
                <button className="btn-primary btn-block" onClick={() => void start()}>
                  Try again
                </button>
              </div>
            </>
          )}
        </main>
      )}
    </div>
  );
}

function fieldMessage(e: ApiError): string | undefined {
  const fields = e.details?.fields as Record<string, string> | undefined;
  return fields?.nickname;
}

function NicknameForm(props: { value: string; error: string | null; onChange: (v: string) => void; onSubmit: () => void }) {
  const id = useId();
  return (
    <form
      className="stack"
      onSubmit={(e) => {
        e.preventDefault();
        props.onSubmit();
      }}
    >
      <h1>Play while you wait.</h1>
      <p className="muted">Quick games with friends at your table or any table here. Your order keeps going.</p>
      <div className="card stack">
        <div className="field" style={{ margin: 0 }}>
          <label htmlFor={id}>Your nickname</label>
          <input
            id={id}
            value={props.value}
            maxLength={12}
            autoComplete="nickname"
            onChange={(e) => props.onChange(e.target.value)}
            aria-describedby={`${id}-hint`}
            aria-invalid={props.error ? true : undefined}
          />
          <div id={`${id}-hint`} className="hint">
            2–12 characters. Other players see it.
          </div>
        </div>
        {props.error && (
          <div className="alert alert-danger" role="alert">
            {props.error}
          </div>
        )}
        <button className="btn-primary btn-block" type="submit">
          Let's play
        </button>
      </div>
    </form>
  );
}

/** G-50 / G-51: "Your food is ready" when a dish becomes Ready (with one buzz); "Your food is
 * here" once everything is served. Only changes seen while on this page count. */
function useFoodAlert(items: OrderItem[]): "ready" | "here" | null {
  const [alert, setAlert] = useState<"ready" | "here" | null>(null);
  const seen = useRef<{ ready: Set<string>; waiting: number } | null>(null);
  const readyIds = useMemo(() => items.filter((i) => i.status === "ready").map((i) => i.id), [items]);
  const waitingCount = waiting(items).length;
  const served = items.some((i) => i.status === "served");
  useEffect(() => {
    const prev = seen.current;
    seen.current = { ready: new Set(readyIds), waiting: waitingCount };
    if (!prev) return; // the first look is the starting point, not news
    if (readyIds.some((id) => !prev.ready.has(id))) {
      setAlert("ready");
      navigator.vibrate?.(200);
    } else if (waitingCount === 0 && prev.waiting > 0 && served) {
      setAlert("here");
    }
  }, [readyIds, waitingCount, served]);
  return alert;
}
