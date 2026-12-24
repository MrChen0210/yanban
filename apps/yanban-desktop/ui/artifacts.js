/* 产物（Artifacts）：产物库 + 预览面板。所有数据来自 Rust 命令，无示例假数据。 */
'use strict';
/* ---------- 产物（Artifacts）：产物库 + 预览面板，参考 Claude，中国大陆使用习惯 ---------- */
var ART_TYPES={
 doc:{label:'文档',color:'#2E6BE6',srcLabel:'编辑',icon:icon('<path d="M7 3.5h7L19 8v12a1.5 1.5 0 0 1-1.5 1.5h-11A1.5 1.5 0 0 1 5 20V5A1.5 1.5 0 0 1 6.5 3.5Z"/><path d="M14 3.5V8h5M8.5 13h7M8.5 16.5h7"/>')},
 sheet:{label:'表格',color:'#1E8A5A',srcLabel:'编辑',icon:icon('<rect x="3.5" y="4.5" width="17" height="15" rx="2"/><path d="M3.5 9.5h17M3.5 14.5h17M9.5 4.5v15M15.5 4.5v15"/>')},
 chart:{label:'图表',color:'#7C5CD6',srcLabel:'数据',icon:icon('<path d="M4 4v15a1.5 1.5 0 0 0 1.5 1.5H20"/><path d="M8 16.5v-4M12.5 16.5V8M17 16.5v-6.5"/>')},
 web:{label:'网页',color:'#0E7C6B',srcLabel:'源码',icon:icon('<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3a13.5 13.5 0 0 1 0 18M12 3a13.5 13.5 0 0 0 0 18"/>')},
 code:{label:'代码',color:'#33465E',srcLabel:'编辑',icon:icon('<path d="m8 7-4.5 5L8 17M16 7l4.5 5L16 17"/>')},
 slides:{label:'演示文稿',color:'#D97757',srcLabel:'编辑',icon:icon('<rect x="3" y="4.5" width="18" height="12" rx="2"/><path d="M12 16.5V20M8.5 20.5h7M8 13.5l2.5-3 2 2L16 8.5"/>')}
};
var ART_FILTERS=[['all','全部'],['doc','文档'],['sheet','表格'],['chart','图表'],['web','网页'],['code','代码'],['slides','演示文稿'],['star','已收藏'],['trash','回收站']];
var ART_ILLUS='<svg width="52" height="52" viewBox="0 0 96 96" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">'+
 '<path d="M48 10 84 30 48 50 12 30Z"/><path d="m14 48 34 19 34-19"/><path d="m14 66 34 19 34-19" opacity=".45"/></svg>';
var artState={filter:'all',query:'',sort:'updated',view:'grid'};
var artifacts=[];
var artRootInfo={base:'',artifacts_dir:'',configurable:true};
var artPanelState={id:null,ver:0,mode:'preview',slideIdx:0,pinned:false,fromView:null};
var artRenameId=null,artShareId=null;
var artReady=false;
var ART_SORTS=[['updated','最近修改'],['created','最近创建'],['name','按名称'],['size','按大小']];
const artInvoke=(cmd,args)=>window.__TAURI__&&window.__TAURI__.core?window.__TAURI__.core.invoke(cmd,args):Promise.reject(new Error('桌面核心未连接'));
async function refreshArtifacts(){
 var data=await artInvoke('artifact_list');
 artifacts=data.items||[];
 artRootInfo=data.root||{};
 artReady=true;
 var note=$('#artRootPath');
 if(note)note.textContent=artRootInfo.artifacts_dir||'';
}
function artById(id){return artifacts.filter(function(a){return String(a.id)===String(id)})[0]}
function artLatest(a){return a.versions[a.versions.length-1]}
function artAlive(){return artifacts.filter(function(a){return !a.trashed})}
function artSizeBytes(a){var n=0;(a.versions||[]).forEach(function(v){n+=(v.size_bytes||0)});return n}
function artSizeText(a){var b=artSizeBytes(a);if(b<1024)return b+' B';if(b<1024*1024)return (b/1024).toFixed(b<10240?1:0)+' KB';return (b/1024/1024).toFixed(1)+' MB'}
function artTileHtml(type,cls){var t=ART_TYPES[type]||ART_TYPES.doc;return '<span class="art-type-tile '+(cls||'')+'" style="background:'+t.color+'">'+t.icon+'</span>'}
function artStarSvg(on){return '<svg width="16" height="16" viewBox="0 0 24 24" fill="'+(on?'currentColor':'none')+'" stroke="currentColor" stroke-width="1.7" stroke-linejoin="round"><path d="m12 3.5 2.6 5.3 5.9.9-4.3 4.1 1 5.8-5.2-2.7-5.2 2.7 1-5.8L3.5 9.7l5.9-.9Z"/></svg>'}
function artTimeText(ts){
 var diff=Date.now()-ts;
 if(diff<60000)return '刚刚';
 if(diff<3600000)return Math.floor(diff/60000)+' 分钟前';
 var d=new Date(ts),now=new Date();
 var dayStart=new Date(now.getFullYear(),now.getMonth(),now.getDate()).getTime();
 var hm=('0'+d.getHours()).slice(-2)+':'+('0'+d.getMinutes()).slice(-2);
 if(ts>=dayStart)return '今天 '+hm;
 if(ts>=dayStart-86400000)return '昨天 '+hm;
 if(ts>=dayStart-2*86400000)return '前天 '+hm;
 if(ts>=dayStart-6*86400000)return '周'+'日一二三四五六'[d.getDay()]+' '+hm;
 if(d.getFullYear()===now.getFullYear())return (d.getMonth()+1)+'月'+d.getDate()+'日 '+hm;
 return d.getFullYear()+'年'+(d.getMonth()+1)+'月'+d.getDate()+'日';
}

function artTitleHtml(a){
 var q=artState.query.trim().toLowerCase();
 var title=a.title||'';
 if(!q)return escHtml(title);
 var idx=title.toLowerCase().indexOf(q);
 if(idx!==-1)return escHtml(title.slice(0,idx))+'<mark>'+escHtml(title.slice(idx,idx+q.length))+'</mark>'+escHtml(title.slice(idx+q.length));
 if(/^[a-z0-9]+$/.test(q)){
  var initials=artPinyinInitials(title);
  var pos=initials.indexOf(q);
  if(pos!==-1){
   // map initials index back to title chars (only chars contributing an initial)
   var chars=title.split(''),out='',ii=0;
   for(var i=0;i<chars.length;i++){
    var init=artPinyinInitials(chars[i]);
    if(!init){out+=escHtml(chars[i]);continue}
    var hit=ii>=pos&&ii<pos+q.length;
    out+=hit?'<mark>'+escHtml(chars[i])+'</mark>':escHtml(chars[i]);
    ii+=init.length;
   }
   return out;
  }
 }
 return escHtml(title);
}
function artSnippetHtml(a){
 var q=artState.query.trim();
 if(!q)return '';
 var content=artLatest(a).content;
 var idx=content.toLowerCase().indexOf(q.toLowerCase());
 if(idx===-1)return '';
 var start=Math.max(0,idx-18),end=Math.min(content.length,idx+q.length+30);
 var text=content.slice(start,end).replace(/\*\*/g,'').replace(/#{1,3}\s/g,'').replace(/\s+/g,' ');
 var pos=text.toLowerCase().indexOf(q.toLowerCase());
 if(pos===-1)return '';
 return '<div class="art-snippet">'+(start>0?'…':'')+escHtml(text.slice(0,pos))+'<mark>'+escHtml(text.slice(pos,pos+q.length))+'</mark>'+escHtml(text.slice(pos+q.length))+(end<content.length?'…':'')+'</div>';
}
/* ----- 各类型预览渲染 ----- */
function mdInline(s){
 return escHtml(s)
  .replace(/\*\*([^*]+)\*\*/g,'<strong>$1</strong>')
  .replace(/`([^`]+)`/g,'<code>$1</code>')
  .replace(/\*([^*]+)\*/g,'<em>$1</em>');
}
function mdToHtml(md){
 var lines=String(md).split('\n'),out=[],i=0;
 function isTableRow(l){return /^\|.*\|$/.test(l.trim())}
 while(i<lines.length){
  var line=lines[i];
  if(!line.trim()){i++;continue}
  var h=line.match(/^(#{1,3})\s+(.*)$/);
  if(h){out.push('<h'+h[1].length+'>'+mdInline(h[2])+'</h'+h[1].length+'>');i++;continue}
  if(/^---+$/.test(line.trim())){out.push('<hr style="border:none;border-top:1px solid var(--border);margin:22px 0">');i++;continue}
  if(/^>\s?/.test(line)){out.push('<blockquote>'+mdInline(line.replace(/^>\s?/,''))+'</blockquote>');i++;continue}
  if(isTableRow(line)&&i+1<lines.length&&/^\|[\s:|-]+\|$/.test(lines[i+1].trim())){
   var head=line.trim().slice(1,-1).split('|').map(function(c){return '<th>'+mdInline(c.trim())+'</th>'}).join('');
   i+=2;var rows='';
   while(i<lines.length&&isTableRow(lines[i])){
    rows+='<tr>'+lines[i].trim().slice(1,-1).split('|').map(function(c){return '<td>'+mdInline(c.trim())+'</td>'}).join('')+'</tr>';i++;
   }
   out.push('<table><thead><tr>'+head+'</tr></thead><tbody>'+rows+'</tbody></table>');continue;
  }
  if(/^\s*[-*]\s+/.test(line)){
   var items='';
   while(i<lines.length&&/^\s*[-*]\s+/.test(lines[i])){items+='<li>'+mdInline(lines[i].replace(/^\s*[-*]\s+/,''))+'</li>';i++}
   out.push('<ul>'+items+'</ul>');continue;
  }
  if(/^\s*\d+[.、]\s+/.test(line)){
   var oitems='';
   while(i<lines.length&&/^\s*\d+[.、]\s+/.test(lines[i])){oitems+='<li>'+mdInline(lines[i].replace(/^\s*\d+[.、]\s+/,''))+'</li>';i++}
   out.push('<ol>'+oitems+'</ol>');continue;
  }
  var para=[line];i++;
  while(i<lines.length&&lines[i].trim()&&!/^(#{1,3})\s/.test(lines[i])&&!/^\s*[-*]\s+/.test(lines[i])&&!/^>/.test(lines[i])){para.push(lines[i]);i++}
  out.push('<p>'+para.map(mdInline).join('<br>')+'</p>');
 }
 return out.join('');
}
function parseCsvRows(text){
 var rows=[],row=[],field='',inQuotes=false,i,c;
 for(i=0;i<text.length;i++){
  c=text[i];
  if(inQuotes){
   if(c==='"'){
    if(text[i+1]==='"'){field+='"';i++}
    else inQuotes=false;
   }else field+=c;
  }else if(c==='"'&&field===''){inQuotes=true}
  else if(c===','){row.push(field);field=''}
  else if(c==='\n'||c==='\r'){
   if(c==='\r'&&text[i+1]==='\n')i++;
   row.push(field);field='';rows.push(row);row=[];
  }else field+=c;
 }
 if(field!==''||row.length){row.push(field);rows.push(row)}
 return rows.filter(function(r){return r.some(function(cell){return String(cell).trim()})});
}
function parseSheet(content){
 var text=String(content).trim();
 if(!text)return [];
 var firstLine=text.split('\n')[0];
 if(firstLine.indexOf('\t')!==-1&&firstLine.indexOf(',')===-1){
  return text.split('\n').filter(function(l){return l.trim()}).map(function(l){return l.split('\t')});
 }
 return parseCsvRows(text);
}
function sheetHtml(content,mini){
 var rows=parseSheet(content);
 if(!rows.length)return '<p style="color:var(--sub)">表格是空的，切到「编辑」填内容。</p>';
 var head=rows[0],body=rows.slice(1);
 if(mini)body=body.slice(0,4);
 function cell(c,tag){
  var num=/^-?[\d.]+%?$/.test(String(c).trim());
  return '<'+tag+(num?' class="num"':'')+'>'+escHtml(c)+'</'+tag+'>';
 }
 var html='<table class="'+(mini?'':'art-sheet')+'"><thead><tr>'+head.map(function(c){return cell(c,'th')}).join('')+'</tr></thead><tbody>';
 html+=body.map(function(r){return '<tr>'+head.map(function(_,idx){return cell(r[idx]||'','td')}).join('')+'</tr>'}).join('');
 return html+'</tbody></table>';
}
function parseChart(content){
 try{var d=JSON.parse(content);if(d&&Array.isArray(d.data)&&d.data.length)return d}catch(e){}
 return null;
}
function chartSvg(content,mini){
 var d=parseChart(content);
 if(!d)return '<p style="color:var(--sub);line-height:1.7">图表数据读不出来。切到「数据」检查格式，需要有标题、单位、限值和数据四项。</p>';
 var W=720,H=mini?300:420,padL=54,padR=18,padT=34,padB=44;
 var iw=W-padL-padR,ih=H-padT-padB;
 var max=0;d.data.forEach(function(r){max=Math.max(max,+r[1]||0)});
 if(d.threshold)max=Math.max(max,d.threshold*1.15);
 max=max*1.12||1;
 var step=iw/d.data.length,bw=Math.min(46,step*0.58);
 var s='<svg viewBox="0 0 '+W+' '+H+'" role="img" aria-label="'+escHtml(d.title||'图表')+'" xmlns="http://www.w3.org/2000/svg">';
 s+='<rect width="'+W+'" height="'+H+'" fill="#FFFFFF"/>';
 for(var g=0;g<=4;g++){
  var y=padT+ih-(ih*g/4),v=(max*g/4);
  s+='<line x1="'+padL+'" y1="'+y+'" x2="'+(W-padR)+'" y2="'+y+'" stroke="#ECECEA" stroke-width="1"/>';
  s+='<text x="'+(padL-8)+'" y="'+(y+4)+'" font-size="12" fill="#9C9C9C" text-anchor="end">'+v.toFixed(v<2?2:1)+'</text>';
 }
 if(d.threshold){
  var ty=padT+ih-(d.threshold/max)*ih;
  s+='<line x1="'+padL+'" y1="'+ty+'" x2="'+(W-padR)+'" y2="'+ty+'" stroke="#D97757" stroke-width="1.6" stroke-dasharray="6 4"/>';
  if(!mini)s+='<text x="'+(padL+6)+'" y="'+(ty-8)+'" font-size="12.5" fill="#C25E3A" stroke="#FFFFFF" stroke-width="3" style="paint-order:stroke">'+escHtml(d.thresholdLabel||('限值 '+d.threshold))+'</text>';
 }
 d.data.forEach(function(r,idx){
  var v=+r[1]||0,bh=(v/max)*ih,x=padL+step*idx+(step-bw)/2,y=padT+ih-bh;
  var over=d.threshold&&v>d.threshold;
  s+='<rect x="'+x.toFixed(1)+'" y="'+y.toFixed(1)+'" width="'+bw.toFixed(1)+'" height="'+bh.toFixed(1)+'" rx="4" fill="'+(over?'#D97757':'#2F7FE0')+'"/>';
  if(!mini)s+='<text x="'+(x+bw/2).toFixed(1)+'" y="'+(y-7).toFixed(1)+'" font-size="12.5" font-weight="600" fill="#3D3D3D" text-anchor="middle">'+v+'</text>';
  s+='<text x="'+(x+bw/2).toFixed(1)+'" y="'+(padT+ih+22)+'" font-size="'+(mini?13:12.5)+'" fill="#6F6F6F" text-anchor="middle">'+escHtml(String(r[0]))+'</text>';
 });
 s+='<line x1="'+padL+'" y1="'+(padT+ih)+'" x2="'+(W-padR)+'" y2="'+(padT+ih)+'" stroke="#D4D4D1" stroke-width="1.2"/>';
 if(d.unit&&!mini)s+='<text x="'+padL+'" y="20" font-size="12.5" fill="#9C9C9C">单位：'+escHtml(d.unit)+'</text>';
 return s+'</svg>';
}
function parseSlides(content){
 return String(content).split(/\n---+\n/).map(function(part){
  var lines=part.trim().split('\n'),slide={kicker:'',title:'',items:[],paras:[]};
  lines.forEach(function(l){
   var h=l.match(/^#{1,2}\s+(.*)$/);
   if(h&&!slide.title)slide.title=h[1];
   else if(/^\s*[-*]\s+/.test(l))slide.items.push(l.replace(/^\s*[-*]\s+/,''));
   else if(l.trim()&&!slide.title&&!slide.kicker)slide.kicker=l.trim();
   else if(l.trim())slide.paras.push(l.trim());
  });
  if(!slide.title)slide.title=slide.kicker||'未命名页';
  return slide;
 });
}
function slideHtml(slide){
 var html='<div class="art-slide">';
 if(slide.kicker&&slide.kicker!==slide.title)html+='<small>'+escHtml(slide.kicker)+'</small>';
 html+='<h3>'+escHtml(slide.title)+'</h3>';
 if(slide.paras.length)html+='<p>'+slide.paras.map(mdInline).join('<br>')+'</p>';
 if(slide.items.length)html+='<ul>'+slide.items.map(function(it){return '<li>'+mdInline(it)+'</li>'}).join('')+'</ul>';
 return html+'</div>';
}
function artWebSrcdoc(content){
 var csp="<meta http-equiv=\"Content-Security-Policy\" content=\"default-src 'none'; style-src 'unsafe-inline'; img-src data: blob:; script-src 'unsafe-inline'; connect-src 'none'; font-src data:; media-src data:\">";
 var text=String(content||'');
 if(/<head[^>]*>/i.test(text))return text.replace(/<head[^>]*>/i,function(tag){return tag+csp});
 if(/<html[^>]*>/i.test(text))return text.replace(/<html[^>]*>/i,function(tag){return tag+'<head>'+csp+'</head>'});
 return '<!doctype html><html><head><meta charset="utf-8">'+csp+'</head><body>'+text+'</body></html>';
}
function artPreviewHtml(a,content){
 if(a.type==='doc')return '<div class="art-doc">'+mdToHtml(content)+'</div>';
 if(a.type==='sheet')return '<div class="art-sheet-wrap">'+sheetHtml(content,false)+'</div>'+
  '<p style="margin-top:12px;font-size:12.5px;color:var(--ph)">共 '+Math.max(0,parseSheet(content).length-1)+' 行数据。下载时可导出 Excel 表格，Excel 和 WPS 都能打开。</p>';
 if(a.type==='chart'){
  var d=parseChart(content);
  return '<div class="art-chart-box"><h3>'+escHtml(d?d.title||a.title:a.title)+'</h3>'+
   (d&&d.threshold?'<div class="art-chart-sub">橙色为超过限值的样品</div>':'')+chartSvg(content,false)+'</div>';
 }
 if(a.type==='code')return '<div class="art-code-box"><div class="art-code-head">'+escHtml(a.lang||'代码')+' · '+content.split('\n').length+' 行</div><pre>'+escHtml(content)+'</pre></div>';
 if(a.type==='web')return '<iframe class="art-web-frame" title="'+escHtml(a.title)+' 预览" sandbox="allow-scripts"></iframe><p style="margin-top:10px;font-size:12.5px;color:var(--ph)">网页产物在沙盒中运行：禁止访问本地文件、研伴接口和外链网络请求。需要外链资源时请先保存到本地，或把资源内联进源码。</p>';
 if(a.type==='slides'){
  var slides=parseSlides(content),idx=Math.min(artPanelState.slideIdx,slides.length-1);
  return slideHtml(slides[idx])+
   '<div class="art-slide-nav"><button data-slide-prev aria-label="上一页" '+(idx===0?'disabled':'')+'>'+icon('<path d="m14.5 5.5-6.5 6.5 6.5 6.5"/>',16)+'</button>'+
   '<span>'+(idx+1)+' / '+slides.length+'</span>'+
   '<button data-slide-next aria-label="下一页" '+(idx===slides.length-1?'disabled':'')+'>'+icon('<path d="m9.5 5.5 6.5 6.5-6.5 6.5"/>',16)+'</button></div>';
 }
 return '';
}
function artCardPreviewHtml(a){
 var content=artLatest(a).content;
 if(a.type==='chart')return '<div class="art-prev-inner pv-chart">'+chartSvg(content,true)+'</div>';
 if(a.type==='sheet')return '<div class="art-prev-inner pv-sheet">'+sheetHtml(content,true)+'</div>';
 if(a.type==='code')return '<div class="art-prev-inner pv-code">'+escHtml(content.split('\n').slice(0,7).join('\n'))+'</div>';
 if(a.type==='slides'){
  var s=parseSlides(content)[0];
  return '<div class="art-prev-inner pv-slides"><small>'+escHtml(s.kicker||'演示文稿')+'</small><h4>'+escHtml(s.title)+'</h4></div>';
 }
 if(a.type==='web'){
  var t=(content.match(/<title>([^<]*)<\/title>/)||[])[1]||a.title;
  var h=(content.match(/<h1[^>]*>([^<]*)<\/h1>/)||[])[1]||t;
  return '<div class="art-prev-inner pv-web"><div class="pv-web-bar"><i></i><i></i><i></i><span>yanban.app/a/'+a.id+'</span></div>'+
   '<div class="pv-web-body"><h4>'+escHtml(h)+'</h4><p>在对话里生成的小工具，点开就能用，也可以改源码、下载成 HTML 文件发给别人。</p><span class="pv-web-btn">打开看看</span></div></div>';
 }
 var firstH=(content.match(/^#\s+(.*)$/m)||[])[1]||a.title;
 return '<div class="art-prev-inner pv-doc"><h4>'+escHtml(firstH)+'</h4><div class="pv-lines"><i></i><i></i><i></i><i></i></div></div>';
}
/* ----- 产物库页 ----- */
async function openArtifacts(){
 setActiveNav('artifacts');
 showView('artifacts');
 $('#scroll').scrollTop=0;
 if(window.innerWidth<=900)$('#sidebar').classList.add('hidden');
 try{await refreshArtifacts();renderArtifacts();}catch(e){toast(String(e));}
}
/* 拼音首字母搜索：常用科研/产物汉字首字母映射，输入 dxs 匹配「地下水」、fx 匹配「分析」 */
var ART_PY_GROUPS={
 a:'啊阿安按案暗岸',b:'把白百版办半帮包保报备本比笔必边变标表别并病波部布步',
 c:'才材参餐藏操草测层查茶产长常场唱超车沉成程吃迟尺冲虫抽出初除储处传船创窗床词此次从粗存错',
 d:'大带单但当党导到道得的灯等低地第点电店调定东冬懂动都读独度段断对队多',
 e:'俄额恶恩而耳二',
 f:'发法反饭方防房访放飞非分份风封峰否夫服福父负复富副分氟',
 g:'该改概干感刚港高告哥歌格个各给根更工公功供共构估古骨固故瓜挂关观管光广规国果过',
 h:'还海含汉好号合何和河黑很红后厚候呼湖户护花华化画话怀环换黄回会活火获',
 j:'机积基及极即急集几计记技际济继加家假价架间简建健渐江讲交教节结解介今金进近京经精井警净境九就局举句具距聚决觉均',
 k:'开看康考科可克客课空孔控口苦库快宽况矿',
 l:'来兰蓝览老乐类冷离里理力历立利例连联练良两量亮料列林临零领另流留六龙楼漏路录绿论落',
 m:'马买卖满慢忙毛每美门们梦米面描秒灭民名明命模末目',
 n:'那纳奶男难南脑内能你年念娘鸟农浓努女暖',
 o:'欧偶',
 p:'怕排派盘判旁跑培配批皮片篇偏票拼品平评破普',
 q:'七期齐其奇骑起气汽千前钱潜浅强桥切且亲青轻清情请庆秋求区取去全权泉群',
 r:'然让热人认任日容如入软润',
 s:'三散色森沙山删闪善商上少绍设社射申深什神审生声胜省师诗施十石时实识史始世市事试是收手首受书输熟属数树竖刷双水睡顺说思四送速塑算随岁碎孙所索',
 t:'他它台太谈探汤堂糖躺套特提题体天田条跳铁听停通同统投透图土团推退托',
 w:'挖外完玩晚万王网望危微为违围维伟尾委位味温文闻问我无五午武物误',
 x:'西吸希息稀习席洗系细下先县现线限相香详想向象消小校笑效些协斜写谢心新信星行形型醒姓性修秀需许序续选学雪血寻询训讯',
 y:'压牙言岩沿研盐眼演验央样腰要药也业叶页夜一衣医依仪移已以艺议易译意因阴音银引饮印应英迎影永用优由邮油游友有右幼鱼渔与语玉育预域欲遇元原员园源远院愿约月越云运',
 z:'杂灾再在咱暂脏早造则责怎增扎摘展占战站张章长掌找照者这针真整正证政之支知直值职只纸指至志制质治致中终种重周洲轴昼朱猪主住注柱祝著抓专转装状追准桌子字自总走足组祖钻最昨左作坐做'};
var ART_PY_MAP=null;
function artPinyinInitials(text){
 if(!ART_PY_MAP){
  ART_PY_MAP={};
  Object.keys(ART_PY_GROUPS).forEach(function(k){
   ART_PY_GROUPS[k].split('').forEach(function(ch){if(!ART_PY_MAP[ch])ART_PY_MAP[ch]=k});
  });
 }
 var out='';
 String(text||'').split('').forEach(function(ch){
  if(/[a-zA-Z0-9]/.test(ch))out+=ch.toLowerCase();
  else if(ART_PY_MAP[ch])out+=ART_PY_MAP[ch];
 });
 return out;
}
function artMatchesQuery(a,q){
 var hay=(a.title+' '+a.source+' '+ART_TYPES[a.type].label+' '+artLatest(a).content).toLowerCase();
 if(hay.indexOf(q)!==-1)return true;
 if(!/^[a-z0-9]+$/.test(q))return false;
 var fields=[a.title,a.source,ART_TYPES[a.type].label,artLatest(a).content.slice(0,240)];
 return fields.some(function(f){return artPinyinInitials(f).indexOf(q)!==-1});
}
function artFiltered(){
 var q=artState.query.trim().toLowerCase();
 var list=artifacts.filter(function(a){
  if(artState.filter==='trash'){if(!a.trashed)return false}
  else if(a.trashed)return false;
  if(artState.filter==='star'&&!a.star)return false;
  if(artState.filter!=='all'&&artState.filter!=='star'&&artState.filter!=='trash'&&a.type!==artState.filter)return false;
  if(q&&!artMatchesQuery(a,q))return false;
  return true;
 });
 list.sort(function(x,y){
  if(artState.sort==='name')return x.title.localeCompare(y.title,'zh-Hans-CN');
  if(artState.sort==='created')return y.createdAt-x.createdAt;
  if(artState.sort==='size')return artSizeBytes(y)-artSizeBytes(x);
  return y.updatedAt-x.updatedAt;
 });
 return list;
}
function artMenuHtml(a){
 if(a.trashed)return '<div class="art-menu" data-art-menu="'+a.id+'" role="menu">'+
  '<button data-art-act="restore" data-art-id="'+a.id+'" role="menuitem">'+icon('<path d="M4 10a8 8 0 1 1 2.3 5.6M4 15v-5h5"/>',15)+'恢复</button>'+
  '<div class="art-menu-sep"></div>'+
  '<button class="danger" data-art-act="purge" data-art-id="'+a.id+'" role="menuitem">'+icon('<path d="M4 7h16M9 7V5a1.5 1.5 0 0 1 1.5-1.5h3A1.5 1.5 0 0 1 15 5v2m3 0-1 12.5a1.5 1.5 0 0 1-1.5 1.5h-7A1.5 1.5 0 0 1 7 19.5L6 7"/>',15)+'彻底删除</button></div>';
 return '<div class="art-menu" data-art-menu="'+a.id+'" role="menu">'+
  '<button data-art-act="open" data-art-id="'+a.id+'" role="menuitem">'+icon('<path d="M5 12h14m0 0-5-5m5 5-5 5"/>',15)+'打开</button>'+
  '<button data-art-act="rename" data-art-id="'+a.id+'" role="menuitem">'+ICONS.pencil+'重命名</button>'+
  '<button data-art-act="copy" data-art-id="'+a.id+'" role="menuitem">'+icon('<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V6a2 2 0 0 1 2-2h9"/>',15)+'复制内容</button>'+
  '<button data-art-act="duplicate" data-art-id="'+a.id+'" role="menuitem">'+icon('<path d="M12 5v14M5 12h14"/>',15)+'复制一份</button>'+
  '<button data-art-act="share" data-art-id="'+a.id+'" role="menuitem">'+icon('<path d="M12 15V4m0 0L8 8m4-4 4 4"/><path d="M5 13v6a1.5 1.5 0 0 0 1.5 1.5h11A1.5 1.5 0 0 0 19 19v-6"/>',15)+'分享</button>'+
  '<button data-art-act="download" data-art-id="'+a.id+'" role="menuitem">'+icon('<path d="M12 4v11m0 0 4.5-4.5M12 15 7.5 10.5"/><path d="M4 17.5V19a1.5 1.5 0 0 0 1.5 1.5h13A1.5 1.5 0 0 0 20 19v-1.5"/>',15)+'下载</button>'+
  '<button data-art-act="kb" data-art-id="'+a.id+'" role="menuitem">'+icon('<path d="M5 4.5A1.5 1.5 0 0 1 6.5 3H19v15H6.7A1.7 1.7 0 0 0 5 19.7Z"/><path d="M5 19.5A1.5 1.5 0 0 1 6.5 18H19v3H6.5A1.5 1.5 0 0 1 5 19.5Z"/>',15)+(a.inKb?'已存入知识库':'存入知识库')+'</button>'+
  '<button data-art-act="save-local" data-art-id="'+a.id+'" role="menuitem">'+icon('<path d="M5 4h11l3 3v13H5Z"/><path d="M8 4v5h7V4M8 20v-6h8v6"/>',15)+'保存到本地</button>'+
  '<button data-art-act="reveal" data-art-id="'+a.id+'" role="menuitem">'+icon('<path d="M3.5 6.5A1.5 1.5 0 0 1 5 5h4l2 2.5h8A1.5 1.5 0 0 1 20.5 9v8A1.5 1.5 0 0 1 19 18.5H5A1.5 1.5 0 0 1 3.5 17Z"/>',15)+'在文件夹中显示</button>'+
  '<div class="art-menu-sep"></div>'+
  '<button class="danger" data-art-act="delete" data-art-id="'+a.id+'" role="menuitem">'+icon('<path d="M4 7h16M9 7V5a1.5 1.5 0 0 1 1.5-1.5h3A1.5 1.5 0 0 1 15 5v2m3 0-1 12.5a1.5 1.5 0 0 1-1.5 1.5h-7A1.5 1.5 0 0 1 7 19.5L6 7"/>',15)+'移到回收站</button></div>';
}
function artCardHtml(a){
 var t=ART_TYPES[a.type];
 return '<article class="art-card" data-art-card="'+a.id+'" tabindex="0" aria-label="打开产物「'+escHtml(a.title)+'」">'+
  '<div class="art-prev">'+artCardPreviewHtml(a)+
   '<span class="art-badge">'+t.icon+escHtml(t.label)+'</span>'+
   '<button class="art-star'+(a.star?' on':'')+'" data-art-star="'+a.id+'" title="'+(a.star?'取消收藏':'收藏')+'" aria-label="'+(a.star?'取消收藏':'收藏')+'「'+escHtml(a.title)+'」">'+artStarSvg(a.star)+'</button>'+
  '</div>'+
  '<div class="art-card-body"><h3>'+artTitleHtml(a)+'</h3>'+
   '<div class="art-card-meta"><span>'+artTimeText(a.updatedAt)+'更新</span><span>共 '+a.versions.length+' 个版本</span><span>'+artSizeText(a)+'</span>'+(a.shared?'<span>已分享</span>':'')+'</div>'+
   '<div class="art-card-src">'+ICONS.chat+'<span>来自对话：'+escHtml(a.source)+'</span></div>'+
   artSnippetHtml(a)+
  '</div>'+
  '<button class="art-more" data-art-more="'+a.id+'" title="更多操作" aria-label="「'+escHtml(a.title)+'」的更多操作" aria-haspopup="menu" aria-expanded="false">'+ICONS.dots+'</button>'+
  artMenuHtml(a)+
  '</article>';
}
function artRowHtml(a){
 var t=ART_TYPES[a.type];
 return '<article class="art-row" data-art-card="'+a.id+'" tabindex="0" aria-label="打开产物「'+escHtml(a.title)+'」">'+
  artTileHtml(a.type)+
  '<div class="art-row-main"><h3>'+artTitleHtml(a)+'</h3>'+
   '<div class="art-row-meta"><span>'+escHtml(t.label)+'</span><span>'+artTimeText(a.updatedAt)+'更新</span><span>共 '+a.versions.length+' 个版本</span><span>'+artSizeText(a)+'</span>'+(a.shared?'<span>已分享</span>':'')+'<span>来自对话：'+escHtml(a.source)+'</span></div>'+
   artSnippetHtml(a)+
  '</div>'+
  '<button class="art-star'+(a.star?' on':'')+'" data-art-star="'+a.id+'" title="'+(a.star?'取消收藏':'收藏')+'" aria-label="'+(a.star?'取消收藏':'收藏')+'「'+escHtml(a.title)+'」">'+artStarSvg(a.star)+'</button>'+
  '<button class="art-more" data-art-more="'+a.id+'" title="更多操作" aria-label="「'+escHtml(a.title)+'」的更多操作" aria-haspopup="menu" aria-expanded="false">'+ICONS.dots+'</button>'+
  artMenuHtml(a)+
  '</article>';
}
function renderArtifacts(){
 var chips=$('#artChips');
 chips.innerHTML=ART_FILTERS.map(function(f){
  var alive=artAlive();
  var n=f[0]==='all'?alive.length:f[0]==='star'?alive.filter(function(a){return a.star}).length:f[0]==='trash'?artifacts.length-alive.length:alive.filter(function(a){return a.type===f[0]}).length;
  return '<button class="art-chip'+(artState.filter===f[0]?' active':'')+'" role="tab" aria-selected="'+(artState.filter===f[0])+'" data-art-filter="'+f[0]+'">'+f[1]+(n?' '+n:'')+'</button>';
 }).join('');
 $('#artCount').textContent=artAlive().length?'共 '+artAlive().length+' 个':'';
 var body=$('#artBody');
 if(!artAlive().length&&artState.filter!=='trash'){
  body.innerHTML='<div class="art-empty"><span class="art-illus">'+ART_ILLUS+'</span>'+
   '<h2>还没有产物</h2>'+
   '<p>在对话里让研伴「把数据做成图表」「整理成一份文档」「写个小工具页面」，生成的东西就会收在这里。也可以先新建一个空白产物。</p>'+
   '<button class="art-empty-btn btn btn-primary" data-art-new-empty>新建产物</button></div>';
  return;
 }
 var list=artFiltered();
 if(!list.length){
  body.innerHTML='<div class="art-no-result">'+(artState.filter==='trash'?'回收站是空的。删掉的产物会先放在这里，30 天内都能恢复。':artState.query?'没有找到和「'+escHtml(artState.query)+'」匹配的产物，换个关键词试试。':'这个分类下还没有产物。')+'</div>';
  return;
 }
 var trashBar=artState.filter==='trash'?'<div class="art-trash-bar"><span>回收站里的产物保留 30 天，之后自动彻底删除。恢复后会回到产物库。</span><button data-art-empty-trash>清空回收站</button></div>':'';
 body.innerHTML=trashBar+(artState.view==='list'
  ?'<div class="art-list">'+list.map(artRowHtml).join('')+'</div>'
  :'<div class="art-grid">'+list.map(artCardHtml).join('')+'</div>');
}
function closeArtMenus(){
 document.querySelectorAll('.art-menu.open').forEach(function(m){m.classList.remove('open')});
 document.querySelectorAll('[aria-expanded="true"][data-art-more],#artNewBtn[aria-expanded="true"],#artPanelDownload[aria-expanded="true"],#artPanelMore[aria-expanded="true"],#artVerBtn[aria-expanded="true"]').forEach(function(b){b.setAttribute('aria-expanded','false')});
}
$('#artChips').addEventListener('click',function(e){
 var chip=e.target.closest('[data-art-filter]');
 if(!chip)return;
 artState.filter=chip.dataset.artFilter;
 renderArtifacts();
});
$('#artSearch').addEventListener('input',function(){closeArtMenus();artState.query=this.value;renderArtifacts()});
$('#artSortBtn').onclick=function(){
 var idx=ART_SORTS.map(function(s){return s[0]}).indexOf(artState.sort);
 var next=ART_SORTS[(idx+1)%ART_SORTS.length];
 artState.sort=next[0];
 $('#artSortLabel').textContent=next[1];
 toast('按'+next[1]+'排序');
 renderArtifacts();
};
$('#artViewBtn').onclick=function(){
 artState.view=artState.view==='grid'?'list':'grid';
 $('#artViewLabel').textContent=artState.view==='grid'?'列表':'网格';
 renderArtifacts();
};
var ART_NEW_TYPES=[['doc','空白文档'],['sheet','空白表格'],['slides','空白演示文稿'],['chart','新建图表'],['web','空白网页'],['code','新建代码']];
$('#artNewMenu').innerHTML=ART_NEW_TYPES.map(function(n){
 return '<button data-art-new="'+n[0]+'" role="menuitem">'+ART_TYPES[n[0]].icon+n[1]+'</button>';
}).join('')+'<div class="art-menu-sep"></div><div class="art-menu-hint">也可以在对话里直接说「做成图表 / 文档 / 网页」，研伴生成后会自动收进这里。</div>';
$('#artNewBtn').onclick=function(e){
 e.stopPropagation();
 var menu=$('#artNewMenu'),open=menu.classList.contains('open');
 closeArtMenus();
 if(!open){menu.classList.add('open');this.setAttribute('aria-expanded','true')}
};
$('#artNewMenu').addEventListener('click',function(e){
 var b=e.target.closest('[data-art-new]');
 if(!b)return;
 closeArtMenus();
 createBlankArtifact(b.dataset.artNew);
});
$('#artBody').addEventListener('click',async function(e){
 if(e.target.closest('[data-art-new-empty]')){createBlankArtifact('doc');return}
 if(e.target.closest('[data-art-empty-trash]')){
  $('#confirmTitle').textContent='清空回收站？';
  $('#confirmOk').textContent='清空回收站';
  $('#confirmText').textContent='回收站里的产物将被彻底删除，此操作无法撤销。';
  $('#confirmOverlay').classList.add('open');
  $('#confirmCancel').focus();
  confirmCallback=async function(){
   try{await artInvoke('artifact_empty_trash');await refreshArtifacts();renderArtifacts();toast('回收站已清空');}catch(error){toast(String(error));}
  };
  return;
 }
 var star=e.target.closest('[data-art-star]');
 if(star){
  e.stopPropagation();
  var sa=artById(star.dataset.artStar);
  if(sa){try{await artInvoke('artifact_favorite',{artifactId:sa.id,favorite:!sa.star});await refreshArtifacts();renderArtifacts();toast(sa.star?'已取消收藏':'已收藏「'+sa.title+'」');}catch(error){toast(String(error));}}
  return;
 }
 var more=e.target.closest('[data-art-more]');
 if(more){
  e.stopPropagation();
  var menu=document.querySelector('[data-art-menu="'+more.dataset.artMore+'"]');
  var wasOpen=menu&&menu.classList.contains('open');
  closeArtMenus();
  if(menu&&!wasOpen){
   menu.style.top='';menu.style.bottom='';
   menu.classList.add('open');more.setAttribute('aria-expanded','true');
   if(menu.closest('.art-row')&&menu.getBoundingClientRect().bottom>window.innerHeight-8){
    menu.style.top='auto';menu.style.bottom='calc(100% - 8px)';
   }
   if(menu.closest('.art-card')&&menu.getBoundingClientRect().top<8){
    menu.style.top='calc(100% - 36px)';menu.style.bottom='auto';
   }
  }
  return;
 }
 var act=e.target.closest('[data-art-act]');
 if(act){
  e.stopPropagation();
  closeArtMenus();
  artAction(act.dataset.artAct,act.dataset.artId);
  return;
 }
 var card=e.target.closest('[data-art-card]');
 if(card){
  var ca=artById(card.dataset.artCard);
  if(ca&&ca.trashed){toast('这个产物在回收站里，先恢复再打开');return}
  openArtifact(card.dataset.artCard);
 }
});
$('#artBody').addEventListener('keydown',function(e){
 if(e.key!=='Enter')return;
 var card=e.target.closest&&e.target.closest('[data-art-card]');
 if(card&&e.target===card)openArtifact(card.dataset.artCard);
});
document.addEventListener('click',function(e){
 if(!e.target.closest('.art-menu'))closeArtMenus();
});
/* ----- 产物预览面板 ----- */
function artPanelArt(){return artPanelState.id!=null?artById(artPanelState.id):null}
function artPanelContent(a){return a.versions[artPanelState.ver].content}
function openArtifact(id,opts){
 opts=opts||{};
 var a=artById(id);if(!a)return;
 if($('#artPanel').classList.contains('open')&&artIsDirty()){
  guardArtDirty(function(){doOpenArtifact(id,opts)});
  return;
 }
 doOpenArtifact(id,opts);
}
function doOpenArtifact(id,opts){
 opts=opts||{};
 var a=artById(id);if(!a)return;
 artPanelState={id:id,ver:a.versions.length-1,mode:opts.mode||'preview',slideIdx:0,pinned:opts.pinned!=null?opts.pinned:artPanelState.pinned,fromView:window.state.view};
 var bp=$('#browserPanel');
 if(bp&&bp.classList.contains('open')&&window.__yanbanBrowserPanel)window.__yanbanBrowserPanel.close();
 renderArtPanel(true);
 var panel=$('#artPanel');
 panel.classList.add('open');
 document.body.classList.add('art-open');
 panel.setAttribute('aria-hidden','false');
 $('#artPanelBody').scrollTop=0;
}
function closeArtifactPanel(){
 var panel=$('#artPanel');
 panel.classList.remove('open');
 document.body.classList.remove('art-open');
 panel.setAttribute('aria-hidden','true');
 closeArtMenus();
}
function artIsDirty(){
 var a=artPanelArt();
 if(!a||artPanelState.mode!=='source')return false;
 return $('#artSource').value!==artPanelContent(a);
}
async function saveArtVersion(){
 var a=artPanelArt();if(!a||!artIsDirty())return false;
 try{
  var data=await artInvoke('artifact_save_version',{artifactId:a.id,content:$('#artSource').value,note:'手动编辑'});
  await refreshArtifacts();
  a=artById(data.id)||data;
  artPanelState.ver=a.versions.length-1;
  artPanelState.slideIdx=0;
  toast('已保存为版本 '+a.versions.length+'，旧版本还在版本菜单里');
  return true;
 }catch(error){toast(String(error));return false;}
}
/* 源码改了没保存就切预览/切版本/关面板：先问清放弃还是存新版本，不让改动悄悄丢 */
function guardArtDirty(proceed){
 if(!artIsDirty()){proceed();return}
 var overlay=$('#artDirtyOverlay');
 if(!overlay){
  overlay=document.createElement('div');
  overlay.className='art-overlay';
  overlay.id='artDirtyOverlay';
  overlay.innerHTML='<div class="art-modal" role="dialog" aria-modal="true" aria-labelledby="artDirtyTitle" style="position:relative">'+
   '<button type="button" class="modal-x" data-dirty-x aria-label="取消" title="取消"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6 6 18"/></svg></button>'+
   '<h2 id="artDirtyTitle" style="padding-right:32px">有未保存的修改</h2>'+
   '<p class="art-modal-desc">源码已经改过但还没保存。保存为新版本后旧版本仍保留；放弃则恢复到当前版本内容。</p>'+
   '<div class="art-dirty-actions">'+
    '<button type="button" data-dirty-cancel>取消</button>'+
    '<button type="button" class="danger" data-dirty-discard>放弃修改</button>'+
    '<button type="button" class="primary" data-dirty-save>保存为新版本</button>'+
   '</div></div>';
  document.body.appendChild(overlay);
 }
 function close(){overlay.classList.remove('open')}
 overlay.querySelector('[data-dirty-cancel]').onclick=close;
  overlay.querySelector('[data-dirty-x]').onclick=close;
 overlay.querySelector('[data-dirty-discard]').onclick=function(){close();proceed()};
 overlay.querySelector('[data-dirty-save]').onclick=async function(){if(await saveArtVersion()){close();proceed()}};
 overlay.onclick=function(event){if(event.target===overlay)close()};
 overlay.classList.add('open');
}
function renderArtPanel(syncSource){
 var a=artPanelArt();if(!a)return;
 var t=ART_TYPES[a.type];
 var latest=a.versions.length-1;
 var ver=a.versions[artPanelState.ver];
 var tile=$('#artPanelTile');
 tile.style.background=t.color;tile.innerHTML=t.icon;
 $('#artPanelTitle').textContent=a.title;
 $('#artPanelMeta').textContent=t.label+' · 版本 '+ver.version+' / 共 '+a.versions.length+' 个 · '+artTimeText(a.updatedAt)+'更新'+(a.shared?' · 已分享':'');
 var pinBtn=$('#artPanelPin');
 if(pinBtn){
  pinBtn.classList.toggle('pin-on',!!artPanelState.pinned);
  pinBtn.setAttribute('aria-pressed',artPanelState.pinned?'true':'false');
  pinBtn.title=artPanelState.pinned?'已固定：切到其他页也保留，点此取消固定':'固定面板（切到其他页也不关闭）';
  pinBtn.setAttribute('aria-label',artPanelState.pinned?'取消固定产物面板':'固定产物面板');
 }
 var starBtn=$('#artPanelStar');
 starBtn.innerHTML=artStarSvg(a.star);
 starBtn.classList.toggle('on',a.star);
 starBtn.title=a.star?'取消收藏':'收藏';
 starBtn.setAttribute('aria-label',a.star?'取消收藏':'收藏');
 $('#artSegSource').textContent=t.srcLabel;
 $('#artSeg').querySelectorAll('button').forEach(function(b){
  var on=b.dataset.mode===artPanelState.mode;
  b.classList.toggle('active',on);
  b.setAttribute('aria-selected',on?'true':'false');
 });
 $('#artVerBtn').innerHTML='版本 '+ver.version+(artPanelState.ver===latest?'（最新）':'')+
  '<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"><path d="m6 9 6 6 6-6"/></svg>';
 $('#artVerMenu').innerHTML=a.versions.map(function(v,idx){
  return '<button data-art-ver="'+idx+'" role="menuitem"><span class="v-name">版本 '+v.version+
   (idx===latest?'<span class="v-cur">最新</span>':'')+(idx===artPanelState.ver?'<span class="v-cur">查看中</span>':'')+'</span>'+
   '<span class="v-note">'+escHtml(v.note||'无说明')+' · '+artTimeText(v.at)+'</span></button>';
 }).reverse().join('');
 var banner=$('#artOldBanner');
 if(artPanelState.ver<latest){
  banner.innerHTML='<span>正在查看旧版本（版本 '+ver.version+'），最新是版本 '+a.versions[latest].version+'。</span>'+
   '<button data-art-restore>恢复此版本</button><button data-art-latest>回到最新</button>';
  banner.classList.add('show');
 }else{banner.classList.remove('show');banner.innerHTML=''}
 var preview=$('#artPreview'),source=$('#artSource');
 if(artPanelState.mode==='source'){
  preview.style.display='none';
  source.classList.add('show');
  if(syncSource)source.value=ver.content;
 }else{
  source.classList.remove('show');
  preview.style.display='';
  preview.className='art-preview'+(a.type==='sheet'||a.type==='web'?' wide':'');
  preview.innerHTML=artPreviewHtml(a,ver.content);
  var frame=preview.querySelector('iframe.art-web-frame');
  if(frame)frame.srcdoc=artWebSrcdoc(ver.content);
 }
 $('#artSaveBtn').classList.toggle('show',artIsDirty());
 $('#artDownloadMenu').innerHTML=artDownloadFormats(a).map(function(f,idx){
  return '<button data-art-dl="'+idx+'" role="menuitem">'+icon('<path d="M12 4v11m0 0 4.5-4.5M12 15 7.5 10.5"/><path d="M4 17.5V19a1.5 1.5 0 0 0 1.5 1.5h13A1.5 1.5 0 0 0 20 19v-1.5"/>',15)+f.label+'</button>';
 }).join('');
 $('#artMoreMenu').innerHTML=
  '<button data-art-pact="rename" role="menuitem">'+ICONS.pencil+'重命名</button>'+
  '<button data-art-pact="copy" role="menuitem">'+icon('<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V6a2 2 0 0 1 2-2h9"/>',15)+'复制内容</button>'+
  '<button data-art-pact="duplicate" role="menuitem">'+icon('<path d="M12 5v14M5 12h14"/>',15)+'复制一份</button>'+
  '<button data-art-pact="kb" role="menuitem">'+icon('<path d="M5 4.5A1.5 1.5 0 0 1 6.5 3H19v15H6.7A1.7 1.7 0 0 0 5 19.7Z"/><path d="M5 19.5A1.5 1.5 0 0 1 6.5 18H19v3H6.5A1.5 1.5 0 0 1 5 19.5Z"/>',15)+(a.inKb?'已存入知识库':'存入知识库')+'</button>'+
  '<button data-art-pact="save-local" role="menuitem">'+icon('<path d="M5 4h11l3 3v13H5Z"/><path d="M8 4v5h7V4M8 20v-6h8v6"/>',15)+'保存到本地</button>'+
  '<button data-art-pact="reveal" role="menuitem">'+icon('<path d="M3.5 6.5A1.5 1.5 0 0 1 5 5h4l2 2.5h8A1.5 1.5 0 0 1 20.5 9v8A1.5 1.5 0 0 1 19 18.5H5A1.5 1.5 0 0 1 3.5 17Z"/>',15)+'在文件夹中显示</button>'+
  '<div class="art-menu-sep"></div>'+
  '<button class="danger" data-art-pact="delete" role="menuitem">'+icon('<path d="M4 7h16M9 7V5a1.5 1.5 0 0 1 1.5-1.5h3A1.5 1.5 0 0 1 15 5v2m3 0-1 12.5a1.5 1.5 0 0 1-1.5 1.5h-7A1.5 1.5 0 0 1 7 19.5L6 7"/>',15)+'移到回收站</button>';
 $('#artPanelFoot').innerHTML=
  '<button class="art-src-link" data-art-goto-source title="回到来源对话">'+ICONS.chat+'<span>来自对话：'+escHtml(a.source)+'</span></button>'+
  '<span>'+(artPanelState.pinned?'已固定 · 切页保留':'未固定 · 切到其他页自动关闭')+'</span>'+
  '<span>本版说明：'+escHtml(ver.note||'无')+'</span>'+
  '<span style="margin-left:auto">'+ver.content.length+' 字</span>';
}
$('#artPanelClose').onclick=function(){guardArtDirty(closeArtifactPanel)};
$('#artPanelPin').onclick=function(){
 artPanelState.pinned=!artPanelState.pinned;
 renderArtPanel(false);
 toast(artPanelState.pinned?'产物面板已固定，切到其他页也会保留':'已取消固定，切到其他页时面板自动关闭');
};
$('#artPanelStar').onclick=async function(){
 var a=artPanelArt();if(!a)return;
 try{await artInvoke('artifact_favorite',{artifactId:a.id,favorite:!a.star});await refreshArtifacts();artPanelState.id=a.id;renderArtPanel(false);renderArtifacts();toast(a.star?'已取消收藏':'已收藏「'+a.title+'」');}catch(error){toast(String(error));}
};
$('#artPanelShare').onclick=function(){var a=artPanelArt();if(a)openArtShare(a.id)};
function artToggleMenu(menuId,btn){
 var menu=$(menuId),wasOpen=menu.classList.contains('open');
 closeArtMenus();
 if(!wasOpen){menu.classList.add('open');btn.setAttribute('aria-expanded','true')}
}
$('#artPanelDownload').onclick=function(e){e.stopPropagation();artToggleMenu('#artDownloadMenu',this)};
$('#artPanelMore').onclick=function(e){e.stopPropagation();artToggleMenu('#artMoreMenu',this)};
$('#artVerBtn').onclick=function(e){e.stopPropagation();artToggleMenu('#artVerMenu',this)};
$('#artSeg').addEventListener('click',function(e){
 var b=e.target.closest('[data-mode]');if(!b)return;
 if(b.dataset.mode===artPanelState.mode)return;
 var mode=b.dataset.mode;
 guardArtDirty(function(){
  artPanelState.mode=mode;
  renderArtPanel(true);
  if(artPanelState.mode==='source')setTimeout(function(){$('#artSource').focus()},30);
 });
});
$('#artSource').addEventListener('input',function(){
 $('#artSaveBtn').classList.toggle('show',artIsDirty());
});
$('#artSaveBtn').onclick=async function(){
 if(!await saveArtVersion())return;
 artPanelState.mode='preview';
 renderArtPanel(true);renderArtifacts();
};
$('#artVerMenu').addEventListener('click',function(e){
 var b=e.target.closest('[data-art-ver]');if(!b)return;
 closeArtMenus();
 var ver=+b.dataset.artVer;
 if(ver===artPanelState.ver)return;
 guardArtDirty(function(){
  artPanelState.ver=ver;
  artPanelState.mode='preview';
  artPanelState.slideIdx=0;
  renderArtPanel(true);
  $('#artPanelBody').scrollTop=0;
 });
});
$('#artOldBanner').addEventListener('click',function(e){
 var a=artPanelArt();if(!a)return;
 if(e.target.closest('[data-art-latest]')){
  guardArtDirty(function(){
   artPanelState.ver=a.versions.length-1;artPanelState.mode='preview';artPanelState.slideIdx=0;
   renderArtPanel(true);
  });
  return;
 }
 if(e.target.closest('[data-art-restore]')){
  guardArtDirty(async function(){
   var from=a.versions[artPanelState.ver].version;
   try{
    var data=await artInvoke('artifact_restore_version',{artifactId:a.id,version:from});
    await refreshArtifacts();
    a=artById(data.id)||data;
    artPanelState.id=a.id;
    artPanelState.ver=a.versions.length-1;artPanelState.mode='preview';
    renderArtPanel(true);renderArtifacts();
    toast('已恢复版本 '+from+'，作为最新版本 '+a.versions.length);
   }catch(error){toast(String(error));}
  });
 }
});
$('#artPreview').addEventListener('click',function(e){
 if(e.target.closest('[data-slide-prev]')){artPanelState.slideIdx=Math.max(0,artPanelState.slideIdx-1);renderArtPanel(false)}
 else if(e.target.closest('[data-slide-next]')){artPanelState.slideIdx++;renderArtPanel(false)}
});
$('#artDownloadMenu').addEventListener('click',function(e){
 var b=e.target.closest('[data-art-dl]');if(!b)return;
 closeArtMenus();
 var a=artPanelArt();if(!a)return;
 var fmt=artDownloadFormats(a)[+b.dataset.artDl];
 if(fmt)fmt.run(artPanelContent(a),a);
});
$('#artMoreMenu').addEventListener('click',function(e){
 var b=e.target.closest('[data-art-pact]');if(!b)return;
 closeArtMenus();
 var a=artPanelArt();if(!a)return;
 if(b.dataset.artPact==='copy'){
  copyTextFallback(artPanelContent(a),function(ok){toast(ok===false?'复制失败，请重试':'内容已复制')});
 }else artAction(b.dataset.artPact,a.id,artPanelContent(a));
});
$('#artPanelFoot').addEventListener('click',function(e){
 if(!e.target.closest('[data-art-goto-source]'))return;
 var a=artPanelArt();if(!a)return;
 guardArtDirty(function(){gotoArtSource(a)});
});
function gotoArtSource(a){
 closeArtifactPanel();
 var conversation=String(a.source_conversation_id||'');
 if(/^\d+$/.test(conversation)&&window.YanbanChat&&window.YanbanChat.openTaskById){
  window.YanbanChat.openTaskById(conversation);
 }else{
  toast('这个产物来自手动新建，没有可跳转的来源对话');
 }
}
document.addEventListener('keydown',function(e){
 if(e.key!=='Escape')return;
 if($('#ybSheetOverlay').classList.contains('open'))return;
 if(document.querySelector('.art-menu.open')){closeArtMenus();return}
 var dirty=$('#artDirtyOverlay');if(dirty&&dirty.classList.contains('open')){dirty.classList.remove('open');return}
 var rootOv=$('#artRootOverlay');if(rootOv){rootOv.remove();return}
 if($('#artShareOverlay').classList.contains('open')){closeArtShare();return}
 if($('#artRenameOverlay').classList.contains('open')){closeArtRename();return}
 if($('#artPanel').classList.contains('open'))guardArtDirty(closeArtifactPanel);
});
/* ----- 产物操作：重命名 / 复制 / 分享 / 下载 / 删除 ----- */
async function artAction(act,id,contentOverride){
 var a=artById(id);if(!a)return;
 if(act==='open'){if(a.trashed){toast('这个产物在回收站里，先恢复再打开');return}openArtifact(id);return}
 if(act==='copy'){
  copyTextFallback(artLatest(a).content,function(ok){toast(ok===false?'复制失败，请重试':'内容已复制')});
  return;
 }
 if(act==='restore'){
  try{await artInvoke('artifact_restore',{artifactId:id});await refreshArtifacts();renderArtifacts();toast('已恢复「'+a.title+'」');}catch(error){toast(String(error));}
  return;
 }
 if(act==='purge'){
  $('#confirmTitle').textContent='彻底删除？';
  $('#confirmOk').textContent='彻底删除';
  $('#confirmText').textContent='将彻底删除产物「'+a.title+'」及其全部 '+a.versions.length+' 个版本，此操作无法撤销。';
  $('#confirmOverlay').classList.add('open');
  $('#confirmCancel').focus();
  confirmCallback=async function(){
   try{await artInvoke('artifact_purge',{artifactId:id});if(artPanelState.id===id)closeArtifactPanel();await refreshArtifacts();renderArtifacts();toast('已彻底删除「'+a.title+'」');}catch(error){toast(String(error));}
  };
  return;
 }
 if(act==='rename'){openArtRename(id);return}
 if(act==='share'){openArtShare(id);return}
 if(act==='download'||act==='save-local'){
  var fmt=artDownloadFormats(a)[0];
  if(fmt)fmt.run(contentOverride!=null?contentOverride:artLatest(a).content,a);
  return;
 }
 if(act==='kb'){
  if(a.inKb){toast('「'+a.title+'」已在知识库中，对话里可以直接引用');return}
  try{await artInvoke('artifact_add_to_kb',{artifactId:id});await refreshArtifacts();if(artPanelState.id===a.id)renderArtPanel(false);renderArtifacts();toast('已存入知识库「'+a.title+'」，之后对话可直接引用');}catch(error){toast(String(error));}
  return;
 }
 if(act==='reveal'){
  try{var result=await artInvoke('artifact_reveal',{artifactId:id});toast('已在文件夹中定位「'+a.title+'」（'+result.path+'）');}catch(error){toast(String(error));}
  return;
 }
 if(act==='duplicate'){
  try{var copy=await artInvoke('artifact_duplicate',{artifactId:id});await refreshArtifacts();renderArtifacts();toast('已复制一份「'+copy.title+'」');}catch(error){toast(String(error));}
  return;
 }
 if(act==='delete'){
  $('#confirmTitle').textContent='移到回收站？';
  $('#confirmOk').textContent='移到回收站';
  $('#confirmText').textContent='产物「'+a.title+'」会移到回收站，30 天内都能恢复，之后自动彻底删除。';
  $('#confirmOverlay').classList.add('open');
  $('#confirmCancel').focus();
  confirmCallback=async function(){
   try{await artInvoke('artifact_delete',{artifactId:id});if(artPanelState.id===id)closeArtifactPanel();await refreshArtifacts();renderArtifacts();toast('已移到回收站，可在「回收站」里恢复');}catch(error){toast(String(error));}
  };
 }
}
function openArtRename(id){
 var a=artById(id);if(!a)return;
 artRenameId=id;
 $('#artRenameInput').value=a.title;
 $('#artRenameOverlay').classList.add('open');
 setTimeout(function(){$('#artRenameInput').focus();$('#artRenameInput').select()},30);
}
function closeArtRename(){$('#artRenameOverlay').classList.remove('open');artRenameId=null}
$('#artRenameCancel').onclick=closeArtRename;
$('#artRenameX').onclick=closeArtRename;
$('#artRenameOverlay').addEventListener('click',function(e){if(e.target===this)closeArtRename()});
$('#artRenameForm').addEventListener('submit',async function(e){
 e.preventDefault();
 var name=$('#artRenameInput').value.trim();
 var a=artRenameId!=null?artById(artRenameId):null;
 if(!name||!a){closeArtRename();return}
 try{
  await artInvoke('artifact_rename',{artifactId:a.id,title:name});
  closeArtRename();
  await refreshArtifacts();
  renderArtifacts();
  if(artPanelState.id===a.id)renderArtPanel(false);
  toast('已重命名为「'+name+'」');
 }catch(error){toast(String(error));}
});
var artShareState=null;
function artShareLink(a){return (artShareState&&artShareState.url)||a.shareUrl||''}
function openArtShare(id){
 var a=artById(id);if(!a)return;
 artShareId=id;
 artShareState={enabled:!!a.shared,days:(a.shared?(a.shareDays==null?30:a.shareDays):30),code_on:!!a.shareCodeOn,code:a.shareCode||'',url:a.shareUrl||'',expires_at:a.shareExpiresAt||0,qr_data:null,configured:false,logged_in:false};
 $('#artShareDesc').textContent='「'+a.title+'」（'+ART_TYPES[a.type].label+'，共 '+a.versions.length+' 个版本）';
 syncArtShare();
 $('#artShareOverlay').classList.add('open');
 loadArtShare(id);
}
async function loadArtShare(id){
 try{
  var state=await artInvoke('artifact_share_get',{artifactId:id});
  if(artShareId!==id)return;
  artShareState={enabled:!!state.enabled,days:(state.enabled?(state.days==null?30:state.days):30),code_on:!!state.code_on,code:state.code||'',url:state.url||'',expires_at:state.expires_at||0,qr_data:state.qr_data||null,configured:!!state.configured,logged_in:!!state.logged_in};
  syncArtShare();
 }catch(error){toast(String(error));}
}
function artShareUnavailableMessage(){
 if(!artShareState)return 'CloudBase 分享中继未开通';
 if(!artShareState.configured)return 'CloudBase 分享中继未开通：未配置登录/分享服务地址，不生成链接';
 if(!artShareState.logged_in)return '请先在研伴登录账号后再分享；分享走 CloudBase 中转';
 return '';
}
function syncArtShare(){
 var a=artShareId!=null?artById(artShareId):null;if(!a||!artShareState)return;
 var sw=$('#artShareSwitch');
 sw.classList.toggle('on',!!artShareState.enabled);
 sw.setAttribute('aria-checked',artShareState.enabled?'true':'false');
 $('#artLinkRow').classList.toggle('show',!!artShareState.enabled);
 $('#artShareQrWrap').classList.toggle('show',!!artShareState.enabled);
 $('#artShareOpts').classList.toggle('show',!!artShareState.enabled);
 if(artShareState.enabled){
  $('#artShareQr').innerHTML=artShareState.qr_data?'<img src="'+artShareState.qr_data+'" alt="分享二维码">':'';
 }
 $('#artShareLink').value=artShareState.url||'';
 $('#artShareDays').querySelectorAll('button').forEach(function(b){
  b.classList.toggle('on',+b.dataset.days===artShareState.days);
 });
 var cw=$('#artCodeSwitch');
 cw.classList.toggle('on',!!artShareState.code_on);
 cw.setAttribute('aria-checked',artShareState.code_on?'true':'false');
 $('#artCodeVal').hidden=!artShareState.code_on;
 $('#artCodeRefresh').hidden=!artShareState.code_on;
 if(artShareState.code_on)$('#artCodeVal').textContent=artShareState.code||'开启后生成';
}
async function applyArtShare(opts){
 opts=opts||{};
 var a=artShareId!=null?artById(artShareId):null;if(!a||!artShareState)return false;
 var confirmed=Object.assign({},artShareState);
 try{
  var result=await artInvoke('artifact_share_enable',{artifactId:a.id,days:artShareState.days,codeOn:artShareState.code_on});
  artShareState.enabled=true;artShareState.days=(result.days==null?artShareState.days:result.days);artShareState.code_on=result.code_on;artShareState.code=result.code||'';artShareState.url=result.url||'';artShareState.expires_at=result.expires_at||0;artShareState.qr_data=result.qr_data||null;artShareState.configured=true;artShareState.logged_in=true;
  await refreshArtifacts();renderArtifacts();syncArtShare();
  if(artPanelState.id===a.id)renderArtPanel(false);
  if(!opts.quiet)toast('公开链接已打开，复制后发微信、QQ 就行');
  return true;
 }catch(error){
  /* 失败按最后确认的服务端状态展示，不报成功、不假装已关闭 */
  artShareState=Object.assign({},confirmed,opts.rollback||{});
  syncArtShare();
  toast(String(error));
  return false;
 }
}
function closeArtShare(){$('#artShareOverlay').classList.remove('open');artShareId=null;artShareState=null}
$('#artShareClose').onclick=closeArtShare;
$('#artShareX').onclick=closeArtShare;
$('#artShareOverlay').addEventListener('click',function(e){if(e.target===this)closeArtShare()});
$('#artShareSwitch').onclick=async function(){
 var a=artShareId!=null?artById(artShareId):null;if(!a||!artShareState)return;
 if(!artShareState.enabled){
  var unavailable=artShareUnavailableMessage();
  if(unavailable){toast(unavailable);return;}
  await applyArtShare();
  return;
 }
 try{
  await artInvoke('artifact_share_disable',{artifactId:a.id});
  artShareState.enabled=false;artShareState.url='';artShareState.qr_data=null;
  await refreshArtifacts();renderArtifacts();syncArtShare();
  if(artPanelState.id===a.id)renderArtPanel(false);
  toast('公开链接已关闭，之前的链接已失效');
 }catch(error){toast(String(error));}
};
$('#artShareDays').addEventListener('click',async function(e){
 var b=e.target.closest('[data-days]');if(!b)return;
 var a=artShareId!=null?artById(artShareId):null;if(!a||!artShareState)return;
 var prevDays=artShareState.days;
 artShareState.days=+b.dataset.days;
 if(artShareState.enabled){await applyArtShare({rollback:{days:prevDays}});}
 else{syncArtShare();toast(artShareState.days?'链接有效期已设为 '+artShareState.days+' 天':'链接已设为长期有效');}
});
$('#artCodeSwitch').onclick=async function(){
 var a=artShareId!=null?artById(artShareId):null;if(!a||!artShareState)return;
 var prevCodeOn=artShareState.code_on;
 artShareState.code_on=!artShareState.code_on;
 if(artShareState.enabled){await applyArtShare({rollback:{code_on:prevCodeOn}});}
 else{syncArtShare();toast(artShareState.code_on?'提取码已打开，打开链接要先输提取码':'提取码已关闭');}
};
$('#artCodeRefresh').onclick=async function(){
 var a=artShareId!=null?artById(artShareId):null;if(!a||!artShareState)return;
 if(!artShareState.enabled){toast('开启公开链接后才能生成提取码');return;}
 if(await applyArtShare({quiet:true}))toast('提取码已更换，旧提取码失效');
};
$('#artCopyLink').onclick=function(){
 var a=artShareId!=null?artById(artShareId):null;if(!a||!artShareState||!artShareState.enabled)return;
 var text='【研伴产物】'+a.title+'\n链接：'+artShareState.url;
 if(artShareState.code_on&&artShareState.code)text+='\n提取码：'+artShareState.code;
 text+='\n'+(artShareState.days?'链接 '+artShareState.days+' 天内有效':'链接长期有效')+'，打开就能看，不用登录。';
 copyTextFallback(text,function(ok){toast(ok===false?'复制失败，请手动复制':'已复制，粘贴到微信、QQ 就能发')});
};
function artFileName(a,ext){
 return a.title.replace(/[\\/:*?"<>|]/g,'').trim()||'产物';
}
function artDownloadFormats(a){
 var mk=function(fmt,label){return {label:label,run:async function(){
  try{
   var version=a.versions[artPanelState.ver]?a.versions[artPanelState.ver].version:null;
   var result=await artInvoke('artifact_export_dialog',{artifactId:a.id,format:fmt,version:version});
   toast('已导出：'+result.path);
  }catch(error){toast(String(error).includes('未选择')?'已取消导出':String(error));}
 }}};
 if(a.type==='doc')return [
  mk('docx','Word 文档（.docx，WPS 可打开）'),
  mk('pdf','PDF 文档（.pdf）'),
  mk('md','Markdown 文档（.md）')
 ];
 if(a.type==='sheet')return [
  mk('xlsx','Excel 表格（.xlsx，WPS 可打开）'),
  mk('csv','CSV 表格（.csv，WPS 可打开）'),
  mk('pdf','PDF 表格（.pdf）')
 ];
 if(a.type==='chart')return [
  mk('png','PNG 高清图片（.png）'),
  mk('xlsx','数据表格（.xlsx，WPS 可打开）'),
  mk('json','图表数据（.json）')
 ];
 if(a.type==='web')return [
  mk('html','HTML 网页文件（.html）'),
  mk('pdf','PDF 快照（.pdf）')
 ];
 if(a.type==='code'){
  var ext=(a.lang||'').toLowerCase().indexOf('python')!==-1?'py':'txt';
  return [mk(ext,'代码文件（.'+ext+'）')];
 }
 if(a.type==='slides')return [
  mk('pptx','演示文稿（.pptx，WPS 可打开）'),
  mk('pdf','PDF 演示（.pdf）'),
  mk('md','Markdown 大纲（.md）')
 ];
 return [];
}
/* ----- 新建与对话生成 ----- */
function artBlankTemplate(type){
 if(type==='doc')return '# 未命名文档\n\n在这里写正文。支持标题、列表、引用和表格，切到「预览」看排版效果。\n\n## 第一节\n\n- 要点一\n- 要点二\n';
 if(type==='sheet')return '项目\t内容\t备注\n示例行\t在这里填\t可增删行列\n第二行\t\t';
 if(type==='chart')return JSON.stringify({title:'未命名图表',unit:'',threshold:null,thresholdLabel:'',data:[['类别一',12],['类别二',26],['类别三',18],['类别四',31]]},null,2);
 if(type==='web')return '<!doctype html>\n<html lang="zh-CN"><head><meta charset="utf-8">\n<title>未命名网页</title>\n<style>body{font-family:"PingFang SC","Microsoft YaHei",sans-serif;margin:40px auto;max-width:560px;padding:0 20px;color:#1F1F1F}button{height:38px;padding:0 18px;border:none;border-radius:10px;background:#274B73;color:#fff;font-size:14px;cursor:pointer}</style>\n</head><body>\n<h1>未命名网页</h1>\n<p>切到「源码」改这里，预览会实时更新。</p>\n<button onclick="this.textContent=\'点过了\'">点我试试</button>\n</body></html>';
 if(type==='code')return '# 未命名脚本\n# 切到「编辑」写代码，保存后生成新版本\n\ndef main():\n    print("你好，研伴")\n\nif __name__ == "__main__":\n    main()\n';
 if(type==='slides')return '演示文稿\n# 未命名演示\n副标题写在这里\n---\n第一部分\n## 这一页讲什么\n- 要点一\n- 要点二\n---\n总结\n## 结论\n- 结论一\n- 下一步';
 return '';
}
async function createBlankArtifact(type){
 var names={doc:'未命名文档',sheet:'未命名表格',chart:'未命名图表',web:'未命名网页',code:'未命名代码',slides:'未命名演示文稿'};
 try{
  var a=await artInvoke('artifact_create',{kind:type,title:names[type]});
  await refreshArtifacts();
  openArtifact(a.id,{mode:'source'});
  toast('已新建'+ART_TYPES[type].label+'产物，改完点「保存为新版本」');
 }catch(error){toast(String(error));}
}function makeArtChatCard(a){
 var t=ART_TYPES[a.type];
 var card=document.createElement('button');
 card.className='art-chat-card';
 card.setAttribute('aria-label','打开产物「'+a.title+'」');
 card.innerHTML=artTileHtml(a.type)+
  '<span class="acc-main"><span class="acc-title">'+escHtml(a.title)+'</span>'+
  '<span class="acc-meta">'+t.label+'产物 · 版本 '+a.versions.length+' · 点击打开</span></span>'+
  '<span class="acc-chev">'+icon('<path d="m9 6 6 6-6 6"/>',17)+'</span>';
 card.onclick=function(){openArtifact(a.id)};
 return card;
}

/* ----- 与对话、页面切换、后端事件联动 ----- */
function artGroupedForTask(taskId){
 var map={};
 artifacts.forEach(function(a){
  if(String(a.source_conversation_id||'')!==String(taskId)||a.trashed)return;
  (a.versions||[]).forEach(function(v){
   var seq=v.source_message_seq;
   if(seq==null)return;
   map[String(seq)]=map[String(seq)]||{};
   map[String(seq)][a.id]=a;
  });
 });
 return map;
}
function attachTaskCards(taskId,root){
 var container=root||document.querySelector('#chat');
 if(!container)return;
 container.querySelectorAll('.art-chat-card[data-art-inline]').forEach(function(node){node.remove()});
 var grouped=artGroupedForTask(taskId);
 Object.keys(grouped).forEach(function(seq){
  var row=container.querySelector('.msg-asst[data-index="'+seq+'"]');
  if(!row){var liveRows=container.querySelectorAll('.msg-asst');row=liveRows[liveRows.length-1];}
  if(!row)return;
  var body=row.querySelector('.body')||row;
  Object.keys(grouped[seq]).forEach(function(id){
   var card=makeArtChatCard(grouped[seq][id]);
   card.dataset.artInline='1';
   body.appendChild(card);
  });
 });
}
function attachmentForTask(taskId){
 var map=artGroupedForTask(taskId),count=0;
 Object.keys(map).forEach(function(seq){count+=Object.keys(map[seq]).length});
 return count;
}
window.ArtifactsUI={
 open:openArtifacts,
 refresh:async function(){await refreshArtifacts();renderArtifacts();},
 attachTaskCards:attachTaskCards,
 beforeViewChange:function(view){
  var panel=$('#artPanel');
  if(!panel||!panel.classList.contains('open')||artPanelState.pinned)return true;
  if(view==='artifacts'||view==='chat')return true;
  if(artIsDirty()){
   guardArtDirty(function(){window.__yanbanOrigShowView&&window.__yanbanOrigShowView(view)});
   return false;
  }
  closeArtifactPanel();
  return true;
 },
 editRoot:editArtifactRoot,
 isDirty:artIsDirty
};
function editArtifactRoot(){
 var overlay=document.createElement('div');
 overlay.className='art-overlay open';
 overlay.id='artRootOverlay';
 overlay.innerHTML='<div class="art-modal" role="dialog" aria-modal="true" aria-labelledby="artRootTitle" style="position:relative">'+
  '<button type="button" class="modal-x" data-root-x aria-label="取消" title="取消"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6 6 18"/></svg></button>'+
  '<h2 id="artRootTitle" style="padding-right:32px">更改产物位置</h2>'+
  '<p class="art-modal-desc">产物内容保存在工作文件夹的 Artifacts 子目录。更改后已有文件会复制到新位置，原位置文件保留。</p>'+
  '<input class="art-modal-input" id="artRootInput" type="text" value="'+escHtml(artRootInfo.base||'')+'" aria-label="产物位置">'+
  '<div class="art-dirty-actions"><button type="button" data-root-cancel>取消</button><button type="button" class="primary" data-root-save>保存位置</button></div></div>';
 document.body.appendChild(overlay);
 function close(){overlay.remove()}
 overlay.querySelector('[data-root-cancel]').onclick=close;
 overlay.querySelector('[data-root-x]').onclick=close;
 overlay.addEventListener('keydown',function(event){if(event.key==='Escape')close()});
 overlay.onclick=function(event){if(event.target===overlay)close()};
 overlay.querySelector('[data-root-save]').onclick=async function(){
  var value=overlay.querySelector('#artRootInput').value.trim();
  if(!value){toast('产物位置不能为空');return;}
  try{
   artRootInfo=await artInvoke('artifact_root_set',{path:value});
   var note=$('#artRootPath');if(note)note.textContent=artRootInfo.artifacts_dir||'';
   close();await refreshArtifacts();renderArtifacts();toast('产物位置已改为：'+artRootInfo.base);
  }catch(error){toast(String(error));}
 };
}
(function(){
 var original=window.showView;
 if(typeof original==='function'){
  window.__yanbanOrigShowView=original;
  window.showView=function(view){
   if(window.ArtifactsUI&&!window.ArtifactsUI.beforeViewChange(view))return;
   return original(view);
  };
 }
 if(window.__TAURI__&&window.__TAURI__.event&&window.__TAURI__.event.listen){
  window.__TAURI__.event.listen('yanban://artifact/created',function(event){
   var payload=event&&event.payload?event.payload:{};
   setTimeout(async function(){
    try{
     await refreshArtifacts();
     renderArtifacts();
     var chat=document.querySelector('#chat');
     var active=window.YanbanChat&&window.YanbanChat.currentTaskId?window.YanbanChat.currentTaskId():null;
     if(chat&&(active==null||String(active)===String(payload.task_id)))attachTaskCards(payload.task_id,chat);
     if(payload.artifact_id)openArtifact(payload.artifact_id);
    }catch(error){console.error(error);}
   },450);
  }).catch(function(){});
  window.__TAURI__.event.listen('yanban://artifact/updated',function(){
   refreshArtifacts().then(function(){
    renderArtifacts();
    var chat=document.querySelector('#chat');
    var active=window.YanbanChat&&window.YanbanChat.currentTaskId?window.YanbanChat.currentTaskId():null;
    if(chat&&active!=null)attachTaskCards(active,chat);
    if(artPanelState.id!=null&&artById(artPanelState.id))renderArtPanel(false);
   }).catch(function(){});
  }).catch(function(){});
 }
 document.addEventListener('click',function(event){
  if(event.target.closest('[data-art-root-change]')){event.preventDefault();editArtifactRoot();}
 });
})();