import { apiRequest } from "./client";

export function getBrandProfile() {
  return apiRequest("/api/v1/company/profile");
}

// PUT replaces the complete profile: always send every supported field.
export function updateBrandProfile(profile) {
  const payload = {
    name: profile.name || "",
    logoFileId: profile.logoFileId || null,
    colours: Array.isArray(profile.colours) ? profile.colours : [],
    mission: profile.mission || "",
    vision: profile.vision || "",
    background: profile.background || "",
    website: profile.website || "",
    audience: profile.audience || "",
    tone: profile.tone || "",
  };
  return apiRequest("/api/v1/company/profile", { method: "PUT", body: payload });
}
