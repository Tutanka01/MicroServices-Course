import { Link } from "react-router-dom";
import { Plus, Sparkles, Clock3, CheckCircle2, AlertTriangle, ArrowRight, UserRound, Palette } from "lucide-react";
import { useAuth } from "../auth.jsx";
import { profileGaps } from "../api/brand.js";
import { campaignStage } from "../lib/labels.js";
import { formatDate } from "../lib/format.js";
import { useCampaigns } from "../lib/useCampaigns.js";
import { ErrorNotice, Spinner } from "../components/Feedback.jsx";
import { ChannelTags, StageBadge } from "../components/CampaignBits.jsx";

export default function Dashboard() {
  const { user, company } = useAuth();
  const { campaigns, loading, error, reload } = useCampaigns();
  const groups = campaigns.reduce((acc, c) => ({ ...acc, [campaignStage(c).group]: (acc[campaignStage(c).group] || 0) + 1 }), {});
  const gaps = company ? profileGaps(company) : [];
  const stats = [
    [Sparkles, "Total campaigns", campaigns.length, "In your workspace"],
    [Clock3, "In progress", groups.progress || 0, "Analysing or generating"],
    [CheckCircle2, "Ready", groups.ready || 0, "Assets ready to download"],
    [AlertTriangle, "Needs attention", groups.attention || 0, "Failed or partly generated"],
  ];

  return (
    <>
      <div className="heading">
        <div>
          <p className="eyebrow">YOUR CREATIVE WORKSPACE</p>
          <h1>Welcome back, {user?.name?.split(" ")[0] || "there"} <em>✦</em></h1>
          <p className="sub">Here's what's happening with your campaigns.</p>
        </div>
        <Link className="primary" to="/campaigns/new"><Plus size={17} /> Create campaign</Link>
      </div>

      {gaps.length > 0 && (
        <div className="callout warning">
          <Palette size={18} />
          <div>
            <b>Complete your brand profile before generating content</b>
            <p>Generation needs a brand name, a logo and at least one brand colour. Missing: {gaps.join(", ")}.</p>
          </div>
          <Link className="secondary-button" to="/brand-profile">Open brand profile</Link>
        </div>
      )}

      <ErrorNotice error={error} onRetry={reload} />
      <section className="stats">
        {stats.map(([Icon, label, value, note]) => (
          <article className="card stat" key={label}>
            <span className="stat-icon"><Icon size={19} /></span>
            <p>{label}</p>
            <strong>{loading ? "…" : value}</strong>
            <small>{note}</small>
          </article>
        ))}
      </section>

      <section className="columns">
        <article className="card">
          <div className="panel-title">
            <div><h2>Recent campaigns</h2><p>Your latest content projects</p></div>
            <Link to="/campaigns">View all →</Link>
          </div>
          {loading && !campaigns.length ? <Spinner /> : null}
          {campaigns.slice(0, 5).map((c) => (
            <Link className="campaign" key={c.campaignId} to={`/campaigns/${c.campaignId}`}>
              <span className="campaign-icon"><Sparkles size={17} /></span>
              <div className="campaign-name"><b>{c.name}</b><ChannelTags channels={c.channels} /></div>
              <StageBadge campaign={c} />
              <small>{formatDate(c.createdAt)}</small>
            </Link>
          ))}
          {!loading && !error && campaigns.length === 0 && <div className="empty">No campaigns yet. Create your first one.</div>}
        </article>
        <article className="card">
          <div className="panel-title"><div><h2>Quick start</h2><p>What would you like to create?</p></div></div>
          <Link className="quick" to="/campaigns/new"><Sparkles /><span><b>Start a campaign</b><small>Turn a brief into content</small></span><ArrowRight /></Link>
          <Link className="quick" to="/brand-profile"><UserRound /><span><b>Update brand profile</b><small>Keep your brand context fresh</small></span><ArrowRight /></Link>
          <div className="tip"><b>✦ HOW IT WORKS</b><p>Create a campaign, add a brief, and Brightfield analyses it, then generates posts, articles and images for each channel, following its current best practices.</p></div>
        </article>
      </section>
    </>
  );
}
