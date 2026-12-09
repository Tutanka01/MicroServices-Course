import { useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { LogOut } from "lucide-react";
import { useAuth } from "../auth.jsx";
import { API_BASE_URL } from "../api/client.js";
import { formatDate } from "../lib/format.js";
import { readPreferences, writePreferences } from "../lib/preferences.js";

function useNow(interval = 30_000) {
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), interval);
    return () => clearInterval(timer);
  }, [interval]);
  return now;
}

export default function Settings() {
  const { session, user, company, logout } = useAuth();
  const navigate = useNavigate();
  const [prefs, setPrefs] = useState(readPreferences);
  const now = useNow();
  const minutesLeft = Math.max(0, Math.round((session.expiresAt - now) / 60_000));
  const update = (patch) => setPrefs(writePreferences(patch));

  return (
    <>
      <div className="heading"><div><p className="eyebrow">YOUR PREFERENCES</p><h1>Settings</h1><p className="sub">Your account, your session and the defaults of this browser.</p></div></div>
      <section className="card setting">
        <div><b>Account</b><p>{user?.name} · {user?.email}</p><p className="hint">Role {user?.role} · company {company?.name || user?.companyId}</p></div>
      </section>
      <section className="card setting">
        <div><b>Session</b><p>Signed in until {formatDate(session.expiresAt, { time: true })} ({minutesLeft} min left). You are signed out automatically when the token expires.</p></div>
        <button className="secondary-button" onClick={() => { logout(); navigate("/login", { replace: true }); }}><LogOut size={14} /> Sign out</button>
      </section>
      <section className="card setting">
        <div><b>Generate images by default</b><p>Pre-checks "Include images" when you create a campaign.</p></div>
        <input type="checkbox" checked={prefs.includeMedia} onChange={(e) => update({ includeMedia: e.target.checked })} aria-label="Generate images by default" />
      </section>
      <section className="card setting">
        <div><b>Start generating after the analysis</b><p>Pre-checks the automatic start when you create a campaign.</p></div>
        <input type="checkbox" checked={prefs.autoGenerate} onChange={(e) => update({ autoGenerate: e.target.checked })} aria-label="Start generating after the analysis" />
      </section>
      <section className="card setting">
        <div><b>API</b><p>All calls go through the API Gateway at {API_BASE_URL || window.location.origin}.</p></div>
      </section>
    </>
  );
}
