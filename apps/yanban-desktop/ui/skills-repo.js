/* 技能仓库（Go/Wails 版）：真目录 + 启停/预览安装/卸载。
 * 启用的技能自动出现在新建窗口「+ → 技能」列表中供调用；状态以 skill_library 回读为准。 */
(() => {
  'use strict';
  const esc = (t) => String(t == null ? '' : t).replace(/[&<>"]/g,
    (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[ch]));
  let installed = null;
  let loadError = '';
  let loading = null;
  let pageError = '';
  const busyIds = new Set();
  let market = { q: '', rows: null, error: '', busy: false };
  let marketTimer = null;

  // 主人本机 87 个技能的中文名与一句话说明（内置表，离线可用）
  const BUILTIN_SKILL_ZH = {"pc-maintenance":{"title":"电脑维护知识库","desc":"排查 Windows 故障、做六维度体检并生成修复报告与判读依据"},"cloud-api-operations":{"title":"腾讯云 API 运维","desc":"无专用 MCP 工具时通过云 API 管理监控告警、CLB、CAM、COS 与数据库"},"tool-retry":{"title":"ArcGIS 工具重试","desc":"诊断并修复 ArcGIS 空间分析工具执行失败，仅限 GIS 工具链调用"},"ai-model-web":{"title":"Web 端 AI 模型接入","desc":"在网页或 Web 应用里用 CloudBase Web SDK 调用 AI 生成与流式输出"},"auth-tool-cloudbase":{"title":"云开发登录方式配置","desc":"检查、开启并配置 CloudBase 登录方式与身份源，接入登录前先核对"},"scientific-writing":{"title":"中英论文写作","desc":"基于可核验证据起草、整合与修改中英文论文并交付可编辑文稿"},"tool-execute":{"title":"ArcGIS 工具执行","desc":"按标准流程执行 ArcGIS 空间分析工具，仅限 GIS 工具链调用"},"result-confirm":{"title":"ArcGIS 结果验收","desc":"验收 ArcGIS 工具执行结果与字段非空率门控，确认产出合格可用"},"thesis-workflow":{"title":"毕业论文全流程","desc":"辅助开题报告、文献综述、论文写作、降重润色与答辩 PPT 制作"},"scientific-figure":{"title":"科研绘图","desc":"用真实数据或明确规格生成可复现科研图表与矢量 SVG 示意图"},"research-cycle":{"title":"科研闭环管理","desc":"协调系统思维、科学推理、研究进度闭环与会议决策跟踪"},"data-model-creation":{"title":"云开发数据建模旧版","desc":"已弃用的复杂数据建模工具；简单建表请改用关系型数据库工具"},"xrd-experimental-characterization":{"title":"XRD 物相表征","desc":"解读 XRD 衍射谱、寻峰与标准谱匹配，并对照 DFT 理论计算谱"},"minimal-web-baas-demo":{"title":"CloudBase 极简全栈","desc":"快速搭建基于 Web SDK 与 NoSQL 数据库的最小可用全栈演示"},"docx":{"title":"Word 文档处理","desc":"创建、读取、编辑与排版 Word 文档，处理正文、表格与样式"},"cloud-functions":{"title":"云函数开发部署","desc":"编写、部署与调试 CloudBase 事件函数和 HTTP 云函数"},"homelab-knowledge":{"title":"HomeLab 运维知识库","desc":"查询软路由、固件刷写、代理网关调优与内存排障等精选经验"},"mechanical-properties-evaluation":{"title":"材料力学性能评价","desc":"评估金属、陶瓷与复合材料的拉伸、硬度、冲击、断裂与疲劳性能"},"cloudbase-document-database-web-sdk":{"title":"文档数据库 Web SDK","desc":"在浏览器 Web 应用中用 Web SDK 增删查改 CloudBase 文档数据库"},"workbuddy-docx":{"title":"Word 专业排版","desc":"生成研报、公文、合同等专业 Word 文档，或对已有文档排版美化"},"paper-polish":{"title":"学术论文润色","desc":"润色学术表达、减少 AI 腔并审查逻辑，支持 Word 原稿副本逐段修改"},"agent-harness-architect":{"title":"Agent 架构设计","desc":"按 H 框架澄清需求并输出可直接编码的 Agent 系统架构方案"},"evidence-chain":{"title":"科研证据链追踪","desc":"初始化并校验研究项目状态，让每条结论都可追溯到证据与来源"},"http-api-cloudbase":{"title":"云开发 HTTP 接口","desc":"在后端、脚本或无 SDK 客户端中通过官方 HTTP API 调用 CloudBase"},"wechatide-skill":{"title":"微信开发者工具","desc":"配合微信开发者工具进行小程序项目预览、调试与构建"},"6s191-mit-deeplearning":{"title":"MIT 深度学习笔记","desc":"将 MIT 6.S191 课程字幕整理成结构化笔记、记忆卡片与概念图谱"},"agent-craft":{"title":"Agent 工程工具箱","desc":"设计、实现、评测与上线 LLM Agent 时查询架构模式与工程规范"},"wiki-creator":{"title":"LLM 知识 Wiki","desc":"用 Karpathy 范式把上传资料构建成零向量、可维护的全局知识库"},"study-design":{"title":"研究方案设计","desc":"把研究问题转化为分析单位、终点指标、统计计划与功效假设"},"topic-design":{"title":"科研选题定位","desc":"从已核验证据凝练研究空白、可检验假设与科学定位卡"},"crystallography-refinement":{"title":"晶体结构精修","desc":"查询空间群与对称性，指导 XRD Rietveld 全谱精修与 PDF 分析"},"relational-database-web-cloudbase":{"title":"Web 关系库旧版 SDK","desc":"已弃用的 Web SDK 连接关系库指引；新项目请改用新版数据库方案"},"pdf":{"title":"PDF 文档处理","desc":"提取 PDF 文字与表格、合并拆分、填写表单及读取扫描件"},"cloudbase-cli":{"title":"CloudBase 命令行","desc":"用 tcb CLI 部署云函数、CloudRun、数据库与静态网站并管理资源"},"cloudbase-declarative-deploy":{"title":"声明式部署","desc":"基于 cloudbaserc 配置通过 deployPlan/Apply 做预览与声明式发布"},"academic-works-writing":{"title":"挑战杯作品写作","desc":"辅助挑战杯自然科学与社科类研究报告写作，强调真实文献与创新性"},"materials-characterization-atlas":{"title":"材料表征图谱","desc":"查询 XRD、电镜、能谱、热分析等七大表征手段原理、操作与选型"},"param-confirm":{"title":"GIS 参数确认补全","desc":"执行 ArcGIS 工具前核查缺失或有歧义的业务参数并查文档补参"},"ai-spectral-analysis":{"title":"AI 谱图解析选型","desc":"按 NMR、质谱、红外、XPS 等谱图类型推荐 AI 解析工具与复核流程"},"spec-workflow":{"title":"规格驱动开发","desc":"中大型改动编码前先明确需求、技术设计与任务拆解"},"cloudbase-wechat-integration":{"title":"微信生态支付接入","desc":"接入小程序微信支付、虚拟支付与公众号 JSAPI 支付等能力"},"auth-web-cloudbase":{"title":"Web 端登录接入","desc":"在登录方式配置完成后，为 Web 前端接入 CloudBase 身份认证"},"cloud-storage-web":{"title":"Web 云存储 SDK","desc":"在 Web 前端用 js-sdk 上传下载文件、生成临时链接与管理云存储"},"cloudrun-development":{"title":"CloudRun 服务开发","desc":"开发部署需长连接或容器运行的 CloudBase Run 后端服务"},"pptx":{"title":"PPT 演示制作","desc":"创建、读取与修改 .pptx 演示文稿、路演稿和页面版式"},"agentic-ai-research":{"title":"Agent 前沿简报","desc":"检索顶会顶刊 Agentic AI 最新成果并整理成人类可读研究简报"},"personal-virtual-payment":{"title":"个人小程序虚拟支付","desc":"指导个人主体小程序开通并接入虚拟支付与道具发货流程"},"materials-testing-standards":{"title":"材料测试标准 SOP","desc":"查询 ASTM、ISO、GB/T 标准引用规范与材料测试 SOP 流程"},"ui-design":{"title":"UI 视觉与原型设计","desc":"在写代码前确定网页或小程序的视觉方向、层级、布局与设计规范"},"coding-prompt":{"title":"编程提示词优化","desc":"优化写给 AI 的编程需求与提示词，提升编码任务执行准确率"},"skill-1kocdxs":{"title":"场景化概念解释","desc":"按具体场景拆解专业术语含义，给出边界清晰的通俗解释"},"paper-refine":{"title":"论文降重去AI","desc":"兼顾查重降重与去 AI 痕迹精修论文，控制字数变化并保持学术风格"},"r-data-workbench":{"title":"R 数据分析工作台","desc":"用 R 做数据清洗、统计建模、缺失值插补与 ggplot2 可视化"},"ai-model-wechat":{"title":"小程序 AI 接入","desc":"在小程序中通过 wx.cloud.extend.AI 接入文本生成与流式输出"},"origin-automation":{"title":"Origin 自动绘图","desc":"用 PowerShell COM 与 LabTalk 批量生成 Origin 图表并做像素验收"},"lab-data-workshop":{"title":"实验数据清洗","desc":"批量读取 CSV、XLSX 等实验数据做质检、平滑并导出 Origin 格式"},"miniprogram-development":{"title":"小程序开发调试","desc":"开发、调试、预览、测试与发布微信小程序及云开发项目"},"gis-engine-bridge":{"title":"五引擎 GIS 桥接","desc":"在 inner、Whitebox、GDAL、QGIS 与 ArcGIS 五引擎间执行空间分析"},"ops-inspector":{"title":"CloudBase 智能巡检","desc":"检查 CloudBase 应用健康度、诊断日志、解读告警与指标异常"},"auth-wechat-miniprogram":{"title":"小程序原生登录","desc":"处理微信小程序 CloudBase 原生身份认证、OPENID 与权限登录"},"relational-database-mcp-cloudbase":{"title":"MCP 关系库旧版","desc":"已弃用的 MCP 操作关系型数据库 SQL 规范，新项目请改用新接口"},"cloudbase-platform":{"title":"CloudBase 平台导览","desc":"了解 CloudBase 核心概念、能力选型、控制台入口与整体路由"},"tcp-tunnel":{"title":"TCP 内网穿透","desc":"无公网 IP 时把内网 SSH、远程桌面或数据库安全连到公网访问"},"postgresql-best-practices-cloudbase":{"title":"PG 查询性能优化","desc":"优化 CloudBase PostgreSQL 读写模式，消除逐行查询并排查慢 SQL"},"cloudbase-sites-runtime":{"title":"站点托管运行时","desc":"CloudBase 静态网站托管与站点运行时部署说明"},"postgresql-development-cloudbase":{"title":"PG 数据库开发","desc":"开发调试 CloudBase PostgreSQL 表结构、查询与数据库管理调用"},"cloudbase-document-database-in-wechat-miniprogram":{"title":"小程序文档数据库","desc":"在小程序端用微信 SDK 对 CloudBase 文档数据库做增删改查与聚合"},"revision-workflow":{"title":"审稿意见回复","desc":"解析编辑与审稿意见生成修订矩阵、回复初稿与完成证据"},"wechat-article-search":{"title":"公众号文章检索","desc":"通过搜狗微信检索高质量公众号文章，辅助网页搜索与深度研究"},"journal-matching":{"title":"投稿期刊匹配","desc":"根据论文内容匹配期刊收稿范围与文章类型，制定分梯度投稿清单"},"cloudbase-code-review":{"title":"CloudBase 代码审查","desc":"审查并验证 CloudBase Web、小程序、云函数与 CloudRun 代码质量"},"reverse-engineer-anything":{"title":"授权软件逆向分析","desc":"用 REA 分析自有或已授权软件，按证据链调查并标注未知项"},"cloudbase-mcp":{"title":"云开发 MCP 指南","desc":"连接本地或远程 CloudBase MCP，查询工具 schema 并调用各域工具"},"web-development":{"title":"Web 前端开发","desc":"在产品方向明确后实现、联调、构建、部署并验证 Web 前端功能"},"cloudbase-agent":{"title":"CloudBase 智能体","desc":"用 CloudBase Agent SDK 开发部署支持 AG-UI 流式交互的 AI 智能体"},"auth-nodejs-cloudbase":{"title":"Node 服务端认证","desc":"在 Node.js 服务端用 CloudBase SDK 校验身份、查用户与签发登录票据"},"scientific-presentation":{"title":"学术汇报设计","desc":"生成学术汇报故事线、幻灯片结构、讲稿备注并模拟导师质询"},"electrochemical-evaluation":{"title":"电化学测试判读","desc":"选择 EIS、CV、充放电与 GITT 等测试并规避电池数据常见误读"},"ai-model-nodejs":{"title":"Node 后端 AI 接入","desc":"在云函数、CloudRun 或 Node 服务里用 node-sdk 调用 AI 模型"},"visual-check":{"title":"GIS 结果视觉核验","desc":"对 GIS 面状覆盖结果做视觉核验，排查孔洞、碎屑与覆盖缺失"},"manuscript-audit":{"title":"论文一致性核查","desc":"只读核查论文逻辑、引用、数值与章节覆盖，定位版本不一致"},"ai-learning-roadmap":{"title":"AI 学习路线","desc":"按个人基础与目标生成分周 AI 学习计划，附资源与验收标准"},"awesome-journal-skills":{"title":"期刊投稿格式速查","desc":"查询经管、综合与中文核心期刊的投稿格式和作者指南要求"},"literature-research":{"title":"文献检索与综述","desc":"做有证据支撑的领域综述、论文精读讨论、增量笔记与定向检索"},"scientific-visualization":{"title":"期刊级科研制图","desc":"按 Nature 等期刊规范绘制色盲友好、带显著性标注的发表级图表"},"cloudbase":{"title":"CloudBase 全栈开发","desc":"开发、部署、调试与迁移 CloudBase Web、小程序及云后端项目"},"xlsx":{"title":"Excel 表格处理","desc":"创建、编辑与分析 Excel 表格，处理公式、格式、数据清洗与图表"}};

  function cleanDesc(v) {
    let t = String(v == null ? '' : v).trim();
    if (t.length >= 2) {
      const a = t.charAt(0), b = t.charAt(t.length - 1);
      if ((a === '"' && b === '"') || (a === "'" && b === "'")) t = t.slice(1, -1);
    }
    t = t.replace(/\s+/g, ' ').trim();
    return (t === '-' || t === '—') ? '' : t;
  }

  let storeMap = new Map(), lastStoreArr = null;
  function getStoreMap() {
    const arr = window.PM_SKILL_STORE_CATALOG;
    if (arr !== lastStoreArr) {
      lastStoreArr = arr;
      storeMap = new Map();
      if (Array.isArray(arr)) arr.forEach((c) => { if (c && c.id) storeMap.set(String(c.id), c); });
    }
    return storeMap;
  }

  const fmCache = new Map();
  function fmKey(s) { return String(s.id || '') + '|' + String(s.source_location || ''); }

  function resolveSkillDisplay(s) {
    s = s || {};
    const id = String(s.id || s.name || '');
    const rawName = String(s.name || s.id || '');
    const rawFullDesc = String(s.description || '').trim();
    const bi = BUILTIN_SKILL_ZH[id];
    const fm = fmCache.get(id + '|' + s.source_location);
    const st = getStoreMap().get(id);
    const title = (bi && bi.title) ||
      (typeof s.display_name === 'string' ? cleanDesc(s.display_name) : '') ||
      (fm && fm.display_name) ||
      (st && cleanDesc(st.title)) ||
      (typeof s.display_title === 'string' ? cleanDesc(s.display_title) : '') ||
      rawName;
    const desc = (bi && bi.desc) ||
      (fm && fm.description_zh) ||
      cleanDesc(s.description_zh) ||
      (st && cleanDesc(st.desc)) ||
      cleanDesc(s.description);
    return { id, key: id, rawName, title, desc, rawFullDesc };
  }
  window.resolveSkillDisplay = resolveSkillDisplay;

  function sourceLabel(s) {
    s = s || {};
    if (s.source_kind === 'bundled') return '来源：内置';
    if (s.source_kind === 'market' || /skills\.sh|github\.com/i.test(String(s.source || ''))) return '来源：技能市场';
    if (s.source_kind === 'folder' || s.source === 'local/folder' || s.source_location === 'upload') return '来源：本地导入';
    if (s.source_kind === 'filesystem') return s.scope === 'project' ? '本地创建 · 项目级' : '本地创建 · 用户级';
    const src = String(s.source || '').trim();
    if (!src) return '已安装';
    if (/[\\/]/.test(src) || (/^[\x20-\x7E]+$/.test(src) && !/\s/.test(src) && src.length <= 40)) return '来源：本地导入';
    return '来源：' + cleanDesc(src);
  }
  window.getSkillSourceLabel = sourceLabel;

  async function eco(action, args) {
    const r = await fetch('/migration/ecosystem', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(Object.assign({ action }, args || {}))
    });
    const text = await r.text();
    let data = null; try { data = JSON.parse(text); } catch (e) { /* 纯文本错误 */ }
    if (!r.ok) {
      const msg = (data && (data.error || data.message || data.reason)) || text.trim() || ('请求失败 ' + r.status);
      throw new Error(msg + (data && data.error_code ? '（' + data.error_code + '）' : '') + (data && data.next_step ? '；' + data.next_step : ''));
    }
    if (data && data.pending_authorization) throw new Error('操作待授权，尚未执行');
    if (data && data.error && data.ok === false) throw new Error(String(data.error));
    return data;
  }

  function onSkillPage() {
    try {
      return !!(window.state && state.view === 'plugins' &&
        typeof plugState !== 'undefined' && plugState.tab === 'skill');
    } catch (e) { return false; }
  }

  function rerender() {
    if (onSkillPage() && typeof renderPlugins === 'function') {
      const sc = document.getElementById('scroll'), top = sc ? sc.scrollTop : 0;
      renderPlugins();
      if (sc) sc.scrollTop = top;
    }
  }

  // 解析 SKILL.md frontmatter（只取 display_name / description_zh，严禁 eval）
  function parseFrontmatter(text) {
    const norm = String(text || '').replace(/^\uFEFF/, '').replace(/\r\n?/g, '\n');
    if (norm.slice(0, 3) !== '---') return null;
    const firstNl = norm.indexOf('\n');
    if (firstNl < 0) return null;
    const rest = norm.slice(firstNl + 1);
    const endM = rest.match(/\n---[ \t]*(?:\n|$)/);
    if (!endM || endM.index === undefined) return null;
    const lines = rest.slice(0, endM.index).split('\n');
    const out = { display_name: '', description_zh: '' };
    for (let i = 0; i < lines.length; i++) {
      const m = lines[i].match(/^([A-Za-z_][A-Za-z0-9_-]*):[ \t]*(.*)$/);
      if (!m || (m[1] !== 'display_name' && m[1] !== 'description_zh')) continue;
      const v = m[2].trim();
      let val = '';
      if (/^[|>][0-9+-]*$/.test(v)) {
        const parts = [];
        for (let j = i + 1; j < lines.length; j++) {
          const ln = lines[j];
          if (ln.trim() && !/^[ \t]/.test(ln)) break;
          if (ln.trim()) parts.push(ln.trim());
          i = j;
        }
        val = parts.join(' ');
      } else {
        val = v;
      }
      out[m[1]] = cleanDesc(val).slice(0, 500);
    }
    return (out.display_name || out.description_zh) ? out : null;
  }

  let renderGen = 0;
  const inflightKeys = new Set();

  function avatarChar(title) {
    const ch = String(title || '?').trim().charAt(0) || '?';
    return /[a-z]/.test(ch) ? ch.toUpperCase() : ch;
  }

  function patchSkillCardDom(id, cur, d) {
    if (!onSkillPage()) return;
    const card = document.querySelector('[data-sk-card="' + CSS.escape(id) + '"]');
    if (!card) return;
    const tEl = card.querySelector('.sk-title-txt');
    if (tEl) tEl.textContent = d.title;
    const nameEl = card.querySelector('.plug-name');
    if (nameEl) nameEl.setAttribute('title', d.title + (cur.id && String(cur.id) !== d.title ? '（' + cur.id + '）' : ''));
    let enEl = card.querySelector('.plug-en');
    if (String(cur.id || '') && d.title !== String(cur.id)) {
      if (!enEl) {
        enEl = document.createElement('span');
        enEl.className = 'plug-en';
        nameEl.insertBefore(enEl, nameEl.querySelector('.sk-off-tag'));
      }
      enEl.textContent = cur.id;
    } else if (enEl) {
      enEl.remove();
    }
    const descEl = card.querySelector('.plug-desc');
    if (descEl) {
      descEl.textContent = d.desc;
      descEl.setAttribute('title', d.rawFullDesc && d.rawFullDesc !== d.desc ? d.desc + '\n原始说明：' + d.rawFullDesc : d.desc);
    }
    const sw = card.querySelector('.sk-switch');
    if (sw) sw.setAttribute('aria-label', (sw.classList.contains('on') ? '停用' : '启用') + '「' + d.title + '」');
  }

  function scheduleEnrich(list, gen) {
    if (!Array.isArray(list)) return;
    const queue = [];
    list.forEach((s) => {
      if (!s || BUILTIN_SKILL_ZH[s.id]) return;
      if (s.source_kind !== 'filesystem') return;
      const p = String(s.source_location || '');
      if (!(/^[A-Za-z]:[\\/]/.test(p) || p.charAt(0) === '/')) return;
      const key = fmKey(s);
      if (fmCache.has(key) || inflightKeys.has(key)) return;
      inflightKeys.add(key);
      queue.push(s);
    });
    if (!queue.length) return;
    let idx = 0;
    const worker = async () => {
      while (idx < queue.length) {
        const s = queue[idx++];
        const id = String(s.id || ''), key = fmKey(s);
        let parsed = null;
        try {
          const r = await fetch('/migration/ecosystem', {
            method: 'POST', headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ action: 'read_document', name: 'SKILL.md', path: s.source_location })
          });
          if (r.ok) {
            const j = await r.json();
            const text = j && j.document && j.document.text;
            if (typeof text === 'string') parsed = parseFrontmatter(text);
          }
        } catch (e) { parsed = null; }
        fmCache.set(key, parsed);
        inflightKeys.delete(key);
        const cur = (installed || []).find((x) => String(x.id || '') === id);
        if (cur) {
          const d = resolveSkillDisplay(cur);
          cur.display_title = d.title;
          cur.display_desc = d.desc;
          if (gen === renderGen) patchSkillCardDom(id, cur, d);
        }
      }
    };
    const n = Math.min(4, queue.length);
    Promise.all(Array.from({ length: n }, () => worker())).then(() => {
      if (typeof window.__refreshPlusMenus === 'function') window.__refreshPlusMenus();
    }).catch(() => {});
  }

  async function load(force) {
    if (loading && !force) return loading;
    if (loading) await loading.catch(() => {});
    const gen = ++renderGen;
    loading = (async () => {
      let ok = false;
      try {
        const data = await eco('skill_library', {});
        installed = data.installed || data.skills || [];
        installed.forEach((s) => { const d = resolveSkillDisplay(s); s.display_title = d.title; s.display_desc = d.desc; });
        window.__YANBAN_SKILLS__ = installed;
        loadError = '';
        ok = true;
      } catch (e) {
        loadError = String(e && e.message || e);
      } finally {
        loading = null;
        rerender();
        if (window.__refreshPlusMenus) window.__refreshPlusMenus();
        if (ok) scheduleEnrich(installed, gen);
      }
    })();
    return loading;
  }
  window.__reloadSkillLibrary = () => load(true);

  function letterIcon(name) {
    const ch = (String(name || '?').trim().charAt(0) || '?').toUpperCase();
    let h = 0; for (const c of String(name || '')) h = (h * 31 + c.codePointAt(0)) % 360;
    return '<span class="plug-icon sk-avatar" style="background:hsl(' + h + ',55%,45%);color:#fff" aria-hidden="true">' +
      esc(ch) + '</span>';
  }
  function switchHtml(id, kind, on, label, disabled) {
    return '<button type="button" class="sk-switch' + (on ? ' on' : '') + '" role="switch" aria-checked="' + (!!on) + '" aria-label="' + esc(label) + '" ' +
      (disabled ? 'disabled ' : '') + 'data-sk-act="' + kind + '" data-sk-id="' + esc(id) + '">' +
      '<span class="sk-knob"></span></button>';
  }
  function descTitleOf(d) {
    return d.rawFullDesc && d.rawFullDesc !== d.desc ? d.desc + '\n原始说明：' + d.rawFullDesc : d.desc;
  }
  function nameTitleOf(d, sid) {
    return d.title + (sid && String(sid) !== d.title ? '（' + sid + '）' : '');
  }
  const SKILL_CARD_GLYPH = '<svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m15 4 5 5L7 22l-5-5L15 4Z"/><path d="m14 7 3 3"/><path d="M5 6v4M3 8h4M19 14v4m-2-2h4"/></svg>';
  function installedItem(s) {
    const d = resolveSkillDisplay(s);
    const dis = busyIds.has(s.id);
    const enabled = s.enabled !== false;
    const sid = String(s.id || '');
    return '<article class="plug-item static sk-card' + (enabled ? '' : ' is-off') + '" data-sk-card="' + esc(sid) + '">' +
      '<div class="sk-card-top"><span class="plug-icon sk-avatar sk-avatar-icon" aria-hidden="true">' + SKILL_CARD_GLYPH + '</span>' +
      '<div class="plug-info"><div class="plug-name" title="' + esc(nameTitleOf(d, sid)) + '">' +
      '<span class="sk-title-txt">' + esc(d.title) + '</span>' +
      (sid && d.title !== sid ? '<span class="plug-en">' + esc(sid) + '</span>' : '') +
      (!enabled ? '<span class="sk-off-tag">已停用</span>' : '') + '</div>' +
      '<div class="plug-desc" title="' + esc(descTitleOf(d)) + '">' + esc(d.desc) + '</div>' +
      '<div class="plug-meta">' + esc(sourceLabel(s)) + '</div>' +
      '</div></div>' +
      '<div class="sk-card-foot">' +
      '<span class="sk-ctrl-item sk-enable-item">' + switchHtml(sid, 'enabled', enabled, (enabled ? '停用' : '启用') + '「' + d.title + '」', dis) + '<small>启用</small></span>' +
      '<button type="button" class="sk-uninstall-btn" data-sk-act="uninstall" data-sk-id="' + esc(sid) + '"' + (dis ? ' disabled' : '') + ' aria-label="卸载「' + esc(d.title) + '」">卸载</button>' +
      '</div></article>';
  }
  function marketItem(m) {
    const done = (installed || []).some((s) => s.id === m.skillId);
    return '<article class="plug-item static">' + letterIcon(m.skillId) +
      '<div class="plug-info"><div class="plug-name"><span>' + esc(m.skillId) + '</span></div>' +
      '<div class="plug-desc">来源 ' + esc(m.source) + '（skills.sh 市场）</div>' +
      '<div class="plug-meta"><a href="' + esc(m.url) + '" target="_blank" rel="noopener noreferrer">查看来源</a></div></div>' +
      '<div class="plug-side">' + (done
        ? '<button class="plug-install done btn btn-secondary btn-sm" disabled>已安装</button>'
        : '<button class="plug-install btn btn-secondary btn-sm" data-repo-install="' + esc(m.skillId) +
          '" data-repo-source="' + esc(m.source) + '">预览与安装</button>') + '</div></article>';
  }

  async function searchMarket(q) {
    if (market.busy && market.q === q) return;
    market = { q, rows: null, error: '', busy: true };
    try {
      const r = await fetch('/migration/skills/search?' + new URLSearchParams({ q }), { cache: 'no-store' });
      const text = await r.text();
      let rows = null; try { rows = JSON.parse(text); } catch (e) { /* HTML 404 */ }
      if (!r.ok || !Array.isArray(rows)) {
        throw new Error((rows && rows.error) || (r.status === 404 ? '未连接桌面核心（技能市场接口不可用）' : '暂时连不上技能目录（' + r.status + '），请重试'));
      }
      if (market.q !== q) return;
      market.rows = (rows || []).filter((m) => {
        try {
          const u = new URL(m.url);
          return u.origin === 'https://skills.sh' && u.pathname === '/' + m.source + '/' + m.skillId;
        } catch (e) { return false; }
      });
    } catch (e) {
      if (market.q === q) market.error = String(e && e.message || e);
    } finally {
      if (market.q === q) { market.busy = false; rerender(); }
    }
  }

  window.renderSkills = function (q) {
    if (!installed) {
      load();
      return '<section><div class="cn-empty">' +
        (loadError ? '技能库读取失败：' + esc(loadError) + '（未连接桌面核心时不会展示假技能）' +
          '<div style="margin-top:10px"><button type="button" class="btn btn-secondary btn-sm" data-sk-act="reload">重新读取</button></div>'
                   : '正在读取技能库…') + '</div></section>';
    }
    const match = (s) => {
      if (!q) return true;
      const d = resolveSkillDisplay(s);
      return ((s.name || '') + (s.id || '') + (s.description || '') + (s.source || '') + ' ' + d.title + ' ' + d.desc).toLowerCase().indexOf(q) !== -1;
    };
    const mine = installed.filter(match);
    let html = '<section><div class="plug-sec-head"><h2>已安装（' + installed.length + '）</h2>' +
      '<button class="plug-sec-action" data-skill-create>' +
      (typeof ICONS !== 'undefined' ? ICONS.plus : '') + '创建技能</button></div>' +
      (pageError ? '<p class="cn-error sk-page-err" role="alert">' + esc(pageError) + '</p>' : '') +
      (mine.length
        ? '<div class="plug-grid sk-grid">' + mine.map(installedItem).join('') + '</div>'
        : '<div class="plug-empty-note">' +
          (q ? '已安装里没有匹配的技能。' : '还没有安装技能。在上方搜索框输入关键词搜技能仓库，或点「创建技能」自己写一个。') +
          '</div>') + '</section>';
    if (q && q.length >= 2) {
      if (market.q !== q) {
        clearTimeout(marketTimer);
        marketTimer = setTimeout(() => searchMarket(q), 350);
      }
      html += '<section><div class="plug-sec-head"><h2>技能仓库（skills.sh）</h2></div>' +
        (market.q === q && market.rows
          ? (market.rows.length
              ? '<div class="plug-grid">' + market.rows.map(marketItem).join('') + '</div>'
              : '<div class="plug-empty">仓库里没有找到匹配的技能，试试其他关键词。</div>')
          : '<div class="cn-empty">' + esc(market.q === q && market.error ? market.error : '正在搜索技能仓库…') + '</div>') +
        '</section>';
    }
    return html;
  };

  async function previewInstall(id, source, btn) {
    btn.disabled = true;
    try {
      const q = new URLSearchParams({ id, source });
      const r = await fetch('/migration/skills/inspect?' + q, { cache: 'no-store' });
      const text = await r.text();
      let data = null; try { data = JSON.parse(text); } catch (e) { /* */ }
      if (!r.ok || !data || typeof data.Text !== 'string') {
        throw new Error((data && (data.error || data.message)) || (r.status === 422 ? '该技能包含不支持的附件或脚本'
          : r.status === 404 ? '未找到支持的技能文件（或未连接桌面核心）' : '暂时读不到技能来源：HTTP ' + r.status));
      }
      openPlugModal(
        '<h3 style="margin:0 32px 4px 0">安装技能「' + esc(id) + '」</h3>' +
        '<p style="margin:0;font-size:13px;opacity:.75">来源 ' + esc(data.Source) +
        ' · 版本 ' + esc(String(data.Revision || '').slice(0, 12)) + '。下面是 SKILL.md 全文，确认后再安装。</p>' +
        '<pre class="sk-preview-pre">' + esc(data.Text) + '</pre>' +
        '<p class="cn-error" id="repoInstallError" role="alert"></p>' +
        '<div class="plug-modal-actions">' +
        '<button type="button" class="plug-btn-ghost btn btn-secondary" data-plug-close>取消</button>' +
        '<button type="button" class="plug-btn-primary btn btn-primary" data-plug-primary id="repoInstallGo">确认安装</button></div>',
        '安装技能「' + id + '」');
      document.getElementById('repoInstallGo').addEventListener('click', async (e) => {
        const go = e.currentTarget;
        go.disabled = true; go.textContent = '安装中…';
        try {
          const r2 = await fetch('/migration/skills/install', {
            method: 'POST', headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ Source: data.Source, ID: data.ID, Revision: data.Revision, Digest: data.Digest })
          });
          const t2 = await r2.text();
          let j2 = null; try { j2 = JSON.parse(t2); } catch (err) { /* */ }
          if (!r2.ok || (j2 && j2.ok === false)) {
            throw new Error((j2 && (j2.error || j2.message)) || (r2.status === 409 ? '已安装，或来源已变化。请重新搜索' : '安装失败：' + (t2.trim().slice(0, 160) || r2.status)));
          }
          closePlugModal();
          await load(true);
          if (typeof toast === 'function') toast('技能「' + id + '」已安装并落盘');
        } catch (err) {
          go.disabled = false; go.textContent = '确认安装';
          document.getElementById('repoInstallError').textContent = String(err && err.message || err);
        }
      });
    } catch (err) {
      pageError = '安装失败：' + String(err && err.message || err);
      rerender();
      if (typeof toast === 'function') toast(pageError);
    } finally { btn.disabled = false; }
  }

  async function toggleEnabled(id, b) {
    const s = (installed || []).find((x) => x.id === id);
    if (!s || b.disabled) return;
    const next = !(s.enabled !== false);
    b.disabled = true;
    pageError = '';
    try {
      await eco('set_skill_enabled', { skill_id: id, enabled: next, auto_match: false });
      s.enabled = next;
      s.auto_match = false;
      const d = resolveSkillDisplay(s);
      s.display_title = d.title;
      s.display_desc = d.desc;
      const card = b.closest('[data-sk-card]');
      if (card) {
        card.classList.toggle('is-off', !next);
        b.classList.toggle('on', next);
        b.setAttribute('aria-checked', next ? 'true' : 'false');
        b.setAttribute('aria-label', (next ? '停用' : '启用') + '「' + d.title + '」');
        const nameWrap = card.querySelector('.plug-name'), tag = card.querySelector('.sk-off-tag');
        if (!next && !tag && nameWrap) nameWrap.insertAdjacentHTML('beforeend', '<span class="sk-off-tag">已停用</span>');
        else if (next && tag) tag.remove();
      }
      window.__YANBAN_SKILLS__ = installed;
      if (typeof window.__refreshPlusMenus === 'function') window.__refreshPlusMenus();
      toast(next ? '已启用「' + d.title + '」，可在「+ → 技能」调用' : '已停用「' + d.title + '」');
    } catch (err) {
      toast('操作失败：' + String(err && err.message || err));
    } finally {
      b.disabled = false;
    }
  }

  async function uninstallSkill(id, force, btn) {
    const target = (installed || []).find((x) => x.id === id) || { id };
    const td = resolveSkillDisplay(target);
    const disp = td.title + (id && String(id) !== td.title ? '（' + id + '）' : '');
    if (!force) {
      if (!window.confirm('确认卸载技能「' + disp + '」？将从本机技能目录删除，卸载后无法在「+ → 技能」中调用。')) return;
    }
    btn.disabled = true; pageError = '';
    try {
      await eco('uninstall_skill', { skill_id: id, force: !!force });
      await load(true);
      toast('已卸载技能「' + td.title + '」');
    } catch (err) {
      const msg = String(err && err.message || err);
      if (!force && /modified|修改/i.test(msg)) {
        if (window.confirm('技能「' + disp + '」安装后被修改过。是否强制卸载？（不保留本地改动）')) {
          btn.disabled = false;
          return uninstallSkill(id, true, btn);
        }
      }
      pageError = '卸载「' + td.title + '」失败：' + msg;
      toast(pageError);
      btn.disabled = false; rerender();
    }
  }

  document.addEventListener('click', async (e) => {
    const lbl = e.target.closest && e.target.closest('.sk-ctrl-item small');
    if (lbl) {
      const wrap = lbl.closest('.sk-ctrl-item');
      const sw = wrap && wrap.querySelector('.sk-switch');
      if (sw && !sw.disabled) { e.preventDefault(); e.stopPropagation(); sw.click(); }
      return;
    }
    const ins = e.target.closest && e.target.closest('[data-repo-install]');
    if (ins) { previewInstall(ins.dataset.repoInstall, ins.dataset.repoSource, ins); return; }
    const b = e.target.closest && e.target.closest('[data-sk-act]');
    if (!b) return;
    e.preventDefault(); e.stopPropagation();
    const act = b.dataset.skAct, id = b.dataset.skId;
    if (act === 'reload') { load(true); return; }
    if (act === 'uninstall') { uninstallSkill(id, false, b); return; }
    if (act === 'enabled') { await toggleEnabled(id, b); return; }
  }, true);

  load();
})();
