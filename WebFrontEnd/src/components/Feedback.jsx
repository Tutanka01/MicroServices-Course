import { AlertCircle, Loader2, RefreshCw } from "lucide-react";

export function Spinner({ label = "Loading…", inline = false }) {
  return (
    <div className={inline ? "spinner inline" : "spinner"} role="status" aria-live="polite">
      <Loader2 size={inline ? 14 : 20} className="spin" />
      <span>{label}</span>
    </div>
  );
}

/** An API error, with its reference (X-Correlation-ID) and an optional retry. */
export function ErrorNotice({ error, onRetry, compact = false }) {
  if (!error) return null;
  const message = typeof error === "string" ? error : error.message || "Something went wrong.";
  const reference = typeof error === "object" ? error.correlationId : null;
  return (
    <div className={compact ? "error-notice compact" : "error-notice"} role="alert">
      <AlertCircle size={16} />
      <div>
        <p>{message}</p>
        {reference && <small>Reference: {reference}</small>}
      </div>
      {onRetry && (
        <button type="button" className="text-button" onClick={onRetry}>
          <RefreshCw size={12} /> Try again
        </button>
      )}
    </div>
  );
}

export function EmptyState({ icon: Icon, title, children, action }) {
  return (
    <div className="empty-state">
      {Icon && <span className="empty-icon"><Icon size={22} /></span>}
      <b>{title}</b>
      {children && <p>{children}</p>}
      {action}
    </div>
  );
}
