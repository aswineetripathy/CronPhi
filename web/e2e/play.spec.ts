import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Frame, type Page } from "@playwright/test";
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { call, newGuest, orderCola, seat, sharedWaiterAuth as waiterAuth } from "./api";
import type { Seed } from "./global-setup";

// Play Game While You Wait, through the real guest app and the real Godot build: two guests at
// different tables create and join a room, play Four in a Row to a winner, and the food alerts and
// checkout reach them mid-game. The Godot canvas is driven with real clicks and key presses; a
// read-only probe (window.cronphiGameProbe) says which screen is up and where its controls are.

const seed = (): Seed => JSON.parse(readFileSync(join(import.meta.dirname, ".state", "seed.json"), "utf8"));
const built = existsSync(join(import.meta.dirname, "..", "dist", "games", "current.json"));
const TAGS = ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"];

interface Probe {
  screen: string;
  room: string;
  room_state: string;
  players: string[];
  version: number;
  finished: boolean;
  my_turn: boolean;
  winner_me: boolean;
  error: string;
  toast: string;
  targets: Record<string, [number, number, number, number]>;
  values: Record<string, string>;
}

async function gameFrame(page: Page): Promise<Frame> {
  await expect(page.locator("iframe.g-frame")).toBeVisible();
  let f: Frame | undefined;
  await expect.poll(() => (f = page.frames().find((x) => x.url().includes("/games/"))) !== undefined, { timeout: 15_000 }).toBe(true);
  return f!;
}

async function probe(frame: Frame): Promise<Probe | null> {
  const raw = await frame.evaluate(() => (window as unknown as { cronphiGameProbe?: string }).cronphiGameProbe ?? null);
  return raw ? (JSON.parse(raw) as Probe) : null;
}

async function until(frame: Frame, ok: (p: Probe) => boolean, what: string, timeout = 20_000): Promise<Probe> {
  let last: Probe | null = null;
  await expect
    .poll(async () => {
      last = await probe(frame);
      return last !== null && ok(last);
    }, { timeout, message: what })
    .toBe(true);
  return last!;
}

/** Clicks a control in the Godot canvas, found by the probe. */
async function tap(page: Page, frame: Frame, target: string) {
  const p = await until(frame, (x) => target in x.targets, `target ${target}`);
  const box = (await page.locator("iframe.g-frame").boundingBox())!;
  const [x, y, w, h] = p.targets[target]!;
  await page.mouse.click(box.x + (x + w / 2) * box.width, box.y + (y + h / 2) * box.height);
}

/** Types into a Godot text field, checking it took the text (focus can lag on a busy machine). */
async function typeInto(page: Page, frame: Frame, target: string, text: string) {
  for (let attempt = 0; ; attempt++) {
    await tap(page, frame, target);
    await page.waitForTimeout(200);
    await page.keyboard.press("Control+A");
    await page.keyboard.type(text, { delay: 30 });
    try {
      await until(frame, (p) => p.values[target] === text, `${target} reads "${text}"`, 3_000);
      return;
    } catch (e) {
      if (attempt >= 2) throw e;
    }
  }
}

// Sessions a test opened; closed afterwards even when the test fails, so T12/T13 are free again.
const opened: { sid: string; waiter: string }[] = [];
test.afterEach(async () => {
  for (const { sid, waiter } of opened.splice(0)) {
    try {
      const due = await call<{ status: string; bill: { balance: number } }>("GET", `/api/v1/staff/sessions/${sid}`, waiter);
      if (due.status === "closed") continue;
      if (due.bill.balance > 0) await call("POST", `/api/v1/staff/sessions/${sid}/payments`, waiter, { method: "cash", amount: due.bill.balance });
      await call("POST", `/api/v1/staff/sessions/${sid}/close`, waiter, {});
    } catch {
      /* best effort */
    }
  }
});

/** A guest seated at the table, PIN entered (verified), with a dish on its way. */
async function seatedGuest(qr: string, waiter: string, key: string) {
  const token = await newGuest(qr);
  const { sid, pin } = await seat(qr, token, waiter);
  opened.push({ sid, waiter });
  await orderCola(token, sid, pin, key);
  return { token, sid, pin };
}

async function phone(browser: import("@playwright/test").Browser, token: string, sid: string, table: string) {
  const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: false });
  await ctx.addInitScript(
    ([t, id, n]) => {
      localStorage.setItem("cronphi.device", JSON.stringify({ token: t, device_id: "", outlet_id: "" }));
      localStorage.setItem("cronphi.session", JSON.stringify({ id, table_number: n }));
    },
    [token.replace("Device ", ""), sid, table],
  );
  return ctx;
}

test("two tables play Four in a Row; food alerts and checkout reach them mid-game", async ({ browser }) => {
  test.skip(!built, "the Godot build is missing: run scripts/build-games.sh before npm run build");
  test.setTimeout(180_000);
  const s = seed();
  const waiter = await waiterAuth(s.apiWaiterPhone, s.apiWaiterPin);
  const a = await seatedGuest(s.qrT12, waiter, "play-a");
  const b = await seatedGuest(s.qrT13, waiter, "play-b");

  // ---- Asha at T12: PLAY GAME on My orders (food is on its way), nickname, the game loads.
  const ctxA = await phone(browser, a.token, a.sid, "T12");
  const pa = await ctxA.newPage();
  await pa.goto(`/s/${a.sid}/orders`);
  await pa.getByRole("link", { name: /PLAY GAME/ }).click();
  await expect(pa).toHaveURL(new RegExp(`/s/${a.sid}/play$`));
  const nick = pa.getByLabel("Your nickname");
  await expect(nick).toHaveValue("Guest T12"); // G-10: "Guest" plus the table when no name was given
  expect((await new AxeBuilder({ page: pa }).withTags(TAGS).analyze()).violations.filter((v) => v.impact === "serious" || v.impact === "critical")).toEqual([]);
  await nick.fill("Asha");
  await pa.getByRole("button", { name: "Let's play" }).click();
  await expect(pa.getByRole("link", { name: "← Back to my order" })).toBeVisible(); // G-12, always visible
  await expect(pa.getByRole("status").first()).toContainText("1 item sent to the kitchen");
  const fa = await gameFrame(pa);
  await until(fa, (p) => p.screen === "home", "Asha reaches the games home", 60_000);
  await expect(pa.locator(".g-loading")).toHaveCount(0);

  // Create a Four in a Row room.
  await tap(pa, fa, "create");
  await until(fa, (p) => p.screen === "create", "create screen");
  await tap(pa, fa, "game_four_in_a_row");
  await typeInto(pa, fa, "room_name", "Table Fun");
  await typeInto(pa, fa, "room_pin", "1234");
  await tap(pa, fa, "submit");
  await until(fa, (p) => p.error === "That PIN is too easy to guess", "a weak PIN is refused on the spot");
  await typeInto(pa, fa, "room_pin", "4827");
  await tap(pa, fa, "submit");
  await until(fa, (p) => p.screen === "lobby" && p.room === "Table Fun" && "pin" in p.targets, "Asha's lobby shows the PIN");

  // ---- Ravi at T13 joins from /play (another table, G-30), over plain HTTP on a LAN-style address
  // like the local demo on the Wi-Fi: not a secure context, which the single-threaded build allows.
  const ctxB = await phone(browser, b.token, b.sid, "T13");
  const pb = await ctxB.newPage();
  await pb.goto("http://lan.test:18181/play");
  await expect(pb).toHaveURL(new RegExp(`/s/${b.sid}/play$`));
  expect(await pb.evaluate(() => window.isSecureContext)).toBe(false);
  await pb.getByLabel("Your nickname").fill("Ravi");
  await pb.getByRole("button", { name: "Let's play" }).click();
  const fb = await gameFrame(pb);
  await until(fb, (p) => p.screen === "home", "Ravi reaches the games home", 60_000);
  await tap(pb, fb, "join");
  await typeInto(pb, fb, "room_name", "table fun");
  await typeInto(pb, fb, "room_pin", "4826");
  await tap(pb, fb, "submit");
  await until(fb, (p) => p.error === "Wrong PIN (4 tries left)", "a wrong PIN says how many tries are left");
  await typeInto(pb, fb, "room_pin", "4827");
  await tap(pb, fb, "submit");
  await until(fb, (p) => p.screen === "lobby" && !("pin" in p.targets), "Ravi is in, without the PIN");
  await until(fa, (p) => p.players.join() === "Asha,Ravi", "Asha sees Ravi");

  // ---- Start and play: Asha always drops in column 0, Ravi in column 1; whoever starts wins.
  await tap(pa, fa, "start");
  await until(fa, (p) => p.screen === "game", "Asha's game");
  await until(fb, (p) => p.screen === "game", "Ravi's game");
  for (let move = 0; move < 12; move++) {
    const [qa, qb] = [await probe(fa), await probe(fb)];
    if (qa?.finished && qb?.finished) break;
    if (qa?.my_turn) {
      await tap(pa, fa, "column_0");
      await until(fa, (p) => p.version > qa.version, "Asha's move lands");
    } else if (qb?.my_turn) {
      await tap(pb, fb, "column_1");
      await until(fb, (p) => p.version > qb.version, "Ravi's move lands");
    } else {
      await pa.waitForTimeout(150);
      move--;
    }
  }
  const endA = await until(fa, (p) => p.finished, "game over for Asha");
  const endB = await until(fb, (p) => p.finished, "game over for Ravi");
  expect(endA.winner_me !== endB.winner_me).toBe(true); // exactly one winner
  await until(fa, (p) => "play_again" in p.targets && "close_room" in p.targets, "the host can play again or close (G-45)");
  expect("play_again" in (await probe(fb))!.targets).toBe(false);
  await pa.screenshot({ path: join(import.meta.dirname, "..", "test-results", "play-result-host.png") });

  // ---- G-50: Ravi's food is ready while he plays: the top bar says so.
  const kds = `Device ${s.kdsToken}`;
  const ses = await call<{ rounds: { items: { id: string }[] }[] }>("GET", `/api/v1/staff/sessions/${b.sid}`, waiter);
  const ids = ses.rounds.flatMap((r) => r.items.map((i) => i.id));
  await call("POST", "/api/v1/kds/order-items/status", kds, { item_ids: ids, status: "preparing" });
  await call("POST", "/api/v1/kds/order-items/status", kds, { item_ids: ids, status: "ready" });
  await expect(pb.getByRole("alert")).toHaveText("Your food is ready — it's on its way");
  await expect(pb.getByRole("status").first()).toContainText("1 item ready");

  // ---- G-52: Ravi's table pays and closes: he's told, and leaves the room.
  const due = await call<{ bill: { balance: number } }>("GET", `/api/v1/staff/sessions/${b.sid}`, waiter);
  await call("POST", `/api/v1/staff/sessions/${b.sid}/payments`, waiter, { method: "cash", amount: due.bill.balance });
  await call("POST", `/api/v1/staff/sessions/${b.sid}/close`, waiter, {});
  await expect(pb.getByRole("heading", { name: "Your table has checked out" })).toBeVisible();
  await until(fa, (p) => p.players.join() === "Asha", "Ravi left Asha's room");

  // ---- Asha closes the room and is back on the games home.
  await tap(pa, fa, "close_room");
  await until(fa, (p) => p.screen === "home", "room closed");
  // Back to the order: the menu and orders keep working.
  await pa.getByRole("link", { name: "← Back to my order" }).click();
  await expect(pa.getByRole("heading", { name: "Orders" })).toBeVisible();
  await ctxA.close();
  await ctxB.close();
});

test("Colour Clash: draw, keep and turns work through the canvas", async ({ browser }) => {
  test.skip(!built, "the Godot build is missing: run scripts/build-games.sh before npm run build");
  test.setTimeout(180_000);
  const s = seed();
  const waiter = await waiterAuth(s.apiWaiterPhone, s.apiWaiterPin);
  const a = await seatedGuest(s.qrT12, waiter, "clash-a");
  const b = await seatedGuest(s.qrT13, waiter, "clash-b");
  const open = async (g: { token: string; sid: string }, table: string, name: string) => {
    const ctx = await phone(browser, g.token, g.sid, table);
    const page = await ctx.newPage();
    await page.goto(`/s/${g.sid}/play`);
    await page.getByLabel("Your nickname").fill(name);
    await page.getByRole("button", { name: "Let's play" }).click();
    const frame = await gameFrame(page);
    await until(frame, (p) => p.screen === "home", `${name} reaches the games home`, 60_000);
    return { ctx, page, frame };
  };
  const A = await open(a, "T12", "Meera");
  await tap(A.page, A.frame, "create");
  await tap(A.page, A.frame, "game_colour_clash");
  await typeInto(A.page, A.frame, "room_name", "Card Night");
  await typeInto(A.page, A.frame, "room_pin", "6093");
  await tap(A.page, A.frame, "submit");
  await until(A.frame, (p) => p.screen === "lobby", "Meera's lobby");
  const B = await open(b, "T13", "Meera"); // same nickname: the server numbers it (G-31)
  await tap(B.page, B.frame, "join");
  await typeInto(B.page, B.frame, "room_name", "Card Night");
  await typeInto(B.page, B.frame, "room_pin", "6093");
  await tap(B.page, B.frame, "submit");
  await until(A.frame, (p) => p.players.join() === "Meera,Meera 2", "the duplicate nickname gets a number");
  await tap(A.page, A.frame, "start");
  const first = await until(A.frame, (p) => p.screen === "game" && Object.keys(p.targets).some((k) => k.startsWith("card_")), "Meera's hand is dealt");
  expect(Object.keys(first.targets).filter((k) => k.startsWith("card_"))).toHaveLength(7);

  // Six turns of drawing: each draw either ends the turn or offers "Keep it", which ends it.
  for (let turn = 0; turn < 6; turn++) {
    const qa = (await probe(A.frame))!;
    const qb = (await probe(B.frame))!;
    const me = qa.my_turn ? A : qb.my_turn ? B : null;
    if (!me) {
      await A.page.waitForTimeout(150);
      turn--;
      continue;
    }
    const before = (me === A ? qa : qb).version;
    await tap(me.page, me.frame, "draw_pile");
    const after = await until(me.frame, (p) => p.version > before, "the draw lands");
    if ("keep" in after.targets && after.my_turn) {
      await tap(me.page, me.frame, "keep");
      await until(me.frame, (p) => p.version > after.version && !p.my_turn, "keeping ends the turn");
    }
  }
  await A.page.screenshot({ path: join(import.meta.dirname, "..", "test-results", "play-clash.png") });
  await tap(A.page, A.frame, "leave");
  await A.page.waitForTimeout(300);
  await tap(A.page, A.frame, "leave"); // "Tap again to leave" mid-game
  await until(A.frame, (p) => p.screen === "home", "Meera left");
  await until(B.frame, (p) => p.finished || p.screen !== "game", "the other player is told");
  await B.page.screenshot({ path: join(import.meta.dirname, "..", "test-results", "play-clash-left.png") });
  await A.ctx.close();
  await B.ctx.close();
});

test("PLAY GAME is there as soon as the table is seated: no order needed, the PIN first", async ({ browser }) => {
  const s = seed();
  const waiter = await waiterAuth(s.apiWaiterPhone, s.apiWaiterPin);
  // Seated, no order yet and not PIN-verified: the Play tab and the My orders card are there.
  const token = await newGuest(s.qrT12);
  const { sid, pin } = await seat(s.qrT12, token, waiter);
  opened.push({ sid, waiter });
  const ctx = await phone(browser, token, sid, "T12");
  const p = await ctx.newPage();
  await p.goto(`/s/${sid}/orders`);
  await expect(p.getByRole("heading", { name: "Orders" })).toBeVisible();
  await expect(p.getByRole("link", { name: /PLAY GAME/ })).toBeVisible();
  // The Play tab asks for the table PIN, then the games (no order placed).
  await p.getByRole("navigation", { name: "Sections" }).getByRole("link", { name: "Play" }).click();
  await expect(p.getByRole("heading", { name: "Play with table T12." })).toBeVisible();
  const pad = p.getByRole("dialog", { name: "Enter the table PIN" });
  for (const d of pin) await pad.getByRole("button", { name: d, exact: true }).click();
  await expect(p.getByLabel("Your nickname")).toBeVisible();
  await ctx.close();
  // The table page offers PLAY GAME too, for someone else scanning the QR code.
  const other = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true });
  const q = await other.newPage();
  await q.goto(`/t/${s.qrT12}`);
  await expect(q.getByRole("button", { name: "Join this table" })).toBeVisible();
  await expect(q.getByRole("button", { name: /PLAY GAME/ })).toBeVisible();
  await other.close();
});

test("PLAY GAME on the table page: a friend at the table scans the QR, enters the PIN and plays", async ({ browser }) => {
  test.setTimeout(180_000);
  const s = seed();
  const waiter = await waiterAuth(s.apiWaiterPhone, s.apiWaiterPin);
  const a = await seatedGuest(s.qrT12, waiter, "table-play");

  // A new phone (nothing stored) scans T12's QR code: the table is ordering, food is on its way.
  const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true });
  const p = await ctx.newPage();
  await p.goto(`/t/${s.qrT12}`);
  await expect(p.getByRole("button", { name: "Join this table" })).toBeVisible();
  const play = p.getByRole("button", { name: /PLAY GAME/ });
  await expect(play).toBeVisible();
  expect((await new AxeBuilder({ page: p }).withTags(TAGS).analyze()).violations.filter((v) => v.impact === "serious" || v.impact === "critical")).toEqual([]);

  // PLAY GAME asks for the table PIN (only verified phones may play, PRD 7.2), with tries left.
  await play.click();
  const pad = p.getByRole("dialog", { name: "Enter the table PIN" });
  await expect(pad).toBeVisible();
  const wrong = a.pin === "9753" ? "9754" : "9753";
  for (const d of wrong) await pad.getByRole("button", { name: d, exact: true }).click();
  await expect(pad.getByRole("alert")).toContainText("4 attempts left");
  for (const d of a.pin) await pad.getByRole("button", { name: d, exact: true }).click();

  // Straight into the games hub for this table; the waiter sees a second verified phone.
  await expect(p).toHaveURL(new RegExp(`/s/${a.sid}/play$`));
  await expect(p.getByLabel("Your nickname")).toHaveValue("Guest T12");
  const ses = await call<{ session: { devices: { verified: boolean }[] } }>("GET", `/api/v1/staff/sessions/${a.sid}`, waiter);
  expect(ses.session.devices.filter((d) => d.verified)).toHaveLength(2);
  if (built) {
    await p.getByLabel("Your nickname").fill("Kabir");
    await p.getByRole("button", { name: "Let's play" }).click();
    const f = await gameFrame(p);
    await until(f, (x) => x.screen === "home", "Kabir reaches the games home", 60_000);
  }
  // Coming back to the table page, an already verified phone goes straight to the games.
  await p.goto(`/t/${s.qrT12}`);
  await p.getByRole("button", { name: /PLAY GAME/ }).click();
  await expect(p).toHaveURL(new RegExp(`/s/${a.sid}/play$`));
  await expect(p.getByRole("dialog", { name: "Enter the table PIN" })).toHaveCount(0);
  await ctx.close();
});

test("Friends join from the table list: pick the busy table, enter its PIN, order and play together", async ({ browser }) => {
  const s = seed();
  const waiter = await waiterAuth(s.apiWaiterPhone, s.apiWaiterPin);
  // Asha is seated at T12 and hasn't ordered anything.
  const token = await newGuest(s.qrT12);
  const a = await seat(s.qrT12, token, waiter);
  opened.push({ sid: a.sid, waiter });

  // Her friend opens the outlet without a QR code: T12 can be joined, with games.
  const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true });
  const p = await ctx.newPage();
  await p.goto("/");
  await expect(p.getByRole("heading", { name: "Choose your table" })).toBeVisible();
  await expect(p.getByRole("heading", { name: "Here with friends?" })).toBeVisible();
  const tile = p.getByRole("link", { name: /^T12 Join · Play$/ });
  await expect(tile).toBeVisible();
  expect((await new AxeBuilder({ page: p }).withTags(TAGS).analyze()).violations.filter((v) => v.impact === "serious" || v.impact === "critical")).toEqual([]);

  // The PIN comes first; a wrong one doesn't let the phone in.
  await tile.click();
  await expect(p.getByRole("heading", { name: "Join table T12" })).toBeVisible();
  const pad = p.getByRole("dialog", { name: "Enter the table PIN" });
  await expect(pad).toBeVisible();
  const wrong = a.pin === "9753" ? "9754" : "9753";
  for (const d of wrong) await pad.getByRole("button", { name: d, exact: true }).click();
  await expect(pad.getByRole("alert")).toContainText("attempts left");
  for (const d of a.pin) await pad.getByRole("button", { name: d, exact: true }).click();

  // On the table with Asha: the menu, and the Play tab straight into the games (already verified).
  await expect(p).toHaveURL(new RegExp(`/s/${a.sid}$`));
  await expect(p.getByText("Table T12")).toBeVisible();
  await p.getByRole("navigation", { name: "Sections" }).getByRole("link", { name: "Play" }).click();
  await expect(p.getByLabel("Your nickname")).toBeVisible();
  const ses = await call<{ session: { devices: { verified: boolean }[] } }>("GET", `/api/v1/staff/sessions/${a.sid}`, waiter);
  expect(ses.session.devices.filter((d) => d.verified)).toHaveLength(1); // the friend; Asha hasn't entered the PIN
  await ctx.close();
});
