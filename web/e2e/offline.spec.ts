import { expect, test, type Page, type WebSocketRoute } from "@playwright/test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { call, newGuest, orderCola, seat, waiterAuth } from "./api";
import type { Seed } from "./global-setup";

// Phase 3 offline and reconnect behaviour (PRD 5.6, K-12, W-05, 10.5).

const seed = (): Seed => JSON.parse(readFileSync(join(import.meta.dirname, ".state", "seed.json"), "utf8"));

/** Lets a test cut the page's live connection (the server stays up) and restore it. */
async function controllableSocket(page: Page) {
  let blocked = false;
  const open = new Set<WebSocketRoute>();
  await page.routeWebSocket(/\/ws(\?|$)/, (ws) => {
    if (blocked) {
      ws.close({ code: 4000, reason: "network down" });
      return;
    }
    ws.connectToServer();
    open.add(ws);
    ws.onClose(() => open.delete(ws));
  });
  return {
    drop: () => {
      blocked = true;
      for (const ws of open) void ws.close({ code: 4000, reason: "network down" });
    },
    restore: () => {
      blocked = false;
    },
  };
}

test("guest: no connection keeps the cart, the retry sends once, and the menu stays viewable offline", async ({ browser }) => {
  const s = seed();
  const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true });
  const page = await ctx.newPage();
  const waiter = await waiterAuth(s.apiWaiterPhone, s.apiWaiterPin);

  await page.goto(`/t/${s.qrT3}`);
  await page.getByRole("button", { name: "Request table" }).click();
  await expect(page.getByText("Waiting for staff")).toBeVisible();
  const floor = await call<{ seat_requests: { id: string; table_number: string }[] }>("GET", "/api/v1/staff/floor", waiter);
  const sr = floor.seat_requests.find((r) => r.table_number === "T3")!;
  const seated = await call<{ session: { id: string; pin: string } }>("POST", `/api/v1/staff/seat-requests/${sr.id}/confirm`, waiter, {});
  await expect(page.getByRole("button", { name: /Cola.*₹90\.00/ })).toBeVisible();

  // Let the service worker take control so the shell and menu are cached (5.6).
  await page.evaluate(async () => void (await navigator.serviceWorker.ready));
  await page.reload();
  await expect.poll(() => page.evaluate(() => navigator.serviceWorker.controller !== null)).toBe(true);
  await expect(page.getByRole("button", { name: /Cola.*₹90\.00/ })).toBeVisible();

  // Offline: Place order says so and keeps the cart; nothing is queued (5.6).
  await page.getByRole("button", { name: /Cola.*₹90\.00/ }).click();
  await page.getByRole("dialog", { name: "Cola" }).getByRole("button", { name: "Add to cart" }).click();
  await page.getByRole("link", { name: /Cart \(1\)/ }).click();
  await ctx.setOffline(true);
  await page.getByRole("button", { name: "Place order" }).click();
  await page.getByRole("button", { name: "No allergies / skip" }).click();
  await expect(page.getByRole("alert").filter({ hasText: "No connection — try again" })).toBeVisible();
  await expect(page.getByRole("link", { name: /Cart \(1\)/ })).toBeVisible();

  // Back online: the same cart goes through once.
  await ctx.setOffline(false);
  await page.getByRole("button", { name: "Place order" }).click();
  for (const d of seated.session.pin) await page.locator(".pinpad").getByRole("button", { name: d, exact: true }).click();
  await expect(page.getByText("Round 1 sent to the kitchen.")).toBeVisible();
  const ss = await call<{ rounds: unknown[] }>("GET", `/api/v1/staff/sessions/${seated.session.id}`, waiter);
  expect(ss.rounds).toHaveLength(1);

  // Fully offline, a reload still shows the app and the saved menu.
  await ctx.setOffline(true);
  await page.goto(`/s/${seated.session.id}`);
  await expect(page.getByRole("button", { name: /Masala Dosa/ })).toBeVisible();
  await expect(page.getByRole("status").filter({ hasText: "No connection — showing the saved menu" })).toBeVisible();
  await ctx.setOffline(false);
  // …and recovers by itself when the network returns.
  await expect(page.getByRole("status").filter({ hasText: "No connection" })).toHaveCount(0, { timeout: 30_000 });
  await ctx.close();
});

test("kitchen display: OFFLINE bar when the connection drops, missed tickets appear on reconnect (K-12)", async ({ browser }) => {
  const s = seed();
  const ctx = await browser.newContext({ viewport: { width: 1366, height: 900 } });
  const kds = await ctx.newPage();
  const net = await controllableSocket(kds);
  await kds.goto("/kds");
  await kds.getByLabel("Device token").fill(s.kdsToken);
  await kds.getByRole("button", { name: "Connect" }).click();
  await expect(kds.getByRole("region", { name: "New" })).toBeVisible();
  await expect(kds.getByText("OFFLINE — orders may be missing")).toHaveCount(0);

  const waiter = await waiterAuth(s.apiWaiterPhone, s.apiWaiterPin);
  const guest = await newGuest(s.qrT4);
  const { sid, pin } = await seat(s.qrT4, guest, waiter);

  // The kitchen's connection drops; an order arrives meanwhile.
  net.drop();
  await ctx.setOffline(true); // the HTTP fallback can't reach the server either
  await expect(kds.getByRole("alert").filter({ hasText: "OFFLINE — orders may be missing" })).toBeVisible();
  await orderCola(guest, sid, pin, "kds-offline-1");

  // Back on line: the bar goes and the missed ticket is there without anyone touching the screen.
  net.restore();
  await ctx.setOffline(false);
  await expect(kds.getByText("OFFLINE — orders may be missing")).toHaveCount(0, { timeout: 30_000 });
  await expect(kds.getByRole("article", { name: "Table T4 round 1" })).toBeVisible();
  await ctx.close();
});

test("waiter: Reconnecting… banner with the data's age while the connection is down (W-05)", async ({ browser }) => {
  const s = seed();
  const ctx = await browser.newContext({ viewport: { width: 1180, height: 820 } });
  const page = await ctx.newPage();
  const net = await controllableSocket(page);
  await page.goto("/waiter");
  await page.getByLabel("Phone").fill(s.waiterPhone);
  await page.getByLabel("6-digit staff PIN").fill(s.waiterPin);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { name: /Needs action/ })).toBeVisible();
  await expect(page.getByText(/Reconnecting/)).toHaveCount(0);

  net.drop();
  await expect(page.getByRole("status").filter({ hasText: /Reconnecting… showing data from .* \(\d+ s ago\)/ })).toBeVisible();
  net.restore();
  await expect(page.getByText(/Reconnecting/)).toHaveCount(0, { timeout: 30_000 });
  await ctx.close();
});

test("guest: a table confirmed while the phone is still connecting opens anyway (no missed event)", async ({ browser }) => {
  const s = seed();
  const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true });
  const page = await ctx.newPage();
  const waiter = await waiterAuth(s.apiWaiterPhone, s.apiWaiterPin);
  // Hold the live connection open but not yet subscribed, as on a slow network.
  let release!: () => void;
  const gate = new Promise<void>((r) => (release = r));
  await page.routeWebSocket(/\/ws(\?|$)/, async (ws) => {
    await gate;
    ws.connectToServer();
  });
  await page.goto(`/t/${s.qrT10}`);
  await page.getByRole("button", { name: "Request table" }).click();
  await expect(page.getByRole("heading", { name: "Waiting for staff to confirm your table" })).toBeVisible();
  // The waiter confirms in that gap: no event can reach the phone for it.
  const fl = await call<{ seat_requests: { id: string; table_number: string }[] }>("GET", "/api/v1/staff/floor", waiter);
  await call("POST", `/api/v1/staff/seat-requests/${fl.seat_requests.find((r) => r.table_number === "T10")!.id}/confirm`, waiter, {});
  release();
  // Once subscribed, the phone reads the request again and opens the table.
  await expect(page).toHaveURL(/\/s\/[0-9a-f-]+$/, { timeout: 5_000 });
  await ctx.close();
});
