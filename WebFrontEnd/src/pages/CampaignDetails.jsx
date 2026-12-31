import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useLocation, useParams, useSearchParams } from "react-router-dom";
import { AlertCircle, ArrowLeft, CheckCircle2, Clock, Download, FileText, ImageIcon, Package, RefreshCw, Sparkles, Wand2 } from "lucide-react";
import { useAuth } from "../auth.jsx";
import { profileGaps } from "../api/brand.js";
import {
  briefFromText, briefProblem, getAnalysis, getCampaign, getJob, getPackageLink, listJobs, newIdempotencyKey,
  retryFailedAssets, startGeneration, uploadBrief,
} from "../api/campaigns.js";
import { ACTIVE_ANALYSIS_STATUSES, analysisStatus, assetKindLabel, channelLabel, isJobActive, isJobFinished, jobPercent, jobStatus, taskStatus } from "../lib/labels.js";
import { formatDate, shortId, timeAgo } from "../lib/format.js";
import { usePolling, useResource } from "../lib/hooks.js";
import { clearAutoGenerate, readPreferences, takeAutoGenerate } from "../lib/preferences.js";
import BriefInput, { briefFile, emptyBrief } from "../components/BriefInput.jsx";
import { ChannelTags, StageBadge } from "../components/CampaignBits.jsx";
import { EmptyState, ErrorNotice, Spinner } from "../components/Feedback.jsx";
import FilePreview from "../components/FilePreview.jsx";
import Status from "../components/Status.jsx";

const isAssetTask = (task) => task.taskType !== "PACKAGING";
const hasPackage = (job) =>
  Boolean(job) && ["SUCCEEDED", "PARTIALLY_SUCCEEDED"].includes(job.status) &&
  (!job.tasks || job.tasks.some((t) => t.taskType === "PACKAGING" && t.status === "SUCCEEDED"));

function notFoundAsNull(promise) {
  return promise.catch((error) => {
    if (error.status === 404) return null;
    throw error;
  });
}

export default function CampaignDetails() {
  const { campaignId } = useParams();
  const location = useLocation();
  const [searchParams, setSearchParams] = useSearchParams();
  const { company } = useAuth();

  const campaignRes = useResource((o) => getCampaign(campaignId, o), [campaignId]);
  const analysisRes = useResource((o) => notFoundAsNull(getAnalysis(campaignId, o)), [campaignId]);
  const jobsRes = useResource((o) => listJobs(campaignId, o).then((r) => r?.items || []), [campaignId]);
  const jobs = useMemo(() => jobsRes.data || [], [jobsRes.data]);
  const selectedJobId = searchParams.get("job") || jobs[0]?.jobId || null;
  const jobRes = useResource((o) => (selectedJobId ? getJob(campaignId, selectedJobId, o) : null), [campaignId, selectedJobId]);
  const job = jobRes.data?.jobId === selectedJobId ? jobRes.data : null;

  const campaign = campaignRes.data;
  const analysis = analysisRes.data;
  const analysing = Boolean(analysis && ACTIVE_ANALYSIS_STATUSES.includes(analysis.status));
  const { setData: setCampaign } = campaignRes;
  const { setData: setAnalysis } = analysisRes;
  const { setData: setJobs } = jobsRes;
  const { setData: setJob } = jobRes;

  const refreshCampaign = useCallback(async (o) => setCampaign(await getCampaign(campaignId, o)), [campaignId, setCampaign]);
  const refreshJobs = useCallback(async (o) => setJobs((await listJobs(campaignId, o))?.items || []), [campaignId, setJobs]);

  // The analysis runs in a worker: poll it until it is ANALYSED or FAILED.
  usePolling(async (o) => {
    const next = await getAnalysis(campaignId, o);
    setAnalysis(next);
    if (!ACTIVE_ANALYSIS_STATUSES.includes(next.status)) await refreshCampaign(o);
  }, { active: analysing, interval: 2000 });

  // The job runs in the workers: poll it until it is finished.
  usePolling(async (o) => {
    const next = await getJob(campaignId, selectedJobId, o);
    setJob(next);
    const patch = { status: next.status, progress: next.progress, finishedAt: next.finishedAt };
    setJobs((list) => (list || []).map((j) => (j.jobId === next.jobId ? { ...j, ...patch } : j)));
    setCampaign((c) => (c?.latestJob?.jobId === next.jobId ? { ...c, latestJob: { ...c.latestJob, ...patch } } : c));
    if (!isJobActive(next)) await refreshCampaign(o);
  }, { active: isJobActive(job), interval: 2500 });

  // --- generation -------------------------------------------------------------------------
  const [includeMedia, setIncludeMedia] = useState(() => location.state?.includeMedia ?? readPreferences().includeMedia);
  const [generating, setGenerating] = useState(false);
  const [generateError, setGenerateError] = useState(null);
  // Kept after a failure without an answer, so clicking again replays instead of starting
  // a second job (Idempotency-Key). Bound to the body it was used with.
  const pendingKey = useRef(null);

  const selectJob = useCallback((jobId) => setSearchParams(jobId ? { job: jobId } : {}, { replace: true }), [setSearchParams]);

  const generate = useCallback(async (media) => {
    setGenerating(true);
    setGenerateError(null);
    if (!pendingKey.current || pendingKey.current.includeMedia !== media) pendingKey.current = { key: newIdempotencyKey(), includeMedia: media };
    try {
      const accepted = await startGeneration(campaignId, { includeMedia: media, idempotencyKey: pendingKey.current.key });
      pendingKey.current = null;
      await refreshJobs();
      selectJob(accepted.jobId);
      refreshCampaign().catch(() => {});
    } catch (error) {
      if (error.status) pendingKey.current = null; // the server answered: this key is settled
      setGenerateError(error);
    } finally {
      setGenerating(false);
    }
  }, [campaignId, refreshCampaign, refreshJobs, selectJob]);

  // Started from the creation form: generate as soon as the analysis is done.
  useEffect(() => {
    if (!analysis || jobsRes.loading) return;
    if (analysis.status === "FAILED") return clearAutoGenerate(campaignId);
    if (analysis.status !== "ANALYSED") return;
    const request = takeAutoGenerate(campaignId);
    clearAutoGenerate(campaignId);
    if (request) setIncludeMedia(Boolean(request.includeMedia));
    if (request && jobs.length === 0) generate(Boolean(request.includeMedia));
  }, [analysis, jobsRes.loading, jobs.length, campaignId, generate]);

  // --- brief ------------------------------------------------------------------------------
  const [showBriefForm, setShowBriefForm] = useState(false);
  const [brief, setBrief] = useState(emptyBrief);
  const [briefBusy, setBriefBusy] = useState(false);
  const [briefError, setBriefError] = useState(location.state?.briefError || null);

  async function sendBrief(event) {
    event.preventDefault();
    setBriefError(null);
    const { file, problem } = briefFile(brief, campaign?.name, { briefFromText, briefProblem });
    if (problem) return setBriefError(problem);
    setBriefBusy(true);
    try {
      const sent = await uploadBrief(campaignId, file);
      setAnalysis({ campaignId, briefId: sent.briefId, filename: sent.filename, status: sent.analysisStatus || "PENDING", summary: null, error: null, uploadedAt: new Date().toISOString(), analysedAt: null });
      setShowBriefForm(false);
      setBrief(emptyBrief());
      setSearchParams(searchParams, { replace: true }); // drops location.state, or a reload shows the old upload error again
      refreshCampaign().catch(() => {});
    } catch (error) {
      setBriefError(error);
    } finally {
      setBriefBusy(false);
    }
  }

  // --- retry and package ------------------------------------------------------------------
  const [selected, setSelected] = useState([]);
  const [retryBusy, setRetryBusy] = useState(false);
  const [retryError, setRetryError] = useState(null);
  const [packageBusy, setPackageBusy] = useState(false);
  const [packageError, setPackageError] = useState(null);
  useEffect(() => setSelected([]), [selectedJobId]);

  async function retry(taskIds) {
    setRetryBusy(true);
    setRetryError(null);
    try {
      await retryFailedAssets(campaignId, selectedJobId, taskIds);
      setSelected([]);
      setJob(await getJob(campaignId, selectedJobId));
      refreshJobs().catch(() => {});
      refreshCampaign().catch(() => {});
    } catch (error) {
      setRetryError(error);
    } finally {
      setRetryBusy(false);
    }
  }

  async function downloadPackage() {
    setPackageBusy(true);
    setPackageError(null);
    try {
      // A personal link valid 15 minutes, asked for on click (BR8).
      const { url } = await getPackageLink(campaignId, selectedJobId);
      const link = document.createElement("a");
      link.href = url;
      link.rel = "noopener";
      document.body.appendChild(link);
      link.click();
      link.remove();
    } catch (error) {
      setPackageError(error);
    } finally {
      setPackageBusy(false);
    }
  }

  // --- render -----------------------------------------------------------------------------
  if (campaignRes.loading && !campaign) return <Spinner label="Loading campaign…" />;
  if (campaignRes.error && !campaign) {
    return (
      <>
        <Link className="back" to="/campaigns"><ArrowLeft size={13} /> Back to campaigns</Link>
        {campaignRes.error.status === 404
          ? <div className="card"><EmptyState icon={AlertCircle} title="Campaign not found">It does not exist, or it belongs to another company.</EmptyState></div>
          : <ErrorNotice error={campaignRes.error} onRetry={campaignRes.reload} />}
      </>
    );
  }

  const gaps = company ? profileGaps(company) : [];
  const assetTasks = (job?.tasks || []).filter(isAssetTask);
  const packaging = (job?.tasks || []).find((t) => !isAssetTask(t));
  const failedTasks = assetTasks.filter((t) => t.status === "FAILED");
  const canRetry = isJobFinished(job) && (failedTasks.length > 0 || packaging?.status === "FAILED");
  const activeJob = jobs.find(isJobActive);
  const canGenerate = analysis?.status === "ANALYSED" && !activeJob && !generating;
  const byChannel = campaign.channels.map((channel) => [channel, assetTasks.filter((t) => t.channel === channel)]);

  return (
    <>
      <Link className="back" to="/campaigns"><ArrowLeft size={13} /> Back to campaigns</Link>
      <div className="heading">
        <div>
          <p className="eyebrow">CAMPAIGN · {shortId(campaign.campaignId)}</p>
          <h1>{campaign.name}</h1>
          <div className="heading-meta"><ChannelTags channels={campaign.channels} /><span>Created {formatDate(campaign.createdAt, { time: true })}</span></div>
        </div>
        <div className="heading-actions">
          <StageBadge campaign={campaign} />
          {hasPackage(job) && (
            <button className="primary" onClick={downloadPackage} disabled={packageBusy}><Download size={14} />{packageBusy ? "Preparing…" : "Download package"}</button>
          )}
        </div>
      </div>
      <ErrorNotice error={packageError} />

      <Stepper analysis={analysis} job={job} />

      <div className="detail-grid">
        <section className="detail-main">
          {/* Generation */}
          <article className="card panel">
            <div className="panel-title">
              <div><h2>Generated content</h2><p>{job ? `Job ${shortId(job.jobId)} · started ${timeAgo(job.createdAt)}` : "Texts and images for each channel"}</p></div>
              {jobs.length > 1 && (
                <select value={selectedJobId || ""} onChange={(e) => selectJob(e.target.value)} aria-label="Generation history">
                  {jobs.map((j, i) => <option key={j.jobId} value={j.jobId}>{i === 0 ? "Latest" : `#${jobs.length - i}`} · {jobStatus(j.status).label} · {formatDate(j.createdAt, { time: true })}</option>)}
                </select>
              )}
            </div>

            {gaps.length > 0 && !job && (
              <div className="callout warning"><AlertCircle size={16} /><div><b>Brand profile incomplete</b><p>Missing: {gaps.join(", ")}. Generation will be refused until it is complete.</p></div><Link className="secondary-button" to="/brand-profile">Complete it</Link></div>
            )}

            {jobsRes.error && <ErrorNotice error={jobsRes.error} onRetry={jobsRes.reload} compact />}
            {jobRes.error && <ErrorNotice error={jobRes.error} onRetry={jobRes.reload} compact />}

            {!selectedJobId && !jobsRes.loading && (
              <GenerateBox analysis={analysis} includeMedia={includeMedia} setIncludeMedia={setIncludeMedia} canGenerate={canGenerate} generating={generating} onGenerate={() => generate(includeMedia)} />
            )}
            <ErrorNotice error={generateError} compact />
            {generateError?.status === 409 && /brand profile/i.test(generateError.message) && <p className="hint">→ <Link to="/brand-profile">Complete the brand profile</Link>, then try again.</p>}

            {selectedJobId && !job && jobRes.loading && <Spinner label="Loading the job…" />}
            {job && (
              <>
                <JobHeader job={job} packaging={packaging} />
                {byChannel.map(([channel, tasks]) => tasks.length > 0 && (
                  <div className="channel-section" key={channel}>
                    <h3>{channelLabel(channel)}</h3>
                    <div className="asset-grid">
                      {tasks.map((task) => (
                        <TaskCard key={task.taskId} task={task} campaignId={campaignId} jobId={job.jobId}
                          selectable={canRetry && task.status === "FAILED"} selected={selected.includes(task.taskId)}
                          onToggle={() => setSelected((s) => (s.includes(task.taskId) ? s.filter((x) => x !== task.taskId) : [...s, task.taskId]))} />
                      ))}
                    </div>
                  </div>
                ))}
                {canRetry && (
                  <div className="retry-bar">
                    <span>{failedTasks.length ? `${failedTasks.length} asset${failedTasks.length > 1 ? "s" : ""} failed.` : "Packaging failed."} Retrying keeps the same brand profile and guideline versions.</span>
                    {failedTasks.length > 0 && <button className="secondary-button" onClick={() => retry(selected)} disabled={retryBusy || !selected.length}><RefreshCw size={14} /> Retry selected ({selected.length})</button>}
                    <button className="primary" onClick={() => retry([])} disabled={retryBusy}><RefreshCw size={14} /> {retryBusy ? "Retrying…" : "Retry all failed"}</button>
                  </div>
                )}
                <ErrorNotice error={retryError} compact />
                {isJobFinished(job) && (
                  <div className="regenerate">
                    <GenerateBox analysis={analysis} includeMedia={includeMedia} setIncludeMedia={setIncludeMedia} canGenerate={canGenerate} generating={generating} onGenerate={() => generate(includeMedia)} again />
                  </div>
                )}
              </>
            )}
          </article>
        </section>

        <aside className="detail-side">
          <article className="card panel">
            <div className="panel-title"><div><h2>Brief</h2><p>What the content is generated from</p></div></div>
            {analysisRes.loading && !analysis ? <Spinner inline /> : analysisRes.error ? <ErrorNotice error={analysisRes.error} onRetry={analysisRes.reload} compact /> : analysis ? (
              <>
                <p className="file-line"><FileText size={13} /><b>{analysis.filename}</b></p>
                <p className="hint">Uploaded {formatDate(analysis.uploadedAt, { time: true })}</p>
                <Status label={analysisStatus(analysis.status).label} tone={analysisStatus(analysis.status).tone} pulse={analysing} />
                {analysis.status === "FAILED" && <p className="asset-error"><AlertCircle size={12} /> {analysis.error || "The analysis failed."}{!/upload (it|the brief) again/i.test(analysis.error || "") && " Upload the brief again."}</p>}
                {analysis.summary && <AnalysisSummary summary={analysis.summary} />}
              </>
            ) : <p className="hint">No brief yet. Upload one to start.</p>}

            <ErrorNotice error={briefError} compact />
            {showBriefForm || (!analysis && !analysisRes.loading && !analysisRes.error) ? (
              <form onSubmit={sendBrief} className="brief-form">
                <BriefInput value={brief} onChange={setBrief} disabled={briefBusy} />
                <div className="form-footer">
                  {analysis && <button type="button" className="text-button" onClick={() => setShowBriefForm(false)} disabled={briefBusy}>Cancel</button>}
                  <button className="primary" disabled={briefBusy}>{briefBusy ? "Uploading…" : analysis ? "Replace brief" : "Upload brief"}</button>
                </div>
              </form>
            ) : analysis && !analysing && (
              <button className="secondary-button full" onClick={() => setShowBriefForm(true)}><RefreshCw size={13} /> Replace the brief</button>
            )}
          </article>
        </aside>
      </div>
    </>
  );
}

function Stepper({ analysis, job }) {
  const steps = [
    ["Brief", analysis ? "done" : "current"],
    ["Analysis", !analysis ? "todo" : analysis.status === "ANALYSED" ? "done" : analysis.status === "FAILED" ? "error" : "current"],
    ["Generation", !job ? (analysis?.status === "ANALYSED" ? "current" : "todo") : isJobActive(job) && job.status !== "PACKAGING" ? "current" : job.status === "FAILED" ? "error" : "done"],
    ["Package", !job ? "todo" : hasPackage(job) ? "done" : job.status === "PACKAGING" ? "current" : job.status === "FAILED" ? "error" : "todo"],
  ];
  return (
    <ol className="stepper">
      {steps.map(([label, state], i) => (
        <li key={label} className={state}>
          <span>{state === "done" ? <CheckCircle2 size={14} /> : state === "error" ? <AlertCircle size={14} /> : i + 1}</span>{label}
        </li>
      ))}
    </ol>
  );
}

function GenerateBox({ analysis, includeMedia, setIncludeMedia, canGenerate, generating, onGenerate, again = false }) {
  const waiting = !analysis ? "Upload a brief first." : analysis.status === "FAILED" ? "The analysis failed: upload the brief again." : analysis.status !== "ANALYSED" ? "Waiting for the brief analysis…" : null;
  return (
    <div className="generate-box">
      {!again && <EmptyState icon={Wand2} title="Nothing generated yet">{waiting || "The brief is analysed. Start the generation when you are ready."}</EmptyState>}
      <div className="generate-actions">
        <label className="check-row inline"><input type="checkbox" checked={includeMedia} onChange={(e) => setIncludeMedia(e.target.checked)} disabled={generating} /><span><b><ImageIcon size={13} /> Include images</b></span></label>
        <button className={again ? "secondary-button" : "primary"} onClick={onGenerate} disabled={!canGenerate}>
          <Sparkles size={14} /> {generating ? "Starting…" : again ? "Generate a new version" : "Generate content"}
        </button>
      </div>
    </div>
  );
}

function JobHeader({ job, packaging }) {
  const status = jobStatus(job.status);
  const percent = jobPercent(job);
  const { total = 0, succeeded = 0, failed = 0, pending = 0 } = job.progress || {};
  return (
    <div className="job-header">
      <div className="job-header-top">
        <Status label={status.label} tone={status.tone} pulse={isJobActive(job)} />
        <span>{succeeded} ready · {failed} failed · {pending} in progress · {total} assets{job.includeMedia ? " (with images)" : ""}</span>
        <b>{percent}%</b>
      </div>
      <div className="large-progress"><span className={isJobActive(job) ? "animated" : ""} style={{ width: `${percent}%` }} /></div>
      {packaging && (
        <p className="hint"><Package size={12} /> Package: {taskStatus(packaging.status).label.toLowerCase()}{packaging.error?.message ? ` — ${packaging.error.message}` : ""}</p>
      )}
      {job.finishedAt && <p className="hint">Finished {formatDate(job.finishedAt, { time: true })}</p>}
    </div>
  );
}

function TaskCard({ task, campaignId, jobId, selectable, selected, onToggle }) {
  const status = taskStatus(task.status);
  const output = task.outputs?.[0];
  const link = `/campaigns/${campaignId}/jobs/${jobId}/assets/${task.taskId}`;
  return (
    <article className={`asset-card ${task.status.toLowerCase()}`}>
      <Link to={link} className="asset-preview" aria-label={`Open ${assetKindLabel(task.assetKind)}`}>
        {task.status === "SUCCEEDED" && output ? (
          <FilePreview fileId={output.fileId} contentType={output.contentType} alt={assetKindLabel(task.assetKind)} maxChars={320} />
        ) : (
          <div className="asset-placeholder">
            {task.status === "FAILED" ? <AlertCircle size={26} /> : task.assetKind === "IMAGE" ? <ImageIcon size={26} /> : <FileText size={26} />}
          </div>
        )}
        {(task.status === "PENDING" || task.status === "DISPATCHED") && <span className="preview-overlay"><Clock size={13} /> {status.label}</span>}
      </Link>
      <div className="asset-info">
        <div className="asset-title"><b><Link to={link} className="asset-detail-link">{assetKindLabel(task.assetKind)}</Link></b><Status label={status.label} tone={status.tone} /></div>
        {task.error?.message && task.status === "FAILED" && <p className="asset-error"><AlertCircle size={12} />{task.error.message}</p>}
        <div className="asset-actions">
          {selectable ? (
            <label className="select-asset"><input type="checkbox" checked={selected} onChange={onToggle} /> Select to retry</label>
          ) : task.status === "SUCCEEDED" ? <span className="success-text"><CheckCircle2 size={12} /> Ready</span> : <span className="muted">{task.attempt > 1 ? `Attempt ${task.attempt}` : ""}</span>}
          <Link to={link}>Open →</Link>
        </div>
      </div>
    </article>
  );
}

function AnalysisSummary({ summary }) {
  const list = (items) => (Array.isArray(items) && items.length ? <ul>{items.map((x, i) => <li key={i}>{x}</li>)}</ul> : null);
  return (
    <div className="analysis">
      {summary.summary && <><p className="detail-label">SUMMARY</p><p className="brief-copy">{summary.summary}</p></>}
      {summary.keyMessages?.length > 0 && <><p className="detail-label">KEY MESSAGES</p>{list(summary.keyMessages)}</>}
      {summary.objectives?.length > 0 && <><p className="detail-label">OBJECTIVES</p>{list(summary.objectives)}</>}
      {summary.targetAudience && <><p className="detail-label">AUDIENCE</p><p>{summary.targetAudience}</p></>}
      {summary.tone && <><p className="detail-label">TONE</p><p>{summary.tone}</p></>}
      {summary.productFacts?.length > 0 && <><p className="detail-label">PRODUCT FACTS</p>{list(summary.productFacts)}</>}
      {summary.callToAction && <><p className="detail-label">CALL TO ACTION</p><p>{summary.callToAction}</p></>}
    </div>
  );
}
