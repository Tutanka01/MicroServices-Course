import { channelLabel, campaignStage, isJobActive, jobPercent } from "../lib/labels.js";
import Status from "./Status.jsx";

export function StageBadge({ campaign }) {
  const stage = campaignStage(campaign);
  return <Status label={stage.label} tone={stage.tone} pulse={stage.group === "progress"} />;
}

export function ChannelTags({ channels }) {
  return <div className="channel-tags">{(channels || []).map((c) => <span key={c}>{channelLabel(c)}</span>)}</div>;
}

export function JobProgress({ job, compact = false }) {
  if (!job) return <span className="muted">—</span>;
  const percent = jobPercent(job);
  const { succeeded = 0, total = 0, failed = 0 } = job.progress || {};
  return (
    <span className={compact ? "job-progress compact" : "job-progress"} title={`${succeeded} ready, ${failed} failed, ${total} assets`}>
      <span className={`progress${isJobActive(job) ? " animated" : ""}`}><span style={{ width: `${percent}%` }} /></span>
      {percent}%
    </span>
  );
}
