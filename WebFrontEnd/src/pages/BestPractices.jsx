import { useState } from "react";
import { History } from "lucide-react";
import { getAllGuidelines, getGuideline, getGuidelineVersions } from "../api/bestPractices.js";
import { assetKindLabel, channelLabel } from "../lib/labels.js";
import { formatDate } from "../lib/format.js";
import { useResource } from "../lib/hooks.js";
import { ErrorNotice, Spinner } from "../components/Feedback.jsx";

const LIMIT_LABELS = { maxChars: "max characters", minWords: "min words", maxWords: "max words", minHashtags: "min hashtags", maxHashtags: "max hashtags" };

export default function BestPractices() {
  const res = useResource((o) => getAllGuidelines(o), []);
  return (
    <>
      <div className="heading"><div><p className="eyebrow">GUIDANCE</p><h1>Best practices</h1><p className="sub">The channel rules every generation follows. A job keeps the versions that were active when it started.</p></div></div>
      {res.loading && !res.data && <Spinner label="Loading channel guidelines…" />}
      <ErrorNotice error={res.error} onRetry={res.reload} />
      <div className="practice-grid">
        {(res.data || []).map((entry) => <ChannelGuideline key={entry.channel} {...entry} />)}
      </div>
    </>
  );
}

function ChannelGuideline({ channel, guideline: active, error }) {
  const [versions, setVersions] = useState(null);
  const [shown, setShown] = useState(active);
  const [state, setState] = useState({ busy: false, error: null });

  async function openHistory() {
    setState({ busy: true, error: null });
    try {
      setVersions(await getGuidelineVersions(channel));
      setState({ busy: false, error: null });
    } catch (err) {
      setState({ busy: false, error: err });
    }
  }
  async function pick(version) {
    setState({ busy: true, error: null });
    try {
      setShown(await getGuideline(channel, version));
      setState({ busy: false, error: null });
    } catch (err) {
      setState({ busy: false, error: err });
    }
  }

  const guideline = shown || active;
  return (
    <article className="card practice">
      <span>{channel}</span>
      <h2>{channelLabel(channel)}</h2>
      {error ? (
        <p className="hint">{error.status === 404 ? "No active guideline: campaigns on this channel cannot be generated yet." : error.message}</p>
      ) : (
        <>
          <p className="practice-meta">
            <b>{guideline.version}</b> {guideline.active ? <span className="status completed">Active</span> : <span className="status pending">Archived</span>} · published {formatDate(guideline.publishedAt)}
          </p>
          {guideline.changeNote && <p className="hint">{guideline.changeNote}</p>}
          <ul>{(guideline.rules || []).map((rule, i) => <li key={i}>{rule}</li>)}</ul>
          {guideline.formatSpecifications && Object.keys(guideline.formatSpecifications).length > 0 && (
            <>
              <h3>Format limits</h3>
              <div className="spec-list">
                {Object.entries(guideline.formatSpecifications).map(([kind, spec]) => (
                  <p key={kind}><b>{assetKindLabel(kind)}</b> {Object.entries(spec).map(([k, v]) => `${LIMIT_LABELS[k] || k}: ${v}`).join(" · ")}</p>
                ))}
              </div>
            </>
          )}
          <div className="practice-history">
            {versions ? (
              <select value={guideline.version} onChange={(e) => pick(e.target.value)} disabled={state.busy} aria-label={`${channelLabel(channel)} versions`}>
                {versions.map((v) => <option key={v.version} value={v.version}>{v.version}{v.active ? " (active)" : ""} · {formatDate(v.publishedAt)}</option>)}
              </select>
            ) : (
              <button type="button" className="text-button" onClick={openHistory} disabled={state.busy}><History size={12} /> Version history</button>
            )}
            {state.busy && <Spinner inline label="" />}
          </div>
          <ErrorNotice error={state.error} compact />
        </>
      )}
    </article>
  );
}

