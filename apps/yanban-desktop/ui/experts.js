/* Shared rendering/IPC for desktop and Android. Business rules reside in Rust. */
(() => {
  const ipc=(cmd,args={})=>window.__TAURI__.core.invoke(cmd,args);
  const node=(tag,text,cls)=>{const n=document.createElement(tag);if(text!==undefined)n.textContent=text;if(cls)n.className=cls;return n;};
  const button=(label,fn,id)=>{const b=node('button',label,'ex-button');b.type='button';if(id)b.id=id;b.onclick=()=>{try{const result=fn();result?.catch?.(error);}catch(e){error(e);}};return b;};
  let data, snapshot, teamDraft;
  const root=node('section',undefined,'expert-hub');root.id='expert-hub';
  const status=node('p','','ex-status');status.id='expert-notice';status.setAttribute('role','status');
  const cards=node('div',undefined,'ex-grid'), teams=node('div',undefined,'ex-teams'), run=node('div',undefined,'ex-run');run.id='team-run';run.setAttribute('role','region');run.setAttribute('aria-label','专家团运行记录');
  const title=node('h2','我的专家'), toolbar=node('div',undefined,'ex-actions');
  const file=node('input');file.type='file';file.accept='.md';file.id='expert-file';file.setAttribute('aria-label','导入本地 .md 专家');
  const error=e=>{status.textContent=String(e);const out=document.getElementById('ex-dialog-status');if(out)out.textContent=String(e);};
  const notify=t=>{status.textContent=t;};
  window.addEventListener('expert-error',e=>error(e.detail));
  const refresh=async()=>{data=await ipc('app_state');window.dispatchEvent(new CustomEvent('expert-data',{detail:data}));render();};
  const importLabel=node('label','导入 .md 专家','ex-import');importLabel.append(file);
  const sampleImport=button('导入随包样例',async()=>{const markdown=await ipc('expert_sample');const e=await ipc('import_expert',{filename:'origin-chart-engineer.md',bytes:Array.from(new TextEncoder().encode(markdown))});await refresh();notify('已导入专家：'+e.name);detail(e);},'import-origin-chart-engineer');
  toolbar.append(importLabel,sampleImport,button('从 WorkBuddy 导入专家',()=>openLocalScan(),'scan-local-experts'),button('新建自定义专家',()=>editExpert(),'create-expert'));
  const pathRow=node('div',undefined,'ex-actions'),pathInput=node('input');pathInput.id='expert-import-path';pathInput.placeholder='本地 .md 文件完整路径';pathInput.setAttribute('aria-label','本地专家文件路径');
  pathRow.append(pathInput,button('从路径导入 .md',async()=>{const e=await ipc('import_expert_path',{path:pathInput.value});await refresh();notify('已导入专家：'+e.name);detail(e);},'expert-import-path-button'));
  file.onchange=async()=>{try{const f=file.files[0];if(!f)return;if(f.size>65536)throw '专家文件超过 64 KiB 上限';const e=await ipc('import_expert',{filename:f.name,bytes:Array.from(new Uint8Array(await f.arrayBuffer()))});await refresh();notify('已导入专家：'+e.name);detail(e);}catch(e){error(e);}finally{file.value='';}};
  const myTools=node('section',undefined,'ex-my-tools');myTools.id='expert-my-tools';myTools.hidden=true;myTools.append(title,toolbar,pathRow);
  const directory=window.ExpertDirectory.create({detail:e=>detail(e),summon:e=>summon(e),mineChanged:shown=>{myTools.hidden=!shown;},license:()=>showLicense(),error});
  directory.teamsPanel.append(node('h2','让不同专长一起协作'),node('p','选择模板，配置每位成员与团长，再派发共同目标。','ex-muted'),teams,run);
  root.append(directory.root,myTools,status);
  const dialog=node('dialog',undefined,'ex-dialog');dialog.id='expert-dialog';dialog.setAttribute('aria-label','专家详情与组团');document.body.append(dialog);
  function show(title){dialog.replaceChildren();const x=button('×',()=>dialog.close(),'expert-close');x.setAttribute('aria-label','取消');x.title='取消';x.style.cssText='position:absolute;top:10px;right:12px;width:30px;height:30px;border-radius:8px;font-size:18px;line-height:1';dialog.style.position='relative';dialog.append(node('h2',title),x);const body=node('div',undefined,'ex-dialog-body');dialog.append(body);const s=node('p','','ex-status');s.id='ex-dialog-status';s.setAttribute('role','status');dialog.append(s);if(!dialog.open)dialog.showModal();return body;}
  const list=(values,items)=>values.map(id=>items.find(s=>s.id===id)?.name||id).join('、')||'无';
  async function choose(e){const eco=await ipc('select_expert',{expertId:e.id});data.ecosystem=eco;window.dispatchEvent(new CustomEvent('expert-data',{detail:data}));render();notify('已选择 '+e.name+'，已应用默认技能与连接器');}
  async function summon(e,question){const result=await ipc('summon_expert',{expertId:e.id});data.ecosystem=result.ecosystem;const card=data.experts.find(x=>x.id===e.id);if(card)card.last_used_at_ms=result.ecosystem.expert_last_used_at_ms[e.id];window.dispatchEvent(new CustomEvent('expert-data',{detail:data}));window.dispatchEvent(new CustomEvent('expert-session',{detail:result.snapshot}));if(question)window.dispatchEvent(new CustomEvent('expert-question',{detail:question}));if(dialog.open)dialog.close();notify('已召唤 '+e.name+'，完整角色提示将在发送时注入');}
  async function detail(e){if(!e.system_prompt)e=await ipc('expert_detail',{expertId:e.id});const body=show((e.emoji?e.emoji+' ':'')+e.name+' · v'+e.version);body.append(node('p',e.description),node('p',e.tags.join(' · '),'ex-muted'),node('p','默认技能：'+list(e.default_skills,data.skills)),node('p','默认连接器：'+list(e.default_connectors,data.connectors)));body.append(modelBinding(e));const actions=node('div',undefined,'ex-actions');actions.append(button('召唤专家',()=>summon(e),'expert-select'),button('导出 .md',async()=>{const text=await ipc('export_expert',{expertId:e.id});const a=node('a');a.download=(e.builtin?'custom-':'')+e.id+'.md';a.href=URL.createObjectURL(new Blob([text],{type:'text/markdown;charset=utf-8'}));a.click();setTimeout(()=>URL.revokeObjectURL(a.href),1000);document.getElementById('ex-dialog-status').textContent='已导出 .md 文件';},'expert-export'));
    if(!e.builtin)actions.append(button('编辑专家',()=>editExpert(e),'expert-edit'),button('删除专家',()=>{const b=show('删除自定义专家');b.append(node('p','确认删除「'+e.name+'」？已有任务的提示快照保留。'),button('确认删除专家',async()=>{await ipc('delete_expert',{expertId:e.id});dialog.close();await refresh();notify('自定义专家已删除');},'expert-delete-confirm'));},'expert-delete'));
    body.append(actions);const exportPath=field(body,'导出路径（.md，不覆盖已有文件）','','expert-export-path');body.append(button('导出到路径',async()=>{await ipc('export_expert_file',{expertId:e.id,path:exportPath.value});document.getElementById('ex-dialog-status').textContent='已导出到：'+exportPath.value;},'expert-export-file'));
    body.append(node('h3','示例问题'));for(const q of e.example_questions)body.append(button(q,()=>summon(e,q),'example-'+e.example_questions.indexOf(q)));
    if(e.source){const source=node('details');source.id='expert-source';source.append(node('summary','来源 · '+e.source.package+' · MIT'));source.append(node('p',e.source.path+' · '+e.source.revision),node('p',e.source.url),node('p','原模板提及的工具、服务和经历不代表当前环境已具备；示例问题由研伴生成。','ex-muted'),node('pre',e.source.license_notice));body.append(source);}
    const prompt=node('details');prompt.append(node('summary','完整系统提示'));const pre=node('pre',e.system_prompt);prompt.append(pre);body.append(prompt);
  }
  async function showLicense(){const e=await ipc('expert_detail',{expertId:data.experts.find(e=>e.source_package==='agency-agents-zh').id});const body=show('专家包来源与 MIT 许可证');body.append(node('p','agency-agents-zh · 328 位专家 · 22 个部门'),node('p',e.source.url),node('p','固定提交：'+e.source.revision),node('pre',e.source.license_notice));}
  function field(parent,label,value,id,multi=false){const l=node('label',label),input=node(multi?'textarea':'input');input.value=value??'';input.id=id;if(multi)input.rows=5;l.append(input);parent.append(l);return input;}
  function editExpert(e){const body=show(e?'编辑 '+e.name:'新建自定义专家');const id=field(body,'稳定 ID（custom- 开头）',e?.id||'custom-','expert-id');id.disabled=!!e;const name=field(body,'名称',e?.name,'expert-name'),desc=field(body,'简介',e?.description,'expert-description'),version=field(body,'版本',e?.version||'1.0.0','expert-version'),tags=field(body,'标签（每行一项）',e?.tags.join('\n'),'expert-tags',true),skills=field(body,'默认技能 ID（每行一项）',e?.default_skills.join('\n'),'expert-skills',true),connectors=field(body,'默认连接器 ID（每行一项）',e?.default_connectors.join('\n'),'expert-connectors',true),examples=field(body,'示例问题（每行一项）',e?.example_questions.join('\n'),'expert-examples',true),prompt=field(body,'完整系统提示',e?.system_prompt,'expert-prompt',true);prompt.rows=8;
    body.append(node('p','可用技能：'+data.skills.map(s=>s.id).join('、')+'；连接器：'+data.connectors.map(s=>s.id).join('、'),'ex-muted'));
    const lines=v=>v.value.split('\n').map(s=>s.trim()).filter(Boolean);
    body.append(button('保存专家',async()=>{await ipc('save_expert',{expert:{id:id.value,name:name.value,description:desc.value,version:version.value,tags:lines(tags),default_skills:lines(skills),default_connectors:lines(connectors),example_questions:lines(examples),system_prompt:prompt.value,builtin:false,emoji:e?.emoji||'',color:e?.color||'',department:e?.department||'',source:e?.source||null}});await refresh();detail(data.experts.find(x=>x.id===id.value));notify('专家已保存');},'expert-save'));
  }
  function modelOptions(select,chosen){select.replaceChildren();const opts=(window.ModelUI&&window.ModelUI.options())||[];const cur=`${chosen.channel_id}|${chosen.model}|${chosen.reasoning_effort||''}`;let matched=false;for(const o of opts){const v=`${o.channel}|${o.model}|${o.effort||''}`;const op=node('option',o.label);op.value=v;op.disabled=!!o.disabled;select.append(op);if(o.channel===chosen.channel_id&&o.model===chosen.model&&(o.effort||'')===(chosen.reasoning_effort||''))matched=true;}if(!matched){const op=node('option',`${chosen.model} / ${chosen.channel_id}${chosen.reasoning_effort?' · '+chosen.reasoning_effort:''}`);op.value=cur;select.append(op);}select.value=cur;}
  function editTeam(template){teamDraft=JSON.parse(JSON.stringify(template));const body=show('组团 · '+template.name);const name=field(body,'团名',template.name,'team-name');const id=field(body,'保存 ID（custom- 开头）',template.builtin?'custom-'+template.id:template.id,'team-id');const members=node('div');body.append(members);
    const renderMembers=()=>{members.replaceChildren();const row=(m,index,leader=false)=>{const box=node('div',undefined,'ex-member');box.append(node('h3',leader?'团长 · 汇总验收者':'成员 '+(index+1)));const expert=node('select');expert.id=leader?'team-leader-expert':'team-expert-'+index;for(const e of data.experts){const o=node('option',e.name);o.value=e.id;expert.append(o);}expert.value=m.expert_id;expert.onchange=()=>m.expert_id=expert.value;const model=node('select');model.id=leader?'team-leader-model':'team-model-'+index;modelOptions(model,m);model.onchange=()=>{const [ch,md,ef]=model.value.split('|');m.channel_id=ch;m.model=md;m.reasoning_effort=ef||null;};const assignment=field(box,'分工',m.assignment,leader?'team-leader-assignment':'team-assignment-'+index,true);assignment.rows=2;assignment.oninput=()=>m.assignment=assignment.value;box.prepend(expert,model);if(!leader)box.append(button('移除此成员',()=>{teamDraft.members.splice(index,1);renderMembers();}));members.append(box);};teamDraft.members.forEach((m,i)=>row(m,i));row(teamDraft.leader,0,true);};renderMembers();
    body.append(button('添加成员',()=>{teamDraft.members.push({expert_id:'general',channel_id:'xingchi',model:data.default_xingchi_model,reasoning_effort:null,assignment:''});renderMembers();},'team-add-member'));
    const goal=field(body,'共同目标', '', 'team-goal',true);goal.rows=3;body.append(node('p','按成员分工自动生成独立子任务并全部并行执行；全部结束后团长汇总验收。','ex-muted'));
    const collect=()=>({...teamDraft,name:name.value});
    body.append(button('保存自定义团',async()=>{const saved={...collect(),id:id.value,builtin:false};await ipc('save_expert_team',{team:saved});teamDraft=saved;await refresh();document.getElementById('ex-dialog-status').textContent='自定义专家团已保存';},'team-save'),button('一键派发专家团',async()=>{const s=await ipc('start_expert_team',{team:collect(),goal:goal.value});snapshot=s;dialog.close();window.dispatchEvent(new CustomEvent('expert-session',{detail:s}));renderRun();notify('专家团已派发，成员状态自动更新');},'team-start'));
  }
  function modelBinding(e){
    const wrap=node('section',undefined,'ex-model-binding');
    const pref=(data.ecosystem&&data.ecosystem.expert_models&&data.ecosystem.expert_models[e.id])||null;
    const caption=node('p','','ex-muted');
    const sel=node('select');sel.id='expert-model-select';sel.setAttribute('aria-label','该专家的默认模型与思考等级');
    sel.append(new Option('不指定 · 召唤时用发送所选模型',''));
    const opts=(window.ModelUI&&window.ModelUI.options())||[];
    for(const o of opts){const v=`${o.channel}|${o.model}|${o.effort||''}`;const op=new Option(o.label,v);op.disabled=!!o.disabled;op.title=o.effort?('思考等级 '+o.effort+' · 来源原值'):'来源未提供等级';sel.append(op);}
    if(pref)sel.value=`${pref.channel_id}|${pref.model}|${pref.reasoning_effort||''}`;
    caption.textContent=pref?`当前：${pref.channel_id} · ${pref.model}${pref.reasoning_effort?' · '+pref.reasoning_effort:''}`:'未绑定，召唤后沿用发送时所选模型。';
    wrap.append(node('h3','模型与思考等级'),caption,sel);
    wrap.append(button('保存该专家的模型',async()=>{
      const raw=sel.value;
      if(!raw){await ipc('set_expert_model',{expertId:e.id,channelId:'',model:'',reasoningEffort:null});await refresh();caption.textContent='未绑定，召唤后沿用发送时所选模型。';notify('已清除「'+e.name+'」的模型绑定');return;}
      const [channel,model,effort]=raw.split('|');
      const eco=await ipc('set_expert_model',{expertId:e.id,channelId:channel,model,reasoningEffort:effort||null});
      data.ecosystem=eco;window.dispatchEvent(new CustomEvent('expert-data',{detail:data}));
      caption.textContent=`当前：${channel} · ${model}${effort?' · '+effort:''}`;
      notify('已保存「'+e.name+'」的模型：'+model+(effort?' · '+effort:'')+'（发送时同样可选其他模型）');
    },'expert-model-save'));
    return wrap;
  }
  function openLocalScan(){
    const body=show('扫描本地 WorkBuddy 专家包');
    body.append(node('p','只读扫描 ~/.workbuddy/plugins/marketplaces/experts 与 my-experts（也可指定目录），导入头像/人设/skills，标来源作者；脚本钩子默认不启用。导入专家同步到你自己的云端账号，换电脑登录恢复；不打包分发。','ex-muted'));
    const pathInput=field(body,'专家包目录（留空自动扫描默认位置）','','local-scan-root');
    const list=node('div',undefined,'ex-grid');list.id='local-scan-list';
    const run=async()=>{list.replaceChildren();notify('正在扫描本地专家包…');try{const scan=await ipc('scan_local_experts',{root:pathInput.value});renderScanList(list,scan);notify(`扫描完成：${scan.entries.length} 个候选，跳过 ${scan.skipped}`);}catch(e){error(e);}};
    body.append(button('开始扫描',run,'local-scan-run'),list);
    run().catch(error);
  }
  function renderScanList(host,scan){
    host.replaceChildren();
    host.append(node('p',`共 ${scan.entries.length} 个候选 · 根目录 ${scan.roots} 个 · 跳过 ${scan.skipped}${scan.limited?' · 结果已截断':''}`,'ex-muted'));
    if(!scan.entries.length){host.append(node('p','未发现可转换的专家包；可手动填写目录后重新扫描。','ex-muted'));return;}
    for(const en of scan.entries){
      const box=node('div',undefined,'ex-member');
      box.append(node('h3',en.name),node('p',en.description||'（无简介）','ex-muted'),node('small',`${en.plugin} · ${en.role} · v${en.version} · ${en.source}${en.installed?' · 已安装 '+en.installed.version:''}`));
      box.append(button(en.installed?'预览并更新':'预览并导入',async()=>{
        const pv=await ipc('preview_local_expert',{directory:en.directory,persona:en.persona});
        const pb=show('预览 · '+pv.expert.name);
        pb.append(node('p',pv.expert.description),node('p','状态：'+({new:'全新',current:'已是最新',changed:'已变更',update:'可更新',older:'本机版本较新，将保留'}[pv.status]||pv.status),'ex-muted'),node('p','来源：'+(pv.expert.source?pv.expert.source.package+' · '+pv.expert.source.license_notice:'本地'),'ex-muted'),node('p','关联技能：'+(pv.skills.map(s=>s.name).join('、')||'无')),node('p','快捷指令：'+((pv.expert.example_questions||[]).length)+' 条','ex-muted'));
        pb.append(button('确认导入到研伴',async()=>{
          const ex=await ipc('import_local_expert',{directory:en.directory,persona:en.persona,sha256:pv.registration.sha256,previous:pv.previous?pv.previous.sha256:null});
          await refresh();dialog.close();notify('已导入本地专家：'+ex.name);detail(ex);
        },'local-expert-import-confirm'));
        const pre=node('details');pre.append(node('summary','完整系统提示（导入后叠加默认提示层，不丢失）'));pre.append(node('pre',pv.expert.system_prompt));pb.append(pre);
      },'local-expert-preview-'+en.plugin+'-'+en.role));
      host.append(box);
    }
  }
  function render(){if(!data)return;directory.setData(data);const hasSample=data.experts.some(e=>e.id==='custom-origin-chart-engineer');sampleImport.disabled=hasSample;sampleImport.textContent=hasSample?'已导入随包样例':'导入随包样例';teams.replaceChildren();for(const t of data.teams){const card=node('article',undefined,'ex-card');card.append(node('h3',t.name),node('p',t.description),node('small',t.members.map(m=>data.experts.find(e=>e.id===m.expert_id)?.name||m.expert_id).join(' + ')),button('配置并派发 '+t.name,()=>editTeam(t),'team-config-'+t.id));if(!t.builtin)card.append(button('删除 '+t.name,async()=>{const b=show('删除专家团');b.append(node('p','确认删除「'+t.name+'」？运行历史保留。'),button('确认删除专家团',async()=>{await ipc('delete_expert_team',{teamId:t.id});dialog.close();await refresh();},'team-delete-confirm'));},'team-delete-'+t.id));teams.append(card);}renderRun();}
  function renderRun(){run.replaceChildren();if(!snapshot)return;const runs=(snapshot.tasks||[]).filter(t=>t.team_run);for(const t of runs){const r=t.team_run,box=node('article',undefined,'ex-card');box.append(node('h3',r.team.name+' · '+({members:'成员执行中',acceptance:'团长汇总中',complete:'已汇总',interrupted:'已中断'}[r.phase]||r.phase)),node('p',r.goal));for(const id of r.member_task_ids){const m=snapshot.tasks.find(x=>x.id===id);box.append(button('#'+id+' '+(m?.title||'成员')+' · '+(m?.state_label||'未知'),async()=>window.dispatchEvent(new CustomEvent('expert-session',{detail:await ipc('select_task',{taskId:id})}))));}if(t.verdict)box.append(node('strong','验收结论：'+(t.verdict.passed?'通过':'不通过')),node('p','理由：'+t.verdict.reason));box.append(button('查看团长汇总',async()=>window.dispatchEvent(new CustomEvent('expert-session',{detail:await ipc('select_task',{taskId:t.id})}))));run.append(box);}}
  window.ExpertHub={mount(host){host.prepend(root);host.classList.add('has-expert-directory');},data(a){data=a;render();},session(s){snapshot=s;renderRun();},show(){directory.show();},diagnostics(){return directory.diagnostics();}};
  window.__TAURI__?.event.listen('ecosystem-updated',()=>refresh().catch(error));
})();
