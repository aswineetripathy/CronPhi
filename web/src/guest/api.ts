import { createClient } from "../api/client";
import type { BillDoc, CartLineInput, GuestSession, GuestTable, Menu, PickerArea, PlaceResult, Quote, SeatRequest, SessionView, GameTicket } from "../api/types";
import { clearDevice, getDevice, setDevice, type StoredDevice } from "../lib/device";
import type { PollResult } from "../live/live";

async function createDevice(qrCode?: string): Promise<StoredDevice> {
  const anon = createClient({ auth: () => null });
  const d = await anon.post<StoredDevice & { device_token: string }>("/api/v1/guest/devices", qrCode ? { qr_code: qrCode } : undefined);
  const stored = { token: d.device_token, device_id: d.device_id, outlet_id: d.outlet_id };
  setDevice(stored);
  return stored;
}

/** Returns this phone's device token, creating one on first visit (C-01). */
export async function ensureDevice(qrCode?: string): Promise<StoredDevice> {
  return getDevice() ?? createDevice(qrCode);
}

export const guestApi = createClient({
  auth: () => {
    const d = getDevice();
    return d ? `Device ${d.token}` : null;
  },
  // The token is unknown to the server (e.g. a reset): start over with a fresh device.
  onUnauthorized: async () => {
    clearDevice();
    try {
      await createDevice();
      return true;
    } catch {
      return false;
    }
  },
});

const enc = encodeURIComponent;

export const guest = {
  table: (code: string) => guestApi.get<GuestTable>(`/api/v1/guest/tables/${enc(code)}`),
  tables: () => guestApi.get<{ areas: PickerArea[] }>("/api/v1/guest/tables"),
  requestTable: (body: { qr_code?: string; table_id?: string; party_size: number; guest_name: string }) =>
    guestApi.post<SeatRequest>("/api/v1/guest/seat-requests", body),
  seatRequest: (id: string) => guestApi.get<SeatRequest>(`/api/v1/guest/seat-requests/${enc(id)}`),
  join: (sessionId: string) => guestApi.post<{ session: SessionView; verified: boolean }>(`/api/v1/guest/sessions/${enc(sessionId)}/join`),
  /** The table PIN without placing an order (to play a game from the table page). */
  verify: (sessionId: string, pin: string) =>
    guestApi.post<{ verified: boolean }>(`/api/v1/guest/sessions/${enc(sessionId)}/verify`, { pin }),
  /** Join friends at an occupied table picked from the list (no QR code): the table PIN first. */
  joinWithPIN: (tableId: string, pin: string) =>
    guestApi.post<{ session_id: string; table_number: string }>(`/api/v1/guest/tables/${enc(tableId)}/join`, { pin }),
  session: (id: string) => guestApi.get<GuestSession>(`/api/v1/guest/sessions/${enc(id)}`),
  outlet: () => guestApi.get<{ name: string }>("/api/v1/outlet"),
  setAllergies: (id: string, allergies: string) => guestApi.put<SessionView>(`/api/v1/guest/sessions/${enc(id)}/allergies`, { allergies }),
  menu: () => guestApi.get<Menu>("/api/v1/menu"),
  quote: (id: string, items: CartLineInput[]) => guestApi.post<Quote>(`/api/v1/guest/sessions/${enc(id)}/orders/quote`, { items }),
  place: (id: string, items: CartLineInput[], key: string, pin?: string, round?: { tags?: string[] }) =>
    guestApi.post<PlaceResult>(`/api/v1/guest/sessions/${enc(id)}/orders`, { items, ...round, ...(pin ? { pin } : {}) }, { idempotencyKey: key }),
  finalBill: (id: string) => guestApi.get<BillDoc>(`/api/v1/guest/sessions/${enc(id)}/bill`),
  gameTicket: (id: string, nickname: string) => guestApi.post<GameTicket>(`/api/v1/guest/sessions/${enc(id)}/game-ticket`, { nickname }),
  serviceRequest: (id: string, kind: "call_waiter" | "bill") =>
    guestApi.post<{ merged: boolean }>(`/api/v1/guest/sessions/${enc(id)}/service-requests`, { kind }),
  poll: (since: number | null) => guestApi.get<PollResult>("/api/v1/events" + (since === null ? "" : `?since=${since}`)),
};

export const guestProtocolAuth = () => {
  const d = getDevice();
  return d ? `device.${d.token}` : null;
};

export const guestHeader = () => {
  const d = getDevice();
  return d ? `Device ${d.token}` : null;
};
