/* 最新前端：侧栏 Bots 白卡（复刻页结构）+ 真后端 bot_list，不写死假 bot。
   点击 bot / New bot 进助理与 Bot 编排中心（真派活、真删除、真落盘）。 */
(function(){
'use strict';
function esc(s){return String(s==null?'':s).replace(/[&<>\"]/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]})}
var GRADS=['linear-gradient(145deg,#8B5CF6,#6D28D9)','linear-gradient(145deg,#3B9BFF,#1D6FF2)','linear-gradient(145deg,#3ED65F,#22B84A)','linear-gradient(145deg,#FFA51F,#FF7A00)','linear-gradient(145deg,#FF6B61,#F43F3A)','linear-gradient(145deg,#1FC8B4,#0DA08C)','linear-gradient(145deg,#F472B6,#E11D8F)','linear-gradient(145deg,#9A9AA0,#636366)'];
var ST={ready:'待命',running:'执行中',completed:'已完成',failed:'失败',interrupted:'已中断'};
function openHub(){if(window.__assistantHubOpen)window.__assistantHubOpen('bots')}
function render(bots,err){
 var list=document.getElementById('obSideList'),count=document.getElementById('obSideCount');
 if(!list)return;
 count.textContent=bots?bots.length+' 个':'';
 if(err){list.innerHTML='<div style="padding:8px;color:#8A8A8E;font-size:12.5px">'+esc(err)+'</div>';return}
 if(!bots.length){list.innerHTML='<div style="padding:8px;color:#8A8A8E;font-size:12.5px">还没有 bot，点 New bot 新建</div>';return}
 list.innerHTML=bots.map(function(b,i){
  var name=b.name||((b.role||'Bot')+' bot');
  return '<button class="orca-side-bot" data-bot-id="'+esc(b.id||'')+'">'+
   '<span class="orca-ava" style="background:'+GRADS[i%GRADS.length]+'">'+esc(name.charAt(0))+'</span>'+
   '<span class="orca-side-main"><span class="orca-side-name">'+esc(name)+'</span>'+
   '<span class="orca-side-duty">'+esc(b.role||'')+' · '+esc(ST[b.status]||b.status||'待命')+(b.model?' · '+esc(b.model):'')+'</span></span>'+
   '<span class="chev">›</span></button>'}).join('');
 list.querySelectorAll('[data-bot-id]').forEach(function(el){el.onclick=openHub});
}
function load(){
 if(new URLSearchParams(location.search).get('runtime')!=='wails'){render([],'');return}
 fetch('/migration/projects',{method:'POST',headers:{'Content-Type':'application/json'},
  body:JSON.stringify({template_id:'default',action:'bot_list'}),cache:'no-store'})
 .then(function(r){return r.json().then(function(d){if(!r.ok)throw new Error((d&&d.error)||('HTTP '+r.status));return d})})
 .then(function(d){render(Array.isArray(d.bots)?d.bots:[])})
 .catch(function(e){render(null,'Bot 列表读取失败：'+(e.message||e))});
}
function init(){
 var nav=document.getElementById('nav');if(!nav||document.getElementById('obSideList'))return;
 var side=document.createElement('section');side.className='orca-side';side.setAttribute('aria-label','Bots');
 side.innerHTML='<div class="orca-side-head"><b>Bots</b><span id="obSideCount"></span><button class="orca-new" id="obNewBot">＋ New bot</button></div><div class="orca-side-list" id="obSideList"></div>';
 nav.parentNode.insertBefore(side,nav.nextSibling);
 document.getElementById('obNewBot').onclick=openHub;
 load();setInterval(load,15000);
}
if(document.readyState==='loading')document.addEventListener('DOMContentLoaded',init);else init();
})();
