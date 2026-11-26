import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { newGuest, seat, waiterAuth } from "./api";
import type { Seed } from "./global-setup";

// PRD 10.1: "Menu load on 4G, first visit: under 3 s to interactive; repeat visits under 1 s from
// cache." Measured on Lighthouse's conservative mobile profile: slow 4G (1.6 Mbps down, 750 kbps up,
// 150 ms round trips) and a 4× slower CPU.

const seed = (): Seed => JSON.parse(readFileSync(join(import.meta.dirname, ".state", "seed.json"), "utf8"));

async function slow4G(page: Page) {
  const cdp = await page.context().newCDPSession(page);
  await cdp.send("Network.enable");
  await cdp.send("Network.emulateNetworkConditions", {
    offline: false,
    latency: 150,
    downloadThroughput: (1.6 * 1024 * 1024) / 8,
    uploadThroughput: (750 * 1024) / 8,
  });
  await cdp.send("Emulation.setCPUThrottlingRate", { rate: 4 });
}

/** Time until the menu is on screen and its dishes can be tapped. */
async function timeToMenu(page: Page, go: () => Promise<unknown>): Promise<number> {
  const start = Date.now();
  await go();
  await expect(page.getByRole("button", { name: /Masala Dosa/ })).toBeEnabled({ timeout: 15_000 });
  return Date.now() - start;
}

test("menu is interactive within 3 s on a first 4G visit and within 1 s on repeat visits", async ({ browser }) => {
  const s = seed();
  const waiter = await waiterAuth(s.apiWaiterPhone, s.apiWaiterPin);
  const guest = await newGuest(s.qrT2);
  const { sid } = await seat(s.qrT2, guest, waiter);

  // A phone that has scanned the QR code: its device token and table are stored, caches are empty.
  const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true });
  const token = guest.replace("Device ", "");
  await ctx.addInitScript(
    ([t, id]) => {
      if (!localStorage.getItem("cronphi.device")) {
        localStorage.setItem("cronphi.device", JSON.stringify({ token: t, device_id: "", outlet_id: "" }));
        localStorage.setItem("cronphi.session", JSON.stringify({ id, table_number: "T2" }));
      }
    },
    [token, sid],
  );
  const page = await ctx.newPage();
  await slow4G(page);

  const first = await timeToMenu(page, () => page.goto(`/s/${sid}`));
  console.log(`first visit (slow 4G, 4× CPU): ${first} ms`);
  expect(first).toBeLessThan(3000);

  // The service worker takes over; the next visit comes from cache.
  await page.evaluate(async () => void (await navigator.serviceWorker.ready));
  await page.reload();
  await expect(page.getByRole("button", { name: /Masala Dosa/ })).toBeVisible();
  const repeat = await timeToMenu(page, () => page.reload());
  console.log(`repeat visit (slow 4G, 4× CPU): ${repeat} ms`);
  expect(repeat).toBeLessThan(1000);
  await ctx.close();
});
