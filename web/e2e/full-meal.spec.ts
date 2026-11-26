import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import type { Seed } from "./global-setup";

// Phase 2 exit criterion through the real UI: "Full meal from QR scan to paid bill with add-ons" —
// a guest phone, a waiter tablet and the kitchen display, all live.

const seed = (): Seed => JSON.parse(readFileSync(join(import.meta.dirname, ".state", "seed.json"), "utf8"));

function financialYear(d = new Date()): string {
  const ist = new Date(d.getTime() + 330 * 60_000); // outlet time zone is Asia/Kolkata
  const y = ist.getUTCMonth() < 3 ? ist.getUTCFullYear() - 1 : ist.getUTCFullYear();
  return `${y}-${String((y + 1) % 100).padStart(2, "0")}`;
}

async function enterPIN(page: Page, pin: string) {
  for (const d of pin) await page.locator(".pinpad").getByRole("button", { name: d, exact: true }).click();
}

test("full meal: QR scan → order → add-on → kitchen → serve → pay → close → final bill", async ({ browser }) => {
  const s = seed();
  const phone = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, acceptDownloads: true });
  const tablet = await browser.newContext({ viewport: { width: 1180, height: 820 } });
  const kitchen = await browser.newContext({ viewport: { width: 1366, height: 900 } });
  const guest = await phone.newPage();
  const waiter = await tablet.newPage();
  const kds = await kitchen.newPage();

  // Kitchen screen: set up once with its device token (section 2).
  await kds.goto("/kds");
  await kds.getByLabel("Device token").fill(s.kdsToken);
  await kds.getByRole("button", { name: "Connect" }).click();
  await expect(kds.getByRole("region", { name: "New" })).toBeVisible();

  // Guest at T2 requests the table; the waiter confirms and reads out the PIN.
  await guest.goto(`/t/${s.qrT2}`);
  await guest.getByRole("button", { name: "Request table" }).click();
  await waiter.goto("/waiter");
  await waiter.getByLabel("Phone").fill(s.waiterPhone);
  await waiter.getByLabel("6-digit staff PIN").fill(s.waiterPin);
  await waiter.getByRole("button", { name: "Sign in" }).click();
  await expect(waiter.getByText("Kitchen screen offline")).toHaveCount(0); // the KDS is checking in (10.5)
  await waiter.getByRole("listitem").filter({ hasText: "Seat request · T2" }).getByRole("button", { name: "Confirm" }).click();
  const seated = waiter.getByRole("dialog", { name: "Table T2 seated" });
  const pin = (await seated.locator(".pin-big").innerText()).trim();

  // Round 1: Large dosa + cola, with an allergy.
  await guest.getByRole("button", { name: /Masala Dosa/ }).click();
  await guest.getByRole("radio", { name: /Large/ }).check();
  await guest.getByRole("button", { name: "Add to cart" }).click();
  await guest.getByRole("button", { name: /Cola.*₹90\.00/ }).click();
  await guest.getByRole("dialog", { name: "Cola" }).getByRole("button", { name: "Add to cart" }).click();
  await guest.getByRole("link", { name: /Cart/ }).click();
  await guest.getByRole("button", { name: "Place order" }).click();
  await guest.getByLabel("Does anyone at the table have food allergies?").fill("peanuts");
  await guest.getByRole("button", { name: "Save and continue" }).click();
  await enterPIN(guest, pin);
  await expect(guest.getByText("Round 1 sent to the kitchen.")).toBeVisible();

  // Kitchen: the ticket arrives live in New with the allergy band; Start waits for the acknowledgement (K-01..K-03).
  const t1 = kds.getByRole("article", { name: "Table T2 round 1" });
  await expect(kds.getByRole("region", { name: "New" }).getByRole("article", { name: "Table T2 round 1" })).toBeVisible();
  await expect(t1.getByRole("alert")).toContainText("ALLERGY: peanuts");
  await expect(t1.getByRole("button", { name: "Start all" })).toBeDisabled();
  await t1.getByRole("button", { name: "Acknowledge allergy" }).click();
  await t1.getByRole("button", { name: "Start all" }).click();
  await expect(kds.getByRole("region", { name: "Preparing" }).getByRole("article", { name: "Table T2 round 1" })).toBeVisible();
  await expect(guest.getByText("Preparing").first()).toBeVisible(); // live on the guest's phone
  await t1.getByRole("button", { name: "Done all" }).click();
  await expect(kds.getByRole("region", { name: "Done (last 10 min)" }).getByRole("article", { name: "Table T2 round 1" })).toBeVisible();

  // Waiter: "Food ready to serve" → table → Serve all ready (W-03, W-31).
  await seated.getByRole("button", { name: "Open table" }).click();
  await expect(waiter.getByText("2 items ready to serve")).toBeVisible();
  await waiter.getByRole("button", { name: "Serve all ready" }).click();
  await expect(waiter.getByText("ready to serve")).toHaveCount(0);

  // Add-on round from the verified phone: straight to the kitchen as ADD-ON (C-34, K-06).
  await guest.getByRole("link", { name: "Menu" }).click();
  await guest.getByRole("button", { name: /Cola.*₹90\.00/ }).click();
  await guest.getByRole("dialog", { name: "Cola" }).getByRole("button", { name: "Add to cart" }).click();
  await guest.getByRole("link", { name: /Cart/ }).click();
  await guest.getByRole("button", { name: "Place order" }).click();
  await expect(guest.getByText("Round 2 sent to the kitchen.")).toBeVisible();
  const t2 = kds.getByRole("article", { name: "Table T2 round 2" });
  await expect(t2).toContainText("ADD-ON");
  await expect(t2).toContainText("follows Round 1");
  await t2.getByRole("button", { name: "Acknowledge allergy" }).click();
  await t2.getByRole("button", { name: "Done all" }).click();
  await expect(waiter.getByText("1 item ready to serve")).toBeVisible();
  await waiter.getByRole("button", { name: "Serve all ready" }).click();
  await guest.getByRole("link", { name: "My orders" }).click();
  await expect(guest.locator(".card").filter({ hasText: "Round 2" }).getByText("Served")).toBeVisible();

  // Bill: 230 + 90 + 90 = 410; food 5% = 11.50; drinks 18% of 180 = 32.40 → 453.90 → ₹454.00.
  await expect(waiter.locator(".grand").last()).toHaveText("₹454.00");

  // Payments: part cash, rest UPI (W-42).
  await waiter.getByRole("button", { name: "Record payment" }).click();
  let pay = waiter.getByRole("dialog", { name: "Record payment" });
  await pay.getByLabel("Amount (₹)").fill("200");
  await expect(pay.getByText("Partial payment: ₹254.00 will remain.")).toBeVisible();
  await pay.getByRole("button", { name: "Record ₹200.00" }).click();
  await expect(pay).toHaveCount(0);
  await expect(waiter.locator(".card li").filter({ hasText: /^CASH ·/ })).toContainText("₹200.00");
  await waiter.getByRole("button", { name: "Record payment" }).click();
  pay = waiter.getByRole("dialog", { name: "Record payment" });
  await expect(pay.getByLabel("Amount (₹)")).toHaveValue("254.00");
  await pay.getByRole("radio", { name: "UPI" }).click();
  await pay.getByLabel(/Reference/).fill("UPI-77");
  await pay.getByRole("button", { name: "Record ₹254.00" }).click();
  await expect(pay).toHaveCount(0);
  await expect(waiter.getByText("UPI · UPI-77", { exact: false })).toBeVisible();

  // Close (W-43): bill number, table back to Empty.
  await waiter.getByRole("button", { name: "Close bill" }).click();
  await waiter.getByRole("dialog", { name: "Close the bill?" }).getByRole("button", { name: "Close bill" }).click();
  // Gapless numbering per financial year: "<FY>/<6 digits>" (other tests in this run close bills too).
  const closed = waiter.getByRole("dialog", { name: "Bill closed" });
  await expect(closed).toContainText(new RegExp(`${financialYear()}/\\d{6}`));
  const number = new RegExp(`${financialYear()}/\\d{6}`).exec(await closed.innerText())![0];
  await waiter.getByRole("link", { name: "Back to the floor" }).click();
  await expect(waiter.getByRole("button", { name: /^T2\s*Empty/ })).toBeVisible();

  // The guest's phone shows the final bill and can download it (C-43).
  await expect(guest.getByRole("heading", { name: "Thank you!" })).toBeVisible();
  await expect(guest.getByRole("heading", { name: `Bill ${number}` })).toBeVisible();
  await expect(guest.locator(".grand").last()).toHaveText("₹454.00");
  const [download] = await Promise.all([guest.waitForEvent("download"), guest.getByRole("button", { name: "Download bill (PDF)" }).click()]);
  expect(download.suggestedFilename()).toBe(`bill-${number.replace("/", "-")}.pdf`);
  // Local data for the closed table is cleared: reopening the app starts fresh.
  await guest.getByRole("link", { name: "Done" }).click();
  await expect(guest.getByRole("heading", { name: "Choose your table" })).toBeVisible();

  await phone.close();
  await tablet.close();
  await kitchen.close();
});
