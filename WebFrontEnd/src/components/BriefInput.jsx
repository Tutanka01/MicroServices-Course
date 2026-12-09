import { useRef } from "react";
import { FileText, PenLine, UploadCloud, X } from "lucide-react";
import { BRIEF_EXTENSIONS } from "../api/campaigns.js";
import { formatBytes } from "../lib/format.js";

/** The brief, written in the page or as a file. value: {mode: "write"|"file", text, file}. */
export default function BriefInput({ value, onChange, disabled = false }) {
  const input = useRef(null);
  const set = (patch) => onChange({ ...value, ...patch });

  return (
    <div className="brief-input">
      <div className="segmented" role="tablist">
        <button type="button" role="tab" aria-selected={value.mode === "write"} className={value.mode === "write" ? "selected" : ""} onClick={() => set({ mode: "write" })} disabled={disabled}><PenLine size={14} /> Write the brief</button>
        <button type="button" role="tab" aria-selected={value.mode === "file"} className={value.mode === "file" ? "selected" : ""} onClick={() => set({ mode: "file" })} disabled={disabled}><UploadCloud size={14} /> Upload a file</button>
      </div>
      {value.mode === "write" ? (
        <label>
          Describe what you want to communicate
          <textarea value={value.text} onChange={(e) => set({ text: e.target.value })} rows={7} disabled={disabled} maxLength={20000}
            placeholder={"Product, audience, key messages, tone of voice, call to action…\n\nWrite full sentences: the analysis extracts the summary and key messages from them."} />
          <small className="hint">{value.text.trim().length} characters · sent as a Markdown brief</small>
        </label>
      ) : (
        <>
          <input ref={input} type="file" hidden accept={BRIEF_EXTENSIONS.join(",")} onChange={(e) => { set({ file: e.target.files?.[0] || null }); e.target.value = ""; }} />
          {value.file ? (
            <div className="file-row">
              <span><FileText size={16} /><b>{value.file.name}</b><small>{formatBytes(value.file.size)}</small></span>
              <button type="button" className="icon-button" onClick={() => set({ file: null })} aria-label={`Remove ${value.file.name}`} disabled={disabled}><X size={15} /></button>
            </div>
          ) : (
            <div className="upload" onDragOver={(e) => e.preventDefault()} onDrop={(e) => { e.preventDefault(); if (!disabled && e.dataTransfer.files?.[0]) set({ file: e.dataTransfer.files[0] }); }}>
              <UploadCloud size={22} />
              <span><b>Drop your brief here</b><small>PDF, DOCX, PPTX, TXT or MD · 20 MB maximum</small></span>
              <button type="button" onClick={() => input.current?.click()} disabled={disabled}>Browse files</button>
            </div>
          )}
        </>
      )}
    </div>
  );
}

export const emptyBrief = () => ({ mode: "write", text: "", file: null });

/** The File to upload, or a validation message. */
export function briefFile(value, campaignName, { briefFromText, briefProblem }) {
  if (value.mode === "write") {
    if (value.text.trim().length < 30) return { problem: "Write at least a few sentences (30 characters or more) in the brief." };
    return { file: briefFromText(value.text.trim(), campaignName) };
  }
  const problem = briefProblem(value.file);
  return problem ? { problem } : { file: value.file };
}
