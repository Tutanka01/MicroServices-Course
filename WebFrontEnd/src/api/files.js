import { apiRequest } from "./client.js";

export const LOGO_TYPES = ["image/png", "image/jpeg"];
export const LOGO_MAX_BYTES = 2 * 1024 * 1024;

export function logoProblem(file) {
  if (!file) return "Choose a logo file.";
  if (!LOGO_TYPES.includes(file.type)) return "The logo must be a PNG or JPEG image.";
  if (file.size > LOGO_MAX_BYTES) return "The logo must not exceed 2 MB.";
  return null;
}

/** POST /api/v1/files/logos: raw body (not multipart), then PUT the profile with the fileId. */
export function uploadCompanyLogo(file) {
  const problem = logoProblem(file);
  if (problem) throw new Error(problem);
  return apiRequest("/api/v1/files/logos", { method: "POST", headers: { "Content-Type": file.type }, body: file, timeoutMs: 60_000 });
}

/** GET /api/v1/files/{fileId}/download with the user's token: the bytes, as a Blob. */
export function downloadFileBlob(fileId, options = {}) {
  return apiRequest(`/api/v1/files/${encodeURIComponent(fileId)}/download`, { ...options, responseType: "blob", timeoutMs: 120_000 });
}

// Small in-memory cache: a gallery shows the same files again while a job is polled.
const cache = new Map();
const MAX_CACHED = 60;

export function cachedFileBlob(fileId) {
  if (!cache.has(fileId)) {
    const promise = downloadFileBlob(fileId).catch((error) => {
      cache.delete(fileId);
      throw error;
    });
    cache.set(fileId, promise);
    if (cache.size > MAX_CACHED) cache.delete(cache.keys().next().value);
  }
  return cache.get(fileId);
}

export function clearFileCache() {
  cache.clear();
}

/** Save a Blob under a file name (the browser's download prompt). */
export function saveBlob(blob, filename) {
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  document.body.appendChild(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(url), 10_000);
}
