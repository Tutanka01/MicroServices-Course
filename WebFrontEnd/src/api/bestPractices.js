import { apiRequest } from "./client";

export const GUIDELINE_CHANNELS = ["LINKEDIN", "INSTAGRAM", "TIKTOK", "WEB"];

export function getBestPractices(channel, version) {
  if (!GUIDELINE_CHANNELS.includes(channel)) throw new Error(`Unsupported channel: ${channel}`);
  const query = version ? `?version=${encodeURIComponent(version)}` : "";
  return apiRequest(`/api/v1/guidelines/${channel}${query}`);
}

export function getGuidelineVersions(channel) {
  if (!GUIDELINE_CHANNELS.includes(channel)) throw new Error(`Unsupported channel: ${channel}`);
  return apiRequest(`/api/v1/guidelines/${channel}/versions`);
}

export async function getAllBestPractices() {
  const entries = await Promise.all(GUIDELINE_CHANNELS.map(async channel => [channel, await getBestPractices(channel)]));
  return Object.fromEntries(entries);
}
