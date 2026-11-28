// Types mirror the Go API's JSON exactly. Money is integer minor units (paise) everywhere.

export type UUID = string;

export interface ApiErrorBody {
  error: { code: string; message: string; details?: Record<string, unknown> };
}

// ---------------------------------------------------------------- menu

export type Diet = "veg" | "non_veg" | "vegan" | "egg";

export interface Modifier {
  id: UUID;
  group_id: UUID;
  name: string;
  price_delta: number;
  available: boolean;
  sort: number;
}

export interface ModifierGroup {
  id: UUID;
  item_id: UUID;
  name: string;
  min: number;
  max: number;
  sort: number;
  modifiers: Modifier[];
}

export interface MenuItem {
  id: UUID;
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
  available_now: boolean;
  price_version: number;
  sort: number;
  modifier_groups: ModifierGroup[];
}

export interface MenuCategory {
  id: UUID;
  name: string;
  sort: number;
  available_from: string | null;
  available_to: string | null;
  available_now: boolean;
  items: MenuItem[];
}

export interface Menu {
  currency: string;
  generated_at: string;
  categories: MenuCategory[];
  /** Dietary preference tags guests can apply (C-24). */
  dietary_tags: string[];
}

// ---------------------------------------------------------------- tables & seating

export interface GuestTable {
  id: UUID;
  number: string;
  area: string;
  state: TableState;
  session_active: boolean;
  session_id: UUID | null;
  /** PLAY GAME can be offered on the table page (games on, a dish on its way). */
  games: boolean;
}

export interface PickerArea {
  name: string;
  /** games: PLAY GAME is offered for this occupied table (games on, a dish on its way). */
  tables: { id: UUID; number: string; session_active: boolean; games: boolean }[];
}

export type SeatRequestStatus = "pending" | "confirmed" | "rejected" | "moved" | "expired";

export interface SeatRequest {
  id: UUID;
  table_id: UUID;
  table_number?: string;
  party_size: number;
  guest_name: string | null;
  status: SeatRequestStatus;
  reason: string | null;
  moved_to_table_id: UUID | null;
  session_id: UUID | null;
  expires_at: string;
  created_at: string;
  resolved_at: string | null;
}

export type TableState = "empty" | "reserved" | "booked";
export type SessionStatus = "active" | "bill_requested" | "closed";

export interface DeviceView {
  device_id: UUID;
  verified: boolean;
  verified_at: string | null;
  failed_pins: number;
  locked_until: string | null;
  joined_at: string;
}

export interface SessionView {
  id: UUID;
  table_id: UUID;
  table_number: string;
  party_size: number;
  status: SessionStatus;
  opened_at: string;
  allergies: string | null;
  pin?: string;
  pin_version?: number;
  devices?: DeviceView[];
}

// ---------------------------------------------------------------- ordering

export interface CartLineInput {
  menu_item_id: UUID;
  qty: number;
  modifier_ids: UUID[];
  note: string;
  price_version: number;
  /** Dietary preference tags for this line (C-24); omitted when none. */
  tags?: string[];
}

export interface PricedModifier {
  modifier_id: UUID;
  name: string;
  price_delta: number;
}

export interface PricedLine {
  index: number;
  menu_item_id: UUID;
  name: string;
  qty: number;
  unit_price: number;
  modifiers: PricedModifier[];
  note: string;
  line_total: number;
  price_version: number;
}

export type ProblemReason = "item_unavailable" | "price_changed" | "invalid_modifiers" | "price_version_required" | "invalid_tags";

export interface LineProblem {
  index: number;
  menu_item_id: UUID;
  reason: ProblemReason;
  message: string;
  current_price_version?: number;
  current_price?: number;
}

export interface Quote {
  lines: PricedLine[];
  problems: LineProblem[];
  subtotal: number;
  ok: boolean;
  note: string;
}

export type ItemStatus = "pending" | "sent" | "preparing" | "ready" | "served" | "voided";

export interface OrderItem {
  id: UUID;
  menu_item_id: UUID;
  name: string;
  qty: number;
  unit_price: number;
  modifiers: PricedModifier[];
  note: string;
  tags: string[];
  status: ItemStatus;
  line_total: number;
  prep_minutes: number;
  void_reason?: string | null;
}

export interface Order {
  id: UUID;
  session_id: UUID;
  table_id: UUID;
  table_number: string;
  party_size: number;
  round_no: number | null;
  source: "guest" | "waiter";
  /** pending_approval / rejected: a guest round placed after Request bill (B-04). */
  status: "pending_pin" | "pending_approval" | "confirmed" | "rejected" | "expired" | "completed";
  placed_by_device?: UUID;
  placed_by_staff?: UUID;
  first_from_device: boolean;
  add_on: boolean;
  allergies: string | null;
  created_at: string;
  confirmed_at: string | null;
  expires_at?: string | null;
  /** Dietary preference tags for the whole round (C-24). */
  tags: string[];
  decided_at?: string;
  reject_reason?: string;
  items: OrderItem[];
}

export interface PlaceResult {
  status: "confirmed" | "pin_required" | "awaiting_approval";
  order: Order;
  replayed: boolean;
}

export interface BillLine {
  order_item_id: UUID;
  round_no: number;
  name: string;
  qty: number;
  unit_price: number;
  modifier_total: number;
  modifiers: string[];
  tax_class: string;
  tax_rate_bp: number;
  voided: boolean;
  void_reason?: string;
  total: number;
}

export interface Bill {
  lines: BillLine[];
  subtotal: number;
  discounts: { id: UUID; kind: "amount" | "percent"; value: number; reason: string; amount: number }[];
  discount_total: number;
  taxes: { tax_class_id: UUID; name: string; rate_bp: number; taxable: number; amount: number }[];
  tax_total: number;
  round_off: number;
  grand_total: number;
  paid: number;
  balance: number;
}

export interface GuestSession {
  session: SessionView;
  verified: boolean;
  rounds: Order[];
  bill: Bill | null;
  my_pending: Order[];
  /** Unanswered Call waiter / Request bill (C-42). */
  open_requests: ("call_waiter" | "bill")[];
  /** This table was merged into another session; the phone now belongs there (W-35). */
  merged_into?: UUID;
  /** PLAY GAME is offered at this outlet (Play Game PRD G-01, G-04). */
  games: { enabled: boolean };
  /** The name this phone gave when asking for the table (G-10: the nickname's default). */
  guest_name: string;
}

export interface GameTicket {
  ticket: string;
  expires_at: string;
  nickname: string;
  table: string;
}

export interface ServiceRequest {
  id: UUID;
  kind: "call_waiter" | "bill";
  status: "open" | "resolved";
  created_at: string;
  session_id: UUID;
  table_number?: string;
}

export interface SplitResult {
  mode: "equal" | "items";
  grand_total: number;
  paid: number;
  balance: number;
  shares: { label: string; amount: number; items?: string[] }[];
  note?: string;
}

export interface Payment {
  id: UUID;
  method: PaymentMethod;
  amount: number;
  reference: string;
  at: string;
}

export type PaymentMethod = "cash" | "card" | "upi" | "other";

export interface StaffSession {
  session: SessionView;
  rounds: Order[];
  waiting_for_pin: Order[];
  bill: Bill;
  payments: Payment[];
  /** Set once the session is closed. */
  bill_number: string | null;
  requests: ServiceRequest[];
  merged_into?: UUID;
  /** Guest rounds placed after Request bill, waiting for a waiter (B-04). */
  awaiting_approval: Order[];
}

/** The bill as printed / frozen at closing. */
export interface BillDoc {
  number?: string;
  final: boolean;
  outlet_name: string;
  gstin: string;
  table: string;
  party_size: number;
  opened_at: string;
  closed_at?: string;
  bill: Bill;
  payments: Payment[];
  unpaid: boolean;
  close_reason?: string;
}

export interface Manager {
  id: UUID;
  name: string;
}

// ---------------------------------------------------------------- kitchen display

export interface KdsItem {
  id: UUID;
  qty: number;
  name: string;
  modifiers: string[];
  note: string;
  tags: string[];
  status: ItemStatus;
  prep_minutes: number;
  void_reason?: string | null;
  voided_at?: string | null;
  recalled_at?: string | null;
}

export interface Ticket {
  order_id: UUID;
  session_id: UUID;
  table_number: string;
  round_no: number;
  party_size: number;
  add_on: boolean;
  follows_order_id: UUID | null;
  confirmed_at: string;
  column: "new" | "preparing" | "done" | "voided";
  done_at: string | null;
  target_minutes: number;
  allergies: string | null;
  needs_ack: boolean;
  new_allergy: boolean;
  allergy_ack_at: string | null;
  tags: string[];
  items: KdsItem[];
}

export interface Board {
  seq: number;
  generated_at: string;
  tickets: Ticket[];
}

// ---------------------------------------------------------------- waiter floor

export interface Badges {
  ready_items: number;
  call_waiter: number;
  seat_requests: number;
  pin_lockouts: number;
  pending_pin_orders: number;
  awaiting_approval: number;
  bill_requested: boolean;
}

export interface TableTile {
  id: UUID;
  number: string;
  capacity: number;
  state: TableState;
  version: number;
  reservation: { name?: string; party_size?: number; time?: string } | null;
  session: {
    id: UUID;
    party_size: number;
    status: SessionStatus;
    seated_at: string;
    verified_devices: number;
    has_allergies: boolean;
  } | null;
  badges: Badges;
  /** The waiter this table is assigned to (W-36). */
  assigned_to: { id: UUID; name: string } | null;
}

export interface ActionItem {
  kind: "seat_request" | "items_ready" | "call_waiter" | "pin_lockout" | "pending_pin" | "round_approval" | "bill_requested" | "open_after_closing";
  id: UUID;
  table_id: UUID;
  table_number: string;
  session_id?: UUID;
  device_id?: UUID;
  since: string;
}

export interface FloorSnapshot {
  seq: number;
  generated_at: string;
  areas: { id: UUID; name: string; tables: TableTile[] }[];
  needs_action: ActionItem[];
  seat_requests: SeatRequest[];
  kitchen: { online: boolean; last_seen: string | null };
}

export interface StaffLogin {
  access_token: string;
  token_type: "Bearer";
  expires_in: number;
  expires_at: string;
  outlet_id: UUID;
  staff: { id: UUID; name: string; roles: string[] };
  mfa: boolean;
}

// ---------------------------------------------------------------- live events

export interface LiveEvent {
  type: string;
  seq: number;
  topic: string;
  data: Record<string, unknown>;
  ts: string;
}
