import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { call, newGuest, orderCola, seat, waiterAuth } from "./api";
import type { Seed } from "./global-setup";

// Phase 5 (P1) through the real UI: call waiter and request bill (C-42), move and merge tables
// (W-35), discount with manager approval (W-41), split bill paid share by share (W-44).

const seed = (): Seed => JSON.parse(readFileSync(join(import.meta.dirname, ".state", "seed.json"), "utf8"));

test("call waiter, request bill, move, merge, discount and split, end to end", async ({ browser }) => {
  test.setTimeout(120_000);
  const s = seed();
  const waiterToken = await waiterAuth(s.apiWaiterPhone, s.apiWaiterPin);

  // Two occupied tables: a guest phone (in the browser) at T6, another at T8.
  const phoneA = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true });
  const a = await phoneA.newPage();
  await a.goto(`/t/${s.qrT6}`);
  await a.getByRole("button", { name: "Request table" }).click();
  await expect(a.getByRole("heading", { name: "Waiting for staff to confirm your table" })).toBeVisible(); // the request has reached the server
  const floor = await call<{ seat_requests: { id: string; table_number: string }[] }>("GET", "/api/v1/staff/floor", waiterToken);
  const sr = floor.seat_requests.find((r) => r.table_number === "T6")!;
  const seated = await call<{ session: { id: string; pin: string } }>("POST", `/api/v1/staff/seat-requests/${sr.id}/confirm`, waiterToken, {});
  const sidA = seated.session.id;
  await a.getByRole("button", { name: /Cola.*₹90\.00/ }).click();
  await a.getByRole("button", { name: "Add to cart" }).click();
  await a.getByRole("link", { name: /Cart/ }).click();
  await a.getByRole("button", { name: "Place order" }).click();
  await a.getByRole("button", { name: "No allergies / skip" }).click();
  for (const d of seated.session.pin) await a.locator(".pinpad").getByRole("button", { name: d, exact: true }).click();
  await expect(a.getByText("Round 1 sent to the kitchen.")).toBeVisible();

  const phoneB = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true });
  const b = await phoneB.newPage();
  const tokenB = await newGuest(s.qrT8);
  const { sid: sidB, pin: pinB } = await seat(s.qrT8, tokenB, waiterToken);
  await orderCola(tokenB, sidB, pinB, "p1-b1");
  await b.addInitScript(
    ([t, id]) => {
      localStorage.setItem("cronphi.device", JSON.stringify({ token: t, device_id: "", outlet_id: "" }));
      localStorage.setItem("cronphi.session", JSON.stringify({ id, table_number: "T8" }));
    },
    [tokenB.replace("Device ", ""), sidB],
  );
  await b.goto(`/s/${sidB}`);
  await expect(b.getByText("Table T8")).toBeVisible();

  // Waiter tablet.
  const tablet = await browser.newContext({ viewport: { width: 1180, height: 820 } });
  const w = await tablet.newPage();
  await w.goto("/waiter");
  await w.getByLabel("Phone").fill(s.waiterPhone);
  await w.getByLabel("6-digit staff PIN").fill(s.waiterPin);
  await w.getByRole("button", { name: "Sign in" }).click();
  await expect(w.getByRole("heading", { name: /Needs action/ })).toBeVisible();

  // ---- Call waiter (C-42): the guest taps, the floor shows it, the waiter handles it.
  await a.getByRole("button", { name: "Call waiter" }).click();
  await expect(a.getByText("A waiter is on the way")).toBeVisible();
  const call1 = w.getByRole("listitem").filter({ hasText: "T6 · Calling the waiter" });
  await expect(call1).toBeVisible();
  await call1.getByRole("button", { name: "Open table" }).click();
  await expect(w.getByText("The table is calling for a waiter")).toBeVisible();
  await w.getByRole("button", { name: "Done" }).click();
  await expect(a.getByRole("button", { name: "Call waiter" })).toBeVisible();

  // ---- Move T6 → T7 (10.5): the guest's screen follows.
  await w.getByRole("button", { name: "Move table…" }).click();
  await w.getByRole("dialog").getByRole("button", { name: /^T7/ }).click();
  await expect(w.getByRole("heading", { name: "Table T7" })).toBeVisible();
  await expect(a.getByText("Table T7")).toBeVisible();

  // ---- Merge T8 into T7 (W-35): one bill; T8's phone follows to the merged table.
  await w.getByRole("button", { name: "Merge another table in…" }).click();
  await w.getByRole("dialog").getByRole("button", { name: /^T8/ }).click();
  await expect(w.locator(".card").filter({ hasText: "Round 2" })).toBeVisible();
  await expect(b).toHaveURL(new RegExp(`/s/${sidA}$`));
  await expect(b.getByText("Table T7")).toBeVisible();

  // ---- Request bill (C-42): ordering pauses for guests; the waiter sees it and can resume.
  await a.getByRole("link", { name: "Bill" }).click();
  await a.getByRole("button", { name: "Request bill" }).click();
  await a.getByRole("dialog").getByRole("button", { name: "Request bill" }).click();
  await expect(a.getByText("Bill requested: your waiter will bring it.")).toBeVisible();
  await expect(w.getByText("The table asked for the bill")).toBeVisible();
  await expect(w.getByText("anything more the guests order waits for your approval")).toBeVisible();

  // ---- Discount (W-41): 10% with the manager's PIN on the waiter's device.
  await w.getByRole("button", { name: "Discount…" }).click();
  const dd = w.getByRole("dialog", { name: "Add a discount" });
  await dd.getByLabel("Percent off").fill("10");
  await dd.getByLabel("Reason (required)").fill("Regulars");
  await dd.getByLabel("Manager", { exact: true }).selectOption({ label: "Meera" });
  await dd.getByLabel("Manager’s 6-digit PIN").fill(s.managerPin);
  await dd.getByRole("button", { name: "Apply discount" }).click();
  await expect(w.getByText("Discount (Regulars)")).toBeVisible();
  // Colas 90 + 90 = 180 → −18 = 162 → +18% 29.16 = 191.16 → ₹191.00 (also live on the guest's bill).
  await expect(w.locator(".grand").last()).toHaveText("₹191.00");
  await expect(a.locator(".grand").last()).toHaveText("₹191.00");

  // ---- Split equally in two (W-44); each share recorded as its own payment; then close.
  await w.getByRole("button", { name: "Split bill…" }).click();
  const split = w.getByRole("dialog", { name: "Split the bill" });
  await expect(split.getByText("Share 1 of 2")).toBeVisible();
  await expect(split.getByText("₹95.50")).toHaveCount(2);
  await split.getByRole("button", { name: "Record this share" }).first().click();
  const pay = w.getByRole("dialog", { name: "Record payment" });
  await expect(pay.getByLabel("Amount (₹)")).toHaveValue("95.50");
  await expect(pay.getByLabel(/Reference/)).toHaveValue("Share 1 of 2");
  await pay.getByRole("button", { name: "Record ₹95.50" }).click();
  await expect(pay).toHaveCount(0);
  // The plan stays on the table screen; share 1 is ticked off, share 2 is next.
  const plan = w.getByRole("region", { name: "Split shares" });
  await expect(plan.getByText("Paid")).toHaveCount(1);
  await plan.getByRole("button", { name: "Record share 2 of 2" }).click();
  await w.getByRole("dialog", { name: "Record payment" }).getByRole("button", { name: "Record ₹95.50" }).click();
  await w.getByRole("button", { name: "Close bill" }).click();
  await w.getByRole("dialog", { name: "Close the bill?" }).getByRole("button", { name: "Close bill" }).click();
  await expect(w.getByRole("dialog", { name: "Bill closed" })).toBeVisible();

  // Both phones end on the thank-you screen with the one merged bill.
  await expect(a.getByRole("heading", { name: "Thank you!" })).toBeVisible();
  await expect(b.getByRole("heading", { name: "Thank you!" })).toBeVisible();

  await phoneA.close();
  await phoneB.close();
  await tablet.close();
});
