import { useEffect, useState } from "react";
import { Save, UploadCloud } from "lucide-react";
import { getBrandProfile, updateBrandProfile } from "../api/brand";
import { uploadCompanyLogo } from "../api/files";

const emptyProfile = {
  name: "", website: "", audience: "", tone: "", description: "", logoFileId: ""
};

export default function BrandProfile() {
  const [values, setValues] = useState(emptyProfile);
  const [logo, setLogo] = useState(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    let active = true;
    getBrandProfile()
      .then(data => {
        if (!active || !data) return;
        setValues({ ...emptyProfile, ...data });
      })
      .catch(err => {
        if (active) setError(`Could not load brand profile: ${err.message}`);
      })
      .finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, []);

  function change(event) {
    setValues(current => ({ ...current, [event.target.name]: event.target.value }));
    setMessage("");
  }

  async function save(event) {
    event.preventDefault();
    setBusy(true);
    setError("");
    setMessage("");
    try {
      let logoFileId = values.logoFileId;
      if (logo) {
        const uploaded = await uploadCompanyLogo(logo);
        // The exact response property must match File Service's OpenAPI contract.
        logoFileId = uploaded.fileId || uploaded.id;
        if (!logoFileId) {
          throw new Error("Logo upload response did not contain fileId. Check the File Service response schema.");
        }
      }
      await updateBrandProfile({ ...values, logoFileId });
      setValues(current => ({ ...current, logoFileId }));
      setLogo(null);
      setMessage("Brand profile saved.");
    } catch (err) {
      setError(err.status === 404
        ? "Logo file not found or it belongs to another company."
        : err.message);
    } finally {
      setBusy(false);
    }
  }

  return <>
    <div className="heading">
      <div><p className="eyebrow">WORKSPACE IDENTITY</p><h1>Brand profile</h1>
        <p className="sub">Manage the company information used to create campaigns.</p></div>
      <button className="primary" form="brand-profile-form" disabled={busy || loading}>
        <Save size={16}/> {busy ? "Saving…" : "Save changes"}
      </button>
    </div>
    <form id="brand-profile-form" className="card form" onSubmit={save}>
      <h2>Brand information</h2>
      {loading ? <p>Loading brand profile…</p> : <>
        {[
          ["name", "Brand name"], ["website", "Website"],
          ["description", "Brand description"], ["audience", "Target audience"],
          ["tone", "Brand tone"]
        ].map(([key, label]) => <label key={key}>{label}
          {key === "description"
            ? <textarea name={key} rows="3" value={values[key] || ""} onChange={change}/>
            : <input name={key} value={values[key] || ""} onChange={change}/>}
        </label>)}
        <label>Company logo
          <input type="file" accept="image/png,image/jpeg,image/webp,image/svg+xml" onChange={e => setLogo(e.target.files?.[0] || null)}/>
          <small>{logo ? `Selected: ${logo.name}` : values.logoFileId ? `Current file ID: ${values.logoFileId}` : "Choose a logo to upload."}</small>
        </label>
      </>}
      {message && <p className="message">{message}</p>}
      {error && <p className="form-error">{error}</p>}
      <p className="notification-note">Logo upload uses a raw file body, not multipart. Confirm the public POST /api/v1/files route and response fields with the Gateway/File Service owners.</p>
    </form>
  </>;
}
