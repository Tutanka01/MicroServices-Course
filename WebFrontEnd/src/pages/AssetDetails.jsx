import { Link, useParams } from "react-router-dom";
import { ArrowLeft, Download, FileImage, FileVideo, RefreshCw, AlertCircle, CheckCircle2, Clock3 } from "lucide-react";
import { useStore } from "../store.jsx";
import Status from "../components/Status.jsx";

function formatDate(value) {
  if (!value) return "Not provided";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString();
}

export default function AssetDetails() {
  const { campaignId, assetId } = useParams();
  const { campaigns, retryAssets } = useStore();
  const campaign = campaigns.find(c => c.id === campaignId);
  const asset = campaign?.assets?.find(a => a.id === assetId);

  if (!campaign || !asset) return <><Link className="back" to={campaign ? `/campaigns/${campaignId}` : "/campaigns"}><ArrowLeft size={13}/> Back</Link><div className="card empty">Asset not found. It may have been removed or is not part of this campaign.</div></>;

  const isVideo = asset.type === "video" || /\.(mp4|webm|mov)$/i.test(asset.name || "");
  const Icon = isVideo ? FileVideo : FileImage;
  const canPreview = Boolean(asset.url);
  const created = asset.createdAt || asset.generatedAt;

  return <>
    <Link className="back" to={`/campaigns/${campaign.id}`}><ArrowLeft size={13}/> Back to campaign</Link>
    <div className="heading asset-detail-heading">
      <div><p className="eyebrow">ASSET DETAILS · {asset.id}</p><h1>{asset.name || "Generated asset"}</h1><p className="sub"><Link to={`/campaigns/${campaign.id}`}>{campaign.name}</Link> · {campaign.id}</p></div>
      <Status value={asset.status}/>
    </div>
    <div className="asset-detail-grid">
      <section className="card asset-detail-preview">
        <div className="asset-detail-preview-stage">
          {canPreview && isVideo
            ? <video src={asset.url} controls preload="metadata">Your browser does not support video playback.</video>
            : canPreview && !isVideo
              ? <img src={asset.url} alt={asset.name}/>
              : <div className="asset-no-preview"><Icon size={42}/><b>Preview unavailable</b><span>{asset.status === "processing" ? "This asset is still being generated." : "No preview URL has been provided for this asset."}</span></div>}
        </div>
        <div className="asset-preview-actions">
          {canPreview && <a className="primary" href={asset.url} download={asset.name || true} target="_blank" rel="noreferrer"><Download size={14}/> Download / open file</a>}
          {asset.status === "failed" && <button className="secondary-button" onClick={()=>retryAssets(campaign.id,[asset.id])}><RefreshCw size={14}/> Retry generation</button>}
        </div>
      </section>
      <aside className="card asset-metadata">
        <h2>Asset information</h2>
        <div className="metadata-item"><span>File name</span><b>{asset.name || "Not provided"}</b></div>
        <div className="metadata-item"><span>Asset ID</span><b>{asset.id}</b></div>
        <div className="metadata-item"><span>Type</span><b className="metadata-type"><Icon size={14}/>{isVideo ? "Video" : "Image"}</b></div>
        <div className="metadata-item"><span>Status</span><Status value={asset.status}/></div>
        <div className="metadata-item"><span>Format</span><b>{(asset.name || "").split(".").pop()?.toUpperCase() || "Unknown"}</b></div>
        <div className="metadata-item"><span>Generated at</span><b>{formatDate(created)}</b></div>
        {asset.error && <div className="asset-error-box"><AlertCircle size={15}/><div><b>Generation error</b><p>{asset.error}</p></div></div>}
        {asset.status === "completed" && <div className="asset-success-box"><CheckCircle2 size={15}/> Asset generated successfully</div>}
        {asset.status === "processing" && <div className="asset-processing-box"><Clock3 size={15}/> Generation is in progress</div>}
        <p className="notification-note">Metadata shown here is limited to fields currently available in the frontend demo. The backend should provide the authoritative file reference, size, MIME type and timestamps.</p>
      </aside>
    </div>
  </>;
}
