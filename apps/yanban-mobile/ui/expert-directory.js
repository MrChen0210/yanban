/* Virtual view only. Rust owns matching, sort order, source data and recent summons. */
(() => {
  const make=(tag,text,cls)=>{const n=document.createElement(tag);if(text!==undefined)n.textContent=text;if(cls)n.className=cls;return n;};
  const control=(label,id,fn)=>{const b=make('button',label,'dir-button');b.type='button';b.id=id;b.onclick=()=>{try{const result=fn();result?.catch?.(e=>window.dispatchEvent(new CustomEvent('expert-error',{detail:String(e)})));}catch(e){window.dispatchEvent(new CustomEvent('expert-error',{detail:String(e)}));}};return b;};
  window.ExpertDirectory={create({detail,summon,mineChanged,license,error}){
    let revision=0;
    let app,byId=new Map(),ids=[],department='',mine=false,tab='experts',ticket=0,timer,frame=0,lastDraw='',lastData='',lastQuery='',draws=0;
    const root=make('section',undefined,'expert-directory');root.id='expert-directory';
    const head=make('div',undefined,'dir-head'),heading=make('div');heading.append(make('p','研伴 · 专家库','dir-eyebrow'),make('h1','找到你的下一位搭档'));
    const actions=make('div',undefined,'dir-head-actions');const mineButton=control('我的专家','expert-mine',()=>{mine=!mine;department='';mineButton.setAttribute('aria-pressed',String(mine));mineChanged(mine);activate('experts');refresh(true);});mineButton.setAttribute('aria-pressed','false');actions.append(mineButton,control('来源与 MIT','expert-license',license));head.append(heading,actions);
    const tabs=make('div',undefined,'dir-tabs');tabs.setAttribute('role','tablist');tabs.setAttribute('aria-label','专家与专家团');
    const expertTab=control('专家','experts-tab',()=>activate('experts')),teamTab=control('专家团','teams-tab',()=>activate('teams'));expertTab.setAttribute('role','tab');teamTab.setAttribute('role','tab');expertTab.setAttribute('aria-controls','directory-panel');teamTab.setAttribute('aria-controls','directory-team-panel');tabs.append(expertTab,teamTab);
    const panel=make('section');panel.id='directory-panel';panel.setAttribute('role','tabpanel');panel.setAttribute('aria-labelledby','experts-tab');
    const controls=make('div',undefined,'dir-controls'),search=make('input');search.type='search';search.id='expert-search';search.maxLength=256;search.placeholder='搜索专家名称、专长或部门';search.setAttribute('aria-label','搜索专家名称、专长或部门');
    search.oninput=()=>{clearTimeout(timer);timer=setTimeout(()=>refresh(true),100);};search.onkeydown=e=>{if(e.key==='Enter'){clearTimeout(timer);refresh(true);}};
    const sortLabel=make('label','排序'),sort=make('select');sort.id='expert-sort';sort.setAttribute('aria-label','专家排序');for(const [value,label]of [['recent','最近召唤'],['name','名称'],['department','部门']]){const o=make('option',label);o.value=value;sort.append(o);}sort.onchange=()=>refresh(true);sortLabel.append(sort);controls.append(search,sortLabel);
    const categoryRow=make('div',undefined,'dir-category-row'),categories=make('div',undefined,'dir-categories');categories.id='expert-categories';categories.setAttribute('aria-label','按部门筛选');
    categoryRow.append(control('‹','categories-previous',()=>categories.scrollBy({left:-260,behavior:'smooth'})),categories,control('›','categories-next',()=>categories.scrollBy({left:260,behavior:'smooth'})));
    const count=make('p','','dir-count');count.id='expert-count';count.setAttribute('role','status');
    const viewport=make('div',undefined,'dir-viewport');viewport.id='expert-viewport';viewport.tabIndex=0;viewport.setAttribute('role','region');viewport.setAttribute('aria-label','专家卡片，滚动浏览全部结果');
    const canvas=make('div',undefined,'dir-canvas');canvas.id='expert-canvas';canvas.setAttribute('role','list');viewport.append(canvas);
    const empty=make('div',undefined,'dir-empty');empty.hidden=true;empty.append(make('h3','没有找到匹配的专家'),make('p','试试其他关键词，或清除当前筛选。'),control('清除筛选','expert-clear',()=>{search.value='';department='';mine=false;mineButton.setAttribute('aria-pressed','false');mineChanged(false);refresh(true);}));
    const hint=make('p','选择一位专家，为新任务带入完整角色提示。实际工具能力以已连接的环境为准。','dir-hint');
    panel.append(controls,categoryRow,count,viewport,empty,hint);root.append(head,tabs,panel);
    const teamsPanel=make('section');teamsPanel.id='directory-team-panel';teamsPanel.hidden=true;teamsPanel.setAttribute('role','tabpanel');teamsPanel.setAttribute('aria-labelledby','teams-tab');root.append(teamsPanel);
    function activate(next){tab=next;panel.hidden=tab!=='experts';teamsPanel.hidden=tab!=='teams';for(const [b,active]of [[expertTab,tab==='experts'],[teamTab,tab==='teams']]){b.setAttribute('aria-selected',String(active));b.tabIndex=active?0:-1;}if(tab==='experts')schedule();}
    tabs.onkeydown=e=>{if(['ArrowLeft','ArrowRight'].includes(e.key)){activate(tab==='experts'?'teams':'experts');(tab==='experts'?expertTab:teamTab).focus();e.preventDefault();}};
    function renderCategories(){categories.replaceChildren();const counts=new Map();for(const e of app.experts){if(mine&&e.builtin)continue;counts.set(e.department,(counts.get(e.department)||0)+1);}const rows=[['','全部',mine?app.experts.filter(e=>!e.builtin).length:app.experts.length],...Array.from(counts,([id,n])=>[id,app.experts.find(e=>e.department===id)?.department_name||id,n])];for(const [id,name,n]of rows){const b=control(name+' '+n,'department-'+(id||'all'),()=>{department=id;refresh(true);});b.dataset.department=id;b.setAttribute('aria-pressed',String(department===id));categories.append(b);}}
    async function refresh(reset=false){if(!app)return;const q={search:search.value,department,sort:sort.value,mine,offset:0,limit:40};const key=JSON.stringify(q)+lastData;if(key===lastQuery&&!reset){schedule();return;}lastQuery=key;const own=++ticket;count.textContent='正在筛选专家…';try{const result=await window.__TAURI__.core.invoke('query_experts',{query:q});if(own!==ticket)return;ids=result.matched_ids;revision++;lastDraw='';if(reset)viewport.scrollTop=0;const agency=app.experts.filter(e=>e.source_package==='agency-agents-zh').length;count.textContent=`显示 ${result.matched} / ${result.total} 位专家 · Agency ${agency} 位 / 22 部门 · 研伴内置 ${app.experts.filter(e=>e.builtin&&!e.source_package).length} 位${mine?' · 我的专家':''}`;root.dataset.matched=String(ids.length);root.dataset.total=String(result.total);empty.hidden=ids.length!==0;viewport.hidden=ids.length===0;if(!ids.length){canvas.replaceChildren();root.dataset.rendered='0';}renderCategories();draw();}catch(e){if(own===ticket){count.textContent='筛选失败，请重试';error(e);}}}
    function schedule(){if(!frame)frame=requestAnimationFrame(()=>{frame=0;draw();});}
    function draw(){if(!app||tab!=='experts'||!viewport.clientWidth)return;const start=performance.now(),width=viewport.clientWidth,columns=Math.max(1,Math.floor((width+14)/240)),rowHeight=246,gap=14,cardWidth=(width-gap*(columns-1))/columns,rows=Math.ceil(ids.length/columns);canvas.style.height=(rows*rowHeight)+'px';
      const first=Math.max(0,Math.floor(viewport.scrollTop/rowHeight)-1),end=Math.min(rows,Math.ceil((viewport.scrollTop+viewport.clientHeight)/rowHeight)+2),key=[first,end,columns,width,app.ecosystem.selection.expert_id,revision].join(':');if(key===lastDraw)return;lastDraw=key;const retained=new Map([...canvas.children].map(card=>[card.dataset.expertId,card]));
      let cursor=canvas.firstElementChild;
      function place(card){
        if(cursor===card)cursor=cursor.nextElementSibling;
        else canvas.insertBefore(card,cursor);
      }
      for(let i=first*columns;i<Math.min(ids.length,end*columns);i++){const e=byId.get(ids[i]);if(!e)continue;
        const old=retained.get(e.id);
        const stamp=[revision,width,columns,i,app.ecosystem.selection.expert_id===e.id].join(':');
        if(old && old.layoutStamp===stamp){place(old);continue;}
        const card=make('article',undefined,'dir-card');card.dataset.expertId=e.id;card.classList.toggle('is-selected',!!app.ecosystem&&!!app.ecosystem.selection&&app.ecosystem.selection.expert_id===e.id);card.setAttribute('role','listitem');card.setAttribute('aria-posinset',String(i+1));card.setAttribute('aria-setsize',String(ids.length));card.style.width=cardWidth+'px';card.style.height=(rowHeight-gap)+'px';card.style.transform=`translate(${(i%columns)*(cardWidth+gap)}px,${Math.floor(i/columns)*rowHeight}px)`;
        const open=control('','expert-detail-'+e.id,()=>detail(e));open.className='dir-card-open';open.setAttribute('aria-label','查看 '+e.name+' 详情');const top=make('div',undefined,'dir-card-top');top.append(make('span',e.emoji||'🧭','dir-avatar'),make('span',e.department_name,'dir-department'));open.append(top,make('h3',e.name),make('p',e.description,'dir-description'));const tags=make('div',undefined,'dir-tags');for(const t of e.tags.slice(0,3))tags.append(make('span',t));open.append(tags);const summonButton=control(app.ecosystem.selection.expert_id===e.id?'再次召唤':'召唤','expert-choose-'+e.id,()=>summon(e));summonButton.className='dir-summon';card.append(open,summonButton);card.layoutStamp=stamp;place(card);}
      while(cursor){const next=cursor.nextElementSibling;cursor.remove();cursor=next;}
      draws++;root.dataset.rendered=String(canvas.childElementCount);try{performance.measure('expert-directory-render',{start,end:performance.now()});}catch(_){}
    }
    viewport.addEventListener('scroll',schedule,{passive:true});const resize=new ResizeObserver(()=>{lastDraw='';schedule();});resize.observe(viewport);activate('experts');
    try{if(window.CloudCatalog)root.append(window.CloudCatalog.section('experts'));}catch(_){}
    return{root,teamsPanel,setData(a){app=a;byId=new Map(a.experts.map(e=>[e.id,e]));const stamp=a.experts.map(e=>[e.id,e.name,e.description,e.last_used_at_ms]).join('|');if(stamp!==lastData){lastData=stamp;refresh().catch(error);}else{lastDraw='';schedule();}},show(){activate('experts');schedule();},diagnostics(){return{total:app?.experts.length,matched:ids.length,rendered:canvas.childElementCount,draws,scrollTop:viewport.scrollTop,scrollHeight:viewport.scrollHeight,viewportHeight:viewport.clientHeight};}};
  }};
})();
