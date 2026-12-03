import { useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { Bell, CheckCheck, CircleAlert, CircleCheck, Info, Clock3, ArrowUpRight } from "lucide-react";
import { useStore } from "../store.jsx";

const initialNotifications = [
  { id:"NTF-001", type:"success", title:"Campaign completed", message:"Winter product launch has finished generating its assets.", campaignId:"CMP-1048", createdAt:"2026-11-29T14:32:00", read:false },
  { id:"NTF-002", type:"warning", title:"Campaign still processing", message:"Sustainability campaign is 68% complete. One video is still processing.", campaignId:"CMP-1047", createdAt:"2026-11-28T10:15:00", read:false },
  { id:"NTF-003", type:"error", title:"Asset generation failed", message:"black-friday-main.png failed because the provider timed out.", campaignId:"CMP-1046", createdAt:"2026-11-26T16:40:00", read:true },
  { id:"NTF-004", type:"info", title:"Welcome to Brightfield", message:"Your workspace is ready. Create a campaign to get started.", campaignId:null, createdAt:"2026-11-25T09:00:00", read:true }
];

const icons = { success:CircleCheck, warning:Clock3, error:CircleAlert, info:Info };
const labels = { all:"All", unread:"Unread", success:"Success", warning:"In progress", error:"Errors", info:"Info" };

export default function Notifications() {
  const { campaigns } = useStore();
  const [items, setItems] = useState(initialNotifications);
  const [filter, setFilter] = useState("all");
  const visible = useMemo(() => items.filter(n => {
    if (filter === "unread") return !n.read;
    if (filter !== "all") return n.type === filter;
    return true;
  }), [items, filter]);
  const unread = items.filter(n => !n.read).length;

  function markRead(id) { setItems(prev => prev.map(n => n.id === id ? {...n, read:true} : n)); }
  function markAllRead() { setItems(prev => prev.map(n => ({...n, read:true}))); }

  return <>
    <div className="heading">
      <div><p className="eyebrow">WORKSPACE</p><h1>Notifications</h1><p className="sub">Updates about campaign activity and generated assets</p></div>
      <button className="secondary-button" onClick={markAllRead} disabled={!unread}><CheckCheck size={15}/> Mark all as read</button>
    </div>
    <div className="notification-summary">
      <div className="card notification-count"><span className="notification-count-icon"><Bell size={18}/></span><div><b>{unread}</b><small>Unread notifications</small></div></div>
      <div className="card notification-count"><span className="notification-count-icon"><CircleCheck size={18}/></span><div><b>{items.length}</b><small>Total updates</small></div></div>
    </div>
    <section className="card notifications-panel">
      <div className="notification-toolbar">
        <div><h2>Recent activity</h2><p>These are sample notifications in the current frontend demo.</p></div>
        <div className="notification-filters">{Object.entries(labels).map(([key,label])=><button key={key} className={filter===key?"filter-chip selected":"filter-chip"} onClick={()=>setFilter(key)}>{label}</button>)}</div>
      </div>
      {visible.length === 0 ? <div className="empty">No notifications match this filter.</div> :
        <div className="notification-list">{visible.map(n => {
          const Icon = icons[n.type] || Info;
          const campaign = campaigns.find(c => c.id === n.campaignId);
          return <article className={`notification-row ${n.read ? "is-read" : "is-unread"}`} key={n.id}>
            <span className={`notification-icon ${n.type}`}><Icon size={17}/></span>
            <div className="notification-body">
              <div className="notification-heading"><b>{n.title}</b>{!n.read && <span className="unread-dot" title="Unread"/>}</div>
              <p>{n.message}</p>
              <small>{new Date(n.createdAt).toLocaleString()}</small>
              <div className="notification-links">
                {campaign && <Link to={`/campaigns/${campaign.id}`}>Open campaign <ArrowUpRight size={12}/></Link>}
                {!n.read && <button onClick={()=>markRead(n.id)}>Mark as read</button>}
              </div>
            </div>
          </article>;
        })}</div>
      }
      <p className="notification-note">Integration note: connect this page to a notifications endpoint or an event feed from your backend before treating these as live notifications.</p>
    </section>
  </>;
}
