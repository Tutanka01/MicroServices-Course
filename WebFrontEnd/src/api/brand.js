import { apiRequest } from "./client.js";

/** GET /api/v1/company/profile: the current brand profile version of the caller's company. */
export function getBrandProfile(options) {
  return apiRequest("/api/v1/company/profile", options);
}

export const COLOUR_PATTERN = /^#[0-9A-Fa-f]{6}$/;
export const MAX_COLOURS = 10;
export const WEBSITE_PATTERN = /^(https?:\/\/[^\s/]+\S*)?$/;

/** PUT /api/v1/company/profile replaces the whole profile (a new version): send every field. */
export function updateBrandProfile(profile) {
  const body = {
    name: (profile.name || "").trim(),
    logoFileId: profile.logoFileId || null,
    colours: (profile.colours || []).map((c) => c.trim().toUpperCase()).filter(Boolean),
    mission: (profile.mission || "").trim(),
    vision: (profile.vision || "").trim(),
    background: (profile.background || "").trim(),
    website: (profile.website || "").trim(),
    audience: (profile.audience || "").trim(),
    tone: (profile.tone || "").trim(),
  };
  return apiRequest("/api/v1/company/profile", { method: "PUT", body });
}

/** What the Campaign Manager still needs before a generation (BR3: name, logo, a colour). */
export function profileGaps(profile) {
  if (!profile) return ["brand name", "logo", "brand colour"];
  const gaps = [];
  if (!profile.name?.trim()) gaps.push("brand name");
  if (!profile.logoFileId) gaps.push("logo");
  if (!profile.colours?.length) gaps.push("brand colour");
  return gaps;
}
