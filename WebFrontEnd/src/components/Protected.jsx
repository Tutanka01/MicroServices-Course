import { useEffect } from "react";
import { Navigate, useLocation, useNavigate } from "react-router-dom";
import { useStore } from "../store.jsx";
import { logout } from "../api/auth";

export default function Protected({ children }) {
  const { user, setUser } = useStore();
  const loc = useLocation();
  const navigate = useNavigate();
  useEffect(() => {
    function onExpired() {
      logout();
      setUser(null);
      navigate("/login", { replace: true, state: { from: loc.pathname } });
    }
    window.addEventListener("brightfield:auth-expired", onExpired);
    return () => window.removeEventListener("brightfield:auth-expired", onExpired);
  }, [setUser, navigate, loc.pathname]);
  const expiresAt = Number(localStorage.getItem("access_token_expires_at") || 0);
  if (user && expiresAt && Date.now() >= expiresAt) {
    logout();
    setUser(null);
    return <Navigate to="/login" replace state={{ from: loc.pathname }} />;
  }
  return user && localStorage.getItem("access_token") ? children : <Navigate to="/login" replace state={{ from: loc.pathname }} />;
}
