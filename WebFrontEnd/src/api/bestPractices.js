import { apiRequest } from "./client.js";
import { CHANNELS } from "../lib/labels.js";

function checkChannel(channel) {
  if (!CHANNELS.includes(channel)) throw new Error(`Unsupported channel: ${channel}`);
}

/** GET /api/v1/guidelines/{channel}: the active version, or `version`. */
export function getGuideline(channel, version, options) {
  checkChannel(channel);
  const query = version ? `?version=${encodeURIComponent(version)}` : "";
  return apiRequest(`/api/v1/guidelines/${channel}${query}`, options);
}

/** GET /api/v1/guidelines/{channel}/versions: every version, newest first. */
export function getGuidelineVersions(channel, options) {
  checkChannel(channel);
  return apiRequest(`/api/v1/guidelines/${channel}/versions`, options);
}

/** Active guideline of every channel. A channel without one is {error}, not a failure of all. */
export async function getAllGuidelines(options) {
  const results = await Promise.allSettled(CHANNELS.map((channel) => getGuideline(channel, undefined, options)));
  return CHANNELS.map((channel, i) =>
    results[i].status === "fulfilled" ? { channel, guideline: results[i].value } : { channel, error: results[i].reason },
  );
}
