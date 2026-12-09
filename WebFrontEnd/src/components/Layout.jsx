import { NavLink, Outlet, useLocation, useNavigate } from "react-router-dom";
import { Sparkles, LayoutDashboard, Megaphone, UserRound, BookOpen, Settings, Bell, LogOut } from "lucide-react";
import { useAuth } from "../auth.jsx";
import { initials } from "../lib/format.js";
import FilePreview from "./FilePreview.jsx";

const links = [
  ["/dashboard", "Dashboard", LayoutDashboard],
  ["/campaigns", "Campaigns", Megaphone],
  ["/brand-profile", "Brand profile", UserRound],
  ["/best-practices", "Best practices", BookOpen],
  ["/notifications", "Activity", Bell],
];

function pageTitle(pathname) {
  if (pathname === "/campaigns/new") return "Create campaign";
  if (pathname.includes("/assets/")) return "Asset details";
  if (pathname.startsWith("/campaigns/")) return "Campaign details";
  if (pathname === "/settings") return "Settings";
  return links.find(([to]) => to === pathname)?.[1] || "Workspace";
}

export default function Layout() {
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const { user, company, logout } = useAuth();
  const companyName = company?.name || "Your workspace";

  function signOut() {
    logout();
    navigate("/login", { replace: true });
  }

  return (
    <div className="shell">
      <aside className="sidebar">
        <div className="brand">
          <span className="brand-icon"><Sparkles /></span>
          <div><b>brightfield</b><small>CONTENT STUDIO</small></div>
        </div>
        <NavLink to="/brand-profile" className="workspace" title="Brand profile">
          {company?.logoFileId ? (
            <span className="workspace-logo"><FilePreview fileId={company.logoFileId} contentType="image/*" alt="" variant="logo" /></span>
          ) : (
            <span>{initials(companyName)}</span>
          )}
          <div><b>{companyName}</b><small>{company ? `Brand profile ${company.version}` : "Workspace"}</small></div>
        </NavLink>
        <p className="nav-label">WORKSPACE</p>
        <nav>
          {links.map(([to, label, Icon]) => (
            <NavLink key={to} to={to} className={({ isActive }) => (isActive ? "nav active" : "nav")}>
              <Icon size={18} />{label}
            </NavLink>
          ))}
        </nav>
        <p className="nav-label">PREFERENCES</p>
        <NavLink to="/settings" className={({ isActive }) => (isActive ? "nav active" : "nav")}><Settings size={18} />Settings</NavLink>
        <div className="user">
          <span>{initials(user?.name || user?.email)}</span>
          <div><b>{user?.name || "Signed in"}</b><small>{user?.email}</small></div>
          <button className="logout" title="Sign out" aria-label="Sign out" onClick={signOut}><LogOut size={15} /></button>
        </div>
      </aside>
      <main className="main">
        <header className="topbar">
          <div>Workspace <i>/</i> <b>{pageTitle(pathname)}</b></div>
          <div className="top-actions">
            <NavLink className="top-notification-link" to="/notifications" aria-label="Activity"><Bell size={18} /></NavLink>
            <span className="avatar" title={user?.email}>{initials(user?.name || user?.email)}</span>
          </div>
        </header>
        <div className="page"><Outlet /></div>
        <footer>Brightfield Content Studio <span>Connected through the API Gateway</span></footer>
      </main>
    </div>
  );
}
