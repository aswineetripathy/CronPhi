import { useEffect, useState } from "react";
import type { ApiClient } from "../api/client";

/** Shown on every screen of the training outlet, so practice is never mistaken for service. */
export function TrainingBanner({ api }: { api: ApiClient }) {
  const [training, setTraining] = useState(false);
  useEffect(() => {
    api
      .get<{ training: boolean }>("/api/v1/outlet")
      .then((o) => setTraining(o.training))
      .catch(() => undefined);
  }, [api]);
  if (!training) return null;
  return (
    <div className="banner-training" role="status">
      TRAINING MODE — practice only. Nothing reaches the real kitchen or bills.
    </div>
  );
}
