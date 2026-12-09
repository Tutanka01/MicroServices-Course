import { Navigate, useLocation } from "react-router-dom";
import { ShieldAlert } from "lucide-react";
import { useAuth } from "../auth.jsx";

/** Signed-in marketing users only. Anyone else goes to the login page and comes back after. */
export default function Protected({ children }) {
  const { session, logout } = useAuth();
  const location = useLocation();
  if (!session) return <Navigate to="/login" replace state={{ from: `${location.pathname}${location.search}` }} />;
  if (session.user?.role !== "marketing_user") {
    return (
      <div className="auth-page">
        <div className="auth-card card">
          <span className="empty-icon"><ShieldAlert size={22} /></span>
          <h1>Not available for this account</h1>
          <p className="sub">The Content Studio is for marketing users. Platform administrators manage guidelines through the admin API.</p>
          <button className="primary full" onClick={logout}>Sign out</button>
        </div>
      </div>
    );
  }
  return children;
}
