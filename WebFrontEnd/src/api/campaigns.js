
import { apiRequest } from "./client";

/**
 * Retrieve all campaigns belonging to the authenticated company.
 * GET /api/v1/campaigns
 */
export function getCampaigns() {
  return apiRequest("/api/v1/campaigns");
}

/**
 * Retrieve one campaign.
 * GET /api/v1/campaigns/{campaignId}
 */
export function getCampaign(campaignId) {
  return apiRequest(
    `/api/v1/campaigns/${encodeURIComponent(campaignId)}`
  );
}

/**
 * Create a campaign.
 * POST /api/v1/campaigns
 *
 * Expected body:
 * {
 *   name: string,
 *   channels: string[]
 * }
 */
export function createCampaign(campaign) {
  return apiRequest("/api/v1/campaigns", {
    method: "POST",
    body: campaign,
  });
}

/**
 * Upload a campaign brief.
 * POST /api/v1/campaigns/{campaignId}/brief
 *
 * The API expects multipart/form-data with the field "file".
 */
export function uploadCampaignBrief(campaignId, file) {
  const formData = new FormData();
  formData.append("file", file);

  return apiRequest(
    `/api/v1/campaigns/${encodeURIComponent(campaignId)}/brief`,
    {
      method: "POST",
      body: formData,
    }
  );
}

/**
 * Retrieve the analysis of a campaign brief.
 * GET /api/v1/campaigns/{campaignId}/analysis
 */
export function getCampaignAnalysis(campaignId) {
  return apiRequest(
    `/api/v1/campaigns/${encodeURIComponent(campaignId)}/analysis`
  );
}

/**
 * Start campaign content generation.
 * POST /api/v1/campaigns/{campaignId}/generate
 *
 * Optional body:
 * {
 *   includeMedia: boolean
 * }
 */
export function startCampaignGeneration(campaignId, options = {}) {
  return apiRequest(
    `/api/v1/campaigns/${encodeURIComponent(campaignId)}/generate`,
    {
      method: "POST",
      body: options,
    }
  );
}

/**
 * Retrieve the status of a campaign generation job.
 * GET /api/v1/campaigns/{campaignId}/jobs/{jobId}
 *
 * IMPORTANT:
 * Both campaignId and jobId are required by the API route.
 */
export function getJobStatus(campaignId, jobId) {
  return apiRequest(
    `/api/v1/campaigns/${encodeURIComponent(campaignId)}/jobs/${encodeURIComponent(jobId)}`
  );
}

/**
 * Retry failed generation tasks for a specific job.
 * POST /api/v1/campaigns/{campaignId}/jobs/{jobId}/retry
 * Body: { taskIds: string[] }
 */
export function retryCampaign(campaignId, jobId, taskIds) {
  return apiRequest(
    `/api/v1/campaigns/${encodeURIComponent(campaignId)}/jobs/${encodeURIComponent(jobId)}/retry`,
    { method: "POST", body: { taskIds } }
  );
}

/**
 * Request a temporary download package link.
 * GET /api/v1/campaigns/{campaignId}/package
 *
 * The API optionally accepts jobId as a query parameter.
 * Call this function from the user's download click handler.
 */
export function requestCampaignPackageLink(campaignId, jobId) {
  const query = jobId
    ? `?jobId=${encodeURIComponent(jobId)}`
    : "";

  return apiRequest(
    `/api/v1/campaigns/${encodeURIComponent(campaignId)}/package${query}`
  );
}
