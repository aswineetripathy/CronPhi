import type { ApiClient } from "../api/client";
import type { Diet, Menu, UUID } from "../api/types";

// Shapes of the admin API (internal/admin, menu, floor, training, reports).

export interface TaxClass {
  id: UUID;
  name: string;
  rate_bp: number;
}

export interface Category {
  id: UUID;
  name: string;
  sort: number;
  available_from: string | null;
  available_to: string | null;
}

export interface AdminMenu extends Menu {
  tax_classes: TaxClass[];
}

export interface ItemInput {
  category_id: UUID;
  name: string;
  description: string;
  price: number;
  tax_class_id: UUID;
  diet: Diet;
  spice_level: number;
  prep_minutes: number;
  image_url: string;
  available: boolean;
  sort: number;
}

export interface Area {
  id: UUID;
  name: string;
  sort: number;
}

export interface AdminTable {
  id: UUID;
  number: string;
  area_id: UUID;
  area_name?: string;
  capacity: number;
  qr_code: string;
  qr_url: string;
  state: "empty" | "reserved" | "booked";
  version: number;
}

export type Role = "waiter" | "chef" | "manager" | "admin";

export interface Staff {
  id: UUID;
  name: string;
  phone: string | null;
  email: string | null;
  roles: Role[];
  active: boolean;
  has_password: boolean;
  has_pin: boolean;
  totp_enrolled: boolean;
  locked_until: string | null;
  last_login_at: string | null;
}

/** Shown once, never stored in clear. */
export interface Secrets {
  pin?: string;
  totp_secret?: string;
  totp_uri?: string;
}

export interface Device {
  id: UUID;
  kind: "waiter" | "kds" | "admin";
  name: string;
  last_seen_at: string | null;
  revoked_at: string | null;
  created_at: string;
}

export interface OutletSettings {
  address: string;
  rounding: "nearest_rupee" | "none";
  seat_request_expiry_minutes: number;
  pending_pin_expiry_minutes: number;
  pin_lockout_attempts: number;
  pin_lockout_minutes: number;
  table_pin_regen_attempts: number;
  closing_time: string;
  /** Dietary preference tags guests can apply (C-24). */
  dietary_tags: string[];
  /** PLAY GAME for guests waiting for food (Play Game PRD G-04). */
  games_enabled: boolean;
}

export interface Outlet {
  id: UUID;
  name: string;
  gstin: string;
  currency: string;
  timezone: string;
  domain: string | null;
  settings: OutletSettings;
}

export interface TrainingInfo {
  outlet_id: UUID;
  name: string;
  created_at: string;
  waiter: { phone: string; pin?: string };
  manager: { phone: string; pin?: string };
  kds_token?: string;
  tables: { number: string; qr_url: string }[];
}

export interface AuditEntry {
  id: UUID;
  at: string;
  actor: { type: "staff" | "device" | "guest" | "system"; id: UUID | null; name: string };
  device: { id: UUID; kind: "waiter" | "kds" | "admin" | "guest"; name: string } | null;
  action: string;
  entity: string;
  entity_id: UUID | null;
  table_id: UUID | null;
  table_number: string | null;
  before: unknown;
  after: unknown;
  ip?: string;
}

export interface AuditPage {
  timezone: string;
  from: string;
  to: string;
  entries: AuditEntry[];
  next?: string;
}

export interface Report {
  name: string;
  from: string;
  to: string;
  timezone: string;
  columns: string[];
  rows: Record<string, string | number>[];
}

const enc = encodeURIComponent;

export function adminApi(api: ApiClient) {
  return {
    menu: () => api.get<AdminMenu>("/api/v1/admin/menu"),
    // tax classes
    createTax: (b: { name: string; rate_bp: number }) => api.post<TaxClass>("/api/v1/admin/tax-classes", b),
    updateTax: (id: UUID, b: Partial<{ name: string; rate_bp: number }>) => api.patch<TaxClass>(`/api/v1/admin/tax-classes/${enc(id)}`, b),
    deleteTax: (id: UUID) => api.request<void>("DELETE", `/api/v1/admin/tax-classes/${enc(id)}`),
    // categories
    createCategory: (b: Omit<Category, "id">) => api.post<Category>("/api/v1/admin/menu/categories", b),
    updateCategory: (id: UUID, b: Partial<Omit<Category, "id">>) => api.patch<Category>(`/api/v1/admin/menu/categories/${enc(id)}`, b),
    deleteCategory: (id: UUID) => api.request<void>("DELETE", `/api/v1/admin/menu/categories/${enc(id)}`),
    // items
    createItem: (b: ItemInput) => api.post<unknown>("/api/v1/admin/menu/items", b),
    updateItem: (id: UUID, b: Partial<ItemInput>) => api.patch<unknown>(`/api/v1/admin/menu/items/${enc(id)}`, b),
    deleteItem: (id: UUID) => api.request<void>("DELETE", `/api/v1/admin/menu/items/${enc(id)}`),
    // option groups and options
    createGroup: (itemId: UUID, b: { name: string; min: number; max: number; sort: number }) =>
      api.post<unknown>(`/api/v1/admin/menu/items/${enc(itemId)}/modifier-groups`, b),
    updateGroup: (id: UUID, b: Partial<{ name: string; min: number; max: number; sort: number }>) =>
      api.patch<unknown>(`/api/v1/admin/menu/modifier-groups/${enc(id)}`, b),
    deleteGroup: (id: UUID) => api.request<void>("DELETE", `/api/v1/admin/menu/modifier-groups/${enc(id)}`),
    createModifier: (groupId: UUID, b: { name: string; price_delta: number; available: boolean; sort: number }) =>
      api.post<unknown>(`/api/v1/admin/menu/modifier-groups/${enc(groupId)}/modifiers`, b),
    updateModifier: (id: UUID, b: Partial<{ name: string; price_delta: number; available: boolean; sort: number }>) =>
      api.patch<unknown>(`/api/v1/admin/menu/modifiers/${enc(id)}`, b),
    deleteModifier: (id: UUID) => api.request<void>("DELETE", `/api/v1/admin/menu/modifiers/${enc(id)}`),
    // floor
    areas: () => api.get<{ areas: Area[] }>("/api/v1/admin/areas"),
    createArea: (b: { name: string; sort: number }) => api.post<Area>("/api/v1/admin/areas", b),
    updateArea: (id: UUID, b: Partial<{ name: string; sort: number }>) => api.patch<Area>(`/api/v1/admin/areas/${enc(id)}`, b),
    deleteArea: (id: UUID) => api.request<void>("DELETE", `/api/v1/admin/areas/${enc(id)}`),
    tables: () => api.get<{ tables: AdminTable[] }>("/api/v1/admin/tables"),
    createTable: (b: { number: string; area_id: UUID; capacity: number }) => api.post<AdminTable>("/api/v1/admin/tables", b),
    updateTable: (id: UUID, b: Partial<{ number: string; area_id: UUID; capacity: number }>) => api.patch<AdminTable>(`/api/v1/admin/tables/${enc(id)}`, b),
    deleteTable: (id: UUID) => api.request<void>("DELETE", `/api/v1/admin/tables/${enc(id)}`),
    regenerateQR: (id: UUID) => api.post<AdminTable>(`/api/v1/admin/tables/${enc(id)}/qr/regenerate`),
    // staff
    staff: () => api.get<{ staff: Staff[] }>("/api/v1/admin/staff"),
    createStaff: (b: { name: string; phone?: string; email?: string; password?: string; roles: Role[] }) =>
      api.post<{ staff: Staff; secrets: Secrets }>("/api/v1/admin/staff", b),
    updateStaff: (id: UUID, b: Partial<{ name: string; phone: string | null; email: string | null; roles: Role[]; active: boolean }>) =>
      api.patch<{ staff: Staff; secrets: Secrets }>(`/api/v1/admin/staff/${enc(id)}`, b),
    resetPIN: (id: UUID) => api.post<Secrets>(`/api/v1/admin/staff/${enc(id)}/reset-pin`),
    resetPassword: (id: UUID, password: string) => api.post<void>(`/api/v1/admin/staff/${enc(id)}/reset-password`, { password }),
    resetTOTP: (id: UUID) => api.post<Secrets>(`/api/v1/admin/staff/${enc(id)}/reset-totp`),
    // devices
    devices: () => api.get<{ devices: Device[] }>("/api/v1/admin/devices"),
    registerDevice: (b: { kind: Device["kind"]; name: string }) => api.post<{ device: Device; device_token: string }>("/api/v1/admin/devices", b),
    revokeDevice: (id: UUID) => api.post<Device>(`/api/v1/admin/devices/${enc(id)}/revoke`),
    // settings
    settings: () => api.get<Outlet>("/api/v1/admin/settings"),
    updateSettings: (b: Partial<Omit<Outlet, "id" | "settings">> & { settings?: Partial<OutletSettings> }) =>
      api.patch<Outlet>("/api/v1/admin/settings", b),
    // training
    training: () => api.get<TrainingInfo>("/api/v1/admin/training"),
    resetTraining: () => api.post<TrainingInfo>("/api/v1/admin/training/reset"),
    // audit log (A-08)
    audit: (f: { from: string; to: string; table_id?: string; staff_id?: string; action?: string; before?: string }) =>
      api.get<AuditPage>(
        "/api/v1/admin/audit?" + new URLSearchParams(Object.entries(f).filter(([, v]) => v) as [string, string][]).toString(),
      ),
    auditActions: () => api.get<{ actions: string[] }>("/api/v1/admin/audit/actions"),
    // reports
    report: (name: string, from: string, to: string) => api.get<Report>(`/api/v1/admin/reports/${enc(name)}?from=${enc(from)}&to=${enc(to)}`),
  };
}

export type AdminApi = ReturnType<typeof adminApi>;
