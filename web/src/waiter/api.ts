import type { ApiClient } from "../api/client";
import type { BillDoc, Manager, PaymentMethod, SplitResult, CartLineInput, FloorSnapshot, Menu, MenuItem, PlaceResult, SeatRequest, SessionView, StaffSession, TableTile, Order } from "../api/types";
import type { PollResult } from "../live/live";

const enc = encodeURIComponent;

export interface Approval {
  approver_id: string;
  approver_pin: string;
}

export interface ResolveResult {
  request: SeatRequest;
  session?: SessionView;
}

export function waiterApi(api: ApiClient) {
  return {
    floor: () => api.get<FloorSnapshot>("/api/v1/staff/floor"),
    confirm: (id: string, reservedParty = false) =>
      api.post<ResolveResult>(`/api/v1/staff/seat-requests/${enc(id)}/confirm`, { reserved_party: reservedParty }),
    reject: (id: string, reason: string) => api.post<ResolveResult>(`/api/v1/staff/seat-requests/${enc(id)}/reject`, { reason }),
    move: (id: string, tableId: string, reservedParty = false) =>
      api.post<ResolveResult>(`/api/v1/staff/seat-requests/${enc(id)}/move`, { table_id: tableId, reserved_party: reservedParty }),
    setState: (t: TableTile, body: { state: string; party_size?: number; reservation?: { name?: string; party_size?: number; time?: string } }) =>
      api.patch<{ table: TableTile; session?: SessionView }>(`/api/v1/staff/tables/${enc(t.id)}/state`, { ...body, version: t.version }),
    session: (id: string) => api.get<StaffSession>(`/api/v1/staff/sessions/${enc(id)}`),
    regeneratePIN: (id: string) => api.post<SessionView>(`/api/v1/staff/sessions/${enc(id)}/pin/regenerate`),
    unlock: (id: string, device: string) => api.post<void>(`/api/v1/staff/sessions/${enc(id)}/devices/${enc(device)}/unlock`),
    removeDevice: (id: string, device: string) => api.post<void>(`/api/v1/staff/sessions/${enc(id)}/devices/${enc(device)}/remove`),
    setAllergies: (id: string, allergies: string) => api.put<SessionView>(`/api/v1/staff/sessions/${enc(id)}/allergies`, { allergies }),
    order: (id: string, items: CartLineInput[], key: string) =>
      api.post<PlaceResult>(`/api/v1/staff/sessions/${enc(id)}/orders`, { items }, { idempotencyKey: key }),
    menu: () => api.get<Menu>("/api/v1/menu"),
    setAvailability: (itemId: string, available: boolean) =>
      api.patch<MenuItem>(`/api/v1/staff/menu-items/${enc(itemId)}/availability`, { available }),
    poll: (since: number | null) => api.get<PollResult>("/api/v1/events" + (since === null ? "" : `?since=${since}`)),
    serve: (itemIds: string[]) => api.post<void>("/api/v1/staff/order-items/serve", { item_ids: itemIds }),
    void: (itemId: string, reason: string, approval?: Approval) =>
      api.post<void>(`/api/v1/staff/order-items/${enc(itemId)}/void`, { reason, ...(approval ?? {}) }),
    managers: () => api.get<{ managers: Manager[] }>("/api/v1/staff/managers"),
    pay: (id: string, body: { method: PaymentMethod; amount: number; reference: string }, key: string) =>
      api.post<BillDoc>(`/api/v1/staff/sessions/${enc(id)}/payments`, body, { idempotencyKey: key }),
    close: (id: string, body: { reason?: string } & Partial<Approval>) => api.post<BillDoc>(`/api/v1/staff/sessions/${enc(id)}/close`, body),
    discount: (id: string, body: { kind: "amount" | "percent"; value: number; reason: string } & Partial<Approval>) =>
      api.post<BillDoc>(`/api/v1/staff/sessions/${enc(id)}/discounts`, body),
    removeDiscount: (id: string, discountId: string, approval?: Approval) =>
      api.post<BillDoc>(`/api/v1/staff/sessions/${enc(id)}/discounts/${enc(discountId)}/remove`, approval ?? {}),
    split: (id: string, body: { mode: "equal"; ways: number } | { mode: "items"; groups: string[][] }) =>
      api.post<SplitResult>(`/api/v1/staff/sessions/${enc(id)}/split`, body),
    moveSession: (id: string, tableId: string, reservedParty = false) =>
      api.post<SessionView>(`/api/v1/staff/sessions/${enc(id)}/move`, { table_id: tableId, reserved_party: reservedParty }),
    merge: (intoId: string, fromId: string) => api.post<SessionView>(`/api/v1/staff/sessions/${enc(intoId)}/merge`, { from_session_id: fromId }),
    billRequested: (id: string, requested: boolean) => api.post<SessionView>(`/api/v1/staff/sessions/${enc(id)}/bill-requested`, { requested }),
    resolveRequest: (requestId: string) => api.post<void>(`/api/v1/staff/service-requests/${enc(requestId)}/resolve`),
    // B-04: guest rounds placed after Request bill
    approveRound: (orderId: string) => api.post<Order>(`/api/v1/staff/orders/${enc(orderId)}/approve`),
    rejectRound: (orderId: string, reason: string) => api.post<void>(`/api/v1/staff/orders/${enc(orderId)}/reject`, { reason }),
    // W-36: table assignment
    floorStaff: () => api.get<{ staff: { id: string; name: string; roles: string[] }[] }>("/api/v1/staff/floor-staff"),
    assign: (tableIds: string[], staffId: string | null) => api.post<void>("/api/v1/staff/assignments", { table_ids: tableIds, staff_id: staffId }),
    clearAssignments: () => api.post<{ cleared: number }>("/api/v1/staff/assignments/clear"),
  };
}
