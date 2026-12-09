import { useEffect, useRef, useState } from "react";
import { CheckCircle2, ImagePlus, Plus, Save, X } from "lucide-react";
import { useAuth } from "../auth.jsx";
import { COLOUR_PATTERN, getBrandProfile, MAX_COLOURS, profileGaps, updateBrandProfile, WEBSITE_PATTERN } from "../api/brand.js";
import { logoProblem, uploadCompanyLogo } from "../api/files.js";
import { formatDate } from "../lib/format.js";
import { useResource } from "../lib/hooks.js";
import { ErrorNotice, Spinner } from "../components/Feedback.jsx";
import FilePreview from "../components/FilePreview.jsx";

const EMPTY = { name: "", logoFileId: null, colours: [], mission: "", vision: "", background: "", website: "", audience: "", tone: "" };

export default function BrandProfile() {
  const { setCompany } = useAuth();
  const profileRes = useResource((o) => getBrandProfile(o), []);
  const [values, setValues] = useState(EMPTY);
  const [newColour, setNewColour] = useState("#6F63C8");
  const [logo, setLogo] = useState(null);
  const [logoUrl, setLogoUrl] = useState(null);
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);
  const [error, setError] = useState(null);
  const [problems, setProblems] = useState([]);
  const logoInput = useRef(null);
  const profile = profileRes.data;

  useEffect(() => {
    if (profile) setValues({ ...EMPTY, ...profile, colours: Array.isArray(profile.colours) ? profile.colours : [] });
  }, [profile]);

  useEffect(() => {
    if (!logo) return setLogoUrl(null);
    const url = URL.createObjectURL(logo);
    setLogoUrl(url);
    return () => URL.revokeObjectURL(url);
  }, [logo]);

  const change = (event) => {
    setValues((v) => ({ ...v, [event.target.name]: event.target.value }));
    setSaved(false);
  };

  function addColour() {
    const colour = newColour.trim().toUpperCase();
    if (!COLOUR_PATTERN.test(colour)) return setProblems(["A colour is a hex value such as #1A2B3C."]);
    if (values.colours.includes(colour)) return;
    if (values.colours.length >= MAX_COLOURS) return setProblems([`At most ${MAX_COLOURS} colours.`]);
    setProblems([]);
    setSaved(false);
    setValues((v) => ({ ...v, colours: [...v.colours, colour] }));
  }

  function chooseLogo(file) {
    const problem = file && logoProblem(file);
    if (problem) return setProblems([problem]);
    setProblems([]);
    setSaved(false);
    setLogo(file || null);
  }

  async function save(event) {
    event.preventDefault();
    setError(null);
    setSaved(false);
    const issues = [];
    if (!values.name.trim()) issues.push("The brand name is required.");
    if (values.website.trim() && !WEBSITE_PATTERN.test(values.website.trim())) issues.push("The website must start with http:// or https://.");
    setProblems(issues);
    if (issues.length) return;
    setBusy(true);
    try {
      let logoFileId = values.logoFileId;
      if (logo) logoFileId = (await uploadCompanyLogo(logo)).fileId; // then the profile points to it
      const next = await updateBrandProfile({ ...values, logoFileId });
      profileRes.setData(next);
      setCompany(next);
      setLogo(null);
      setSaved(true);
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  }

  if (profileRes.loading && !profile) return <Spinner label="Loading brand profile…" />;
  if (profileRes.error && !profile) return <ErrorNotice error={profileRes.error} onRetry={profileRes.reload} />;

  const gaps = profileGaps({ ...values, logoFileId: logo ? "pending" : values.logoFileId });
  return (
    <>
      <div className="heading">
        <div>
          <p className="eyebrow">WORKSPACE IDENTITY</p>
          <h1>Brand profile</h1>
          <p className="sub">Used by every generation. Each save creates a new version; running jobs keep the version they started with.</p>
        </div>
        <button className="primary" form="brand-profile-form" disabled={busy}><Save size={16} /> {busy ? "Saving…" : "Save changes"}</button>
      </div>

      <div className={gaps.length ? "callout warning" : "callout success"}>
        <CheckCircle2 size={18} />
        <div>
          <b>{gaps.length ? "Not ready for generation yet" : "Ready for generation"}</b>
          <p>{gaps.length ? `Still missing: ${gaps.join(", ")}.` : "Name, logo and colours are set."} Current version: {profile?.version || "—"}, saved {formatDate(profile?.updatedAt, { time: true })}.</p>
        </div>
      </div>

      <form id="brand-profile-form" className="card form" onSubmit={save} noValidate>
        <h2>Identity</h2>
        <label>Brand name *<input name="name" value={values.name} onChange={change} required maxLength={100} /></label>
        <label>Website<input name="website" type="url" value={values.website} onChange={change} placeholder="https://example.com" maxLength={300} /></label>

        <div className="logo-field">
          <div className="logo-box">
            {logoUrl ? <img src={logoUrl} alt="New logo" /> : values.logoFileId ? <FilePreview fileId={values.logoFileId} contentType="image/*" alt="Current logo" variant="logo" /> : <ImagePlus size={26} />}
          </div>
          <div>
            <b>Logo *</b>
            <p className="hint">PNG or JPEG, 2 MB maximum. {logo ? `Selected: ${logo.name} (uploaded when you save).` : ""}</p>
            <input ref={logoInput} type="file" hidden accept="image/png,image/jpeg" onChange={(e) => { chooseLogo(e.target.files?.[0]); e.target.value = ""; }} />
            <button type="button" className="secondary-button" onClick={() => logoInput.current?.click()} disabled={busy}>{values.logoFileId || logo ? "Change logo" : "Upload logo"}</button>
            {logo && <button type="button" className="text-button" onClick={() => setLogo(null)}>Cancel</button>}
          </div>
        </div>

        <div>
          <b>Brand colours *</b>
          <p className="hint">Up to {MAX_COLOURS} hex colours.</p>
          <div className="colour-list">
            {values.colours.map((colour) => (
              <span className="colour-chip" key={colour}>
                <i style={{ background: colour }} />{colour}
                <button type="button" aria-label={`Remove ${colour}`} onClick={() => { setSaved(false); setValues((v) => ({ ...v, colours: v.colours.filter((c) => c !== colour) })); }}><X size={12} /></button>
              </span>
            ))}
            {values.colours.length < MAX_COLOURS && (
              <span className="colour-add">
                <input type="color" value={COLOUR_PATTERN.test(newColour) ? newColour : "#000000"} onChange={(e) => setNewColour(e.target.value.toUpperCase())} aria-label="Pick a colour" />
                <input value={newColour} onChange={(e) => setNewColour(e.target.value)} maxLength={7} aria-label="Colour hex value" onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); addColour(); } }} />
                <button type="button" className="secondary-button" onClick={addColour}><Plus size={13} /> Add</button>
              </span>
            )}
          </div>
        </div>

        <hr />
        <h2>Voice and context</h2>
        <label>Brand tone<input name="tone" value={values.tone} onChange={change} maxLength={200} placeholder="e.g. Warm, confident, jargon-free" /></label>
        <label>Target audience<textarea name="audience" rows="3" value={values.audience} onChange={change} maxLength={2000} /></label>
        <label>Mission<textarea name="mission" rows="3" value={values.mission} onChange={change} maxLength={2000} /></label>
        <label>Vision<textarea name="vision" rows="3" value={values.vision} onChange={change} maxLength={2000} /></label>
        <label>Background<textarea name="background" rows="3" value={values.background} onChange={change} maxLength={2000} /></label>

        {problems.length > 0 && <div className="validation-errors">{problems.map((p) => <p key={p}>{p}</p>)}</div>}
        <ErrorNotice error={error} compact />
        {saved && <p className="message">Brand profile saved as {profile?.version}.</p>}
      </form>
    </>
  );
}
