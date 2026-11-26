// Direct API calls for tests that need state the UI under test doesn't create itself.
const base = "http://127.0.0.1:18181";

export async function call<T>(method: string, path: string, auth: string | null, body?: unknown, key?: string): Promise<T> {
  const res = await fetch(base + path, {
    method,
    headers: {
      "Content-Type": "application/json",
      ...(auth ? { Authorization: auth } : {}),
      ...(key ? { "Idempotency-Key": key } : {}),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await res.text();
  if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${text}`);
  return (text ? JSON.parse(text) : undefined) as T;
}

export async function waiterAuth(phone: string, pin: string): Promise<string> {
  const r = await call<{ access_token: string }>("POST", "/api/v1/staff/auth/login", null, { phone, pin });
  return `Bearer ${r.access_token}`;
}

export async function newGuest(qr: string): Promise<string> {
  const d = await call<{ device_token: string }>("POST", "/api/v1/guest/devices", null, { qr_code: qr });
  return `Device ${d.device_token}`;
}

/** A guest requests the table and the waiter confirms; returns the session and its PIN. */
export async function seat(qr: string, guest: string, waiter: string): Promise<{ sid: string; pin: string }> {
  const sr = await call<{ id: string }>("POST", "/api/v1/guest/seat-requests", guest, { qr_code: qr, party_size: 2 });
  const r = await call<{ session: { id: string; pin: string } }>("POST", `/api/v1/staff/seat-requests/${sr.id}/confirm`, waiter, {});
  return { sid: r.session.id, pin: r.session.pin };
}

export async function orderCola(guest: string, sid: string, pin: string, key: string): Promise<string> {
  const menu = await call<{ categories: { items: { id: string; name: string; price_version: number }[] }[] }>("GET", "/api/v1/menu", guest);
  const cola = menu.categories.flatMap((c) => c.items).find((i) => i.name === "Cola")!;
  const r = await call<{ order: { id: string } }>(
    "POST",
    `/api/v1/guest/sessions/${sid}/orders`,
    guest,
    { items: [{ menu_item_id: cola.id, qty: 1, modifier_ids: [], note: "", price_version: cola.price_version }], pin },
    key,
  );
  return r.order.id;
}
