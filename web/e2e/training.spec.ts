import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { call } from "./api";
import type { Seed } from "./global-setup";
import { totp } from "./totp";

// Staff training mode (phase 3): trainees practise in a separate training outlet, clearly marked.
const seed = (): Seed => JSON.parse(readFileSync(join(import.meta.dirname, ".state", "seed.json"), "utf8"));

interface TrainingInfo {
  outlet_id: string;
  waiter: { phone: string; pin: string };
  kds_token: string;
  tables: { number: string; qr_url: string }[];
}

test("trainee signs in to training mode; every screen says so and live staff never see it", async ({ browser }) => {
  const s = seed();
  // A step ahead of any code already used (TOTP codes are single-use; ±1 step is accepted).
  const admin = await call<{ access_token: string }>("POST", "/api/v1/staff/auth/login", null, {
    email: "owner@e2e.test", password: "e2e-password-123", totp_code: totp(s.adminSecret, Date.now() + 30_000),
  });
  const info = await call<TrainingInfo>("POST", "/api/v1/admin/training/reset", `Bearer ${admin.access_token}`);

  const ctx = await browser.newContext({ viewport: { width: 1180, height: 820 } });
  const page = await ctx.newPage();
  await page.goto("/waiter");
  await page.getByLabel("Phone").fill(info.waiter.phone);
  await page.getByLabel("6-digit staff PIN").fill(info.waiter.pin);
  await page.getByRole("checkbox", { name: /Practice in training mode/ }).check();
  await page.getByRole("button", { name: "Sign in to training" }).click();
  await expect(page.getByRole("status").filter({ hasText: "TRAINING MODE — practice only" })).toBeVisible();
  await expect(page.getByRole("button", { name: /^T1\s*Empty/ })).toBeVisible(); // the copied floor

  // The trainee's PIN is not a live login.
  const live = await ctx.newPage();
  await live.goto("/waiter");
  await live.getByRole("button", { name: "Sign out" }).click();
  await live.getByLabel("Phone").fill(info.waiter.phone);
  await live.getByLabel("6-digit staff PIN").fill(info.waiter.pin);
  await live.getByRole("button", { name: "Sign in" }).click();
  await expect(live.getByRole("alert")).toContainText("Invalid login details");

  // A live waiter sees no banner.
  await live.getByLabel("Phone").fill(s.waiterPhone);
  await live.getByLabel("6-digit staff PIN").fill(s.waiterPin);
  await live.getByRole("button", { name: "Sign in" }).click();
  await expect(live.getByRole("heading", { name: /Needs action/ })).toBeVisible();
  await expect(live.getByText("TRAINING MODE")).toHaveCount(0);

  // The training kitchen screen and a guest at a training table are marked too.
  const kitchen = await browser.newContext({ viewport: { width: 1366, height: 900 } });
  const kds = await kitchen.newPage();
  await kds.goto("/kds");
  await kds.getByLabel("Device token").fill(info.kds_token);
  await kds.getByRole("button", { name: "Connect" }).click();
  await expect(kds.getByText("TRAINING MODE — practice only")).toBeVisible();

  const phone = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true });
  const g = await phone.newPage();
  const path = new URL(info.tables[0]!.qr_url).pathname;
  await g.goto(path);
  await g.getByRole("button", { name: "Request table" }).click();
  await page.getByRole("listitem").filter({ hasText: "Seat request · T1" }).getByRole("button", { name: "Confirm" }).click();
  await expect(g.getByText("TRAINING MODE — practice only")).toBeVisible();

  await ctx.close();
  await kitchen.close();
  await phone.close();
});
