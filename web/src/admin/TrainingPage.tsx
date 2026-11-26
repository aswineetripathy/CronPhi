import { useState } from "react";
import { ApiError } from "../api/client";
import type { TrainingInfo } from "./api";
import { Confirm, Loading, Secret, SecretsModal, useAdmin, useLoad } from "./common";

// Training mode: a separate copy of the menu and floor where trainees practise. Nothing reaches
// the kitchen or the books. Resetting it re-copies the live menu and floor and makes new logins.

export function TrainingPage() {
  const api = useAdmin();
  const info = useLoad(
    () =>
      api.training().then(
        (t) => ({ t }),
        (e) => {
          if (e instanceof ApiError && e.status === 404) return { t: null }; // not set up yet
          throw e;
        },
      ),
    [api],
  );
  const [resetting, setResetting] = useState(false);
  const [fresh, setFresh] = useState<TrainingInfo | null>(null);
  if (!info.data && !fresh) return <main className="page"><Loading error={info.error} /></main>;
  const t = fresh ?? info.data?.t ?? null;

  return (
    <main className="page stack">
      <h1>Training mode</h1>
      <p>
        Trainees practise on a copy of the menu and floor. Their orders never reach the live kitchen, the floor, the bills or
        the reports, and every training screen says “Training”.
      </p>
      {t ? (
        <section className="card stack" aria-labelledby="t-h">
          <h2 id="t-h">Current training copy</h2>
          <p className="small muted">Made {new Date(t.created_at).toLocaleString()}</p>
          <p>
            Trainee waiter: <strong>{t.waiter.phone}</strong> · Trainee manager: <strong>{t.manager.phone}</strong>
            <br />
            <span className="small muted">They sign in on the waiter app with “Training mode” ticked. PINs are only shown right after a reset.</span>
          </p>
          <details>
            <summary>Training table links ({t.tables.length})</summary>
            <ul className="small">
              {t.tables.map((x) => (
                <li key={x.number}>
                  {x.number}: <code>{x.qr_url}</code>
                </li>
              ))}
            </ul>
          </details>
        </section>
      ) : (
        <p className="muted">Training mode isn’t set up yet.</p>
      )}
      <button className="btn-primary" onClick={() => setResetting(true)}>
        {t ? "Reset training mode" : "Set up training mode"}
      </button>
      {resetting && (
        <Confirm
          title={t ? "Reset training mode?" : "Set up training mode?"}
          confirm={t ? "Reset" : "Set up"}
          danger={!!t}
          onCancel={() => setResetting(false)}
          onConfirm={() =>
            api.resetTraining().then((r) => {
              setResetting(false);
              setFresh(r);
              info.reload();
            })
          }
        >
          <p>
            {t
              ? "All training orders and sessions are deleted, the live menu and floor are copied again, and trainees get new PINs."
              : "The live menu and floor are copied into a training outlet, with logins for a trainee waiter and manager."}
          </p>
        </Confirm>
      )}
      {fresh && (fresh.waiter.pin || fresh.kds_token) && (
        <SecretsModal title="Training sign-in details" onClose={() => setFresh({ ...fresh, waiter: { phone: fresh.waiter.phone }, manager: { phone: fresh.manager.phone }, kds_token: undefined })}>
          {fresh.waiter.pin && <Secret label={`Trainee waiter PIN (${fresh.waiter.phone})`} value={fresh.waiter.pin} />}
          {fresh.manager.pin && <Secret label={`Trainee manager PIN (${fresh.manager.phone})`} value={fresh.manager.pin} />}
          {fresh.kds_token && <Secret label="Training kitchen screen token" value={fresh.kds_token} />}
        </SecretsModal>
      )}
    </main>
  );
}
