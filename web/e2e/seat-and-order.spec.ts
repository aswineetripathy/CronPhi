import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import type { Seed } from "./global-setup";

// Phase 1 exit criterion through the real UI: "A guest can be seated and place a confirmed order
// end to end" — a guest phone and a waiter tablet, live updates between them.

const seed = (): Seed => JSON.parse(readFileSync(join(import.meta.dirname, ".state", "seed.json"), "utf8"));

async function waiterLogin(page: Page, s: Seed) {
  await page.goto("/waiter");
  await page.getByLabel("Phone").fill(s.waiterPhone);
  await page.getByLabel("6-digit staff PIN").fill(s.waiterPin);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { name: /Needs action/ })).toBeVisible();
}

async function enterPIN(page: Page, pin: string) {
  for (const d of pin) await page.locator(".pinpad").getByRole("button", { name: d, exact: true }).click();
}

test("guest is seated and places a confirmed order; add-ons and 86 flow live", async ({ browser }) => {
  const s = seed();
  const phone = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });
  const tablet = await browser.newContext({ viewport: { width: 1180, height: 820 } });
  const guest = await phone.newPage();
  const waiter = await tablet.newPage();

  // Guest scans T1's QR code and requests the table (C-01, C-03).
  await guest.goto(`/t/${s.qrT1}`);
  await expect(guest.getByRole("heading", { name: "Table T1" })).toBeVisible();
  await guest.getByRole("button", { name: "More people" }).click(); // 3
  await guest.getByLabel("Your name (optional)").fill("Asha");
  await guest.getByRole("button", { name: "Request table" }).click();
  await expect(guest.getByRole("heading", { name: "Waiting for staff to confirm your table" })).toBeVisible();

  // Waiter sees it in "Needs action" and confirms; the PIN is shown in large digits (W-10, W-11, W-20).
  await waiterLogin(waiter, s);
  const row = waiter.getByRole("listitem").filter({ hasText: "Seat request · T1" });
  await expect(row).toContainText("3 people · Asha");
  await row.getByRole("button", { name: "Confirm" }).click();
  const dialog = waiter.getByRole("dialog", { name: "Table T1 seated" });
  const pin = (await dialog.locator(".pin-big").innerText()).trim();
  expect(pin).toMatch(/^\d{4}$/);

  // The guest's screen moves to the menu by itself (C-04).
  await expect(guest.getByRole("button", { name: /Masala Dosa.*₹180\.00/ })).toBeVisible();
  await expect(guest.getByText("PIN needed at your first order")).toBeVisible();

  // Item detail: required size, a note, quantity (C-12).
  await guest.getByRole("button", { name: /Masala Dosa/ }).click();
  const chooser = guest.getByRole("dialog", { name: "Masala Dosa" });
  await chooser.getByRole("button", { name: "Add to cart" }).click();
  await expect(chooser.getByRole("alert")).toHaveText("Choose a size");
  await chooser.getByRole("radio", { name: /Large/ }).check();
  await chooser.getByLabel("Note for the kitchen").fill("less oil");
  await chooser.getByRole("button", { name: "Add to cart" }).click();
  await expect(guest.getByText("Added Masala Dosa to your cart")).toBeVisible();

  // Cart: server-priced line and subtotal, without tax (C-15).
  await guest.getByRole("link", { name: /Cart \(1\)/ }).click();
  await expect(guest.getByText("₹230.00").first()).toBeVisible();
  await expect(guest.getByText("Taxes are added on the bill")).toBeVisible();

  // The cart survives a reload (C-14, IndexedDB).
  await guest.reload();
  await expect(guest.getByRole("link", { name: /Cart \(1\)/ })).toBeVisible();

  // Place order → allergy question → PIN pad (C-20, C-23, C-31).
  await guest.getByRole("button", { name: "Place order" }).click();
  const allergy = guest.getByRole("dialog", { name: "Food allergies" });
  await expect(allergy.getByText("Please also tell your waiter about severe allergies.")).toBeVisible();
  await allergy.getByLabel("Does anyone at the table have food allergies?").fill("peanuts, shellfish");
  await allergy.getByRole("button", { name: "Save and continue" }).click();
  const pad = guest.getByRole("dialog", { name: "Enter the table PIN" });
  await expect(pad.getByText("Ask your waiter for the table PIN.")).toBeVisible();

  // Wrong PIN shows attempts left (C-32); the right one confirms the order.
  const wrong = String((Number(pin) + 1) % 10000).padStart(4, "0");
  await enterPIN(guest, wrong);
  await expect(pad.getByRole("alert")).toContainText("4 attempts left");
  await enterPIN(guest, pin);
  await expect(guest.getByText("Round 1 sent to the kitchen.")).toBeVisible();
  const round1 = guest.locator(".card").filter({ hasText: "Round 1" });
  await expect(round1).toContainText("Masala Dosa");
  await expect(round1).toContainText("Large");
  await expect(round1).toContainText("“less oil”");
  await expect(round1.getByText("Sent")).toBeVisible();

  // Waiter's table screen: allergy banner, the round, the bill (W-30, W-40).
  await dialog.getByRole("button", { name: "Open table" }).click();
  await expect(waiter.getByRole("heading", { name: "Table T1" })).toBeVisible();
  await expect(waiter.getByRole("alert").filter({ hasText: "ALLERGIES: peanuts, shellfish" })).toBeVisible();
  await expect(waiter.locator(".card").filter({ hasText: "Round 1" })).toContainText("Masala Dosa");
  await expect(waiter.getByText("1 verified")).toBeVisible();

  // Add-on round from the verified phone: no PIN this time (C-34, B-03).
  await guest.getByRole("link", { name: "Menu" }).click();
  await guest.getByRole("button", { name: /Cola.*₹90\.00/ }).click();
  await guest.getByRole("dialog", { name: "Cola" }).getByRole("button", { name: "Add to cart" }).click();
  await guest.getByRole("link", { name: /Cart/ }).click();
  await guest.getByRole("button", { name: "Place order" }).click();
  await expect(guest.getByText("Round 2 sent to the kitchen.")).toBeVisible();
  await expect(guest.locator(".card").filter({ hasText: "Round 2" })).toContainText("ADD-ON");

  // Running bill: 230 + 90 = 320; 5% of 230 = 11.50; 18% of 90 = 16.20 → 347.70 → ₹348.00 (C-41, 8.1).
  await guest.getByRole("link", { name: "Bill" }).click();
  await expect(guest.getByText("₹348.00")).toBeVisible();
  await expect(guest.getByText("Round-off")).toBeVisible();
  await expect(waiter.locator(".card").filter({ hasText: "Round 2" })).toContainText("Cola"); // live on the waiter screen
  await expect(waiter.getByText("₹348.00")).toBeVisible();

  // The waiter 86s Cola; the guest's menu greys it out live (W-34, C-11).
  await waiter.getByRole("link", { name: "Menu" }).click();
  await waiter.getByRole("button", { name: "86 it — Cola" }).click();
  await expect(waiter.getByText("86'd (not available)")).toBeVisible();
  await guest.getByRole("link", { name: "Menu" }).click();
  await expect(guest.getByRole("button", { name: /Cola.*₹90\.00.*Not available/ })).toBeDisabled();

  // The PIN never appears on the guest's phone.
  expect(await guest.content()).not.toContain(`>${pin}<`);

  await phone.close();
  await tablet.close();
});

test("a second phone joins the table and must enter the PIN", async ({ browser }) => {
  const s = seed();
  const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true });
  const page = await ctx.newPage();
  await page.goto(`/t/${s.qrT1}`);
  await expect(page.getByText("This table is already ordering.")).toBeVisible();
  await page.getByRole("button", { name: "Join this table" }).click();
  await expect(page.getByRole("button", { name: /Masala Dosa/ })).toBeVisible();
  await page.getByRole("link", { name: "My orders" }).click();
  await expect(page.getByText("The table’s orders appear here once you’ve entered the table PIN.")).toBeVisible();
  await ctx.close();
});

test("tapping a table whose guest is waiting offers their request, and confirming it opens their menu", async ({ browser }) => {
  const s = seed();
  const phone = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true });
  const guest = await phone.newPage();
  await guest.goto(`/t/${s.qrT11}`);
  await guest.getByRole("button", { name: "Request table" }).click();
  await expect(guest.getByRole("heading", { name: "Waiting for staff to confirm your table" })).toBeVisible();

  const tablet = await browser.newContext({ viewport: { width: 1180, height: 820 } });
  const w = await tablet.newPage();
  await w.goto("/waiter");
  await w.getByLabel("Phone").fill("+919800000010"); // the manager: keeps the waiter account under its login limit
  await w.getByLabel("6-digit staff PIN").fill(s.managerPin);
  await w.getByRole("button", { name: "Sign in" }).click();
  // The waiter taps the table tile rather than the Needs-action entry.
  await w.locator(".grid-tables .tile", { hasText: "T11" }).click();
  const dialog = w.getByRole("dialog", { name: "Table T11 · Empty" });
  await expect(dialog.getByRole("region", { name: "Seat request from a phone at T11" })).toContainText("2 people");
  await expect(dialog.getByRole("button", { name: /Seat .* and open the table/ })).toHaveCount(0); // no walk-in while a guest waits
  await dialog.getByRole("button", { name: "Confirm their request" }).click();
  await expect(w.getByRole("dialog", { name: "Table T11 seated" })).toBeVisible();
  // The guest's phone leaves the waiting screen for the menu.
  await expect(guest).toHaveURL(/\/s\/[0-9a-f-]+$/);
  await expect(guest.getByRole("button", { name: /Masala Dosa/ })).toBeVisible();
  await phone.close();
  await tablet.close();
});
