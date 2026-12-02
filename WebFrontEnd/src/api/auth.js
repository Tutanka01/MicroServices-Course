import { apiRequest } from "./client";

// Confirm these paths and payload fields with the API Gateway/Auth Service owner.
export function login(credentials) {
  return apiRequest("/api/v1/auth/login", {
    method: "POST",
    body: credentials,
  });
}

export function register(userDetails) {
  return apiRequest("/api/v1/auth/register", {
    method: "POST",
    body: userDetails,
  });
}

export function logout() {
  localStorage.removeItem("access_token");
}
