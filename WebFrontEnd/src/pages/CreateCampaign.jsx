import { useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { ArrowLeft, ArrowRight, Instagram, Linkedin, Video, Globe, CheckCircle2, ImageIcon } from "lucide-react";
import { briefFromText, briefProblem, createCampaign, uploadBrief } from "../api/campaigns.js";
import { CHANNELS, channelLabel } from "../lib/labels.js";
import { readPreferences, requestAutoGenerate } from "../lib/preferences.js";
import BriefInput, { briefFile, emptyBrief } from "../components/BriefInput.jsx";
import { ErrorNotice } from "../components/Feedback.jsx";

const ICONS = { LINKEDIN: Linkedin, INSTAGRAM: Instagram, TIKTOK: Video, WEB: Globe };

export default function CreateCampaign() {
  const navigate = useNavigate();
  const prefs = readPreferences();
  const [name, setName] = useState("");
  const [channels, setChannels] = useState(["LINKEDIN"]);
  const [brief, setBrief] = useState(emptyBrief);
  const [includeMedia, setIncludeMedia] = useState(prefs.includeMedia);
  const [autoGenerate, setAutoGenerate] = useState(prefs.autoGenerate);
  const [problems, setProblems] = useState([]);
  const [error, setError] = useState(null);
  const [step, setStep] = useState("");

  const toggle = (channel) => setChannels((list) => (list.includes(channel) ? list.filter((c) => c !== channel) : [...list, channel]));

  async function submit(event) {
    event.preventDefault();
    setError(null);
    const issues = [];
    if (!name.trim()) issues.push("Give the campaign a name.");
    if (!channels.length) issues.push("Select at least one channel.");
    const { file, problem } = briefFile(brief, name, { briefFromText, briefProblem });
    if (problem) issues.push(problem);
    setProblems(issues);
    if (issues.length) return;

    let campaign;
    try {
      setStep("Creating the campaign…");
      campaign = await createCampaign({ name: name.trim(), channels: CHANNELS.filter((c) => channels.includes(c)) });
    } catch (err) {
      setStep("");
      return setError(err);
    }
    try {
      setStep("Uploading the brief…");
      await uploadBrief(campaign.campaignId, file);
      if (autoGenerate) requestAutoGenerate(campaign.campaignId, { includeMedia });
      navigate(`/campaigns/${campaign.campaignId}`, { replace: true, state: { includeMedia } });
    } catch (err) {
      // The campaign exists: continue on its page, where the brief can be sent again.
      navigate(`/campaigns/${campaign.campaignId}`, { replace: true, state: { includeMedia, briefError: err.message } });
    }
  }

  const busy = Boolean(step);
  return (
    <>
      <Link className="back" to="/campaigns"><ArrowLeft size={13} /> Back to campaigns</Link>
      <div className="heading"><div><p className="eyebrow">NEW WORKFLOW</p><h1>Create a campaign</h1><p className="sub">Name it, choose its channels and give the brief. Brightfield analyses it, then generates the content.</p></div></div>
      <form className="card form" onSubmit={submit} noValidate>
        <h2>Campaign details</h2>
        <label>Campaign name *<input value={name} onChange={(e) => setName(e.target.value)} placeholder="e.g. Spring product launch" maxLength={200} disabled={busy} autoFocus /></label>
        <hr />
        <h2>Distribution channels *</h2>
        <p className="hint">Each channel gets its own texts (and an image if you ask for one), following its active best practices.</p>
        <div className="channels">
          {CHANNELS.map((channel) => {
            const Icon = ICONS[channel];
            const chosen = channels.includes(channel);
            return (
              <button type="button" key={channel} className={chosen ? "chosen" : ""} aria-pressed={chosen} onClick={() => toggle(channel)} disabled={busy}>
                <Icon size={17} />{channelLabel(channel)}{chosen && <CheckCircle2 size={14} />}
              </button>
            );
          })}
        </div>
        <hr />
        <h2>Campaign brief *</h2>
        <BriefInput value={brief} onChange={setBrief} disabled={busy} />
        <hr />
        <h2>Generation</h2>
        <label className="check-row"><input type="checkbox" checked={includeMedia} onChange={(e) => setIncludeMedia(e.target.checked)} disabled={busy} /><span><b><ImageIcon size={13} /> Also generate one image per channel</b><small>Images take longer than texts.</small></span></label>
        <label className="check-row"><input type="checkbox" checked={autoGenerate} onChange={(e) => setAutoGenerate(e.target.checked)} disabled={busy} /><span><b>Start generating as soon as the brief is analysed</b><small>Otherwise, review the analysis first and start it yourself.</small></span></label>
        {problems.length > 0 && <div className="validation-errors">{problems.map((p) => <p key={p}>{p}</p>)}</div>}
        <ErrorNotice error={error} compact />
        <div className="form-footer">
          <span className="hint">{step || "* Required fields"}</span>
          <button className="primary" disabled={busy}>{busy ? "Please wait…" : "Create campaign"} <ArrowRight size={14} /></button>
        </div>
      </form>
    </>
  );
}
