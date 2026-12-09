import { useEffect, useState } from "react";
import { getAllBestPractices } from "../api/bestPractices";

export default function BestPractices() {
  const [guidelines, setGuidelines] = useState({});
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  useEffect(() => {
    let active = true;
    getAllBestPractices().then(data => { if (active) setGuidelines(data); })
      .catch(err => { if (active) setError(err.message); })
      .finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, []);
  return <><div className="heading"><div><p className="eyebrow">GUIDANCE</p><h1>Best practices</h1><p className="sub">Published channel guidelines from the Best Practices service.</p></div></div>
    {loading && <p>Loading channel guidelines…</p>}{error && <p className="form-error">{error}</p>}
    <div className="practice-grid">{Object.entries(guidelines).map(([channel, data]) => <article className="card practice" key={channel}><span>{channel}</span><h2>{channel.charAt(0) + channel.slice(1).toLowerCase()}</h2><p><b>Version:</b> {data.version} {data.active ? "· Active" : "· Archived"}</p>{data.changeNote && <p>{data.changeNote}</p>}<ul>{(data.rules || []).map((rule, i) => <li key={i}>{rule}</li>)}</ul>{data.formatSpecifications && <><h3>Format specifications</h3>{Object.entries(data.formatSpecifications).map(([format, spec]) => <p key={format}><b>{format}:</b> {Object.entries(spec).map(([k, v]) => `${k}: ${v}`).join(" · ")}</p>)}</>}</article>)}</div>
  </>;
}
