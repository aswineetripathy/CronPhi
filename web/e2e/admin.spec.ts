import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { call, newGuest, waiterAuth } from "./api";
import type { Seed } from "./global-setup";
import { totp } from "./totp";

// Admin console through the real UI: sign in with 2FA, then menu (A-01), tables and QR codes
// (A-03), staff (A-04), devices (A-05), settings (A-06), reports (A-07) and training. Each change is
// checked where it takes effect (the guest menu, a waiter sign-in, a kitchen screen token), and
// every screen and dialog goes through the accessibility audit. Everything it creates it removes.

const seed = (): Seed => JSON.parse(readFileSync(join(import.meta.dirname, ".state", "seed.json"), "utf8"));
const TAGS = ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"];
const failures: string[] = [];

async function audit(page: Page, screen: string) {
  const r = await new AxeBuilder({ page }).withTags(TAGS).analyze();
  for (const v of r.violations) {
    if (v.impact !== "serious" && v.impact !== "critical") continue;
    failures.push(`${screen}: [${v.impact}] ${v.id} — ${v.help}\n` + v.nodes.slice(0, 3).map((n) => `    ${n.target.join(" ")}`).join("\n"));
  }
}

type GuestMenu = { categories: { name: string; items: { name: string; price: number; available: boolean; modifier_groups: { name: string; max: number; modifiers: { name: string; price_delta: number }[] }[] }[] }[] };

async function download(page: Page, click: () => Promise<void>) {
  const [dl] = await Promise.all([page.waitForEvent("download"), click()]);
  return { name: dl.suggestedFilename(), bytes: readFileSync((await dl.path())!) };
}

test("admin console: sign in with 2FA, then menu, tables, staff, devices, settings, reports and training", async ({ browser }) => {
  test.setTimeout(150_000);
  const s = seed();
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 860 }, acceptDownloads: true });
  const p = await ctx.newPage();

  // ---- Sign in: email, password and authenticator code; a waiter's link is refused.
  await p.goto("/admin");
  await expect(p.getByRole("heading", { name: "Admin sign in" })).toBeVisible();
  await audit(p, "admin: sign in");
  await p.getByLabel("Email").fill(s.consoleEmail);
  await p.getByLabel("Password").fill(s.consolePassword);
  await p.getByLabel("Authenticator code").fill(totp(s.consoleSecret));
  await p.getByRole("button", { name: "Sign in" }).click();
  await expect(p.getByRole("heading", { name: "Menu", exact: true })).toBeVisible();
  await expect(p).toHaveURL(/\/admin\/menu$/);
  // A reload keeps the admin signed in (the refresh cookie keeps the second factor).
  await p.reload();
  await expect(p.getByRole("heading", { name: "Menu", exact: true })).toBeVisible();
  await audit(p, "admin: menu");

  // ---- Menu (A-01): a category, a dish with an option group, 86 and back, then remove them.
  await p.getByRole("button", { name: "Add category" }).click();
  const cd = p.getByRole("dialog", { name: "Add category" });
  await cd.getByLabel("Name").fill("Desserts e2e");
  await audit(p, "admin: category dialog");
  await cd.getByRole("button", { name: "Add category" }).click();
  const cat = p.getByRole("region", { name: "Desserts e2e" });
  await expect(cat.getByText("No dishes.")).toBeVisible();

  await cat.getByRole("button", { name: "Add dish to Desserts e2e" }).click();
  const id = p.getByRole("dialog", { name: "Add dish" });
  await id.getByLabel("Name").fill("Gulab Jamun");
  await id.getByLabel("Price (₹, before tax)").fill("120");
  await id.getByLabel("Tax class").selectOption({ label: "Food (5%)" });
  await id.getByLabel("Target prep time (minutes)").fill("5");
  await audit(p, "admin: dish dialog");
  await id.getByRole("button", { name: "Add dish" }).click();
  const row = cat.getByRole("row", { name: /Gulab Jamun/ });
  await expect(row).toContainText("₹120.00");
  await expect(row).toContainText("5 min");

  await row.getByRole("button", { name: "Edit Gulab Jamun" }).click();
  const ed = p.getByRole("dialog", { name: "Edit Gulab Jamun" });
  await ed.getByLabel("New option group").fill("Toppings");
  await ed.getByLabel("At most").fill("2");
  await ed.getByRole("button", { name: "Add option group" }).click();
  await ed.getByLabel("New option in Toppings").fill("Rabri");
  await ed.getByLabel("Price change (₹)").fill("40");
  await ed.getByRole("button", { name: "Add option", exact: true }).click();
  await expect(ed.getByText("+₹40.00")).toBeVisible();
  await audit(p, "admin: dish options");
  await p.keyboard.press("Escape");
  await expect(row.getByRole("cell", { name: "1", exact: true })).toBeVisible();

  // Guests see it straight away, with its option.
  const guest = await newGuest(s.qrT1);
  const find = async () => (await call<GuestMenu>("GET", "/api/v1/menu", guest)).categories.flatMap((c) => c.items).find((i) => i.name === "Gulab Jamun");
  const gj = await find();
  expect(gj?.price).toBe(12000);
  expect(gj?.modifier_groups[0]).toMatchObject({ name: "Toppings", max: 2, modifiers: [{ name: "Rabri", price_delta: 4000 }] });

  await row.getByLabel("Gulab Jamun available").uncheck();
  await expect(row).toContainText("86’d");
  // The toggle shows 86'd as soon as it is clicked, before the server has saved it.
  await expect(row.getByLabel("Gulab Jamun available")).toBeEnabled();
  await expect.poll(async () => (await find())?.available).toBe(false);

  await row.getByRole("button", { name: "Delete Gulab Jamun" }).click();
  await p.getByRole("dialog", { name: "Delete Gulab Jamun?" }).getByRole("button", { name: "Delete" }).click();
  await expect(row).toHaveCount(0);
  await cat.getByRole("button", { name: "Delete category Desserts e2e" }).click();
  await p.getByRole("dialog", { name: "Delete category Desserts e2e?" }).getByRole("button", { name: "Delete" }).click();
  await expect(cat).toHaveCount(0);
  expect(await find()).toBeUndefined();

  // ---- Tables and QR codes (A-03).
  await p.getByRole("link", { name: "Tables & QR" }).click();
  await expect(p.getByRole("heading", { name: "Tables & QR codes" })).toBeVisible();
  await audit(p, "admin: tables");
  await p.getByLabel("New area name").fill("Patio e2e");
  await p.getByRole("button", { name: "Add area" }).click();
  const patio = p.getByRole("region", { name: "Patio e2e", exact: true });
  await expect(patio.getByText("No tables in this area.")).toBeVisible();
  await p.getByRole("button", { name: "Add table" }).click();
  const td = p.getByRole("dialog", { name: "Add table" });
  await td.getByLabel("Table number or name").fill("P1");
  await td.getByLabel("Area").selectOption({ label: "Patio e2e" });
  await td.getByLabel("Seats").fill("2");
  await audit(p, "admin: table dialog");
  await td.getByRole("button", { name: "Add table" }).click();
  const p1 = patio.getByRole("row", { name: /P1/ });
  await expect(p1).toContainText("Empty");

  const png = await download(p, () => p1.getByRole("button", { name: "QR image for P1" }).click());
  expect(png.name).toBe("table-P1.png");
  expect(png.bytes.subarray(1, 4).toString()).toBe("PNG");
  const pdf = await download(p, () => p.getByRole("button", { name: "Download QR cards (PDF)" }).click());
  expect(pdf.name).toBe("table-qr-cards.pdf");
  expect(pdf.bytes.subarray(0, 5).toString()).toBe("%PDF-");

  // A new QR code replaces the old one: the old link stops working.
  const oldURL = (await p1.locator("code").innerText()).trim();
  const oldCode = oldURL.split("/t/")[1]!;
  await newGuest(oldCode); // works before
  await p1.getByRole("button", { name: "New QR for P1" }).click();
  await p.getByRole("dialog", { name: "New QR code for P1?" }).getByRole("button", { name: "Make a new QR code" }).click();
  await expect(p1.locator("code")).not.toHaveText(oldURL);
  await expect(newGuest(oldCode)).rejects.toThrow(/404|410/);
  await newGuest((await p1.locator("code").innerText()).trim().split("/t/")[1]!);

  await p1.getByRole("button", { name: "Delete P1" }).click();
  await p.getByRole("dialog", { name: "Delete table P1?" }).getByRole("button", { name: "Delete" }).click();
  await expect(patio.getByText("No tables in this area.")).toBeVisible();
  await p.getByRole("button", { name: "Delete area Patio e2e" }).click();
  await expect(patio).toHaveCount(0);

  // ---- Staff (A-04): the PIN is shown once and works; deactivating signs them out for good.
  await p.getByRole("link", { name: "Staff" }).click();
  await expect(p.getByRole("heading", { name: "Staff", exact: true })).toBeVisible();
  await audit(p, "admin: staff");
  await p.getByRole("button", { name: "Add staff" }).click();
  const sd = p.getByRole("dialog", { name: "Add staff" });
  await sd.getByLabel("Name").fill("Ravi e2e");
  await sd.getByLabel("Phone").fill("+919800000077");
  await audit(p, "admin: staff dialog");
  await sd.getByRole("button", { name: "Add staff" }).click();
  const secrets = p.getByRole("dialog", { name: "Sign-in details for Ravi e2e" });
  const pin = (await secrets.getByTestId("secret-Staff PIN").innerText()).trim();
  expect(pin).toMatch(/^\d{6}$/);
  await audit(p, "admin: one-time secrets");
  await secrets.getByRole("button", { name: "Done", exact: true }).click();
  await waiterAuth("+919800000077", pin);

  await p.getByRole("row", { name: /Ravi e2e/ }).getByRole("button", { name: "Edit Ravi e2e" }).click();
  const se = p.getByRole("dialog", { name: "Edit Ravi e2e" });
  await se.getByLabel(/^Active/).uncheck();
  await se.getByRole("button", { name: "Save" }).click();
  await expect(p.getByRole("row", { name: /Ravi e2e/ })).toContainText("Deactivated");
  await expect(waiterAuth("+919800000077", pin)).rejects.toThrow(/401/);

  // ---- Devices (A-05): a kitchen screen token is shown once, works, and stops when revoked.
  await p.getByRole("link", { name: "Devices" }).click();
  await audit(p, "admin: devices");
  await p.getByRole("button", { name: "Register device" }).click();
  const dd = p.getByRole("dialog", { name: "Register device" });
  await dd.getByLabel("Name").fill("Grill e2e");
  await dd.getByRole("button", { name: "Register" }).click();
  const tok = p.getByRole("dialog", { name: "Token for Grill e2e" });
  const token = (await tok.getByTestId("secret-Device token").innerText()).trim();
  await tok.getByRole("button", { name: "Done", exact: true }).click();
  await call("GET", "/api/v1/kds/tickets", `Device ${token}`);
  await p.getByRole("row", { name: /Grill e2e/ }).getByRole("button", { name: "Revoke Grill e2e" }).click();
  await p.getByRole("dialog", { name: "Revoke Grill e2e?" }).getByRole("button", { name: "Revoke" }).click();
  await expect(p.getByRole("row", { name: /Grill e2e/ })).toHaveCount(0);
  await expect(call("GET", "/api/v1/kds/tickets", `Device ${token}`)).rejects.toThrow(/401/);

  // ---- Settings (A-06): saved, still there after a reload; then put back.
  await p.getByRole("link", { name: "Settings" }).click();
  const closing = p.getByLabel("Closing time");
  await expect(closing).not.toHaveValue("");
  await audit(p, "admin: settings");
  const was = await closing.inputValue();
  await closing.fill("23:30");
  await p.getByRole("button", { name: "Save settings" }).click();
  await expect(p.getByText("Settings saved.")).toBeVisible();
  await p.reload();
  await expect(p.getByLabel("Closing time")).toHaveValue("23:30");
  await p.getByLabel("Closing time").fill(was);
  await p.getByRole("button", { name: "Save settings" }).click();
  await expect(p.getByText("Settings saved.")).toBeVisible();

  // ---- Reports (A-07): on screen and as CSV.
  await p.getByRole("link", { name: "Reports" }).click();
  await p.getByRole("button", { name: "Show" }).click();
  await expect(p.getByRole("region", { name: "Daily sales report" })).toBeVisible();
  await audit(p, "admin: reports");
  const csv = await download(p, () => p.getByRole("button", { name: "Download CSV" }).click());
  expect(csv.name).toMatch(/^daily-sales_\d{4}-\d{2}-\d{2}_\d{4}-\d{2}-\d{2}\.csv$/);
  expect(csv.bytes.toString().split("\n")[0]).toBe("day,bills,subtotal,discounts,tax,round_off,total,paid,cash,card,upi,other,unpaid_bills,unpaid_amount");
  await p.getByLabel("Report", { exact: true }).selectOption({ label: "Item sales" });
  await p.getByRole("button", { name: "Show" }).click();
  await expect(p.getByRole("region", { name: "Item sales report" })).toBeVisible();

  // ---- Training.
  await p.getByRole("link", { name: "Training" }).click();
  await expect(p.getByRole("heading", { name: "Training mode" })).toBeVisible();
  await expect(p.getByRole("button", { name: /(Set up|Reset) training mode/ })).toBeVisible();
  await audit(p, "admin: training");

  // Signing out ends the session.
  await p.getByRole("button", { name: "Sign out" }).click();
  await expect(p.getByRole("heading", { name: "Admin sign in" })).toBeVisible();
  await p.reload();
  await expect(p.getByRole("heading", { name: "Admin sign in" })).toBeVisible();

  await ctx.close();
  expect(failures, failures.join("\n")).toEqual([]);
});

test("staff without the admin role can't use the admin console, even when signed in", async ({ browser }) => {
  const s = seed();
  const ctx = await browser.newContext();
  const p = await ctx.newPage();
  // A manager signs in on the waiter app (same refresh cookie), then opens /admin.
  await p.goto("/waiter");
  await p.getByLabel("Phone").fill("+919800000010");
  await p.getByLabel("6-digit staff PIN").fill(s.managerPin);
  await p.getByRole("button", { name: "Sign in" }).click();
  await expect(p.getByRole("heading", { name: /Needs action/ })).toBeVisible();
  await p.goto("/admin");
  await expect(p.getByRole("alert")).toHaveText("This account isn’t an admin. Ask the owner for access.");
  await expect(p.getByRole("navigation", { name: "Admin" })).toHaveCount(0);
  await ctx.close();
});
