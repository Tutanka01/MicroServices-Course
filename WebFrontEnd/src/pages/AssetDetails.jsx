import { useState } from "react";
import { Link, useParams } from "react-router-dom";
import { AlertCircle, ArrowLeft, CheckCircle2, Clock3, Copy, Download, RefreshCw } from "lucide-react";
import { getJob, retryFailedAssets } from "../api/campaigns.js";
import { cachedFileBlob, saveBlob } from "../api/files.js";
import { assetKindLabel, channelLabel, isJobActive, isJobFinished, taskStatus } from "../lib/labels.js";
import { extensionFor, formatBytes, shortId } from "../lib/format.js";
import { usePolling, useResource } from "../lib/hooks.js";
import { EmptyState, ErrorNotice, Spinner } from "../components/Feedback.jsx";
import FilePreview from "../components/FilePreview.jsx";
import Status from "../components/Status.jsx";

export default function AssetDetails() {
  const { campaignId, jobId, taskId } = useParams();
  const jobRes = useResource((o) => getJob(campaignId, jobId, o), [campaignId, jobId]);
  const job = jobRes.data;
  const task = job?.tasks?.find((t) => t.taskId === taskId);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState(null);
  const [copied, setCopied] = useState(false);

  usePolling(async (o) => jobRes.setData(await getJob(campaignId, jobId, o)), { active: isJobActive(job), interval: 2500 });

  const back = `/campaigns/${campaignId}?job=${encodeURIComponent(jobId)}`;
  if (jobRes.loading && !job) return <Spinner label="Loading the asset…" />;
  if (jobRes.error && !job) return <><Link className="back" to={back}><ArrowLeft size={13} /> Back to campaign</Link><ErrorNotice error={jobRes.error} onRetry={jobRes.reload} /></>;
  if (!task) return <><Link className="back" to={back}><ArrowLeft size={13} /> Back to campaign</Link><div className="card"><EmptyState icon={AlertCircle} title="Asset not found">It is not part of this generation job.</EmptyState></div></>;

  const status = taskStatus(task.status);
  const title = `${channelLabel(task.channel)} · ${assetKindLabel(task.assetKind)}`;
  const output = task.outputs?.[0];
  const isText = output && /^text\//.test(output.contentType);

  async function download(file) {
    setBusy("download");
    setError(null);
    try {
      const blob = await cachedFileBlob(file.fileId);
      const name = `${task.channel || "asset"}-${task.assetKind || "file"}`.toLowerCase().replace(/_/g, "-");
      saveBlob(blob, `${name}.${extensionFor(file.contentType)}`);
    } catch (err) {
      setError(err);
    } finally {
      setBusy("");
    }
  }

  async function copyText() {
    setError(null);
    try {
      const text = await (await cachedFileBlob(output.fileId)).text();
      await navigator.clipboard.writeText(text);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch (err) {
      setError(err.message ? err : "Copy failed: your browser refused clipboard access.");
    }
  }

  async function retry() {
    setBusy("retry");
    setError(null);
    try {
      await retryFailedAssets(campaignId, jobId, [taskId]);
      jobRes.setData(await getJob(campaignId, jobId));
    } catch (err) {
      setError(err);
    } finally {
      setBusy("");
    }
  }

  return (
    <>
      <Link className="back" to={back}><ArrowLeft size={13} /> Back to campaign</Link>
      <div className="heading asset-detail-heading">
        <div><p className="eyebrow">ASSET · {shortId(task.taskId)}</p><h1>{title}</h1><p className="sub">Generation job {shortId(jobId)}</p></div>
        <Status label={status.label} tone={status.tone} pulse={task.status === "DISPATCHED"} />
      </div>
      <ErrorNotice error={error} />
      <div className="asset-detail-grid">
        <section className="card asset-detail-preview">
          <div className={`asset-detail-preview-stage${isText ? " text" : ""}`}>
            {task.status === "SUCCEEDED" && output ? (
              <FilePreview fileId={output.fileId} contentType={output.contentType} alt={title} variant="full" />
            ) : (
              <div className="asset-no-preview">
                {task.status === "FAILED" ? <AlertCircle size={42} /> : <Clock3 size={42} />}
                <b>{task.status === "FAILED" ? "Generation failed" : "Not generated yet"}</b>
                <span>{task.status === "FAILED" ? task.error?.message || "The worker reported an error." : "This page updates by itself when the asset is ready."}</span>
              </div>
            )}
          </div>
          <div className="asset-preview-actions">
            {output && <button className="primary" onClick={() => download(output)} disabled={busy === "download"}><Download size={14} /> {busy === "download" ? "Downloading…" : "Download"}</button>}
            {isText && <button className="secondary-button" onClick={copyText}><Copy size={14} /> {copied ? "Copied" : "Copy text"}</button>}
            {task.status === "FAILED" && isJobFinished(job) && <button className="secondary-button" onClick={retry} disabled={busy === "retry"}><RefreshCw size={14} /> {busy === "retry" ? "Retrying…" : "Retry this asset"}</button>}
            {task.status === "FAILED" && !isJobFinished(job) && <span className="hint">You can retry once the whole job has finished.</span>}
          </div>
        </section>
        <aside className="card asset-metadata">
          <h2>Asset information</h2>
          <div className="metadata-item"><span>Channel</span><b>{channelLabel(task.channel)}</b></div>
          <div className="metadata-item"><span>Asset</span><b>{assetKindLabel(task.assetKind)}</b></div>
          <div className="metadata-item"><span>Type</span><b>{task.taskType === "MEDIA_GENERATION" ? "Media" : "Text"}</b></div>
          <div className="metadata-item"><span>Status</span><Status label={status.label} tone={status.tone} /></div>
          <div className="metadata-item"><span>Attempt</span><b>{task.attempt || "—"}{task.run > 1 ? ` (run ${task.run})` : ""}</b></div>
          {(task.outputs || []).map((file) => (
            <div className="metadata-item" key={file.fileId}><span>File</span><b>{file.contentType} · {formatBytes(file.sizeBytes)}</b></div>
          ))}
          {task.error && <div className="asset-error-box"><AlertCircle size={15} /><div><b>{task.error.code || "Generation error"}</b><p>{task.error.message}</p></div></div>}
          {task.status === "SUCCEEDED" && <div className="asset-success-box"><CheckCircle2 size={15} /> Asset generated successfully</div>}
          {(task.status === "PENDING" || task.status === "DISPATCHED") && <div className="asset-processing-box"><Clock3 size={15} /> Generation is in progress</div>}
        </aside>
      </div>
    </>
  );
}
