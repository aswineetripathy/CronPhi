import { NavLink, Navigate, Route, Routes } from "react-router-dom";
import { TrainingBanner } from "../components/TrainingBanner";
import { AssignPage } from "./AssignPage";
import { AuthProvider, useAuth } from "./auth";
import { Floor } from "./Floor";
import { StaffLiveProvider } from "./live";
import { Login } from "./Login";
import { MenuPage } from "./MenuPage";
import { SessionPage } from "./SessionPage";

function Shell() {
  const { staff, ready, logout, api } = useAuth();
  if (!ready) return <main className="page"><p aria-busy="true">Loading…</p></main>;
  if (!staff) return <Login />;
  const canFloor = staff.roles.some((r) => r === "waiter" || r === "manager");
  return (
    <StaffLiveProvider>
    <div className="staff">
      <TrainingBanner api={api} />
      <nav className="staff-nav" aria-label="Waiter">
        <NavLink className="btn" to="/waiter" end>
          Floor
        </NavLink>
        <NavLink className="btn" to="/waiter/menu">
          Menu
        </NavLink>
        <span className="grow" />
        <span className="small">{staff.name}</span>
        <button onClick={() => void logout()}>Sign out</button>
      </nav>
      {!canFloor ? (
        <main className="page">
          <div className="alert alert-warn">This account has no waiter or manager role.</div>
        </main>
      ) : (
        <Routes>
          <Route index element={<Floor />} />
          <Route path="sessions/:id" element={<SessionPage />} />
          <Route path="menu" element={<MenuPage />} />
          <Route path="assign" element={<AssignPage />} />
          <Route path="*" element={<Navigate to="/waiter" replace />} />
        </Routes>
      )}
    </div>
    </StaffLiveProvider>
  );
}

export default function WaiterApp() {
  return (
    <AuthProvider>
      <Shell />
    </AuthProvider>
  );
}
