import {Navigate,Route,Routes} from "react-router-dom";
import Layout from "./components/Layout.jsx";
import Protected from "./components/Protected.jsx";
import Auth from "./pages/Auth.jsx";
import Dashboard from "./pages/Dashboard.jsx";
import Campaigns from "./pages/Campaigns.jsx";
import CreateCampaign from "./pages/CreateCampaign.jsx";
import CampaignDetails from "./pages/CampaignDetails.jsx";
import BrandProfile from "./pages/BrandProfile.jsx";
import BestPractices from "./pages/BestPractices.jsx";
import Settings from "./pages/Settings.jsx";
import Notifications from "./pages/Notifications.jsx";
import AssetDetails from "./pages/AssetDetails.jsx";
function Private({children}){return <Protected><Layout>{children}</Layout></Protected>}
export default function App(){return <Routes><Route path="/login" element={<Auth/>}/><Route path="/register" element={<Auth mode="register"/>}/><Route path="/" element={<Private/>}><Route index element={<Navigate to="/dashboard" replace/>}/><Route path="dashboard" element={<Dashboard/>}/><Route path="campaigns" element={<Campaigns/>}/><Route path="campaigns/new" element={<CreateCampaign/>}/><Route path="campaigns/:id" element={<CampaignDetails/>}/><Route path="campaigns/:campaignId/assets/:assetId" element={<AssetDetails/>}/><Route path="notifications" element={<Notifications/>}/><Route path="brand-profile" element={<BrandProfile/>}/><Route path="best-practices" element={<BestPractices/>}/><Route path="settings" element={<Settings/>}/><Route path="*" element={<main className="page"><h1>Page not found</h1></main>}/></Route></Routes>}
