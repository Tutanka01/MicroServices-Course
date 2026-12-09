import { describe, expect, it } from "vitest";
import { campaignStage, jobPercent } from "./labels.js";
import { formatBytes, initials, shortId } from "./format.js";
import { parseBlocks } from "../components/Markdown.jsx";
import { profileGaps } from "../api/brand.js";

describe("campaign stage", () => {
  it("follows the newest job first, then the campaign status", () => {
    expect(campaignStage({ status: "CREATED" }).group).toBe("draft");
    expect(campaignStage({ status: "BRIEF_UPLOADED" }).group).toBe("progress");
    expect(campaignStage({ status: "ANALYSIS_FAILED" }).group).toBe("attention");
    expect(campaignStage({ status: "ANALYSED", latestJob: { status: "RUNNING" } }).group).toBe("progress");
    expect(campaignStage({ status: "ANALYSED", latestJob: { status: "SUCCEEDED" } }).group).toBe("ready");
    expect(campaignStage({ status: "ANALYSED", latestJob: { status: "PARTIALLY_SUCCEEDED" } }).tone).toBe("warning");
  });

  it("counts failed assets as done in the progress", () => {
    expect(jobPercent({ progress: { total: 4, succeeded: 1, failed: 1, pending: 2 } })).toBe(50);
    expect(jobPercent({ progress: { total: 0 } })).toBe(0);
  });
});

describe("brand profile", () => {
  it("lists what blocks a generation (BR3)", () => {
    expect(profileGaps({ name: "Acme", logoFileId: null, colours: [] })).toEqual(["logo", "brand colour"]);
    expect(profileGaps({ name: "Acme", logoFileId: "file_x", colours: ["#000000"] })).toEqual([]);
  });
});

describe("formatting", () => {
  it("formats sizes, initials and ids", () => {
    expect(formatBytes(1536)).toBe("1.5 KB");
    expect(initials("Ada Lovelace")).toBe("AL");
    expect(shortId("cmp_3f9c2a71d4e84b0f")).toBe("cmp_3f9c2a71");
  });
});

describe("markdown", () => {
  it("parses headings, lists and paragraphs of generated texts", () => {
    const blocks = parseBlocks("# Title\n\nFirst line\nsame paragraph\n\n- one\n- two\n\n1. a\n2. b\n> quote");
    expect(blocks.map((b) => b.type)).toEqual(["h", "p", "ul", "ol", "quote"]);
    expect(blocks[1].text).toBe("First line same paragraph");
    expect(blocks[2].items).toEqual(["one", "two"]);
  });

  it("keeps raw HTML as text (rendered by React, never as markup)", () => {
    const [block] = parseBlocks("<img src=x onerror=alert(1)>");
    expect(block).toEqual({ type: "p", text: "<img src=x onerror=alert(1)>" });
  });
});
