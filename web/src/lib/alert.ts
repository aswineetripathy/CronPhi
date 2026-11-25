// Staff alerts are visible, audible and felt (W-31, 10.3): a short tone plus vibration where supported.

let ctx: AudioContext | null = null;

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
    const notes = kind === "urgent" ? [880, 660, 880] : [660, 880];
    notes.forEach((f, i) => {
      const o = ctx!.createOscillator();
      const g = ctx!.createGain();
      o.frequency.value = f;
      g.gain.value = 0.15;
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
