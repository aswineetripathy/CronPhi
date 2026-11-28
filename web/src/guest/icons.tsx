// Line icons for the guest app, drawn to match its hand-made look: 24 px grid, 2 px round strokes
// in the current text colour. Always decorative (aria-hidden): every control has its own text.

import type { ReactNode } from "react";

function Icon({ children, size = 22 }: { children: ReactNode; size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      focusable="false"
    >
      {children}
    </svg>
  );
}

/** A plate with fork and knife. */
export const MenuIcon = () => (
  <Icon>
    <circle cx="12" cy="12" r="5.5" />
    <path d="M3 4v5a1.5 1.5 0 0 0 3 0V4M4.5 9.5V20M20.5 4c-1.7 0-2.5 2.2-2.5 5s.8 3 2.5 3V20" />
  </Icon>
);

/** A shopping bag. */
export const CartIcon = () => (
  <Icon>
    <path d="M5 8h14l-1.2 11.2a1 1 0 0 1-1 .8H7.2a1 1 0 0 1-1-.8z" />
    <path d="M9 8V6.5a3 3 0 0 1 6 0V8" />
  </Icon>
);

/** A clipboard with a ticked list. */
export const OrdersIcon = () => (
  <Icon>
    <rect x="5" y="4.5" width="14" height="16" rx="2" />
    <path d="M9 4.5V3.5h6v1M8.5 10l1.2 1.2 2.3-2.4M14 10.5h2.5M8.5 15l1.2 1.2 2.3-2.4M14 15.5h2.5" />
  </Icon>
);

/** A game controller. */
export const GameIcon = () => (
  <Icon>
    <path d="M7 8h10a4 4 0 0 1 4 4.5l-.6 3.6a2.2 2.2 0 0 1-3.9 1L15 15H9l-1.5 2.1a2.2 2.2 0 0 1-3.9-1L3 12.5A4 4 0 0 1 7 8z" />
    <path d="M8 10.5v3M6.5 12h3M15.5 11.2h.01M17 12.8h.01" />
  </Icon>
);

/** A receipt with a zig-zag tear. */
export const BillIcon = () => (
  <Icon>
    <path d="M6 3h12v18l-2-1.5-2 1.5-2-1.5-2 1.5-2-1.5L6 21z" />
    <path d="M9 8h6M9 11.5h6M9 15h3" />
  </Icon>
);

export const SearchIcon = () => (
  <Icon size={20}>
    <circle cx="10.5" cy="10.5" r="6" />
    <path d="M15 15l5 5" />
  </Icon>
);

/** A service bell. */
export const BellIcon = () => (
  <Icon size={18}>
    <path d="M4 17h16M5.5 17a6.5 6.5 0 0 1 13 0M12 8.5V7M10.5 7h3M3 20h18" />
  </Icon>
);

export const ArrowIcon = () => (
  <Icon size={22}>
    <path d="M4 12h15M14 7l5 5-5 5" />
  </Icon>
);

export const PlusIcon = () => (
  <Icon size={18}>
    <path d="M12 5v14M5 12h14" />
  </Icon>
);

export const CheckIcon = () => (
  <Icon size={16}>
    <path d="M5 12.5l4.2 4.2L19 7" />
  </Icon>
);

/** The angular double line the reference draws across its cards. */
export const Zigzag = ({ className }: { className?: string }) => (
  <svg className={className} viewBox="0 0 120 60" fill="none" stroke="currentColor" strokeWidth="2" strokeLinejoin="round" aria-hidden="true" focusable="false">
    <path d="M2 58 30 34h22L80 8h38" />
    <path d="M2 50 26 28h22L76 2h42" />
  </svg>
);
