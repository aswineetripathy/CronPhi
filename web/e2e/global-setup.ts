import { execFileSync, spawn, spawnSync } from "node:child_process";
import { generateKeyPairSync, randomBytes } from "node:crypto";
import { mkdirSync, openSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { totp } from "./totp";

const repo = resolve(import.meta.dirname, "../..");
const stateDir = join(import.meta.dirname, ".state");
const base = "http://127.0.0.1:18181";

export interface Seed {
  qrT1: string;
  qrT2: string;
  qrT3: string;
  qrT4: string;
  qrT5: string;
  qrT6: string;
  qrT7: string;
  qrT8: string;
  qrT9: string;
  qrT10: string;
  qrT11: string;
  qrT12: string;
  qrT13: string;
  gamesPid: number;
  managerPin: string;
  /** A second admin for the admin-console test (TOTP steps are single-use per account). */
  consoleEmail: string;
  consolePassword: string;
  consoleSecret: string;
  /** A second waiter for direct API calls, so UI logins stay under the per-account login limit. */
  apiWaiterPhone: string;
  apiWaiterPin: string;
  waiterPhone: string;
  waiterPin: string;
  kdsToken: string;
  /** Test-only admin TOTP secret, for tests that need admin APIs. */
  adminSecret: string;
  pid: number;
}

async function api<T>(method: string, path: string, token: string | null, body?: unknown): Promise<T> {
  const res = await fetch(base + path, {
    method,
    headers: { "Content-Type": "application/json", ...(token ? { Authorization: `Bearer ${token}` } : {}) },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await res.text();
  if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${text}`);
  return (text ? JSON.parse(text) : undefined) as T;
}

export default async function globalSetup() {
  const db = process.env.E2E_DATABASE_URL;
  if (!db) throw new Error("Set E2E_DATABASE_URL to a dedicated PostgreSQL database (its public schema is dropped).");
  mkdirSync(stateDir, { recursive: true });
  const bin = join(stateDir, "server");
  execFileSync("go", ["build", "-o", bin, "./cmd/server"], { cwd: repo, stdio: "inherit" });
  const gamesBin = join(stateDir, "gamesvc");
  execFileSync("go", ["build", "-o", gamesBin, "./cmd/gamesvc"], { cwd: repo, stdio: "inherit" });
  // A fresh game-ticket key pair: the backend signs, the game server checks (Play Game PRD 6.2).
  const pair = generateKeyPairSync("ed25519");
  const ticketSeed = (pair.privateKey.export({ format: "der", type: "pkcs8" }) as Buffer).subarray(-32).toString("base64");
  const pub = (pair.publicKey.export({ format: "der", type: "spki" }) as Buffer).subarray(-32).toString("base64");
  execFileSync("psql", [db, "-q", "-c", "DROP SCHEMA public CASCADE; CREATE SCHEMA public"], { stdio: "inherit" });

  const key = () => randomBytes(32).toString("base64");
  const env = {
    ...process.env,
    APP_ENV: "dev",
    DATABASE_URL: db,
    JWT_SECRET: key(),
    ENCRYPTION_KEY: key(),
    LOOKUP_KEY: key(),
    HTTP_ADDR: "127.0.0.1:18181",
    METRICS_ADDR: "127.0.0.1:19191",
    PUBLIC_BASE_URL: base,
    COOKIE_SECURE: "false",
    WEB_DIR: join(repo, "web", "dist"),
    LOG_LEVEL: "warn",
    GAME_TICKET_KEY: ticketSeed,
    GAMES_UPSTREAM: "http://127.0.0.1:18282",
  };
  const boot = spawnSync(bin, ["bootstrap", "-outlet", "E2E Café", "-admin-name", "Owner", "-admin-email", "owner@e2e.test"], {
    env: { ...env, BOOTSTRAP_ADMIN_PASSWORD: "e2e-password-123" },
    encoding: "utf8",
  });
  const secret = /secret: ([A-Z2-7]+)/.exec(boot.stdout)?.[1];
  if (!secret) throw new Error("bootstrap failed: " + boot.stdout + boot.stderr);

  const log = openSync(join(stateDir, "server.log"), "w");
  const proc = spawn(bin, ["serve"], { env, stdio: ["ignore", log, log], detached: true });
  proc.unref();
  const glog = openSync(join(stateDir, "gamesvc.log"), "w");
  const games = spawn(gamesBin, [], {
    env: { ...process.env, DATABASE_URL: db, GAME_TICKET_PUBLIC_KEY: pub, GAMES_HTTP_ADDR: "127.0.0.1:18282", LOG_LEVEL: "warn" },
    stdio: ["ignore", glog, glog],
    detached: true,
  });
  games.unref();
  for (let i = 0; ; i++) {
    try {
      if ((await fetch(base + "/readyz")).ok) break;
    } catch {
      /* not up yet */
    }
    if (i > 100) throw new Error("server did not start; see e2e/.state/server.log");
    await new Promise((r) => setTimeout(r, 100));
  }
  for (let i = 0; ; i++) {
    try {
      if ((await fetch(base + "/games/healthz")).ok) break; // through the backend's pass-through
    } catch {
      /* not up yet */
    }
    if (i > 100) throw new Error("game server did not start; see e2e/.state/gamesvc.log");
    await new Promise((r) => setTimeout(r, 100));
  }

  const login = await api<{ access_token: string }>("POST", "/api/v1/staff/auth/login", null, {
    email: "owner@e2e.test",
    password: "e2e-password-123",
    totp_code: totp(secret),
  });
  const t = login.access_token;
  type Obj = { id: string; qr_code?: string };
  const food = await api<Obj>("POST", "/api/v1/admin/tax-classes", t, { name: "Food", rate_bp: 500 });
  const drinks = await api<Obj>("POST", "/api/v1/admin/tax-classes", t, { name: "Packaged drinks", rate_bp: 1800 });
  const cat = await api<Obj>("POST", "/api/v1/admin/menu/categories", t, { name: "Mains" });
  const bev = await api<Obj>("POST", "/api/v1/admin/menu/categories", t, { name: "Drinks" });
  const dosa = await api<Obj>("POST", "/api/v1/admin/menu/items", t, {
    category_id: cat.id, name: "Masala Dosa", description: "Crisp rice crêpe with potato", price: 18000,
    tax_class_id: food.id, diet: "veg", spice_level: 2, prep_minutes: 12,
  });
  const size = await api<Obj>("POST", `/api/v1/admin/menu/items/${dosa.id}/modifier-groups`, t, { name: "Size", min: 1, max: 1 });
  await api("POST", `/api/v1/admin/menu/modifier-groups/${size.id}/modifiers`, t, { name: "Regular", price_delta: 0 });
  await api("POST", `/api/v1/admin/menu/modifier-groups/${size.id}/modifiers`, t, { name: "Large", price_delta: 5000 });
  await api("POST", "/api/v1/admin/menu/items", t, { category_id: bev.id, name: "Cola", price: 9000, tax_class_id: drinks.id, diet: "vegan" });
  const area = await api<Obj>("POST", "/api/v1/admin/areas", t, { name: "Indoor" });
  const t1 = await api<Obj>("POST", "/api/v1/admin/tables", t, { number: "T1", area_id: area.id, capacity: 4 });
  const t2 = await api<Obj>("POST", "/api/v1/admin/tables", t, { number: "T2", area_id: area.id, capacity: 2 });
  const t3 = await api<Obj>("POST", "/api/v1/admin/tables", t, { number: "T3", area_id: area.id, capacity: 4 });
  const t4 = await api<Obj>("POST", "/api/v1/admin/tables", t, { number: "T4", area_id: area.id, capacity: 4 });
  const t5 = await api<Obj>("POST", "/api/v1/admin/tables", t, { number: "T5", area_id: area.id, capacity: 4 });
  const extra: Obj[] = [];
  for (const n of ["T6", "T7", "T8", "T9", "T10", "T11", "T12", "T13"]) extra.push(await api<Obj>("POST", "/api/v1/admin/tables", t, { number: n, area_id: area.id, capacity: 4 }));
  const apiW = await api<{ secrets: { pin: string } }>("POST", "/api/v1/admin/staff", t, { name: "API waiter", phone: "+919800000011", roles: ["waiter"] });
  const consoleAdmin = await api<{ secrets: { totp_secret: string } }>("POST", "/api/v1/admin/staff", t, {
    name: "Console admin", email: "console@e2e.test", password: "console-password-123", roles: ["admin"],
  });
  const mgr = await api<{ secrets: { pin: string } }>("POST", "/api/v1/admin/staff", t, { name: "Meera", phone: "+919800000010", roles: ["manager"] });
  const w = await api<{ secrets: { pin: string } }>("POST", "/api/v1/admin/staff", t, { name: "Ravi", phone: "+919800000009", roles: ["waiter"] });

  const kds = await api<{ device_token: string }>("POST", "/api/v1/admin/devices", t, { kind: "kds", name: "Kitchen" });
  const seed: Seed = {
    qrT1: t1.qr_code!, qrT2: t2.qr_code!, qrT3: t3.qr_code!, qrT4: t4.qr_code!, qrT5: t5.qr_code!, qrT6: extra[0]!.qr_code!, qrT7: extra[1]!.qr_code!, qrT8: extra[2]!.qr_code!, qrT9: extra[3]!.qr_code!, qrT10: extra[4]!.qr_code!, qrT11: extra[5]!.qr_code!, qrT12: extra[6]!.qr_code!, qrT13: extra[7]!.qr_code!, gamesPid: games.pid!,
    managerPin: mgr.secrets.pin, consoleEmail: "console@e2e.test", consolePassword: "console-password-123", consoleSecret: consoleAdmin.secrets.totp_secret, apiWaiterPhone: "+919800000011", apiWaiterPin: apiW.secrets.pin, waiterPhone: "+919800000009", waiterPin: w.secrets.pin, kdsToken: kds.device_token, adminSecret: secret, pid: proc.pid!,
  };
  writeFileSync(join(stateDir, "seed.json"), JSON.stringify(seed));
}
