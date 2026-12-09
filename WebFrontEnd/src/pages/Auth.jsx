import { useState } from "react";
import { Link, Navigate, useLocation, useNavigate } from "react-router-dom";
import { Sparkles, Eye, EyeOff, ArrowRight } from "lucide-react";
import { EMAIL_PATTERN, PASSWORD_MAX, passwordProblem } from "../api/auth.js";
import { useAuth } from "../auth.jsx";
import { ErrorNotice } from "../components/Feedback.jsx";

export default function Auth({ mode = "login" }) {
  const isRegister = mode === "register";
  const { session, login, register, notice } = useAuth();
  const navigate = useNavigate();
  const location = useLocation();
  const [form, setForm] = useState({ fullName: "", companyName: "", email: "", password: "" });
  const [show, setShow] = useState(false);
  const [error, setError] = useState(null);
  const [busy, setBusy] = useState(false);
  const from = typeof location.state?.from === "string" && location.state.from.startsWith("/") ? location.state.from : "/dashboard";

  if (session) return <Navigate to={from} replace />;

  const change = (event) => setForm((f) => ({ ...f, [event.target.name]: event.target.value }));

  async function submit(event) {
    event.preventDefault();
    setError(null);
    if (isRegister && (!form.fullName.trim() || !form.companyName.trim())) return setError("Enter your full name and your company name.");
    if (!EMAIL_PATTERN.test(form.email.trim())) return setError("Enter a valid email address.");
    if (isRegister) {
      const problem = passwordProblem(form.password);
      if (problem) return setError(problem);
    } else if (!form.password) {
      return setError("Enter your password.");
    }
    setBusy(true);
    try {
      if (isRegister) await register(form);
      else await login(form);
      navigate(from, { replace: true });
    } catch (err) {
      if (err.code === "CONFLICT") setError("An account already exists for this email. Sign in instead.");
      else setError(err);
      setBusy(false);
    }
  }

  return (
    <div className="auth-page">
      <div className="auth-brand">
        <span className="brand-icon"><Sparkles /></span>
        <div><b>brightfield</b><small>CONTENT STUDIO</small></div>
      </div>
      <div className="auth-card card">
        <div className="eyebrow">YOUR CONTENT WORKSPACE</div>
        <h1>{isRegister ? "Create your account" : "Welcome back"}</h1>
        <p className="sub">{isRegister ? "Create your company workspace and start on-brand campaigns." : "Sign in to continue to your workspace."}</p>
        {notice && !isRegister && <p className="message">{notice}</p>}
        <form onSubmit={submit} className="auth-form" noValidate>
          {isRegister && (
            <>
              <label>Full name<input name="fullName" value={form.fullName} onChange={change} placeholder="Your full name" autoComplete="name" required maxLength={100} /></label>
              <label>Company name<input name="companyName" value={form.companyName} onChange={change} placeholder="Your company" autoComplete="organization" required maxLength={100} /></label>
            </>
          )}
          <label>Email address<input name="email" type="email" value={form.email} onChange={change} placeholder="you@company.com" autoComplete="email" required maxLength={254} autoFocus={!isRegister} /></label>
          <label>
            Password
            <div className="password-wrap">
              <input name="password" type={show ? "text" : "password"} value={form.password} onChange={change} placeholder={isRegister ? "12 to 64 characters" : "Your password"} autoComplete={isRegister ? "new-password" : "current-password"} required maxLength={PASSWORD_MAX} />
              <button type="button" className="icon-button" onClick={() => setShow(!show)} aria-label={show ? "Hide password" : "Show password"}>{show ? <EyeOff size={16} /> : <Eye size={16} />}</button>
            </div>
          </label>
          <ErrorNotice error={error} compact />
          <button className="primary full" disabled={busy}>
            {busy ? "Please wait…" : isRegister ? "Create account" : "Sign in"}<ArrowRight size={15} />
          </button>
        </form>
        <p className="auth-switch">
          {isRegister ? "Already have an account?" : "New to Brightfield?"}{" "}
          <Link to={isRegister ? "/login" : "/register"} state={location.state}>{isRegister ? "Sign in" : "Create an account"}</Link>
        </p>
      </div>
    </div>
  );
}
