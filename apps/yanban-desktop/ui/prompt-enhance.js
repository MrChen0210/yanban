/* 增强提示词（✦）：输入框模型/语音旁的增强按钮 + 取消/撤销 + 设置·提示词增强页。
 * 交互对齐 ZCode promptEnhance（空输入提示、增强中可再次点击取消、润色草稿）；
 * 纯前端演示生成结构化草稿并持久化配置到 localStorage，不调用后端模型。 */
(() => {
  'use strict';
  if (window.__YANBAN_PE_V1__) return;
  window.__YANBAN_PE_V1__ = true;

  const LS_KEY = '{{SECRET_ijgxvt4q}}';
  const DEFAULT_SYS = '你是一位资深提示词工程师。请把用户给出的简短草稿改写成清晰、具体、可直接交给智能体执行的高质量提示词：保留用户原意与关键细节，补齐目标、必要约束、执行步骤与输出格式，不虚构用户没有要求的事实，语言简洁自然。';

  /* 参考 Alma / ZCode：精简为「跟随当前 + 少量档位」四档，默认跟随当前对话模型，降低选择成本 */
  const MODEL_OPTS = [
    ['__follow__', '跟随当前模型（推荐）'],
    ['Claude Sonnet 4.5', 'Claude Sonnet 4.5 · 均衡'],
    ['DeepSeek V4 Flash', 'DeepSeek V4 Flash · 快速'],
    ['GPT-5.2', 'GPT-5.2 · 高质量'],
  ];
  const MODES = [
    { id: 'standard', title: '标准润色', desc: '补齐目标、约束与输出格式，适合大多数任务' },
    { id: 'concise', title: '简洁聚焦', desc: '精简冗余表述，只保留关键指令和交付要求' },
    { id: 'deep', title: '深度结构化', desc: '拆解步骤、边界条件和自检标准，适合复杂任务' },
  ];

  function defaultCfg() {
    return { enabled: true, model: '__follow__', effort: 'default', mode: 'standard', lang: 'auto', includeContext: true, systemPrompt: DEFAULT_SYS };
  }
  function loadCfg() {
    try {
      const raw = JSON.parse(localStorage.getItem(LS_KEY) || 'null');
      return Object.assign(defaultCfg(), raw && typeof raw === 'object' ? raw : {});
    } catch (e) { return defaultCfg(); }
  }
  let cfg = loadCfg();
  if (!MODEL_OPTS.some((o) => o[0] === cfg.model)) cfg.model = '__follow__';
  window.promptEnhanceModelApi = {
    options: () => MODEL_OPTS.map((o) => o.slice()),
    getModel: () => cfg.model,
    modelLabel: () => { const hit = MODEL_OPTS.find((o) => o[0] === cfg.model); return hit ? hit[1] : cfg.model; },
    setModel: (m) => { if (MODEL_OPTS.some((o) => o[0] === m)) { cfg.model = m; saveCfg(); } return cfg.model; },
  };
  function saveCfg() { try { localStorage.setItem(LS_KEY, JSON.stringify(cfg)); } catch (e) {} }

  function toast(msg) { if (typeof window.toast === 'function') window.toast(msg); }
  function esc(s) { return String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c])); }

  function activeModelLabel() {
    if (cfg.model && cfg.model !== '__follow__') return cfg.model;
    try { if (window.state && state.model) return state.model; } catch (e) {}
    return '当前对话模型';
  }

  const SPARKLE_SVG = '<svg width="19" height="19" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M11.5 3.5l1.85 5.15L18.5 10.5l-5.15 1.85L11.5 17.5l-1.85-5.15L4.5 10.5l5.15-1.85z"/><path d="M18.5 15.5l.8 2.2 2.2.8-2.2.8-.8 2.2-.8-2.2-2.2-.8 2.2-.8z" stroke-width="1.4"/></svg>';

  function injectStyles() {
    if (document.getElementById('peStyles')) return;
    const st = document.createElement('style');
    st.id = 'peStyles';
    st.textContent = `
.pe-wrap{position:relative;display:inline-flex;align-items:center;margin-right:6px;vertical-align:middle}
.pe-wrap[hidden]{display:none!important}
.pe-btn{width:30px;height:30px;border:0;border-radius:50%!important;background:transparent;color:#6E7B8B;display:inline-flex;align-items:center;justify-content:center;padding:0;cursor:pointer;transition:background .15s ease,color .15s ease,transform .2s ease}
.pe-btn:hover{background:rgba(88,166,232,.12);color:#4B97E8}
.pe-btn:focus-visible{outline:2px solid rgba(88,166,232,.45);outline-offset:2px}
html[data-theme="dark"] .pe-btn{color:#B8C4D2}
html[data-theme="dark"] .pe-btn:hover{background:rgba(124,194,255,.15);color:#7CC2FF}
.pe-tip{position:absolute;left:50%;bottom:calc(100% + 10px);transform:translateX(-50%);background:#3F3F46;color:#fff;border-radius:8px!important;padding:8px 12px;z-index:95;pointer-events:none;display:none;width:max-content;max-width:280px;text-align:left;box-shadow:0 6px 20px rgba(0,0,0,.2)}
.pe-tip b{display:block;font-size:12.5px;font-weight:600;line-height:1.3}
.pe-tip small{display:block;font-size:11.5px;color:rgba(255,255,255,.78);line-height:1.4;margin-top:3px}
.pe-tip::after{content:"";position:absolute;left:50%;top:100%;transform:translateX(-50%);border:5px solid transparent;border-top-color:#3F3F46}
.pe-wrap:hover:not(.suppress-tip) .pe-tip{display:block}
.pe-wrap.running .pe-btn{color:#4B97E8;background:rgba(88,166,232,.14);animation:pePulse 1.1s ease-in-out infinite}
.pe-wrap.running .pe-btn svg{animation:peSpin 1.6s linear infinite}
@keyframes peSpin{to{transform:rotate(360deg)}}
@keyframes pePulse{0%,100%{box-shadow:0 0 0 0 rgba(88,166,232,.22)}50%{box-shadow:0 0 0 6px rgba(88,166,232,0)}}
textarea.pe-enhancing{border-color:rgba(88,166,232,.55)!important;box-shadow:0 0 0 3px rgba(88,166,232,.12)!important;transition:box-shadow .2s ease,border-color .2s ease}
.pe-undo{position:absolute;left:14px;right:14px;top:-38px;height:32px;border-radius:10px!important;background:var(--card,#fff);border:1px solid rgba(88,166,232,.25);box-shadow:0 6px 18px -6px rgba(15,35,70,.14);display:flex;align-items:center;gap:8px;padding:0 10px;font-size:12px;color:var(--sub,#667085);z-index:40}
.pe-undo[hidden]{display:none!important}
.pe-undo .pe-u-spark{color:#4B97E8;display:inline-flex}
.pe-undo .pe-u-text{flex:1;min-width:0;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.pe-undo button{border:0;background:transparent;color:#4B97E8;font-size:12px;cursor:pointer;padding:3px 8px;border-radius:6px!important}
.pe-undo button:hover{background:rgba(88,166,232,.12)}
.pe-undo button.pe-u-close{color:var(--sub,#8A94A3);padding:3px 5px}

.pe-settings select.sm-select{height:38px;padding:0 30px 0 12px;border:1px solid var(--border,#E5E7EB);border-radius:10px!important;background:var(--card,#fff);color:var(--ink,#1D2733);font-size:13.5px;outline:none;max-width:280px;cursor:pointer}
.pe-settings select.sm-select:focus{border-color:#58A6E8;box-shadow:0 0 0 3px rgba(88,166,232,.14)}
/* 设置 · 提示词增强 */
.pe-mode-grid{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px;width:100%;margin-top:8px}
.pe-mode-card{border:1.5px solid rgba(120,150,180,.26)!important;border-radius:12px!important;padding:11px 12px;cursor:pointer;background:var(--card,#fff);text-align:left;transition:border-color .15s ease,background .15s ease}
.pe-mode-card b{display:block;font-size:13px;font-weight:600;color:var(--ink,#1D2733);margin-bottom:4px}
.pe-mode-card span{display:block;font-size:11.5px;line-height:1.45;color:var(--sub,#6E7785)}
.pe-mode-card.on{border-color:#58A6E8!important;background:rgba(88,166,232,.08)!important}
html[data-theme="dark"] .pe-mode-card.on{background:rgba(124,194,255,.10)!important}
.pe-wide-area{width:100%;box-sizing:border-box;padding:10px 12px;border:1px solid var(--border,#E5E7EB);border-radius:12px!important;background:var(--card,#fff);color:var(--ink,#1D2733);font:12.5px/1.65 ui-monospace,Consolas,monospace;resize:vertical;outline:none}
.pe-wide-area:focus{border-color:#58A6E8}
.pe-area-foot{display:flex;align-items:center;justify-content:space-between;margin-top:6px;font-size:12px;color:var(--sub,#8A94A3)}
.pe-btn-row{display:flex;align-items:center;gap:10px;flex-wrap:wrap}
.pe-preview-out{margin-top:10px;padding:12px 14px;border-radius:12px!important;background:var(--input,#F5F9FE);border:1px solid var(--border,rgba(30,80,140,.08));font-size:13px;line-height:1.65;white-space:pre-wrap;word-break:break-word;color:var(--ink,#1D2733);max-height:280px;overflow:auto}
html[data-theme="dark"] .pe-preview-out{background:rgba(255,255,255,.04);color:#E8ECF2}
@media (max-width:680px){.pe-mode-grid{grid-template-columns:1fr}}
`;
    document.head.appendChild(st);
  }

  /* ---------- 生成增强文本（纯前端演示） ---------- */
  function domainProfile(text) {
    if (/论文|文献|科研|课题|实验|图表|数据|引用|综述/.test(text)) {
      return { role: '你是一位严谨的科研助手', points: ['优先核实事实与数据来源，不编造文献、作者或实验数值', '涉及图表时明确坐标轴、单位与图例规范（默认中文标注）', '结论区分「数据支持的事实」与「合理推测」'], format: '结构清晰的正文提纲或分析结论，关键结论附依据与引用位置' };
    }
    if (/代码|脚本|bug|报错|接口|函数|python|js|sql|修复|开发/i.test(text)) {
      return { role: '你是一位资深软件工程师', points: ['先复现并定位根因，再给出最小改动的修复方案', '保证代码可直接运行，说明改动的文件与关键行', '补充必要的边界情况处理与验证步骤'], format: '修改后的完整代码块 + 简要改动说明 + 验证命令' };
    }
    if (/ppt|汇报|演讲|讲稿/i.test(text)) {
      return { role: '你是一位擅长逻辑表达的汇报策划专家', points: ['先提炼一句话核心结论，再按金字塔结构展开', '每页幻灯片只表达一个核心观点，标题即结论', '控制信息密度，标注每页建议的图表或视觉呈现方式'], format: '按页码组织的 PPT 大纲（每页含标题、3-4 个要点、视觉建议）' };
    }
    if (/计划|安排|日程|规划|待办|方案/.test(text)) {
      return { role: '你是一位务实的执行规划师', points: ['目标拆解为可执行的具体动作，标明优先级', '考虑时间约束与依赖关系，给出合理排期', '列出潜在风险与备选应对办法'], format: '分阶段行动清单（含时间节点、交付物与注意事项）' };
    }
    return { role: '你是一位经验丰富的领域专家', points: ['紧扣用户的核心意图，不偏离主题、不堆砌空话', '信息不足的地方列出合理假设并明确标注', '优先给出可落地、可检查的结果'], format: '条理清晰、重点突出的结构化结果（先结论后细节）' };
  }

  function buildEnhanced(orig, opts) {
    opts = opts || {};
    const text = String(orig || '').trim().replace(/\s+\n/g, '\n');
    const mode = opts.mode || cfg.mode;
    const lang = opts.lang || cfg.lang;
    const p = domainProfile(text);
    if (lang === 'en') {
      return [
        'Role: ' + 'You are a senior domain expert and execution partner.',
        'Task: ' + text,
        'Requirements:',
        '1. Preserve all specific details and constraints from the original request.',
        '2. Clarify assumptions explicitly before acting; do not invent facts or sources.',
        '3. Break the work into clear, verifiable steps and deliver a concrete result.',
        'Output format: Start with the direct answer or deliverable, followed by concise supporting details and a brief self-check list.',
      ].join('\n');
    }
    if (mode === 'concise') {
      return p.role + '。请完成以下任务：\n' + text + '\n要求：' +
        p.points.slice(0, 2).join('；') + '。直接给出' + p.format + '，不要客套开场。';
    }
    if (mode === 'deep') {
      return [
        p.role + '。请围绕下面的任务展开系统分析与执行：',
        '',
        '【核心任务】',
        text,
        '',
        '【执行要求与边界】',
        ...p.points.map((x, i) => (i + 1) + '. ' + x),
        (cfg.includeContext && opts.contextNote ? (p.points.length + 1) + '. ' + opts.contextNote : ''),
      ].filter(Boolean).join('\n') + [
        '',
        '【分步执行】',
        '1. 先复述你对目标的理解，并列出关键前提或假设；',
        '2. 拆解为有序步骤逐一执行，每步说明依据与产出；',
        '3. 对照原始需求逐项核对完整性，修正遗漏与矛盾。',
        '',
        '【交付格式】' + p.format,
        '【自检清单】交付前确认：是否回应全部原始诉求、是否有未标注的假设、数据与逻辑是否自洽。',
      ].join('\n');
    }
    // standard
    const lines = [
      p.role + '，请帮我完成以下任务：',
      '',
      '【任务描述】',
      text,
      '',
      '【具体要求】',
      ...p.points.map((x, i) => (i + 1) + '. ' + x),
    ];
    if (cfg.includeContext && opts.contextNote) lines.push((p.points.length + 1) + '. ' + opts.contextNote);
    lines.push('', '【输出格式】' + p.format + '。', '请直接给出高质量结果；若关键前提缺失，先给出合理默认假设并在开头简要说明。');
    return lines.join('\n');
  }

  function currentProjectNote() {
    if (!cfg.includeContext) return '';
    try {
      const saved = localStorage.getItem('yanban-proj-root-' + (window.state && state.projectId || ''));
      if (saved || (window.state && state.project)) return '结合当前项目工作目录中的已有文件与上下文执行。';
    } catch (e) {}
    return '如需处理本地文件，先确认文件位置与作用范围再操作。';
  }

  /* ---------- 输入框按钮与增强流程 ---------- */
  const jobs = new Map(); // composer element -> {timer, orig, ta}

  function setTip(wrap, title, desc) {
    const tip = wrap.querySelector('.pe-tip');
    if (tip) tip.innerHTML = '<b>' + esc(title) + '</b><small>' + esc(desc) + '</small>';
  }

  function ensureButtons() {
    injectStyles();
    document.querySelectorAll('.composer-bar').forEach((bar) => {
      const parent = bar.parentElement;
      if (parent) parent.style.position = 'relative';
      let wrap = bar.querySelector('.pe-wrap');
      if (!wrap) {
        wrap = document.createElement('span');
        wrap.className = 'pe-wrap';
        wrap.innerHTML = '<button type="button" class="pe-btn" aria-label="增强提示词">' + SPARKLE_SVG + '</button>' +
          '<span class="pe-tip"><b>增强提示词</b><small>使用选中的模型配置润色这条草稿</small></span>';
        const anchor = bar.querySelector('.voice-group') || bar.querySelector('.send-wrap');
        if (anchor) bar.insertBefore(wrap, anchor);
        else bar.appendChild(wrap);
        const btn = wrap.querySelector('.pe-btn');
        btn.addEventListener('click', (e) => {
          e.stopPropagation(); e.preventDefault();
          onEnhanceClick(wrap, bar);
        });
      }
      wrap.hidden = !cfg.enabled;
    });
  }

  function removeUndo(bar) {
    const old = bar.querySelector('.pe-undo');
    if (old) old.remove();
  }

  function showUndo(bar, ta, beforeText, modelName) {
    removeUndo(bar);
    const div = document.createElement('div');
    div.className = 'pe-undo';
    div.innerHTML = '<span class="pe-u-spark">' + SPARKLE_SVG + '</span>' +
      '<span class="pe-u-text">已由 ' + esc(modelName) + ' 增强提示词</span>' +
      '<button type="button" class="pe-u-revert">撤销</button>' +
      '<button type="button" class="pe-u-set">设置</button>' +
      '<button type="button" class="pe-u-close" aria-label="关闭">✕</button>';
    bar.appendChild(div);
    div.querySelector('.pe-u-revert').onclick = () => {
      ta.value = beforeText;
      ta.dispatchEvent(new Event('input', { bubbles: true }));
      removeUndo(bar);
      toast('已恢复增强前的提示词');
      ta.focus();
    };
    div.querySelector('.pe-u-set').onclick = () => {
      removeUndo(bar);
      if (typeof window.openSettingsModal === 'function') window.openSettingsModal('promptEnhance');
    };
    div.querySelector('.pe-u-close').onclick = () => removeUndo(bar);
    setTimeout(() => { if (div.parentNode) div.remove(); }, 18000);
  }

  function finishJob(composer, cancelled) {
    const job = jobs.get(composer);
    if (!job) return;
    clearTimeout(job.timer);
    jobs.delete(composer);
    const bar = composer.querySelector('.composer-bar');
    const wrap = bar && bar.querySelector('.pe-wrap');
    job.ta.classList.remove('pe-enhancing');
    if (wrap) {
      wrap.classList.remove('running', 'suppress-tip');
      setTip(wrap, '增强提示词', '使用选中的模型配置润色这条草稿');
    }
    if (cancelled) {
      toast('已取消本次提示词增强');
      return;
    }
    const modelName = activeModelLabel();
    const out = buildEnhanced(job.orig, { mode: cfg.mode, lang: cfg.lang, contextNote: currentProjectNote() });
    job.ta.value = out;
    job.ta.dispatchEvent(new Event('input', { bubbles: true }));
    job.ta.focus();
    showUndo(bar, job.ta, job.orig, modelName);
    toast('提示词已增强，可继续编辑或撤销');
  }

  function onEnhanceClick(wrap, bar) {
    const composer = bar.closest('.composer') || bar;
    if (jobs.has(composer)) { finishJob(composer, true); return; }
    const ta = composer.querySelector('textarea');
    const orig = ta ? ta.value : '';
    if (!orig.trim()) { toast('请先输入需要增强的提示词'); return; }
    wrap.classList.add('running', 'suppress-tip');
    if (ta) ta.classList.add('pe-enhancing');
    setTip(wrap, '取消增强', '再次点击可取消当前这次提示词增强');
    const timer = setTimeout(() => finishJob(composer, false), 900);
    jobs.set(composer, { timer, orig, ta });
  }

  /* ---------- 设置页 ---------- */
  window.promptEnhanceSettingsHtml = function () {
    const row = (label, desc, ctrl) => (typeof window.wbRowHtml === 'function' ? wbRowHtml(label, desc, ctrl) : '<div class="wb-row"><div><div class="wb-label">' + label + '</div><div class="wb-desc">' + desc + '</div></div><div class="wb-ctrl">' + ctrl + '</div></div>');
    const sw = (on, label) => (typeof window.smSwitch === 'function' ? smSwitch(on, label) : '<button type="button" class="sm-switch' + (on ? ' on' : '') + '" data-pe-toggle="enabled"></button>');
    const api = window.promptEnhanceModelApi;
    const curLabel = api ? api.modelLabel() : '跟随当前模型（推荐）';

    /* 参考 ZCode / Alma 精简：本页只留开关与润色方式，模型统一放到「模型」设置页 */
    return '<div class="pe-settings">' +
      '<div class="sm-section"><div class="wb-cap">提示词增强</div>' +
      '<p class="wb-desc" style="margin:2px 0 10px;color:var(--sub)">在输入框点 ✦「增强提示词」即可润色草稿；增强中再次点击可取消。</p>' +
      '<div class="wb-card">' +
      row('显示增强提示词按钮', '关闭后输入框右侧不再显示 ✦ 入口。', sw(cfg.enabled, '显示增强提示词按钮')) +
      row('提示词模型', '模型统一在「模型」设置页中管理，默认跟随当前对话模型。', '<span class="pe-model-ctrl"><span class="pe-cur-model">' + esc(curLabel) + '</span><button type="button" class="sm-btn pe-goto-model" data-pe-act="goto-model">前往修改</button></span>') +
      '</div></div>' +

      '<div class="sm-section"><div class="wb-cap">润色方式</div><div class="wb-card">' +
      '<div style="padding:12px 14px 12px"><div class="wb-label">增强风格</div>' +
      '<div class="wb-desc" style="margin:3px 0 8px">默认「标准润色」即可满足大多数场景。</div>' +
      '<div class="pe-mode-grid" id="peModeGrid">' +
      MODES.map((m) => '<button type="button" class="pe-mode-card' + (cfg.mode === m.id ? ' on' : '') + '" data-pe-mode="' + m.id + '"><b>' + m.title + '</b><span>' + m.desc + '</span></button>').join('') +
      '</div></div></div></div>' +
      '</div>';
  };

  let settingsBound = false;
  window.initPromptEnhanceSettings = function () {
    if (settingsBound) return;
    settingsBound = true;
    const main = document.getElementById('settingsMain');
    if (!main) return;

    main.addEventListener('change', (e) => {
      const sel = e.target.closest('[data-pe-select]');
      if (!sel) return;
      cfg[sel.getAttribute('data-pe-select')] = sel.value;
      saveCfg();
    });
    main.addEventListener('input', (e) => {
      if (e.target && e.target.id === 'peSystemPrompt') {
        cfg.systemPrompt = e.target.value;
        const c = document.getElementById('peSysCount');
        if (c) c.textContent = cfg.systemPrompt.length + ' 字';
        saveCfg();
      }
    });
    main.addEventListener('click', (e) => {
      const wrap = e.target.closest('.pe-settings');
      if (!wrap) return;

      const swBtn = e.target.closest('.sm-switch');
      if (swBtn) {
        // 原生 smMain 监听器已在本监听器之前切换 .on
        const isEnabledRow = swBtn.getAttribute('aria-label') === '显示增强提示词按钮';
        cfg[isEnabledRow ? 'enabled' : 'includeContext'] = swBtn.classList.contains('on');
        saveCfg();
        ensureButtons();
        return;
      }

      const modeBtn = e.target.closest('[data-pe-mode]');
      if (modeBtn) {
        cfg.mode = modeBtn.getAttribute('data-pe-mode');
        saveCfg();
        wrap.querySelectorAll('[data-pe-mode]').forEach((b) => b.classList.toggle('on', b === modeBtn));
        return;
      }

      const actBtn = e.target.closest('[data-pe-act]');
      if (!actBtn) return;
      const act = actBtn.getAttribute('data-pe-act');
      if (act === 'goto-model') {
        if (typeof window.openSettingsModal === 'function') window.openSettingsModal('providers');
        setTimeout(() => { const s = document.getElementById('peModelQuickSelect'); if (s) { try { s.focus() } catch (e) {} } }, 60);
        return;
      } else if (act === 'reset-sys') {
        cfg.systemPrompt = DEFAULT_SYS;
        saveCfg();
        const ta = document.getElementById('peSystemPrompt');
        if (ta) { ta.value = DEFAULT_SYS; ta.dispatchEvent(new Event('input', { bubbles: true })); }
        toast('已恢复默认增强提示词');
      } else if (act === 'save') {
        saveCfg(); ensureButtons();
        toast('提示词增强设置已保存并生效');
      } else if (act === 'try') {
        const inp = document.getElementById('peTryInput'), out = document.getElementById('peTryOut'), meta = document.getElementById('peTryMeta');
        if (!inp || !out) return;
        const raw = inp.value.trim();
        if (!raw) { toast('请先输入需要增强的提示词'); return; }
        actBtn.disabled = true;
        out.hidden = false; out.textContent = '正在用 ' + activeModelLabel() + ' 润色草稿…';
        setTimeout(() => {
          actBtn.disabled = false;
          out.textContent = buildEnhanced(raw, { mode: cfg.mode, lang: cfg.lang, contextNote: currentProjectNote() });
          if (meta) {
            meta.hidden = false;
            const effortLabel = cfg.effort === 'default' ? '模型默认档位' : cfg.effort;
            const modeTitle = (MODES.find((m) => m.id === cfg.mode) || MODES[0]).title;
            meta.textContent = '模型：' + activeModelLabel() + ' · 档位：' + effortLabel + ' · 方式：' + modeTitle + '（演示预览，正式版将调用所选模型）';
          }
        }, 450);
      }
    });
  };

  window.__promptEnhanceDebug = { buildEnhanced, getCfg: () => Object.assign({}, cfg) };

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', () => { ensureButtons(); setInterval(ensureButtons, 2500); });
  else { ensureButtons(); setInterval(ensureButtons, 2500); }
})();
