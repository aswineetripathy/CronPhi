import { useEffect, useState } from "react";
import { Modal, timeOf } from "../components/ui";

/** 4-digit PIN pad: "Ask your waiter for the table PIN" (C-31..C-33). */
export function PinPad(props: {
  onSubmit: (pin: string) => void;
  onClose: () => void;
  busy: boolean;
  error: string | null;
  attemptsLeft: number | null;
  lockedUntil: string | null;
}) {
  const [digits, setDigits] = useState("");
  const locked = props.lockedUntil !== null && new Date(props.lockedUntil).getTime() > Date.now();
  const { error, onSubmit } = props;

  useEffect(() => {
    if (error) setDigits("");
  }, [error]);

  const press = (d: string) => {
    if (props.busy || locked) return;
    const next = (digits + d).slice(0, 4);
    setDigits(next);
    if (next.length === 4) onSubmit(next);
  };

  return (
    <Modal title="Enter the table PIN" onClose={props.onClose}>
      <p>Ask your waiter for the table PIN.</p>
      <div className="pin-dots" aria-label={`${digits.length} of 4 digits entered`} role="img">
        {[0, 1, 2, 3].map((i) => (
          <span key={i} className={i < digits.length ? "filled" : ""} />
        ))}
      </div>
      {locked ? (
        <div className="alert alert-danger" role="alert">
          Too many wrong PINs. This phone is locked until {timeOf(props.lockedUntil!)}. Please ask your waiter.
        </div>
      ) : (
        error && (
          <div className="alert alert-danger" role="alert">
            {error}
            {props.attemptsLeft !== null && ` ${props.attemptsLeft} ${props.attemptsLeft === 1 ? "attempt" : "attempts"} left.`}
          </div>
        )
      )}
      <div className="pinpad">
        {["1", "2", "3", "4", "5", "6", "7", "8", "9"].map((d) => (
          <button key={d} onClick={() => press(d)} disabled={props.busy || locked}>
            {d}
          </button>
        ))}
        <button onClick={() => setDigits("")} disabled={props.busy || locked} aria-label="Clear">
          C
        </button>
        <button onClick={() => press("0")} disabled={props.busy || locked}>
          0
        </button>
        <button onClick={() => setDigits((s) => s.slice(0, -1))} disabled={props.busy || locked} aria-label="Delete last digit">
          ⌫
        </button>
      </div>
    </Modal>
  );
}
