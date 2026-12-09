import { useState } from "react";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { Sparkles, Eye, EyeOff, ArrowRight } from "lucide-react";
import { login, register, saveSession } from "../api/auth";
import { useStore } from "../store.jsx";

export default function Auth({ mode = "login" }) {
  const isRegister = mode === "register";
  const [fullName, setFullName] = useState("");
  const [companyName, setCompanyName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [show, setShow] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const { setUser } = useStore();
  const nav = useNavigate();
  const loc = useLocation();

  async function submit(event) {
    event.preventDefault();
    setError("");
    if (isRegister && (!fullName.trim() || !companyName.trim())) return setError("Enter your full name and company name.");
    if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) return setError("Enter a valid email address.");
    if (
  isRegister &&
  (password.length < 12 ||
    password.length > 64 ||
    new TextEncoder().encode(password).length > 72)
) {
  return setError("Password must contain 12 to 64 characters (maximum 72 bytes).");
}
    setBusy(true);
    try {
      if (isRegister) {
        await register({ email, password, companyName: companyName.trim(), fullName: fullName.trim() });
      }
      const response = await login({ email, password });
      const sessionUser = saveSession(response, { name: fullName || email.split("@")[0], email });
      setUser(sessionUser);
      nav(loc.state?.from || "/dashboard", { replace: true });
    } catch (err) {
      setError(err.message || "Authentication failed. Please try again.");
    } finally {
      setBusy(false);
    }
  }

  return <div className="auth-page"><div className="auth-brand"><span className="brand-icon"><Sparkles /></span><div><b>brightfield</b><small>CONTENT STUDIO</small></div></div><div className="auth-card card"><div className="eyebrow">YOUR CONTENT WORKSPACE</div><h1>{isRegister ? "Create your account" : "Welcome back"}</h1><p className="sub">{isRegister ? "Start creating on-brand campaigns with Brightfield." : "Sign in to continue to your workspace."}</p><form onSubmit={submit} className="auth-form">
    {isRegister && <><label>Full name<input value={fullName} onChange={e => setFullName(e.target.value)} placeholder="Your full name" autoComplete="name" required maxLength={100} /></label><label>Company name<input value={companyName} onChange={e => setCompanyName(e.target.value)} placeholder="Your company" required minLength={1} maxLength={100} /></label></>}
    <label>Email address<input type="email" value={email} onChange={e => setEmail(e.target.value)} placeholder="you@company.com" autoComplete="email" required /></label>
    <label>Password<div className="password-wrap"><input type={show ? "text" : "password"} value={password} onChange={e => setPassword(e.target.value)} placeholder={isRegister ? "12 to 64 characters" : "Your password"} autoComplete={isRegister ? "new-password" : "current-password"} required minLength={isRegister ? 12 : 1} /><button type="button" className="icon-button" onClick={() => setShow(!show)} aria-label={show ? "Hide password" : "Show password"}>{show ? <EyeOff size={16} /> : <Eye size={16} />}</button></div></label>
    {error && <p className="form-error">{error}</p>}<button className="primary full" disabled={busy}>{busy ? "Please wait…" : isRegister ? "Create account" : "Sign in"}<ArrowRight size={15} /></button></form><p className="auth-switch">{isRegister ? "Already have an account?" : "New to Brightfield?"} <Link to={isRegister ? "/login" : "/register"}>{isRegister ? "Sign in" : "Create an account"}</Link></p></div></div>;
}
