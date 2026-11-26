import { useState } from "react";
import { ErrorAlert } from "../components/ui";
import { downloadFile } from "../lib/download";
import { formatMoney } from "../lib/money";
import { useAuth } from "../waiter/auth";
import type { Report } from "./api";
import { useAction, useAdmin } from "./common";

// A-07: the five reports, for a date range in the outlet's time zone, on screen or as CSV.

const REPORTS = [
  ["daily-sales", "Daily sales", "Bills, tax, discounts and payments by method, per day"],
  ["item-sales", "Item sales", "Quantity and revenue per dish, with voids"],
  ["voids-discounts", "Voids and discounts", "By the staff member who made them and who approved them"],
  ["prep-times", "Prep times", "Average cook and ticket time per dish, against its target"],
  ["table-turns", "Table turns", "Sittings, average time and revenue per table"],
] as const;

const MONEY = new Set(["subtotal", "discounts", "tax", "round_off", "total", "paid", "cash", "card", "upi", "other", "unpaid_amount", "gross_revenue", "amount", "revenue"]);
const SECONDS = new Set(["avg_cook_seconds", "avg_ticket_seconds"]);

const HEADINGS: Record<string, string> = {
  day: "Day", bills: "Bills", subtotal: "Subtotal", discounts: "Discounts", tax: "Tax", round_off: "Round-off", total: "Total",
  paid: "Paid", cash: "Cash", card: "Card", upi: "UPI", other: "Other", unpaid_bills: "Unpaid bills", unpaid_amount: "Unpaid",
  item: "Dish", qty: "Qty", gross_revenue: "Revenue", voided_qty: "Voided", type: "Type", staff: "Staff", approved_by: "Approved by",
  count: "Count", amount: "Amount", items: "Items", target_minutes: "Target (min)", avg_cook_seconds: "Avg cook", avg_ticket_seconds: "Avg ticket",
  table: "Table", sittings: "Sittings", avg_minutes: "Avg minutes", avg_party: "Avg party", revenue: "Revenue",
};

function cell(col: string, v: string | number | null | undefined): string {
  if (v === null || v === undefined || v === "") return "—";
  if (MONEY.has(col)) return formatMoney(Number(v));
  if (SECONDS.has(col)) {
    const s = Math.round(Number(v));
    return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
  }
  if (col === "avg_party") return Number(v).toFixed(1);
  if (col === "type") return v === "void" ? "Void" : "Discount";
  return String(v);
}

const today = () => {
  const d = new Date();
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
};

export function ReportsPage() {
  const api = useAdmin();
  const { header } = useAuth();
  const [name, setName] = useState<string>("daily-sales");
  const [from, setFrom] = useState(today);
  const [to, setTo] = useState(today);
  const [report, setReport] = useState<Report | null>(null);
  const a = useAction();
  const run = () => a.run(async () => setReport(await api.report(name, from, to)));
  const totals =
    report && report.rows.length > 1
      ? Object.fromEntries(report.columns.filter((c) => MONEY.has(c) || ["bills", "qty", "voided_qty", "count", "sittings", "unpaid_bills"].includes(c)).map((c) => [c, report.rows.reduce((s, r) => s + Number(r[c] ?? 0), 0)]))
      : null;

  return (
    <main className="page wide stack">
      <h1>Reports</h1>
      <form
        className="card row"
        onSubmit={(e) => {
          e.preventDefault();
          void run();
        }}
        style={{ alignItems: "flex-end" }}
      >
        <div className="field">
          <label htmlFor="rn">Report</label>
          <select id="rn" value={name} onChange={(e) => { setName(e.target.value); setReport(null); }}>
            {REPORTS.map(([v, l]) => (
              <option key={v} value={v}>
                {l}
              </option>
            ))}
          </select>
        </div>
        <div className="field">
          <label htmlFor="rf">From</label>
          <input id="rf" type="date" value={from} max={to} onChange={(e) => setFrom(e.target.value)} />
        </div>
        <div className="field">
          <label htmlFor="rt">To</label>
          <input id="rt" type="date" value={to} min={from} onChange={(e) => setTo(e.target.value)} />
        </div>
        <div className="field row">
          <button className="btn-primary" type="submit" disabled={a.busy || !from || !to}>
            Show
          </button>
          <button
            type="button"
            disabled={a.busy || !from || !to}
            onClick={() => void a.run(() => downloadFile(`/api/v1/admin/reports/${name}?from=${from}&to=${to}&format=csv`, header(), `${name}_${from}_${to}.csv`))}
          >
            Download CSV
          </button>
        </div>
      </form>
      <p className="small muted">{REPORTS.find(([v]) => v === name)?.[2]}.</p>
      <ErrorAlert error={a.error} />
      {report && (
        <section className="stack" aria-label={`${REPORTS.find(([v]) => v === report.name)?.[1]} report`}>
          <p className="small muted">
            {report.from === report.to ? report.from : `${report.from} to ${report.to}`} · times in {report.timezone}
          </p>
          {report.rows.length === 0 ? (
            <p>Nothing in this period.</p>
          ) : (
            <div className="table-scroll">
              <table className="data">
                <thead>
                  <tr>
                    {report.columns.map((c) => (
                      <th key={c} scope="col" className={MONEY.has(c) || typeof report.rows[0]![c] === "number" ? "num" : ""}>
                        {HEADINGS[c] ?? c}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {report.rows.map((r, i) => (
                    <tr key={i}>
                      {report.columns.map((c) => (
                        <td key={c} className={typeof r[c] === "number" ? "num" : ""}>
                          {cell(c, r[c])}
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
                {totals && report.name !== "prep-times" && report.name !== "voids-discounts" && (
                  <tfoot>
                    <tr>
                      {report.columns.map((c, i) => (
                        <th key={c} scope={i === 0 ? "row" : undefined} className={c in totals ? "num" : ""}>
                          {i === 0 ? "Total" : c in totals ? cell(c, totals[c]) : ""}
                        </th>
                      ))}
                    </tr>
                  </tfoot>
                )}
              </table>
            </div>
          )}
        </section>
      )}
    </main>
  );
}
