// Staff alerts are visible, audible and felt (W-31, 10.3): a short tone plus vibration where supported.

let ctx: AudioContext | null = null;
const VOLUME = "cronphi.volume";

/** Alert volume 0–1, set per device (K-10). */
export function getVolume(): number {
  const v = Number(localStorage.getItem(VOLUME));
  return Number.isFinite(v) && localStorage.getItem(VOLUME) !== null ? Math.min(1, Math.max(0, v)) : 0.6;
}
export function setVolume(v: number): void {
  localStorage.setItem(VOLUME, String(v));
}

/** Browsers only allow audio after a user gesture; call this from one (e.g. login). */
export function unlockAudio(): void {
  try {
    ctx ??= new AudioContext();
    void ctx.resume();
  } catch {
    /* no audio */
  }
}

export function alertTone(kind: "info" | "urgent" = "info"): void {
  try {
    if (!ctx) return;
    const vol = getVolume() * 0.3;
    const notes = kind === "urgent" ? [880, 660, 880] : [660, 880];
    notes.forEach((f, i) => {
      const o = ctx!.createOscillator();
      const g = ctx!.createGain();
      o.frequency.value = f;
      g.gain.value = vol;
      o.connect(g).connect(ctx!.destination);
      const t = ctx!.currentTime + i * 0.18;
      o.start(t);
      o.stop(t + 0.15);
    });
  } catch {
    /* ignore */
  }
  navigator.vibrate?.(kind === "urgent" ? [200, 100, 200] : 150);
}
