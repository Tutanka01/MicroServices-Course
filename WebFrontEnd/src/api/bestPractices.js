import { apiRequest } from "./client";

// Confirm the exact route with the Best Practices service/Gateway owner.
export function getBestPractices() {
  return apiRequest("/api/v1/guidelines");
}
