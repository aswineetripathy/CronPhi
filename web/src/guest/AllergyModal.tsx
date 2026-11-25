import { useState } from "react";
import { errorMessage } from "../api/client";
import { ErrorAlert, Modal } from "../components/ui";

const MAX = 200;

/** C-20..C-23: asked before the first order, typed as free text, always skippable. */
export function AllergyModal(props: {
  initial: string;
  onSave: (text: string) => Promise<void>;
  onSkip: () => void;
  onClose: () => void;
  firstOrder: boolean;
}) {
  const [text, setText] = useState(props.initial);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const save = async () => {
    setBusy(true);
    setError(null);
    try {
      await props.onSave(text.trim());
    } catch (e) {
      setError(errorMessage(e));
      setBusy(false);
    }
  };
  return (
    <Modal title="Food allergies" onClose={props.onClose}>
      <label htmlFor="allergies">Does anyone at the table have food allergies?</label>
      <textarea
        id="allergies"
        maxLength={MAX}
        value={text}
        onChange={(e) => setText(e.target.value)}
        placeholder="e.g. peanuts, shellfish"
        aria-describedby="allergy-note"
      />
      <div className="hint">{text.length}/{MAX}. The kitchen sees exactly what you type, with every order.</div>
      <div id="allergy-note" className="alert alert-warn">
        Please also tell your waiter about severe allergies.
      </div>
      <ErrorAlert error={error} />
      <div className="row">
        {props.firstOrder && (
          <button onClick={props.onSkip} disabled={busy}>
            No allergies / skip
          </button>
        )}
        <button className="btn-primary grow" onClick={save} disabled={busy}>
          {props.firstOrder ? "Save and continue" : "Save"}
        </button>
      </div>
    </Modal>
  );
}
