import { apiRequest } from "./client";

// Confirm public Gateway routes and schemas with Lalo/Campaign Manager.
export function getCampaigns() {
  return apiRequest("/api/v1/campaigns");
}

export function getCampaign(campaignId) {
  return apiRequest(`/api/v1/campaigns/${encodeURIComponent(campaignId)}`);
}

export function createCampaign(campaign) {
  return apiRequest("/api/v1/campaigns", { method: "POST", body: campaign });
}

export function getCampaignAnalysis(campaignId) {
  return apiRequest(`/api/v1/campaigns/${encodeURIComponent(campaignId)}/analysis`);
}

export function startCampaignGeneration(campaignId, options = {}) {
  return apiRequest(`/api/v1/campaigns/${encodeURIComponent(campaignId)}/generate`, {
    method: "POST", body: options,
  });
}

export function getJobStatus(jobId) {
  return apiRequest(`/api/v1/jobs/${encodeURIComponent(jobId)}`);
}

export function retryCampaign(campaignId, failedAssetIds) {
  return apiRequest(`/api/v1/campaigns/${encodeURIComponent(campaignId)}/retry`, {
    method: "POST", body: { failedAssetIds },
  });
}

// IMPORTANT: call this only from the user's click handler.
// The authenticated Gateway should derive the caller's userId from the access token.
export function requestCampaignPackageLink(campaignId) {
  return apiRequest(`/api/v1/campaigns/${encodeURIComponent(campaignId)}/package`);
}
