/** Status badge. tone: pending, processing, completed, warning, failed, info. */
export default function Status({ label, tone = "pending", pulse = false }) {
  return (
    <span className={`status ${tone}${pulse ? " pulse" : ""}`}>
      {pulse && <span className="status-dot" aria-hidden="true" />}
      {label}
    </span>
  );
}
