import React, { createContext, useContext, useEffect, useMemo, useState } from "react";

const StoreContext = createContext(null);
const seed = [
  { id:"CMP-1048", name:"Winter product launch", objective:"Product awareness", channels:["Instagram","LinkedIn"], status:"completed", progress:100, createdAt:"2026-11-29", brief:"Introduce our new winter collection with a warm, premium visual identity.", assets:[
    {id:"AST-01",name:"winter-launch-square.png",type:"image",url:"https://images.unsplash.com/photo-1512436991641-6745cdb1723f?w=900",status:"completed"},
    {id:"AST-02",name:"winter-launch-story.png",type:"image",url:"https://images.unsplash.com/photo-1483985988355-763728e1935b?w=900",status:"completed"}
  ]},
  { id:"CMP-1047", name:"Sustainability campaign", objective:"Brand awareness", channels:["LinkedIn","Web"], status:"processing", progress:68, createdAt:"2026-11-28", brief:"Showcase our sustainability commitments and measurable impact.", assets:[
    {id:"AST-03",name:"sustainability-visual.png",type:"image",url:"https://images.unsplash.com/photo-1473341304170-971dccb5ac1e?w=900",status:"completed"},
    {id:"AST-04",name:"impact-video.mp4",type:"video",url:"",status:"processing"}
  ]},
  { id:"CMP-1046", name:"Black Friday teaser", objective:"Sales conversion", channels:["Instagram","TikTok"], status:"failed", progress:35, createdAt:"2026-11-26", brief:"Create an energetic teaser for our Black Friday offers.", assets:[
    {id:"AST-05",name:"black-friday-main.png",type:"image",url:"https://images.unsplash.com/photo-1607082349566-187342175e2f?w=900",status:"failed",error:"Provider timeout"},
    {id:"AST-06",name:"black-friday-story.png",type:"image",url:"",status:"failed",error:"Generation service unavailable"}
  ]}
];
function readInitial(){try{const x=JSON.parse(localStorage.getItem("brightfield_campaigns"));return Array.isArray(x)?x:seed}catch{return seed}}
export function StoreProvider({children}){
 const [campaigns,setCampaigns]=useState(readInitial);
 const [user,setUser]=useState(()=>{try{return JSON.parse(localStorage.getItem("brightfield_user"))}catch{return null}});
 useEffect(()=>localStorage.setItem("brightfield_campaigns",JSON.stringify(campaigns)),[campaigns]);
 useEffect(()=>{if(user)localStorage.setItem("brightfield_user",JSON.stringify(user));else localStorage.removeItem("brightfield_user")},[user]);
 const value=useMemo(()=>({campaigns,setCampaigns,user,setUser,createCampaign(data){
  const id=`CMP-${Date.now().toString().slice(-5)}`;
  const {files=[],...fields}=data; const c={...fields,id,status:"processing",progress:12,createdAt:new Date().toISOString().slice(0,10),assets:[],files:files.map(f=>f.name)};
  setCampaigns(prev=>[c,...prev]);return id;
 },retryAssets(campaignId,assetIds){
  setCampaigns(prev=>prev.map(c=>c.id!==campaignId?c:{...c,status:"processing",progress:Math.max(c.progress||0,15),assets:c.assets.map(a=>assetIds.includes(a.id)?{...a,status:"processing",error:null}:a)}));
 },completeAsset(campaignId,assetId){
  setCampaigns(prev=>prev.map(c=>{if(c.id!==campaignId)return c;const assets=c.assets.map(a=>a.id===assetId?{...a,status:"completed",error:null}:a);const done=assets.every(a=>a.status==="completed");return {...c,assets,status:done?"completed":"processing",progress:done?100:c.progress}}));
 }}),[campaigns,user]);
 return <StoreContext.Provider value={value}>{children}</StoreContext.Provider>
}
export const useStore=()=>useContext(StoreContext);
