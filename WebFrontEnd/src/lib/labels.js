// Display names and status rules for the values of the backend contracts.

export const CHANNELS = ["LINKEDIN", "INSTAGRAM", "TIKTOK", "WEB"];

export const CHANNEL_LABELS = { LINKEDIN: "LinkedIn", INSTAGRAM: "Instagram", TIKTOK: "TikTok", WEB: "Web" };

export const ASSET_KIND_LABELS = {
  POST: "Post",
  ARTICLE: "Article",
  CAPTION: "Caption",
  HASHTAGS: "Hashtags",
  VIDEO_SCRIPT: "Video script",
  BLOG_ARTICLE: "Blog article",
  META_DESCRIPTION: "Meta description",
  IMAGE: "Image",
  VIDEO: "Video",
};

export const channelLabel = (channel) => CHANNEL_LABELS[channel] || channel || "—";
export const assetKindLabel = (kind) => ASSET_KIND_LABELS[kind] || (kind ? kind.charAt(0) + kind.slice(1).toLowerCase().replace(/_/g, " ") : "Asset");

export const ACTIVE_JOB_STATUSES = ["QUEUED", "RUNNING", "PACKAGING"];
export const FINISHED_JOB_STATUSES = ["SUCCEEDED", "PARTIALLY_SUCCEEDED", "FAILED"];
export const ACTIVE_ANALYSIS_STATUSES = ["PENDING", "ANALYSING"];

export const isJobActive = (job) => Boolean(job && ACTIVE_JOB_STATUSES.includes(job.status));
export const isJobFinished = (job) => Boolean(job && FINISHED_JOB_STATUSES.includes(job.status));

// tone = CSS class of the Status badge: pending, processing, completed, warning, failed, info.
const JOB_STATUS = {
  QUEUED: { label: "Queued", tone: "processing" },
  RUNNING: { label: "Generating", tone: "processing" },
  PACKAGING: { label: "Packaging", tone: "processing" },
  SUCCEEDED: { label: "Ready", tone: "completed" },
  PARTIALLY_SUCCEEDED: { label: "Partly ready", tone: "warning" },
  FAILED: { label: "Failed", tone: "failed" },
};

const TASK_STATUS = {
  PENDING: { label: "Queued", tone: "pending" },
  DISPATCHED: { label: "Generating", tone: "processing" },
  SUCCEEDED: { label: "Ready", tone: "completed" },
  FAILED: { label: "Failed", tone: "failed" },
};

const ANALYSIS_STATUS = {
  PENDING: { label: "Waiting for analysis", tone: "processing" },
  ANALYSING: { label: "Analysing", tone: "processing" },
  ANALYSED: { label: "Analysed", tone: "completed" },
  FAILED: { label: "Analysis failed", tone: "failed" },
};

const unknown = (value) => ({ label: value ? value.charAt(0) + value.slice(1).toLowerCase().replace(/_/g, " ") : "Unknown", tone: "pending" });

export const jobStatus = (status) => JOB_STATUS[status] || unknown(status);
export const taskStatus = (status) => TASK_STATUS[status] || unknown(status);
export const analysisStatus = (status) => ANALYSIS_STATUS[status] || unknown(status);

/**
 * Where a campaign stands, from its own status and its newest job.
 * group is used by the filters: progress, ready, attention, draft.
 */
export function campaignStage(campaign) {
  const job = campaign?.latestJob;
  if (job) {
    if (isJobActive(job)) return { key: "generating", group: "progress", ...jobStatus(job.status) };
    if (job.status === "SUCCEEDED") return { key: "ready", group: "ready", ...jobStatus(job.status) };
    return { key: job.status === "FAILED" ? "failed" : "partial", group: "attention", ...jobStatus(job.status) };
  }
  switch (campaign?.status) {
    case "BRIEF_UPLOADED":
      return { key: "analysing", group: "progress", label: "Analysing brief", tone: "processing" };
    case "ANALYSED":
      return { key: "analysed", group: "draft", label: "Ready to generate", tone: "info" };
    case "ANALYSIS_FAILED":
      return { key: "analysis_failed", group: "attention", label: "Analysis failed", tone: "failed" };
    default:
      return { key: "draft", group: "draft", label: "Needs a brief", tone: "pending" };
  }
}

/** 0–100, from the newest job's progress. */
export function jobPercent(job) {
  const total = job?.progress?.total || 0;
  if (!total) return 0;
  const done = (job.progress.succeeded || 0) + (job.progress.failed || 0);
  return Math.round((done / total) * 100);
}

export const STAGE_FILTERS = [
  ["all", "All statuses"],
  ["progress", "In progress"],
  ["ready", "Ready"],
  ["attention", "Needs attention"],
  ["draft", "Drafts"],
];
