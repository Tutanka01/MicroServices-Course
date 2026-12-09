import { apiRequest, apiUrl } from "./client.js";

const base = (campaignId) => `/api/v1/campaigns/${encodeURIComponent(campaignId)}`;

/** GET /api/v1/campaigns: {items, page, pageSize, total}; each item carries latestJob. */
export function listCampaigns({ page = 1, pageSize = 100 } = {}, options) {
  return apiRequest(`/api/v1/campaigns?page=${page}&pageSize=${pageSize}`, options);
}

/** Every campaign of the company, page after page (the API caps pageSize at 100). */
export async function listAllCampaigns(options, maxPages = 20) {
  const items = [];
  for (let page = 1; page <= maxPages; page += 1) {
    const result = await listCampaigns({ page, pageSize: 100 }, options);
    items.push(...(result?.items || []));
    if (items.length >= (result?.total ?? 0) || !result?.items?.length) break;
  }
  return items;
}

export function getCampaign(campaignId, options) {
  return apiRequest(base(campaignId), options);
}

/** POST /api/v1/campaigns {name, channels}: 201 CampaignOut. */
export function createCampaign({ name, channels }) {
  return apiRequest("/api/v1/campaigns", { method: "POST", body: { name, channels } });
}

// Same rules as the Campaign Manager (brief_validation.py).
export const BRIEF_EXTENSIONS = [".pdf", ".docx", ".pptx", ".txt", ".md"];
export const BRIEF_MAX_BYTES = 20 * 1024 * 1024;

export function briefProblem(file) {
  if (!file) return "Choose a brief file.";
  const name = file.name.toLowerCase();
  if (!BRIEF_EXTENSIONS.some((ext) => name.endsWith(ext))) return `${file.name}: use a PDF, DOCX, PPTX, TXT or MD file.`;
  if (file.size === 0) return `${file.name} is empty.`;
  if (file.size > BRIEF_MAX_BYTES) return `${file.name} exceeds the 20 MB limit.`;
  return null;
}

/** A brief typed in the form becomes a Markdown file: the API only takes files. */
export function briefFromText(text, campaignName = "brief") {
  const slug = campaignName.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "").slice(0, 60) || "brief";
  return new File([text], `${slug}-brief.md`, { type: "text/markdown" });
}

/** POST /brief (multipart field "file"): 202, then poll the analysis. */
export function uploadBrief(campaignId, file) {
  const problem = briefProblem(file);
  if (problem) throw new Error(problem);
  const form = new FormData();
  form.append("file", file, file.name);
  return apiRequest(`${base(campaignId)}/brief`, { method: "POST", body: form, timeoutMs: 120_000 });
}

/** GET /analysis: PENDING, ANALYSING, ANALYSED or FAILED. 404 = no brief yet. */
export function getAnalysis(campaignId, options) {
  return apiRequest(`${base(campaignId)}/analysis`, options);
}

export function newIdempotencyKey() {
  if (globalThis.crypto?.randomUUID) return globalThis.crypto.randomUUID();
  return `gen-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`;
}

/** POST /generate: 202 {jobId, status, statusUrl}. The same key replays the same job. */
export function startGeneration(campaignId, { includeMedia = false, idempotencyKey }) {
  return apiRequest(`${base(campaignId)}/generate`, {
    method: "POST",
    headers: { "Idempotency-Key": idempotencyKey || newIdempotencyKey() },
    body: { includeMedia },
  });
}

/** GET /jobs: the latest jobs, newest first, without tasks. */
export function listJobs(campaignId, options) {
  return apiRequest(`${base(campaignId)}/jobs`, options);
}

/** GET /jobs/{jobId}: status, progress and tasks (with their output files). */
export function getJob(campaignId, jobId, options) {
  return apiRequest(`${base(campaignId)}/jobs/${encodeURIComponent(jobId)}`, options);
}

/** POST /retry {jobId, failedAssetIds}: the failed assets (all when none given) run again. */
export function retryFailedAssets(campaignId, jobId, failedAssetIds) {
  const body = { jobId };
  if (failedAssetIds?.length) body.failedAssetIds = failedAssetIds;
  return apiRequest(`${base(campaignId)}/retry`, { method: "POST", body });
}

/** GET /package: a personal link valid 15 minutes. Ask for it on click, never on page load. */
export async function getPackageLink(campaignId, jobId) {
  const query = jobId ? `?jobId=${encodeURIComponent(jobId)}` : "";
  const result = await apiRequest(`${base(campaignId)}/package${query}`);
  if (!result?.url) throw new Error("The package answer has no download link.");
  return { ...result, url: apiUrl(result.url) };
}
