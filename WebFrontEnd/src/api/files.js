import { apiRequest } from "./client";

export function uploadCompanyLogo(file) {
  if (!(file instanceof File)) throw new Error("A logo file is required.");
  if (!["image/png", "image/jpeg"].includes(file.type)) throw new Error("Logo must be a PNG or JPEG image.");
  if (file.size > 2 * 1024 * 1024) throw new Error("Logo must not exceed 2 MiB.");
  return apiRequest("/api/v1/files/logos", {
    method: "POST",
    headers: { "Content-Type": file.type },
    body: file,
  });
}

export function uploadCampaignBrief(campaignId, file) {
  const formData = new FormData();
  formData.append("file", file);
  return apiRequest(`/api/v1/campaigns/${encodeURIComponent(campaignId)}/brief`, {
    method: "POST",
    body: formData,
  });
}

export function downloadFile(fileId) {
  return apiRequest(`/api/v1/files/${encodeURIComponent(fileId)}/download`);
}
