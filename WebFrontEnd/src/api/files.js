import { apiRequest } from "./client";

// Public Gateway route must be confirmed with Lalo.
// The browser sends the File bytes directly: no FormData and no MinIO access.
export function uploadCompanyLogo(file) {
  if (!(file instanceof File)) throw new Error("A logo file is required.");
  return apiRequest("/api/v1/files", {
    method: "POST",
    headers: { "Content-Type": file.type || "application/octet-stream" },
    body: file,
  });
}

// Keep brief upload behavior separate until its contract is confirmed.
// Do not assume the logo's raw-body contract also applies to campaign briefs.
export function uploadCampaignBrief(campaignId, file) {
  const formData = new FormData();
  formData.append("file", file);
  return apiRequest(`/api/v1/campaigns/${encodeURIComponent(campaignId)}/brief`, {
    method: "POST",
    body: formData,
  });
}

export async function downloadFile(fileId) {
  return apiRequest(`/api/v1/files/${encodeURIComponent(fileId)}`);
}
