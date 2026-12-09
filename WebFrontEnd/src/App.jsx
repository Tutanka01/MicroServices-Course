import { Navigate, Route, Routes } from "react-router-dom";
import Layout from "./components/Layout.jsx";
import Protected from "./components/Protected.jsx";
import Auth from "./pages/Auth.jsx";
import Dashboard from "./pages/Dashboard.jsx";
import Campaigns from "./pages/Campaigns.jsx";
import CreateCampaign from "./pages/CreateCampaign.jsx";
import CampaignDetails from "./pages/CampaignDetails.jsx";
import AssetDetails from "./pages/AssetDetails.jsx";
import BrandProfile from "./pages/BrandProfile.jsx";
import BestPractices from "./pages/BestPractices.jsx";
import Notifications from "./pages/Notifications.jsx";
import Settings from "./pages/Settings.jsx";

function NotFound() {
  return <div className="card empty-state"><b>Page not found</b><p>This address does not exist in the Content Studio.</p></div>;
}

export default function App() {
  return (
    <Routes>
      <Route path="/login" element={<Auth />} />
      <Route path="/register" element={<Auth mode="register" />} />
      <Route path="/" element={<Protected><Layout /></Protected>}>
        <Route index element={<Navigate to="/dashboard" replace />} />
        <Route path="dashboard" element={<Dashboard />} />
        <Route path="campaigns" element={<Campaigns />} />
        <Route path="campaigns/new" element={<CreateCampaign />} />
        <Route path="campaigns/:campaignId" element={<CampaignDetails />} />
        <Route path="campaigns/:campaignId/jobs/:jobId/assets/:taskId" element={<AssetDetails />} />
        <Route path="notifications" element={<Notifications />} />
        <Route path="brand-profile" element={<BrandProfile />} />
        <Route path="best-practices" element={<BestPractices />} />
        <Route path="settings" element={<Settings />} />
        <Route path="*" element={<NotFound />} />
      </Route>
    </Routes>
  );
}
