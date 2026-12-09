import { describe, expect, it } from "vitest";
import { briefFromText, briefProblem, getPackageLink, listAllCampaigns, retryFailedAssets, startGeneration } from "./campaigns.js";
import { createSession } from "../lib/session.js";
import { jsonResponse, makeToken, stubFetch } from "../test/helpers.js";

const signIn = () => createSession({ accessToken: makeToken() }, { email: "a@b.co" });

describe("campaign API calls follow the Campaign Manager contract", () => {
  it("starts a generation with an Idempotency-Key and includeMedia", async () => {
    signIn();
    const fetch = stubFetch(() => jsonResponse(202, { jobId: "job_1", status: "QUEUED", statusUrl: "/x" }));
    await startGeneration("cmp_1", { includeMedia: true, idempotencyKey: "key-1" });
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("/api/v1/campaigns/cmp_1/generate");
    expect(init.headers["Idempotency-Key"]).toBe("key-1");
    expect(JSON.parse(init.body)).toEqual({ includeMedia: true });
  });

  it("retries through POST /retry with jobId and failedAssetIds", async () => {
    signIn();
    const fetch = stubFetch(() => jsonResponse(202, { jobId: "job_1", status: "QUEUED", statusUrl: "/x" }));
    await retryFailedAssets("cmp_1", "job_1", ["task_a"]);
    await retryFailedAssets("cmp_1", "job_1", []);
    expect(fetch.mock.calls[0][0]).toBe("/api/v1/campaigns/cmp_1/retry");
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({ jobId: "job_1", failedAssetIds: ["task_a"] });
    expect(JSON.parse(fetch.mock.calls[1][1].body)).toEqual({ jobId: "job_1" }); // all failed assets
  });

  it("reads the package link from `url`", async () => {
    signIn();
    stubFetch(() => jsonResponse(200, { jobId: "job_1", jobStatus: "SUCCEEDED", url: "/api/v1/files/file_1/download?token=t", expiresAt: "x", manifest: [] }));
    expect((await getPackageLink("cmp_1", "job_1")).url).toBe("/api/v1/files/file_1/download?token=t");
  });

  it("walks every page of campaigns", async () => {
    signIn();
    const fetch = stubFetch((url) => {
      const page = Number(new URL(url, "https://x").searchParams.get("page"));
      const items = page === 1 ? Array.from({ length: 100 }, (_, i) => ({ campaignId: `c${i}` })) : [{ campaignId: "last" }];
      return jsonResponse(200, { items, page, pageSize: 100, total: 101 });
    });
    expect(await listAllCampaigns()).toHaveLength(101);
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("checks briefs like the backend: extension, emptiness, 20 MB", () => {
    expect(briefProblem(new File(["x"], "brief.PDF"))).toBeNull();
    expect(briefProblem(new File(["x"], "brief.doc"))).toMatch(/PDF, DOCX/);
    expect(briefProblem(new File([], "brief.md"))).toMatch(/empty/);
    expect(briefProblem({ name: "big.pdf", size: 21 * 1024 * 1024 })).toMatch(/20 MB/);
    const typed = briefFromText("Launch our app.", "Spring Launch 2027!");
    expect(typed.name).toBe("spring-launch-2027-brief.md");
    expect(briefProblem(typed)).toBeNull();
  });
});
