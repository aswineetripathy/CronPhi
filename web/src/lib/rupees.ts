/** Parses a rupee amount typed by staff ("348", "348.5", "1,234.50") into integer paise, or null. */
export function parseRupees(input: string): number | null {
  const s = input.replace(/[,\s₹]/g, "");
  const m = /^(\d{1,9})(?:\.(\d{1,2}))?$/.exec(s);
  if (!m) return null;
  const paise = Number(m[1]) * 100 + Number((m[2] ?? "").padEnd(2, "0"));
  return Number.isSafeInteger(paise) ? paise : null;
}

/** Integer paise → "348.00" for an input field. */
export function toRupeeInput(paise: number): string {
  return `${Math.trunc(paise / 100)}.${String(Math.abs(paise % 100)).padStart(2, "0")}`;
}
