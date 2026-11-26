// Seeds the local demo café through the real API (used by scripts/demo.sh on first start) and
// prints the links and sign-ins. Usage: node demo-seed.mjs <api base> <public base> <admin password> <totp secret>
import { createHmac } from "node:crypto";

const [api, pub, password, secret] = process.argv.slice(2);
if (!secret) {
  console.error("usage: demo-seed.mjs <api base> <public base> <admin password> <totp secret>");
  process.exit(2);
}

function base32(s) {
  const a = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
  let bits = "";
  for (const c of s.replace(/=+$/, "").toUpperCase()) bits += a.indexOf(c).toString(2).padStart(5, "0");
  const out = [];
  for (let i = 0; i + 8 <= bits.length; i += 8) out.push(parseInt(bits.slice(i, i + 8), 2));
  return Buffer.from(out);
}
function totp(at = Date.now()) {
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(Math.floor(at / 30_000)));
  const h = createHmac("sha1", base32(secret)).update(counter).digest();
  const off = h[h.length - 1] & 0x0f;
  return String((h.readUInt32BE(off) & 0x7fffffff) % 1_000_000).padStart(6, "0");
}

let token = null;
async function call(method, path, body) {
  const res = await fetch(api + path, {
    method,
    headers: { "Content-Type": "application/json", ...(token ? { Authorization: `Bearer ${token}` } : {}) },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await res.text();
  if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${text}`);
  return text ? JSON.parse(text) : undefined;
}

token = (await call("POST", "/api/v1/staff/auth/login", { email: "owner@demo.local", password, totp_code: totp() })).access_token;

await call("PATCH", "/api/v1/admin/settings", {
  name: "CronPhi Demo Café",
  settings: { address: "12 MG Road, Bengaluru 560001", closing_time: "23:30" },
});

// ---- Menu (prices in paise, before tax).
const food = await call("POST", "/api/v1/admin/tax-classes", { name: "Food & beverages", rate_bp: 500 });
const packaged = await call("POST", "/api/v1/admin/tax-classes", { name: "Packaged drinks", rate_bp: 1800 });
const menu = [
  ["Breakfast", { from: "07:00", to: "11:30" }, [
    ["Idli (2 pcs)", 6000, "veg", 0, 8, "Steamed rice cakes with sambar and chutney"],
    ["Medu Vada", 7000, "veg", 1, 10, "Crisp lentil fritters"],
    ["Poha", 8000, "veg", 1, 8, "Flattened rice with peanuts and curry leaves"],
    ["Masala Omelette", 9000, "egg", 2, 8, "Two eggs, onion, chilli, coriander"],
  ]],
  ["South Indian", null, [
    ["Masala Dosa", 14000, "veg", 2, 12, "Crisp rice crêpe with spiced potato", "dosa"],
    ["Rava Dosa", 15000, "veg", 1, 14, "Lacy semolina crêpe"],
    ["Onion Uttapam", 13000, "veg", 1, 12, "Thick rice pancake topped with onion"],
    ["Chicken Chettinad", 32000, "non_veg", 3, 20, "Peppery Karaikudi-style curry"],
  ]],
  ["North Indian", null, [
    ["Paneer Butter Masala", 28000, "veg", 1, 18, "Cottage cheese in a tomato-butter gravy"],
    ["Dal Makhani", 22000, "veg", 1, 15, "Black lentils slow-cooked overnight"],
    ["Chole", 20000, "vegan", 2, 15, "Chickpeas in a tangy onion-tomato masala"],
    ["Butter Chicken", 34000, "non_veg", 2, 20, "Tandoori chicken in a creamy tomato gravy", "portion"],
  ]],
  ["Breads", null, [
    ["Tandoori Roti", 4000, "vegan", 0, 8, ""],
    ["Butter Naan", 6000, "veg", 0, 8, ""],
    ["Garlic Naan", 7000, "veg", 0, 8, ""],
  ]],
  ["Drinks", null, [
    ["Filter Coffee", 5000, "veg", 0, 5, "South Indian decoction with milk"],
    ["Masala Chai", 4000, "veg", 0, 5, ""],
    ["Fresh Lime Soda", 7000, "vegan", 0, 4, "", "lime"],
    ["Mango Lassi", 9000, "veg", 0, 5, ""],
    ["Cola (300 ml)", 6000, "vegan", 0, 1, "", null, "packaged"],
  ]],
  ["Desserts", null, [
    ["Gulab Jamun", 8000, "veg", 0, 5, "Two warm milk dumplings in syrup"],
    ["Rasmalai", 10000, "veg", 0, 5, ""],
  ]],
];
let sort = 0;
for (const [name, window, items] of menu) {
  const cat = await call("POST", "/api/v1/admin/menu/categories", {
    name, sort: sort++, ...(window ? { available_from: window.from, available_to: window.to } : {}),
  });
  let i = 0;
  for (const [iname, price, diet, spice, prep, description, options, tax] of items) {
    const it = await call("POST", "/api/v1/admin/menu/items", {
      category_id: cat.id, name: iname, description, price, diet, spice_level: spice, prep_minutes: prep, sort: i++,
      tax_class_id: tax === "packaged" ? packaged.id : food.id,
    });
    const group = async (gname, min, max, mods) => {
      const g = await call("POST", `/api/v1/admin/menu/items/${it.id}/modifier-groups`, { name: gname, min, max });
      for (const [m, delta] of mods) await call("POST", `/api/v1/admin/menu/modifier-groups/${g.id}/modifiers`, { name: m, price_delta: delta });
    };
    if (options === "dosa") {
      await group("Size", 1, 1, [["Regular", 0], ["Family (large)", 6000]]);
      await group("Add-ons", 0, 2, [["Extra chutney", 0], ["Cheese", 4000], ["Ghee roast", 3000]]);
    } else if (options === "portion") {
      await group("Portion", 1, 1, [["Half", 0], ["Full", 14000]]);
    } else if (options === "lime") {
      await group("Style", 1, 1, [["Sweet", 0], ["Salted", 0], ["Mixed", 0]]);
    }
  }
}

// ---- Floor.
const indoor = await call("POST", "/api/v1/admin/areas", { name: "Indoor", sort: 0 });
const terrace = await call("POST", "/api/v1/admin/areas", { name: "Terrace", sort: 1 });
const tables = [];
for (let n = 1; n <= 8; n++) tables.push(await call("POST", "/api/v1/admin/tables", { number: `T${n}`, area_id: indoor.id, capacity: n <= 2 ? 2 : 4 }));
for (let n = 1; n <= 4; n++) tables.push(await call("POST", "/api/v1/admin/tables", { number: `P${n}`, area_id: terrace.id, capacity: 6 }));

// ---- Staff and the kitchen screen.
const staff = [];
for (const [name, phone, roles] of [
  ["Ravi", "+919000000001", ["waiter"]],
  ["Priya", "+919000000002", ["waiter"]],
  ["Meera", "+919000000003", ["manager"]],
]) {
  const r = await call("POST", "/api/v1/admin/staff", { name, phone, roles });
  staff.push({ name, phone, roles, pin: r.secrets.pin });
}
const kds = await call("POST", "/api/v1/admin/devices", { kind: "kds", name: "Kitchen" });

// ---- What to print.
const L = (s = "") => console.log(s);
L("================ CronPhi local demo ================");
L(`Open on this computer or any phone on the same Wi-Fi: ${pub}`);
L();
L("Guests (a phone): scan a table's QR code, or open its link:");
for (const t of tables) L(`  ${t.number.padEnd(4)} ${t.qr_url}`);
L(`  Printable QR cards: Admin → Tables & QR → Download QR cards (PDF)`);
L();
L(`Waiter app: ${pub}/waiter   (sign in with phone + PIN)`);
for (const s of staff) L(`  ${s.name.padEnd(6)} ${s.roles.join(", ").padEnd(8)} phone ${s.phone}   PIN ${s.pin}`);
L();
L(`Kitchen screen: ${pub}/kds   device token:`);
L(`  ${kds.device_token}`);
L();
L(`Admin console: ${pub}/admin`);
L(`  Email owner@demo.local   Password ${password}`);
L(`  Authenticator secret ${secret}  (add it to Google Authenticator, Authy, 1Password…)`);
L(`  otpauth://totp/CronPhi:owner@demo.local?secret=${secret}&issuer=CronPhi`);
L();
L("Note: the demo uses plain HTTP on your network, so phones can't install it as an app or keep");
L("it working offline, and the kitchen screen can't keep itself awake; those need HTTPS.");
L("=====================================================");
