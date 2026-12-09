import { useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { Bell, CheckCheck, CircleAlert, CircleCheck, Clock3, Info, ArrowUpRight } from "lucide-react";
import { useAuth } from "../auth.jsx";
import { isJobActive, jobPercent } from "../lib/labels.js";
import { formatDate, timeAgo } from "../lib/format.js";
import { useCampaigns } from "../lib/useCampaigns.js";
import { ErrorNotice, Spinner } from "../components/Feedback.jsx";

const ICONS = { success: CircleCheck, warning: Clock3, error: CircleAlert, info: Info };
const FILTERS = { all: "All", unread: "Unread", success: "Ready", warning: "In progress", error: "Problems", info: "Created" };

/** Activity built from the campaigns and their latest job (the platform has no notification feed). */
export function buildActivity(campaigns) {
  const items = [];
  for (const c of campaigns) {
    const job = c.latestJob;
    if (job) {
      if (isJobActive(job)) items.push({ id: `${job.jobId}:active`, type: "warning", title: "Generation in progress", message: `${c.name}: ${jobPercent(job)}% of ${job.progress?.total ?? 0} assets done.`, campaignId: c.campaignId, at: job.createdAt });
      else if (job.status === "SUCCEEDED") items.push({ id: `${job.jobId}:done`, type: "success", title: "Content ready", message: `${c.name}: every asset is generated and packaged.`, campaignId: c.campaignId, at: job.finishedAt || job.createdAt });
      else if (job.status === "PARTIALLY_SUCCEEDED") items.push({ id: `${job.jobId}:partial`, type: "error", title: "Some assets failed", message: `${c.name}: ${job.progress?.failed ?? 0} of ${job.progress?.total ?? 0} assets failed. You can retry them.`, campaignId: c.campaignId, at: job.finishedAt || job.createdAt });
      else if (job.status === "FAILED") items.push({ id: `${job.jobId}:failed`, type: "error", title: "Generation failed", message: `${c.name}: the generation failed. Open the campaign to retry.`, campaignId: c.campaignId, at: job.finishedAt || job.createdAt });
    } else if (c.status === "ANALYSIS_FAILED") {
      items.push({ id: `${c.campaignId}:analysis_failed`, type: "error", title: "Brief analysis failed", message: `${c.name}: upload the brief again.`, campaignId: c.campaignId, at: c.createdAt });
    } else if (c.status === "ANALYSED") {
      items.push({ id: `${c.campaignId}:analysed`, type: "success", title: "Brief analysed", message: `${c.name} is ready to generate.`, campaignId: c.campaignId, at: c.createdAt });
    }
    items.push({ id: `${c.campaignId}:created`, type: "info", title: "Campaign created", message: c.name, campaignId: c.campaignId, at: c.createdAt });
  }
  return items.sort((a, b) => new Date(b.at) - new Date(a.at));
}

function readKey(userId) {
  return `brightfield_read_activity_${userId || "anon"}`;
}

export default function Notifications() {
  const { user } = useAuth();
  const { campaigns, loading, error, reload } = useCampaigns();
  const [filter, setFilter] = useState("all");
  const [read, setRead] = useState(() => {
    try {
      return new Set(JSON.parse(localStorage.getItem(readKey(user?.userId))) || []);
    } catch {
      return new Set();
    }
  });
  const items = useMemo(() => buildActivity(campaigns), [campaigns]);
  const isRead = (item) => read.has(item.id) || item.type === "info";
  const visible = items.filter((n) => (filter === "unread" ? !isRead(n) : filter === "all" ? true : n.type === filter));
  const unread = items.filter((n) => !isRead(n)).length;

  function persist(next) {
    setRead(next);
    localStorage.setItem(readKey(user?.userId), JSON.stringify([...next].slice(-500)));
  }

  return (
    <>
      <div className="heading">
        <div><p className="eyebrow">WORKSPACE</p><h1>Activity</h1><p className="sub">What happened to your campaigns, refreshed while something is running.</p></div>
        <button className="secondary-button" onClick={() => persist(new Set([...read, ...items.map((n) => n.id)]))} disabled={!unread}><CheckCheck size={15} /> Mark all as read</button>
      </div>
      <ErrorNotice error={error} onRetry={reload} />
      <div className="notification-summary">
        <div className="card notification-count"><span className="notification-count-icon"><Bell size={18} /></span><div><b>{unread}</b><small>Unread updates</small></div></div>
        <div className="card notification-count"><span className="notification-count-icon"><CircleCheck size={18} /></span><div><b>{items.length}</b><small>Total updates</small></div></div>
      </div>
      <section className="card notifications-panel">
        <div className="notification-toolbar">
          <div><h2>Recent activity</h2><p>From the status of your campaigns and their latest generation.</p></div>
          <div className="notification-filters">{Object.entries(FILTERS).map(([key, label]) => <button key={key} className={filter === key ? "filter-chip selected" : "filter-chip"} onClick={() => setFilter(key)}>{label}</button>)}</div>
        </div>
        {loading && !campaigns.length ? <Spinner /> : visible.length === 0 ? <div className="empty">Nothing here yet.</div> : (
          <div className="notification-list">
            {visible.map((n) => {
              const Icon = ICONS[n.type] || Info;
              return (
                <article className={`notification-row ${isRead(n) ? "is-read" : "is-unread"}`} key={n.id}>
                  <span className={`notification-icon ${n.type}`}><Icon size={17} /></span>
                  <div className="notification-body">
                    <div className="notification-heading"><b>{n.title}</b>{!isRead(n) && <span className="unread-dot" title="Unread" />}</div>
                    <p>{n.message}</p>
                    <small title={formatDate(n.at, { time: true })}>{timeAgo(n.at)}</small>
                    <div className="notification-links">
                      <Link to={`/campaigns/${n.campaignId}`} onClick={() => persist(new Set([...read, n.id]))}>Open campaign <ArrowUpRight size={12} /></Link>
                      {!isRead(n) && <button onClick={() => persist(new Set([...read, n.id]))}>Mark as read</button>}
                    </div>
                  </div>
                </article>
              );
            })}
          </div>
        )}
      </section>
    </>
  );
}
