import { useCallback } from "react";
import { listAllCampaigns } from "../api/campaigns.js";
import { campaignStage } from "./labels.js";
import { usePolling, useResource } from "./hooks.js";

/** Every campaign of the company, refreshed every 5 s while one of them is in progress. */
export function useCampaigns() {
  const resource = useResource((options) => listAllCampaigns(options), []);
  const { data, setData } = resource;
  const active = (data || []).some((c) => campaignStage(c).group === "progress");
  const refresh = useCallback(async (options) => setData(await listAllCampaigns(options)), [setData]);
  usePolling(refresh, { active, interval: 5000 });
  return { ...resource, campaigns: data || [] };
}
