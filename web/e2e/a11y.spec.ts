import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { waiterAuth, call } from "./api";
import type { Seed } from "./global-setup";

// Accessibility audit (PRD 10.3: WCAG 2.2 AA for the PWA; staff screens usable with wet or gloved
// hands). axe-core checks every screen of all three apps in a real browser; any serious or critical
// violation fails the test with the rule, the elements and how to fix them.

const seed = (): Seed => JSON.parse(readFileSync(join(import.meta.dirname, ".state", "seed.json"), "utf8"));
const TAGS = ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"];

const failures: string[] = [];

async function audit(page: Page, screen: string) {
  // Let animations (e.g. the KDS new-ticket flash) settle so contrast is measured on the real colours.
  await page.waitForTimeout(1300);
  const r = await new AxeBuilder({ page }).withTags(TAGS).analyze();
  for (const v of r.violations) {
    if (v.impact !== "serious" && v.impact !== "critical") continue;
    failures.push(
      `${screen}: [${v.impact}] ${v.id} — ${v.help}\n` +
        v.nodes.slice(0, 3).map((n) => `    ${n.target.join(" ")}: ${n.failureSummary?.split("\n").slice(1).join(" ")}`).join("\n"),
    );
  }
}

/** Touch targets: 44 px for guests (10.3), 48 px for staff screens. */
async function targets(page: Page, screen: string, min: number) {
  const small = await page.evaluate((min) => {
    const out: string[] = [];
    for (const el of document.querySelectorAll<HTMLElement>("button, a[href], input:not([type=hidden]), select, textarea, [role=button]")) {
      const r = el.getBoundingClientRect();
      const style = getComputedStyle(el);
      if (r.width === 0 || r.height === 0 || style.visibility === "hidden") continue;
      if ((el as HTMLInputElement).type === "range") continue;
      // Radios/checkboxes sit inside a full-width label row, which is the real target.
      if ((el as HTMLInputElement).type === "radio" || (el as HTMLInputElement).type === "checkbox") {
        const row = el.closest("label")?.getBoundingClientRect();
        if (row && row.height >= min) continue;
      }
      if (r.height < min - 0.5 || r.width < Math.min(min, 24) - 0.5) out.push(`${el.tagName.toLowerCase()} "${(el.innerText || el.getAttribute("aria-label") || "").trim().slice(0, 30)}" ${Math.round(r.width)}×${Math.round(r.height)}`);
    }
    return out;
  }, min);
  for (const s of small) failures.push(`${screen}: touch target under ${min}px: ${s}`);
}

test("every screen meets WCAG 2.2 AA and the touch-target sizes", async ({ browser }) => {
  test.setTimeout(180_000);
  const s = seed();
  const phone = await browser.newContext({ viewport: { width: 360, height: 760 }, isMobile: true, hasTouch: true });
  const g = await phone.newPage();
  const tablet = await browser.newContext({ viewport: { width: 1180, height: 820 } });
  const w = await tablet.newPage();
  const kitchen = await browser.newContext({ viewport: { width: 1366, height: 900 } });
  const k = await kitchen.newPage();

  // ---- guest
  await g.goto("/");
  await expect(g.getByRole("heading", { name: "Choose your table" })).toBeVisible();
  await audit(g, "guest: table picker");
  await targets(g, "guest: table picker", 44);
  await g.goto(`/t/${s.qrT5}`);
  await expect(g.getByRole("button", { name: "Request table" })).toBeVisible();
  await audit(g, "guest: request table");
  await targets(g, "guest: request table", 44);
  await g.getByRole("button", { name: "Request table" }).click();
  await expect(g.getByText("Waiting for staff")).toBeVisible();
  await audit(g, "guest: waiting");

  // ---- waiter
  await w.goto("/waiter");
  await expect(w.getByRole("button", { name: "Sign in" })).toBeVisible();
  await audit(w, "waiter: sign in");
  await targets(w, "waiter: sign in", 48);
  await w.getByLabel("Phone").fill(s.waiterPhone);
  await w.getByLabel("6-digit staff PIN").fill(s.waiterPin);
  await w.getByRole("button", { name: "Sign in" }).click();
  await expect(w.getByText("Seat request · T5")).toBeVisible();
  await audit(w, "waiter: floor");
  await targets(w, "waiter: floor", 48);
  await w.getByRole("listitem").filter({ hasText: "Seat request · T5" }).getByRole("button", { name: "Reject" }).click();
  await audit(w, "waiter: reject dialog");
  await w.keyboard.press("Escape");
  await w.getByRole("listitem").filter({ hasText: "Seat request · T5" }).getByRole("button", { name: "Confirm" }).click();
  const pin = (await w.locator(".pin-big").innerText()).trim();
  await audit(w, "waiter: seated dialog");

  // ---- guest ordering
  await expect(g.getByRole("button", { name: /Masala Dosa/ })).toBeVisible();
  await audit(g, "guest: menu");
  await targets(g, "guest: menu", 44);
  await g.getByRole("button", { name: /Masala Dosa/ }).click();
  await audit(g, "guest: item detail");
  await targets(g, "guest: item detail", 44);
  await g.getByRole("radio", { name: /Large/ }).check();
  await g.getByRole("button", { name: "Add to cart" }).click();
  await g.getByRole("link", { name: /Cart/ }).click();
  await expect(g.getByText("Taxes are added on the bill")).toBeVisible();
  await audit(g, "guest: cart");
  await targets(g, "guest: cart", 44);
  await g.getByRole("button", { name: "Place order" }).click();
  await audit(g, "guest: allergy question");
  await targets(g, "guest: allergy question", 44);
  await g.getByLabel("Does anyone at the table have food allergies?").fill("sesame");
  await g.getByRole("button", { name: "Save and continue" }).click();
  await audit(g, "guest: PIN pad");
  await targets(g, "guest: PIN pad", 44);
  for (const d of pin) await g.locator(".pinpad").getByRole("button", { name: d, exact: true }).click();
  await expect(g.getByText("Round 1 sent to the kitchen.")).toBeVisible();
  await audit(g, "guest: my orders");
  await g.getByRole("link", { name: "Bill" }).click();
  await audit(g, "guest: bill");

  // ---- kitchen
  await k.goto("/kds");
  await audit(k, "kds: setup");
  await k.getByLabel("Device token").fill(s.kdsToken);
  await k.getByRole("button", { name: "Connect" }).click();
  await expect(k.getByRole("article", { name: "Table T5 round 1" })).toBeVisible();
  await audit(k, "kds: board with allergy ticket");
  await targets(k, "kds: board", 48);
  await k.getByRole("article", { name: "Table T5 round 1" }).getByRole("button", { name: "Acknowledge allergy" }).click();
  await k.getByRole("article", { name: "Table T5 round 1" }).getByRole("button", { name: "Done all" }).click();
  await k.getByRole("button", { name: "Recall" }).click();
  await audit(k, "kds: recall list");

  // ---- waiter table screen, void, payment, close
  await w.getByRole("dialog").getByRole("button", { name: "Open table" }).click();
  await expect(w.getByText("ready to serve")).toBeVisible();
  await audit(w, "waiter: table screen");
  await targets(w, "waiter: table screen", 48);
  await w.getByRole("button", { name: "Void Masala Dosa" }).click();
  await audit(w, "waiter: void with manager approval");
  await w.keyboard.press("Escape");
  for (const [button, screen] of [
    ["Discount…", "waiter: discount"],
    ["Split bill…", "waiter: split bill"],
    ["Move table…", "waiter: move table"],
  ] as const) {
    await w.getByRole("button", { name: button }).click();
    await expect(w.getByRole("dialog")).toBeVisible();
    await audit(w, screen);
    await targets(w, screen, 48);
    await w.keyboard.press("Escape");
  }
  await w.getByRole("button", { name: "Serve all ready" }).click();
  await w.getByRole("button", { name: "Record payment" }).click();
  await audit(w, "waiter: payment");
  await targets(w, "waiter: payment", 48);
  await w.getByRole("button", { name: /Record ₹/ }).click();
  await w.getByRole("button", { name: "Close bill" }).click();
  await w.getByRole("dialog").getByRole("button", { name: "Close bill" }).click();
  await audit(w, "waiter: bill closed");
  await w.getByRole("link", { name: "Back to the floor" }).click();
  await w.getByRole("link", { name: "Menu" }).click();
  await expect(w.getByRole("heading", { name: "Menu availability" })).toBeVisible();
  await audit(w, "waiter: menu availability");

  await expect(g.getByRole("heading", { name: "Thank you!" })).toBeVisible();
  await audit(g, "guest: thank you");

  // The table is free again for the other tests.
  const waiter = await waiterAuth(s.apiWaiterPhone, s.apiWaiterPin);
  const fl = await call<{ areas: { tables: { number: string; state: string }[] }[] }>("GET", "/api/v1/staff/floor", waiter);
  expect(fl.areas.flatMap((a) => a.tables).find((t) => t.number === "T5")?.state).toBe("empty");

  await phone.close();
  await tablet.close();
  await kitchen.close();
  expect(failures, failures.join("\n")).toEqual([]);
});
