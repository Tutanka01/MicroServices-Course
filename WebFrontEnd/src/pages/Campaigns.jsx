import { useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { Plus, Search, ArrowUpRight, Megaphone } from "lucide-react";
import { campaignStage, STAGE_FILTERS } from "../lib/labels.js";
import { formatDate, shortId } from "../lib/format.js";
import { useCampaigns } from "../lib/useCampaigns.js";
import { EmptyState, ErrorNotice, Spinner } from "../components/Feedback.jsx";
import { ChannelTags, JobProgress, StageBadge } from "../components/CampaignBits.jsx";

export default function Campaigns() {
  const { campaigns, loading, error, reload } = useCampaigns();
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState("all");
  const rows = useMemo(() => {
    const q = query.trim().toLowerCase();
    return campaigns.filter((c) => (filter === "all" || campaignStage(c).group === filter) && `${c.name} ${c.campaignId}`.toLowerCase().includes(q));
  }, [campaigns, query, filter]);

  return (
    <>
      <div className="heading">
        <div><p className="eyebrow">WORKSPACE</p><h1>Campaigns</h1><p className="sub">Create, monitor and manage your content campaigns.</p></div>
        <Link className="primary" to="/campaigns/new"><Plus size={15} /> New campaign</Link>
      </div>
      <ErrorNotice error={error} onRetry={reload} />
      <div className="card table-card">
        <div className="toolbar">
          <label><Search size={14} /><input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search campaigns…" aria-label="Search campaigns" /></label>
          <select value={filter} onChange={(e) => setFilter(e.target.value)} aria-label="Filter by status">
            {STAGE_FILTERS.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
          </select>
        </div>
        {loading && !campaigns.length ? <Spinner label="Loading campaigns…" /> : (
          <div className="overflow">
            <table>
              <thead><tr><th>CAMPAIGN</th><th>CHANNELS</th><th>CREATED</th><th>LATEST GENERATION</th><th>STATUS</th><th></th></tr></thead>
              <tbody>
                {rows.map((c) => (
                  <tr key={c.campaignId}>
                    <td><Link to={`/campaigns/${c.campaignId}`}><b>{c.name}</b></Link><small>{shortId(c.campaignId)}</small></td>
                    <td><ChannelTags channels={c.channels} /></td>
                    <td>{formatDate(c.createdAt)}</td>
                    <td><JobProgress job={c.latestJob} /></td>
                    <td><StageBadge campaign={c} /></td>
                    <td><Link className="row-link" to={`/campaigns/${c.campaignId}`} aria-label={`Open ${c.name}`}><ArrowUpRight size={16} /></Link></td>
                  </tr>
                ))}
              </tbody>
            </table>
            {!error && campaigns.length === 0 && (
              <EmptyState icon={Megaphone} title="No campaigns yet" action={<Link className="primary" to="/campaigns/new"><Plus size={14} /> Create your first campaign</Link>}>
                A campaign groups a brief and the content generated from it for your channels.
              </EmptyState>
            )}
            {campaigns.length > 0 && rows.length === 0 && <div className="empty">No campaigns match your search.</div>}
          </div>
        )}
      </div>
    </>
  );
}
