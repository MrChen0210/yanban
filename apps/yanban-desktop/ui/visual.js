// Compact task composer and focus-safe settings shared by both application shells.
(() => {
  const menu=$('composer-menu'),plus=$('menu-toggle'),pages={files:'menu-files',experts:'menu-experts',skills:'menu-skills',connectors:'menu-connectors'};
  function collapse(){for(const [name,id] of Object.entries(pages)){const trigger=$('menu-'+name+'-toggle');if(!trigger)continue;$(id).hidden=true;trigger.setAttribute('aria-expanded','false')}}
  for(const [name,id] of Object.entries(pages)){const trigger=$('menu-'+name+'-toggle');if(!trigger)continue;trigger.addEventListener('click',event=>{event.stopPropagation();const open=trigger.getAttribute('aria-expanded')!=='true';collapse();$(id).hidden=!open;trigger.setAttribute('aria-expanded',String(open));if(open){const item=$(id).querySelector('.chip');if(item&&innerWidth>760)$(id).scrollIntoView({block:'nearest',behavior:'smooth'})}})}
  $('menu-toggle').onclick=()=>{const opening=menu.classList.contains('hidden');menu.classList.toggle('hidden',!opening);plus.setAttribute('aria-expanded',String(opening));collapse();if(opening){renderEco();menu.scrollTop=0}};
  $('menu-close').addEventListener('click',()=>{menu.classList.add('hidden');plus.setAttribute('aria-expanded','false');collapse();plus.focus({preventScroll:true})});
  function fitComposerMenu(){if(innerWidth<=760||menu.classList.contains('hidden'))return;const shell=document.querySelector('.composer-shell');if(!shell)return;const top=shell.getBoundingClientRect().top;menu.style.setProperty('--composer-menu-max-height',Math.max(160,Math.floor(top-28))+'px')}
  const scheduleComposerMenuFit=()=>requestAnimationFrame(fitComposerMenu);
  plus.addEventListener('click',scheduleComposerMenuFit);
  new MutationObserver(scheduleComposerMenuFit).observe(menu,{attributes:true,attributeFilter:['class']});
  addEventListener('resize',scheduleComposerMenuFit,{passive:true});
  addEventListener('scroll',scheduleComposerMenuFit,{capture:true,passive:true});
  const voiceMenu=$('voice-menu'),voiceOptions=$('voice-options'),projectPicker=$('project-picker'),projectPopup=$('project-popup'),projectTrigger=$('project-trigger');
  function closeVoiceMenu(){voiceMenu.classList.add('hidden');voiceOptions.setAttribute('aria-expanded','false')}
  function closeProjectPopup(){projectPopup.classList.add('hidden');projectTrigger.setAttribute('aria-expanded','false')}
  function refreshProjectLabel(){const path=document.querySelector('#panel-projects .project-path')?.textContent.trim()||'';const isAndroid=/Android/i.test(navigator.userAgent);const name=isAndroid?'默认项目':path&&path!=='正在读取工作文件夹…'?path.replace(/[\\/]+$/,'').split(/[\\/]/).pop():'当前项目';$('project-name').textContent=name;$('project-popup-name').textContent=name;$('project-popup-path').textContent=isAndroid?'保存在设备本机':path||'本地工作空间'}
  refreshProjectLabel();
  const projectPath=document.querySelector('#panel-projects .project-path');if(projectPath)new MutationObserver(refreshProjectLabel).observe(projectPath,{childList:true,characterData:true,subtree:true});
  projectTrigger.addEventListener('click',()=>{refreshProjectLabel();const opening=projectPopup.classList.contains('hidden');projectPopup.classList.toggle('hidden',!opening);projectTrigger.setAttribute('aria-expanded',String(opening))});
  $('project-open').onclick=()=>{closeProjectPopup();openPanel('projects').catch(error=>notice(String(error)))};
  document.addEventListener('click',event=>{const path=event.composedPath();if(!menu.classList.contains('hidden')&&!path.includes(menu)&&!path.includes(plus)){menu.classList.add('hidden');plus.setAttribute('aria-expanded','false');collapse()}if(!voiceMenu.classList.contains('hidden')&&!path.includes(voiceMenu)&&!path.includes(voiceOptions))closeVoiceMenu();if(!projectPopup.classList.contains('hidden')&&!path.includes(projectPicker))closeProjectPopup()});
  document.addEventListener('keydown',event=>{if(event.key!=='Escape')return;if(!menu.classList.contains('hidden')){event.preventDefault();event.stopImmediatePropagation();menu.classList.add('hidden');plus.setAttribute('aria-expanded','false');collapse();plus.focus({preventScroll:true})}else if(!voiceMenu.classList.contains('hidden'))closeVoiceMenu();else if(!projectPopup.classList.contains('hidden'))closeProjectPopup()},true);
  const picker=$('picker-popup'),pickerButton=$('picker-trigger');function placePicker(){const b=pickerButton.getBoundingClientRect(),width=Math.min(610,innerWidth-34),left=Math.max(17,Math.min(innerWidth-width-17,b.right-width)),top=Math.max(20,Math.min(b.top-470,innerHeight-240));picker.style.setProperty('--picker-anchor-left',Math.round(left)+'px');picker.style.setProperty('--picker-anchor-top',Math.round(top)+'px')}
  pickerButton.addEventListener('click',()=>{if(!picker.classList.contains('hidden'))placePicker()});addEventListener('resize',()=>{if(!picker.classList.contains('hidden'))placePicker()},{passive:true});addEventListener('scroll',()=>{if(!picker.classList.contains('hidden'))placePicker()},{capture:true,passive:true});
  const settings=$('settings-overlay');if(settings){const dialog=settings.querySelector('.settings-window');dialog.tabIndex=-1;const title=$('settings-title');title.tabIndex=-1;new MutationObserver(()=>{if(!settings.classList.contains('hidden')&&innerWidth>760)title.focus({preventScroll:true})}).observe(title,{childList:true});}
})();
