import { useEffect, useState } from "react";
import { FileText, ImageOff, Video } from "lucide-react";
import { cachedFileBlob } from "../api/files.js";
import Markdown from "./Markdown.jsx";
import { Spinner } from "./Feedback.jsx";

const isImage = (type) => String(type || "").startsWith("image/");
const isVideo = (type) => String(type || "").startsWith("video/");
const isText = (type) => /^text\/|json/.test(String(type || ""));

/**
 * Preview of a stored file. The bytes come from GET /api/v1/files/{id}/download with the
 * user's token (an <img src> cannot send it), turned into an object URL or text.
 */
export default function FilePreview({ fileId, contentType, alt = "", variant = "card", maxChars }) {
  const [state, setState] = useState({ loading: true });

  useEffect(() => {
    if (!fileId) return undefined;
    let cancelled = false;
    let objectUrl = null;
    setState({ loading: true });
    cachedFileBlob(fileId)
      .then(async (blob) => {
        if (cancelled) return;
        const type = contentType || blob.type;
        if (isText(type)) {
          const text = await blob.text();
          if (!cancelled) setState({ text });
        } else {
          objectUrl = URL.createObjectURL(blob);
          setState({ url: objectUrl, type });
        }
      })
      .catch((error) => !cancelled && setState({ error }));
    return () => {
      cancelled = true;
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [fileId, contentType]);

  if (!fileId) return <div className="preview-fallback"><ImageOff size={24} /><span>No file</span></div>;
  if (state.loading) return <div className="preview-fallback"><Spinner inline label="Loading preview…" /></div>;
  if (state.error) return <div className="preview-fallback"><ImageOff size={24} /><span>Preview unavailable</span></div>;
  if (state.text !== undefined) {
    const text = maxChars && state.text.length > maxChars ? `${state.text.slice(0, maxChars).trimEnd()}…` : state.text;
    return variant === "card" ? <div className="text-preview"><Markdown source={text} /></div> : <Markdown source={text} className="markdown large" />;
  }
  if (isImage(state.type)) return <img className={`file-image ${variant}`} src={state.url} alt={alt} />;
  if (isVideo(state.type)) return <video className={`file-image ${variant}`} src={state.url} controls preload="metadata" />;
  return (
    <div className="preview-fallback">
      {isVideo(contentType) ? <Video size={24} /> : <FileText size={24} />}
      <span>No preview for this file type</span>
    </div>
  );
}
