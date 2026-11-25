// Money is integer paise end to end. Formatting builds the string from integers, never floats.

const grouping = new Intl.NumberFormat("en-IN", { maximumFractionDigits: 0 });

/** 18050 → "₹180.50"; -20 → "−₹0.20". */
export function formatMoney(paise: number): string {
  if (!Number.isInteger(paise)) throw new Error("money must be integer paise");
  const sign = paise < 0 ? "−" : "";
  const abs = Math.abs(paise);
  const rupees = Math.trunc(abs / 100);
  const rest = abs % 100;
  return `${sign}₹${grouping.format(rupees)}.${String(rest).padStart(2, "0")}`;
}

/** Tax rate in basis points → "5%", "2.5%". */
export function formatRate(bp: number): string {
  const whole = Math.trunc(bp / 100);
  const frac = bp % 100;
  return frac === 0 ? `${whole}%` : `${whole}.${String(frac).padStart(2, "0").replace(/0$/, "")}%`;
}
