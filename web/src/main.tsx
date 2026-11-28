import { StrictMode, Suspense, lazy, useEffect } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter, Outlet, Route, Routes } from "react-router-dom";
import { Home, PickJoin, TableEntry, Waiting } from "./guest/Entry";
import { CartTab } from "./guest/CartTab";
import { MenuTab } from "./guest/MenuTab";
import { BillTab, OrdersTab } from "./guest/OrdersTab";
import { PlayHub, PlayRedirect } from "./guest/Play";
import { SessionShell } from "./guest/Session";
import "./styles.css";
import "./guest/fonts.css";
import "./guest/guest.css";

// The waiter app is a separate chunk: guests never download it.
const WaiterApp = lazy(() => import("./waiter/WaiterApp"));
const KdsApp = lazy(() => import("./kds/KdsApp"));
const AdminApp = lazy(() => import("./admin/AdminApp"));

/** The guest app's look (guest/guest.css); staff apps keep their own. Also tints the phone's browser bar. */
function GuestLayout() {
  useEffect(() => {
    const meta = document.querySelector('meta[name="theme-color"]');
    const prev = meta?.getAttribute("content");
    meta?.setAttribute("content", "#f4b8ae");
    return () => {
      if (prev) meta?.setAttribute("content", prev);
    };
  }, []);
  return (
    <div className="guest-app">
      <Outlet />
    </div>
  );
}

function NotFound() {
  return (
    <main className="page">
      <h1>Page not found</h1>
      <a href="/">Go to the start</a>
    </main>
  );
}

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <BrowserRouter>
      <Routes>
        <Route element={<GuestLayout />}>
          <Route path="/" element={<Home />} />
          <Route path="/t/:code" element={<TableEntry />} />
          <Route path="/pick/:tableId" element={<TableEntry />} />
          <Route path="/pick/:tableId/join" element={<PickJoin />} />
          <Route path="/pick/:tableId/play" element={<PickJoin play />} />
          <Route path="/wait/:id" element={<Waiting />} />
          <Route path="/s/:sid" element={<SessionShell />}>
            <Route index element={<MenuTab />} />
            <Route path="cart" element={<CartTab />} />
            <Route path="orders" element={<OrdersTab />} />
            <Route path="bill" element={<BillTab />} />
            <Route path="play" element={<PlayHub />} />
          </Route>
          <Route path="/play" element={<PlayRedirect />} />
          <Route path="*" element={<NotFound />} />
        </Route>
        <Route
          path="/waiter/*"
          element={
            <Suspense fallback={<main className="page"><p aria-busy="true">Loading…</p></main>}>
              <WaiterApp />
            </Suspense>
          }
        />
        <Route
          path="/kds"
          element={
            <Suspense fallback={<main className="page"><p aria-busy="true">Loading…</p></main>}>
              <KdsApp />
            </Suspense>
          }
        />
        <Route
          path="/admin/*"
          element={
            <Suspense fallback={<main className="page"><p aria-busy="true">Loading…</p></main>}>
              <AdminApp />
            </Suspense>
          }
        />
      </Routes>
    </BrowserRouter>
  </StrictMode>,
);

// PWA (5.6): cache the app shell and menu for weak Wi-Fi. Orders are never queued offline.
if (import.meta.env.PROD && "serviceWorker" in navigator) {
  window.addEventListener("load", () => void navigator.serviceWorker.register("/sw.js"));
}
