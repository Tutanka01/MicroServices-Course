import { useEffect, useState } from "react";
import { Save } from "lucide-react";
import { getBrandProfile, updateBrandProfile } from "../api/brand";
import { uploadCompanyLogo } from "../api/files";

const emptyProfile = { name: "", logoFileId: null, colours: [], mission: "", vision: "", background: "", website: "", audience: "", tone: "" };

export default function BrandProfile() {
  const [values, setValues] = useState(emptyProfile);
  const [colourText, setColourText] = useState("");
  const [logo, setLogo] = useState(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    let active = true;
    getBrandProfile().then(data => {
      if (!active) return;
      setValues({ ...emptyProfile, ...data, colours: Array.isArray(data?.colours) ? data.colours : [] });
      setColourText((data?.colours || []).join(", "));
    }).catch(err => { if (active) setError(err.message); }).finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, []);

  function change(event) { setValues(current => ({ ...current, [event.target.name]: event.target.value })); setMessage(""); }

  async function save(event) {
    event.preventDefault(); setBusy(true); setError(""); setMessage("");
    try {
      let logoFileId = values.logoFileId;
      if (logo) { const result = await uploadCompanyLogo(logo); logoFileId = result.fileId; }
      const colours = colourText.split(",").map(x => x.trim()).filter(Boolean);
      const payload = { ...values, colours, logoFileId };
      const saved = await updateBrandProfile(payload);
      setValues({ ...payload, ...(saved || {}) }); setLogo(null); setMessage("Brand profile saved successfully.");
    } catch (err) { setError(err.message || "Could not save brand profile."); }
    finally { setBusy(false); }
  }

  return <><div className="heading"><div><p className="eyebrow">WORKSPACE IDENTITY</p><h1>Brand profile</h1><p className="sub">Manage the company information used to create campaigns.</p></div><button className="primary" form="brand-profile-form" disabled={busy || loading}><Save size={16} /> {busy ? "Saving…" : "Save changes"}</button></div>
    <form id="brand-profile-form" className="card form" onSubmit={save}><h2>Brand information</h2>{loading ? <p>Loading brand profile…</p> : <>
      <label>Brand name<input name="name" value={values.name} onChange={change} required minLength={1} maxLength={100} /></label>
      <label>Website<input name="website" type="url" value={values.website} onChange={change} placeholder="https://example.com" maxLength={300} /></label>
      <label>Brand colours (comma-separated hex values)<input value={colourText} onChange={e => setColourText(e.target.value)} placeholder="#1A2B3C, #FFFFFF" /></label>
      <label>Mission<textarea name="mission" rows="3" value={values.mission} onChange={change} maxLength={2000} /></label>
      <label>Vision<textarea name="vision" rows="3" value={values.vision} onChange={change} maxLength={2000} /></label>
      <label>Brand description / background<textarea name="background" rows="3" value={values.background} onChange={change} maxLength={2000} /></label>
      <label>Target audience<textarea name="audience" rows="3" value={values.audience} onChange={change} maxLength={2000} /></label>
      <label>Brand tone<input name="tone" value={values.tone} onChange={change} maxLength={200} /></label>
      <label>Company logo (PNG or JPEG, max 2 MiB)<input type="file" accept="image/png,image/jpeg" onChange={e => setLogo(e.target.files?.[0] || null)} /><small>{logo ? `Selected: ${logo.name}` : values.logoFileId ? `Current file ID: ${values.logoFileId}` : "No logo uploaded."}</small></label>
    </>}{message && <p className="message">{message}</p>}{error && <p className="form-error">{error}</p>}</form></>;
}
