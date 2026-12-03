import { apiRequest } from "./client";

// Confirm the route and field names with the Auth & Company service owner.
export function getBrandProfile() {
  return apiRequest("/api/v1/profile");
}

export function updateBrandProfile(profile) {
  return apiRequest("/api/v1/profile", {
    method: "PUT",
    body: profile,
  });
}
