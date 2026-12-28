// Task 17 bridge: B19 memory tidy report, B20 home recommendations,
// B21 follow-up ghost suggestion and B22 local prediction-model lifecycle.
// Go 后端拥有全部状态变更；本文件只渲染真实命令结果。
// 记忆整理/首页推荐/本地预测模型走 wails-task-bridge 真后端
// （本地模型下载/引擎/档位经 /migration/local-model，进度轮询真实状态）；
// 续写生成未接通，界面如实标注。
(() => {
  'use strict';
  const bridge = window.__yanbanTaskBridge;
  if (!bridge) return;
  const invoke = (cmd, args) => bridge.invoke(cmd, args);
  const listen = (name, cb) => bridge.listen(name, cb);
  const $ = (selector, root) => (root || document).querySelector(selector);
  const $$ = (selector, root) => Array.from((root || document).querySelectorAll(selector));
  const toast = (message) => { if (typeof window.toast === 'function') window.toast(String(message)); };
  const esc = (value) => (typeof window.escHtml === 'function' ? window.escHtml(String(value == null ? '' : value)) : String(value == null ? '' : value));
  const prefs = () => (window.__task6 && window.__task6.prefs ? window.__task6.prefs() : null);

  let localStatus = null;
  let localRefreshBusy = false;
  const follow = { taskId: null, text: '', accepted: false, feedbackSent: false };
  let followTimer = null;
  let homeTimer = null;

  function task17Confirm(title, text, okText) {
    return new Promise((resolve) => {
      const overlay = document.createElement('div');
      overlay.className = 'task17-confirm-overlay open';
      overlay.innerHTML = '<div class="task17-confirm-card" role="alertdialog" aria-modal="true">' +
        '<h3></h3><p></p><div class="task17-confirm-actions">' +
        '<button type="button" class="wb-btn-outline btn btn-secondary" data-task17-cancel>取消</button>' +
        '<button type="button" class="sm-btn danger btn btn-danger" data-task17-ok></button></div></div>';
      overlay.querySelector('h3').textContent = title;
      overlay.querySelector('p').textContent = text;
      overlay.querySelector('[data-task17-ok]').textContent = okText || '确定';
      document.body.appendChild(overlay);
      const close = (value) => { overlay.remove(); resolve(value); };
      overlay.querySelector('[data-task17-cancel]').onclick = () => close(false);
      overlay.querySelector('[data-task17-ok]').onclick = () => close(true);
      overlay.addEventListener('click', (event) => { if (event.target === overlay) close(false); });
      overlay.querySelector('[data-task17-ok]').focus();
    });
  }

  /* ---------------- B22 local prediction model ---------------- */

  const TIER_ORDER = ['0.8b', '2b'];
  const TIER_LABELS = { '0.8b': '0.6B', '2b': '1.7B（推荐）' };

  function tierView(id) {
    return (localStatus && localStatus.tiers || []).find((item) => item.id === id) || { id, label: id === '2b' ? 'Qwen3-1.7B' : 'Qwen3-0.6B', size_label: id === '2b' ? '约 1.8 GB' : '约 640 MB', downloaded: false };
  }

  function engineStateText(status) {
    if (status.engine_available) return '推理引擎 llama.cpp ' + (status.engine_version || '') + ' 已就绪';
    const size = status.engine_size_label || '约 28 MB';
    switch (status.engine_state) {
      case 'downloading': return '正在下载本地推理引擎（' + size + '）… ' + (status.engine_percent || 0) + '%';
      case 'verifying': return '正在校验推理引擎 llama.cpp 安装包…';
      case 'extracting': return '正在解压推理引擎 llama.cpp…';
      case 'partial': return '推理引擎已有 ' + (status.engine_percent || 0) + '% 下载，可断点续传';
      case 'failed': return status.engine_error || '推理引擎下载失败';
      default: return '本地推理引擎未安装（' + size + '），下载模型时自动安装';
    }
  }

  function engineProgressBar(status) {
    const state = status.engine_state;
    if (state !== 'downloading' && state !== 'verifying' && state !== 'extracting' && state !== 'partial') return '';
    const value = state === 'verifying' || state === 'extracting' ? 100 : (status.engine_percent || 0);
    return '<div class="local-model-progress local-engine-progress" role="progressbar" aria-label="本地推理引擎下载进度" aria-valuemin="0" aria-valuemax="100" aria-valuenow="' + value + '"><i style="width:' + value + '%"></i></div>';
  }

  function localModelRowInner() {
    const status = localStatus;
    if (!status) return '<div><div class="wb-label local-model-label">本地预测模型<span class="local-model-badge">读取中</span></div><div class="wb-desc" aria-live="polite">正在读取本地模型状态…</div></div><div class="wb-ctrl"></div>';
    if (status.state === 'unavailable') {
      return '<div><div class="wb-label local-model-label">本地预测模型<span class="local-model-badge">尚未接通</span></div>' +
        '<div class="wb-desc" aria-live="polite">本地预测模型当前不可用，暂不能下载，对话后续推荐也不会生成。关掉设置重开可重试。</div></div>' +
        '<div class="wb-ctrl"><button class="wb-btn-outline btn btn-secondary" disabled aria-disabled="true">暂不可用</button></div>';
    }
    const tier = status.tier;
    const model = tierView(tier);
    const tiers = '<div class="theme-seg local-model-tiers" role="group" aria-label="本地预测模型档位">' +
      TIER_ORDER.map((key) => '<button type="button" data-lm-tier="' + key + '" aria-pressed="' + (tier === key) + '"' + (tier === key ? ' class="active"' : '') + ((status.state === 'downloading' || status.state === 'verifying') ? ' disabled' : '') + '>' + TIER_LABELS[key] + '</button>').join('') + '</div>';
    let badge, desc, ctrl, bar = '';
    const engineBusy = ['downloading', 'verifying', 'extracting'].includes(status.engine_state);
    if (status.state === 'downloading' || status.state === 'verifying') {
      const verifying = status.state === 'verifying';
      badge = '<span class="local-model-badge downloading">' + (verifying ? '校验中' : '下载中') + '</span>';
      desc = verifying ? '正在校验 ' + model.label + ' 下载是否完整…' : '正在下载 ' + model.label + '（' + model.size_label + '）… ' + status.percent + '%。下载完成后将自动启用。' + (status.engine_available ? '' : ' ' + engineStateText(status) + '。');
      bar = '<div class="local-model-progress" role="progressbar" aria-label="本地预测模型下载进度" aria-valuemin="0" aria-valuemax="100" aria-valuenow="' + status.percent + '"><i style="width:' + status.percent + '%"></i></div>' + engineProgressBar(status);
      ctrl = '<button class="wb-btn-dark btn btn-primary" disabled aria-disabled="true">' + (verifying ? '正在校验' : '正在下载 ' + status.percent + '%') + '</button>' +
        '<button class="wb-btn-outline btn btn-secondary" data-lm-cancel>取消</button>';
    } else if (status.downloaded && status.ready) {
      badge = '<span class="local-model-badge ready">已就绪</span>';
      desc = model.label + ' · ' + model.size_label + '。模型与推理引擎已就绪，预测在本机完成。';
      ctrl = '<button class="wb-btn-outline btn btn-secondary" data-lm-delete>删除模型</button>';
    } else if (status.downloaded && !status.engine_available) {
      if (engineBusy) {
        badge = '<span class="local-model-badge downloading">引擎下载中</span>';
        desc = model.label + ' · ' + model.size_label + '。模型已下载，' + engineStateText(status) + '，完成后自动启用预测。';
        bar = engineProgressBar(status);
        ctrl = '<button class="wb-btn-outline btn btn-secondary" data-lm-engine-cancel>取消引擎下载</button><button class="wb-btn-outline btn btn-secondary" data-lm-delete>删除模型</button>';
      } else if (status.engine_state === 'failed') {
        badge = '<span class="local-model-badge">模型已下载 · 引擎失败</span>';
        desc = model.label + ' · ' + model.size_label + '。' + (status.engine_error || '推理引擎下载失败') + '。可重试下载官方推理引擎安装包。';
        ctrl = '<button class="wb-btn-dark btn btn-primary" data-lm-engine-download>重试引擎</button><button class="wb-btn-outline btn btn-secondary" data-lm-delete>删除模型</button>';
      } else {
        badge = '<span class="local-model-badge">已下载 · 引擎未就绪</span>';
        desc = model.label + ' · ' + model.size_label + '。' + status.engine_detail + '。';
        ctrl = '<button class="wb-btn-dark btn btn-primary" data-lm-engine-download>下载引擎</button><button class="wb-btn-outline btn btn-secondary" data-lm-delete>删除模型</button>';
      }
    } else if (status.state === 'failed') {
      badge = '<span class="local-model-badge">下载失败</span>';
      desc = status.error || '下载失败，请重试。';
      ctrl = '<button class="wb-btn-dark btn btn-primary" data-lm-download>重新下载</button><button class="wb-btn-outline btn btn-secondary" data-lm-delete>删除</button>';
    } else if (status.state === 'partial') {
      badge = '<span class="local-model-badge">未下载</span>';
      desc = model.label + ' · ' + model.size_label + '。已有 ' + status.percent + '% 的下载内容，点击继续将断点续传。' + (status.engine_available ? '' : ' ' + engineStateText(status) + '。');
      bar = '<div class="local-model-progress" role="progressbar" aria-label="本地预测模型下载进度" aria-valuemin="0" aria-valuemax="100" aria-valuenow="' + status.percent + '"><i style="width:' + status.percent + '%"></i></div>' + engineProgressBar(status);
      ctrl = '<button class="wb-btn-dark btn btn-primary" data-lm-download><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 4v11m0 0 4-4m-4 4-4-4"/><path d="M5 20h14"/></svg>继续下载</button><button class="wb-btn-outline btn btn-secondary" data-lm-delete>删除</button>';
    } else {
      badge = '<span class="local-model-badge">未下载</span>';
      desc = model.label + ' · ' + model.size_label + '。' + (tier === '2b'
        ? '为「对话后续推荐」提供本地预测，下载后自动启用，可随时删除以释放空间。'
        : '占用更少空间与内存，预测效果略逊于 1.7B；下载后自动启用，可随时删除。') + ' ' + engineStateText(status) + '。';
      ctrl = '<button class="wb-btn-dark btn btn-primary" data-lm-download><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 4v11m0 0 4-4m-4 4-4-4"/><path d="M5 20h14"/></svg>下载模型</button>';
    }
    return '<div><div class="wb-label local-model-label">本地预测模型' + badge + '</div>' +
      '<div class="wb-desc" aria-live="polite">' + esc(desc) + '</div>' + tiers + bar + '</div>' +
      '<div class="wb-ctrl">' + ctrl + '</div>';
  }

  function paintLocalModel() {
    const row = $('[data-local-model-row]');
    if (!row) return;
    row.innerHTML = localModelRowInner();
    const download = $('[data-lm-download]', row);
    if (download) download.onclick = () => startLocalDownload();
    const cancel = $('[data-lm-cancel]', row);
    if (cancel) cancel.onclick = cancelLocalDownload;
    const remove = $('[data-lm-delete]', row);
    if (remove) remove.onclick = deleteLocalModel;
    const engineDownload = $('[data-lm-engine-download]', row);
    if (engineDownload) engineDownload.onclick = startEngineDownload;
    const engineCancel = $('[data-lm-engine-cancel]', row);
    if (engineCancel) engineCancel.onclick = cancelEngineDownload;
    $$('[data-lm-tier]', row).forEach((button) => {
      button.onclick = () => changeLocalTier(button.dataset.lmTier);
    });
  }

  async function refreshLocalStatus() {
    if (localRefreshBusy) return localStatus;
    localRefreshBusy = true;
    try {
      localStatus = await invoke('local_model_status');
      paintLocalModel();
      return localStatus;
    } catch (error) {
      toast('读取本地预测模型状态失败：' + String(error));
      return null;
    } finally {
      localRefreshBusy = false;
    }
  }

  async function startLocalDownload() {
    if (!localStatus || localStatus.state === 'downloading' || localStatus.state === 'verifying') return;
    try {
      localStatus = await invoke('local_model_download', { tier: localStatus.tier });
      paintLocalModel();
    } catch (error) {
      toast(String(error));
      await refreshLocalStatus();
    }
  }

  async function cancelLocalDownload() {
    try {
      localStatus = await invoke('local_model_cancel');
      paintLocalModel();
      toast('已取消下载，已下载的部分会保留以便断点续传');
    } catch (error) { toast(String(error)); }
  }

  async function startEngineDownload() {
    try {
      localStatus = await invoke('local_engine_download');
      paintLocalModel();
    } catch (error) {
      toast(String(error));
      await refreshLocalStatus();
    }
  }

  async function cancelEngineDownload() {
    try {
      localStatus = await invoke('local_engine_cancel');
      paintLocalModel();
      toast('已取消推理引擎下载，已下载的部分会保留以便断点续传');
    } catch (error) { toast(String(error)); }
  }

  async function deleteLocalModel() {
    if (!localStatus) return;
    const model = tierView(localStatus.tier);
    const ok = await task17Confirm('删除本地预测模型？', '将删除 ' + model.label + '（' + model.size_label + '）并释放磁盘空间。删除后对话后续推荐不会显示。', '删除模型');
    if (!ok) return;
    try {
      localStatus = await invoke('local_model_delete', { tier: localStatus.tier });
      paintLocalModel();
      clearFollow(false);
      toast('已删除本地预测模型，释放 ' + model.size_label + ' 空间');
    } catch (error) { toast(String(error)); }
  }

  async function changeLocalTier(tier) {
    if (!localStatus || localStatus.tier === tier) return;
    if (localStatus.state === 'downloading' || localStatus.state === 'verifying') return;
    const old = tierView(localStatus.tier);
    let deleteOld = false;
    if (old.downloaded) {
      const ok = await task17Confirm('切换本地预测模型档位？', '切换档位需要先删除已下载的旧模型「' + old.label + '」（' + old.size_label + '），然后下载新档位。是否继续？', '删除旧模型并切换');
      if (!ok) return;
      deleteOld = true;
    }
    try {
      localStatus = await invoke('local_model_set_tier', { tier, deleteOld });
      paintLocalModel();
      clearFollow(false);
      toast(deleteOld ? '已删除旧模型，开始下载新档位' : '已切换本地预测模型档位');
    } catch (error) {
      toast(String(error));
      await refreshLocalStatus();
    }
  }

  /* ---------------- B21 follow-up recommendation ---------------- */

  function currentDockTextarea() { return $('#dockComposerWrap textarea'); }
  function currentHomeTextarea() { return $('#homeComposerWrap textarea'); }

  function sendFollowFeedback(adopted) {
    if (!follow.text || follow.feedbackSent) return;
    follow.feedbackSent = true;
    invoke('follow_recommend_feedback', { taskId: follow.taskId || 0, suggestion: follow.text, adopted }).catch(() => {});
  }

  function clearFollow(recordIgnored) {
    if (recordIgnored && follow.text && !follow.accepted) sendFollowFeedback(false);
    follow.taskId = null;
    follow.text = '';
    follow.accepted = false;
    follow.feedbackSent = false;
    const ta = currentDockTextarea();
    if (ta && ta._clearFollow) ta._clearFollow();
    clearTimeout(followTimer);
  }

  function showFollow(taskId, suggestion) {
    const ta = currentDockTextarea();
    if (!ta || !ta._setFollow || !suggestion) return;
    if (ta.value.trim()) return;
    follow.taskId = taskId;
    follow.text = suggestion;
    follow.accepted = false;
    follow.feedbackSent = false;
    ta._setFollow(suggestion);
  }

  function scheduleFollow(taskId) {
    clearTimeout(followTimer);
    clearFollow(false);
    const p = prefs();
    if (!p || !p.pers_follow_recommend) return;
    if (!localStatus || !localStatus.ready) return;
    followTimer = setTimeout(async () => {
      try {
        const snapshot = await invoke('session_state');
        if (String(snapshot.current_task_id) !== String(taskId)) return;
        const reply = await invoke('follow_recommend_generate', { taskId });
        if (!reply || !reply.enabled || !reply.available || !reply.suggestion) return;
        const current = await invoke('session_state');
        if (String(current.current_task_id) !== String(taskId)) return;
        if (window.state && window.state.view !== 'chat') return;
        showFollow(taskId, reply.suggestion);
      } catch (error) { /* local prediction is best-effort; never toast at typing time */ }
    }, 800);
  }

  if (listen) {
    listen('yanban://task/state', (event) => {
      const payload = event && event.payload;
      if (!payload || payload.state !== 'done') return;
      scheduleFollow(payload.task_id);
    }).catch(() => {});
    listen('yanban://local-model/progress', (event) => {
      const payload = event && event.payload;
      if (!payload) return;
      if (!localStatus) localStatus = {};
      if (payload.target === 'engine') {
        localStatus.engine_state = payload.state === 'downloaded' ? 'installed' : payload.state;
        localStatus.engine_percent = payload.percent;
        localStatus.engine_downloaded_bytes = payload.received_bytes;
        localStatus.engine_total_bytes = payload.total_bytes;
        if (payload.error) localStatus.engine_error = payload.error;
        if (payload.state === 'downloaded' || payload.state === 'failed' || payload.state === 'cancelled') {
          refreshLocalStatus().then((status) => {
            if (payload.state === 'downloaded' && status && status.ready && prefs() && prefs().pers_follow_recommend) toast('本地预测模型与推理引擎已就绪，对话后续推荐已启用');
            else if (payload.state === 'failed') toast((status && status.engine_error) || '推理引擎下载失败');
          }).catch(() => {});
        } else {
          paintLocalModel();
        }
        return;
      }
      localStatus.state = payload.state === 'downloaded' ? 'downloaded' : payload.state;
      localStatus.percent = payload.percent;
      localStatus.downloaded_bytes = payload.received_bytes;
      localStatus.total_bytes = payload.total_bytes;
      if (payload.error) localStatus.error = payload.error;
      if (payload.state === 'downloaded' || payload.state === 'failed' || payload.state === 'cancelled') {
        refreshLocalStatus().then((status) => {
          if (payload.state === 'downloaded' && status && status.ready && prefs() && prefs().pers_follow_recommend) toast('本地预测模型下载完成，对话后续推荐已启用');
          else if (payload.state === 'failed' && status && status.state === 'failed') toast(status.error || '本地预测模型下载失败');
        }).catch(() => {});
      } else {
        paintLocalModel();
      }
    }).catch(() => {});
    listen('yanban://preferences/changed', () => {
      refreshLocalStatus().catch(() => {});
      if (prefs() && !prefs().pers_follow_recommend) clearFollow(false);
    }).catch(() => {});
    listen('yanban://personal/context-notice', (event) => {
      const payload = event && event.payload;
      if (!payload || !Array.isArray(payload.notices) || !payload.notices.length) return;
      if (payload.task_id != null) {
        invoke('session_state').then((snapshot) => {
          if (String(snapshot.current_task_id) !== String(payload.task_id)) return;
          showContextNotices(payload.notices);
        }).catch(() => {});
      } else {
        showContextNotices(payload.notices);
      }
    }).catch(() => {});
  }

  function showContextNotices(notices) {
    const chat = $('#chat');
    if (!chat) return;
    notices.forEach((text) => {
      const row = document.createElement('div');
      row.className = 'task17-context-notice';
      row.textContent = String(text);
      chat.appendChild(row);
    });
    if (typeof window.scrollBottom === 'function') window.scrollBottom();
  }

  document.addEventListener('keydown', (event) => {
    if (event.key === 'Tab' && !event.shiftKey && follow.text && !follow.accepted) {
      const ta = currentDockTextarea();
      if (ta && !ta.value.trim() && document.activeElement === ta) {
        follow.accepted = true;
        sendFollowFeedback(true);
        setTimeout(() => clearFollow(false), 0);
      }
    } else if (event.key === 'Escape' && follow.text && !follow.accepted) {
      const ta = currentDockTextarea();
      if (ta && !ta.value.trim()) {
        sendFollowFeedback(false);
        setTimeout(() => clearFollow(false), 0);
      }
    }
  }, true);

  document.addEventListener('mousedown', (event) => {
    if (!follow.text || follow.accepted) return;
    const ghost = event.target.closest && event.target.closest('.follow-ghost');
    if (!ghost) return;
    follow.accepted = true;
    sendFollowFeedback(true);
    setTimeout(() => clearFollow(false), 0);
  }, true);

  document.addEventListener('input', (event) => {
    const ta = currentDockTextarea();
    if (!ta || event.target !== ta || !follow.text || follow.accepted) return;
    if (ta.value.trim()) { sendFollowFeedback(false); clearFollow(false); }
  }, true);

  /* ---------------- B20 home task recommendations ---------------- */

  const HOME_ICONS = {
    folder: '<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 7.5a2 2 0 0 1 2-2h4l2 2h7a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2Z"/></svg>',
    spark: '<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3v4M12 17v4M3 12h4M17 12h4M5.6 5.6l2.8 2.8M15.6 15.6l2.8 2.8M18.4 5.6l-2.8 2.8M8.4 15.6l-2.8 2.8"/></svg>',
    clock: '<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="8.5"/><path d="M12 7.5V12l3 2"/></svg>',
    doc: '<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M6 3.5h8l4 4v13H6Z"/><path d="M14 3.5v4h4M9 12h6M9 15.5h6"/></svg>'
  };

  // 首页顺序：场景标签（输入框上）→ 输入框 → 模型/完全访问行（原位）→ 推荐条（居中）。
  function homeRecBoxes() {
    let tabsBox = $('#task17HomeTabs');
    if (!tabsBox) {
      tabsBox = document.createElement('div');
      tabsBox.id = 'task17HomeTabs';
      tabsBox.className = 'task17-home-tabs';
      tabsBox.hidden = true;
      const composer = $('#homeComposerWrap');
      if (composer && composer.parentNode) composer.parentNode.insertBefore(tabsBox, composer);
    }
    let listBox = $('#task17HomeRec');
    if (!listBox) {
      listBox = document.createElement('div');
      listBox.id = 'task17HomeRec';
      listBox.className = 'task17-home-rec';
      listBox.hidden = true;
      const controls = $('#homeControls');
      if (controls && controls.parentNode) controls.after(listBox);
      else if ($('#homeComposerWrap')) $('#homeComposerWrap').after(listBox);
    }
    return { tabsBox, listBox };
  }

  function hideHomeRecommendations() {
    for (const id of ['#task17HomeTabs', '#task17HomeRec']) {
      const box = $(id);
      if (box) { box.hidden = true; box.replaceChildren(); }
    }
    const home = $('#home');
    if (home) home.classList.remove('has-home-rec');
    const chips = $('#quickChips');
    if (chips) chips.style.display = '';
  }

  const HOME_SCENES = [
    ['论文写作', ['帮我把这段实验结果改写成论文结果与讨论的写法', '帮我列一篇水文地球化学论文的提纲', '帮我检查这段文字的逻辑和学术表达', '帮我把中文摘要翻译成学术英文']],
    ['数据分析', ['帮我分析这批水质数据的主要离子组成和异常值', '帮我做地下水氟含量的空间分布统计', '帮我把这张表整理成可发表的统计结果', '帮我判断这组数据适合用哪种统计检验']],
    ['科研绘图', ['帮我设计一张 Piper 三线图的绘制方案', '帮我把这组数据做成 Origin 风格的散点图', '帮我规划 ArcGIS 地下水氟分布图的图层和配色', '帮我检查这张图的坐标轴和图例是否规范']],
    ['文献调研', ['帮我调研地下水氟来源的最新研究进展', '帮我整理这几篇文献的研究方法和结论对比', '帮我找水文地球化学模拟的代表性文献', '帮我总结氟在地下水中的迁移转化机制']],
    ['代码开发', ['帮我写一个批量处理实验数据的 Python 脚本', '帮我检查这段代码的报错原因', '帮我把 Excel 数据清洗流程自动化', '帮我给这个项目补单元测试']],
    ['制作PPT', ['帮我做一份组会汇报 PPT 的提纲', '帮我把论文内容压缩成 10 页汇报', '帮我设计开题答辩的 PPT 结构', '帮我优化这页 PPT 的排版和配色']],
    ['深度研究', ['深入分析地下水氟超标的成因和证据链', '帮我设计一个验证研究假设的实验方案', '对比几种除氟方法的原理、成本和适用条件', '帮我梳理这个课题的研究空白和创新点']],
  ];
  const HOME_DEFAULT = [
    '帮我总结今天要推进的研究任务',
    '帮我把这份材料整理成结构化提纲',
    '帮我分析这批数据并给出结论',
    '帮我调研一个课题的最新进展',
  ];
  let homeScene = '';
  let homePersonal = [];

  function renderHomeRec() {
    const { tabsBox, listBox } = homeRecBoxes();
    tabsBox.replaceChildren();
    listBox.replaceChildren();
    const tabs = document.createElement('div');
    tabs.className = 'task17-rec-tabs';
    HOME_SCENES.forEach(([name]) => {
      const tab = document.createElement('button');
      tab.type = 'button';
      tab.className = 'task17-rec-tab' + (homeScene === name ? ' active' : '');
      tab.textContent = name;
      tab.onclick = () => { homeScene = homeScene === name ? '' : name; renderHomeRec(); };
      tabs.appendChild(tab);
    });
    tabsBox.appendChild(tabs);
    const list = document.createElement('div');
    list.className = 'task17-rec-list';
    let prompts;
    if (homeScene) {
      prompts = (HOME_SCENES.find(([name]) => name === homeScene) || [null, HOME_DEFAULT])[1];
    } else if (homePersonal.length) {
      prompts = homePersonal.slice(0, 4).map((item) => item.prompt);
      while (prompts.length < 4) prompts.push(HOME_DEFAULT[prompts.length]);
    } else {
      prompts = HOME_DEFAULT;
    }
    prompts.slice(0, 4).forEach((prompt) => {
      const button = document.createElement('button');
      button.type = 'button';
      button.className = 'task17-home-rec-card';
      const label = document.createElement('span');
      label.className = 'task17-rec-title';
      label.textContent = prompt;
      const arrow = document.createElement('span');
      arrow.className = 'task17-rec-arrow';
      arrow.textContent = '↗';
      button.append(label, arrow);
      button.onclick = () => {
        const ta = currentHomeTextarea();
        if (!ta) return;
        ta.value = prompt;
        ta.dispatchEvent(new Event('input', { bubbles: true }));
        if (typeof window.focusComposer === 'function') window.focusComposer(); else ta.focus();
        ta.setSelectionRange(ta.value.length, ta.value.length);
      };
      list.appendChild(button);
    });
    listBox.appendChild(list);
    tabsBox.hidden = false;
    listBox.hidden = false;
    const home = $('#home');
    if (home) home.classList.add('has-home-rec');
    // 首页推荐开着时藏起静态快捷芯片，避免两套推荐并排重复。
    const chips = $('#quickChips');
    if (chips) chips.style.display = 'none';
  }

  async function refreshHomeRecommendations() {
    clearTimeout(homeTimer);
    homeTimer = setTimeout(async () => {
      const p = prefs();
      if (!p || !p.pers_home_recommend || (window.state && window.state.view !== 'home')) { hideHomeRecommendations(); return; }
      try {
        const view = await invoke('home_recommendations');
        homePersonal = (view && view.enabled && view.items) ? view.items : [];
      } catch (error) { homePersonal = []; }
      renderHomeRec();
    }, 120);
  }

  const baseShowView = window.showView;
  if (typeof baseShowView === 'function') {
    window.showView = function (view) {
      const result = baseShowView.apply(this, arguments);
      if (view === 'home') refreshHomeRecommendations();
      else hideHomeRecommendations();
      return result;
    };
  }

  if (listen) {
    ['task-updated', 'yanban://session/changed', 'schedule-updated'].forEach((name) => {
      listen(name, () => { if (window.state && window.state.view === 'home') refreshHomeRecommendations(); }).catch(() => {});
    });
  }

  /* ---------------- B19 memory tidy report ---------------- */

  function formatReportTime(ms) {
    if (!ms) return '尚未整理';
    return new Date(ms).toLocaleString('zh-CN', { hour12: false });
  }

  async function paintMemoryTidy() {
    const modal = $('#memOverlay .mem-modal');
    if (!modal) return;
    let bar = $('#task17TidyBar', modal);
    if (!bar) {
      bar = document.createElement('div');
      bar.id = 'task17TidyBar';
      bar.className = 'task17-tidy-bar';
      const head = $('.mem-modal-head', modal);
      if (head) head.after(bar); else modal.prepend(bar);
    }
    let report = null;
    try { report = await invoke('memory_tidy_latest'); } catch (error) { report = null; }
    const statusText = !report ? '尚未整理' : (report.status === 'failed' ? '最近整理失败 · ' + formatReportTime(report.at_ms) : '最近整理 · ' + formatReportTime(report.at_ms));
    const summary = report ? report.summary : '还没有整理报告。点击「立即整理」生成第一份报告。';
    bar.innerHTML = '<div class="task17-tidy-main"><span class="task17-tidy-label">' + esc(statusText) + '</span>' +
      '<span class="task17-tidy-summary">' + esc(summary) + '</span></div>' +
      '<div class="task17-tidy-actions"><button class="wb-btn-outline btn btn-secondary" data-tidy-run>立即整理</button>' +
      '<button class="wb-btn-outline btn btn-secondary" data-tidy-view aria-expanded="false">查看报告</button></div>' +
      '<div class="task17-tidy-reports" id="task17TidyReports" hidden></div>';
    const run = $('[data-tidy-run]', bar);
    if (run) run.onclick = async () => {
      run.disabled = true;
      try {
        const result = await invoke('memory_tidy_run');
        toast(result.summary || '记忆整理完成');
        if (window.__task6 && window.__task6.reloadMemories) await window.__task6.reloadMemories();
        await paintMemoryTidy();
      } catch (error) { toast(String(error)); }
      finally { run.disabled = false; }
    };
    const view = $('[data-tidy-view]', bar);
    const panel = $('#task17TidyReports', bar);
    if (view && panel) view.onclick = async () => {
      if (!panel.hidden) { panel.hidden = true; view.setAttribute('aria-expanded', 'false'); return; }
      try {
        const rows = await invoke('memory_tidy_reports', { limit: 10 });
        panel.innerHTML = rows.length ? rows.map((row) =>
          '<div class="task17-tidy-report' + (row.status === 'failed' ? ' failed' : '') + '">' +
          '<div class="task17-tidy-report-head"><span>' + esc(formatReportTime(row.at_ms)) + '</span>' +
          '<span class="task17-tidy-report-badge">' + (row.status === 'failed' ? '失败' : '新增 ' + row.added + ' · 合并 ' + row.merged + ' · 移除 ' + row.removed) + '</span></div>' +
          '<p>' + esc(row.summary) + '</p></div>'
        ).join('') : '<div class="task17-tidy-empty">暂无整理报告</div>';
        panel.hidden = false;
        view.setAttribute('aria-expanded', 'true');
      } catch (error) { toast(String(error)); }
    };
  }

  const memOverlay = $('#memOverlay');
  if (memOverlay) {
    new MutationObserver(() => { if (memOverlay.classList.contains('open')) paintMemoryTidy(); })
      .observe(memOverlay, { attributes: true, attributeFilter: ['class'] });
    if (memOverlay.classList.contains('open')) paintMemoryTidy();
  }

  /* ---------------- boot / wrappers ---------------- */

  const baseInitPersonal = window.initPersonalUI;
  window.initPersonalUI = function (root) {
    if (typeof baseInitPersonal === 'function') baseInitPersonal(root);
    refreshLocalStatus().catch(() => {});
  };

  const baseReload = window.__task6 && window.__task6.reloadPreferences;
  if (baseReload) {
    window.__task6.reloadPreferences = async function () {
      const result = await baseReload.apply(window.__task6, arguments);
      refreshLocalStatus().catch(() => {});
      if (window.state && window.state.view === 'home') refreshHomeRecommendations();
      return result;
    };
  }

  const style = document.createElement('style');
  style.textContent = `
    .local-model-label{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
    .local-model-badge{font-size:11.5px;font-weight:500;line-height:1;color:var(--sub);background:var(--input);border-radius:6px;padding:3px 7px;white-space:nowrap}
    .local-model-badge.downloading{color:#274B73;background:#E7EEF7}
    .local-model-badge.ready{color:#0E7A55;background:#E3F5EC}
    html[data-theme="dark"] .local-model-badge.downloading{color:#9CC2EE;background:rgba(39,75,115,.35)}
    html[data-theme="dark"] .local-model-badge.ready{color:#4ADE9E;background:rgba(14,159,110,.18)}
    .local-model-progress{width:min(420px,100%);height:6px;background:var(--input);border-radius:999px;margin-top:10px;overflow:hidden}
    .local-engine-progress{height:4px;margin-top:6px;opacity:.85}
    .local-model-progress i{display:block;height:100%;background:var(--run-accent);border-radius:inherit;transition:width .25s ease}
    .local-model-row .wb-btn-dark[disabled]{opacity:.75;cursor:default}
    .local-model-row .wb-btn-dark[disabled]:active{transform:none}
    .local-model-tiers{width:fit-content;margin-top:10px}
    .local-model-tiers button[disabled]{opacity:.55;cursor:default}
    @media (prefers-reduced-motion:reduce){.local-model-progress i{transition:none}}
    @media (max-width:760px){.local-model-row{flex-wrap:wrap}.local-model-row>div:first-child{flex:1 1 100%;min-width:0}.local-model-row .wb-ctrl{flex:1 1 100%;justify-content:flex-start}}
    .task17-home-tabs{margin:38px 0 0;position:relative;z-index:3;width:100%}
    .task17-home-tabs[hidden]{display:none}
    .home.has-home-rec .composer-wrap{margin-top:14px}
    .task17-home-rec{margin:16px 0 0;position:relative;z-index:3;width:100%}
    .task17-rec-tabs{display:flex;flex-wrap:wrap;gap:8px;justify-content:center}
    .task17-rec-tab{height:32px;padding:0 14px;border:1px solid var(--border);border-radius:999px;background:var(--card);color:var(--ink);font:inherit;font-size:13px;cursor:pointer}
    .task17-rec-tab:hover{background:var(--hover)}
    .task17-rec-tab.active{background:#171717;color:#fafafa;border-color:#171717}
    .task17-rec-list{display:flex;flex-direction:column;gap:8px;width:100%;max-width:660px;margin:0 auto}
    .task17-rec-arrow{margin-left:auto;color:var(--sub);flex:0 0 auto}
    .task17-home-rec[hidden]{display:none}
    .task17-home-rec-card{display:flex;align-items:center;gap:10px;text-align:left;min-height:40px;padding:8px 14px;border-radius:999px;border:1px solid var(--border);border-radius:12px;background:var(--card);color:var(--ink);font:inherit;cursor:pointer;box-shadow:0 1px 4px rgba(0,0,0,.03);transition:background .12s ease,border-color .12s ease}
    .task17-home-rec-card:hover{background:var(--hover);border-color:var(--border-strong)}
    .task17-rec-ico{width:32px;height:32px;border-radius:9px;background:var(--pill);color:var(--icon2);display:flex;align-items:center;justify-content:center;flex:0 0 auto}
    .task17-rec-main{display:flex;flex-direction:column;align-items:flex-start;line-height:1.25;min-width:0}
    .task17-rec-title{font-size:13.5px;font-weight:500;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;max-width:100%}
    .task17-rec-sub{font-size:11.5px;color:var(--sub);margin-top:2px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;max-width:100%}
    @media (max-width:760px){.task17-home-rec{grid-template-columns:1fr}}
    .task17-tidy-bar{margin:14px 0 6px;padding:12px 14px;background:var(--input);border:1px solid var(--border);border-radius:10px;display:flex;align-items:flex-start;justify-content:space-between;gap:12px;flex-wrap:wrap}
    .task17-tidy-main{display:flex;flex-direction:column;gap:4px;min-width:220px;flex:1}
    .task17-tidy-label{font-size:13px;font-weight:600;color:var(--ink)}
    .task17-tidy-summary{font-size:12px;line-height:1.55;color:var(--sub)}
    .task17-tidy-actions{display:flex;gap:8px;flex-wrap:wrap}
    .task17-tidy-reports{flex:1 1 100%;border-top:1px solid var(--border);margin-top:4px;padding-top:8px;display:flex;flex-direction:column;gap:8px;max-height:220px;overflow:auto}
    .task17-tidy-reports[hidden]{display:none}
    .task17-tidy-report{padding:8px 10px;background:var(--card);border:1px solid var(--border);border-radius:8px}
    .task17-tidy-report.failed{border-color:rgba(179,38,30,.35)}
    .task17-tidy-report-head{display:flex;justify-content:space-between;gap:10px;font-size:12px;color:var(--sub)}
    .task17-tidy-report-badge{color:var(--ink);font-weight:500}
    .task17-tidy-report p{margin:5px 0 0;font-size:12.5px;line-height:1.55;color:var(--sub)}
    .task17-tidy-empty{font-size:12.5px;color:var(--sub);padding:4px 0}
    .task17-context-notice{margin:8px 0;padding:8px 12px;border:1px solid #E8C9A6;border-radius:9px;background:#FFF7EA;color:#7A4A12;font-size:12.5px;line-height:1.55}
    html[data-theme="dark"] .task17-context-notice{border-color:rgba(230,168,86,.4);background:rgba(122,74,18,.22);color:#F2D5AE}
    .task17-confirm-overlay{position:fixed;inset:0;z-index:140;background:rgba(8,18,36,.46);display:none;align-items:center;justify-content:center;padding:20px}
    .task17-confirm-overlay.open{display:flex}
    .task17-confirm-card{width:min(400px,100%);background:var(--card);color:var(--ink);border:1px solid var(--border);border-radius:16px;box-shadow:0 24px 64px rgba(0,0,0,.3);padding:22px}
    .task17-confirm-card h3{margin:0 0 8px;font-size:16px}
    .task17-confirm-card p{margin:0;color:var(--sub);font-size:13px;line-height:1.65}
    .task17-confirm-actions{display:flex;justify-content:flex-end;gap:10px;margin-top:18px}
    .task17-confirm-actions .sm-btn{min-width:76px}
  `;
  document.head.appendChild(style);

  (async () => {
    try {
      await refreshLocalStatus();
      if (window.state && window.state.view === 'home') refreshHomeRecommendations();
      paintMemoryTidy();
    } catch (error) { /* status surfaces in its own row */ }
  })();

  window.__task17 = {
    localStatus: () => localStatus,
    refreshLocalStatus,
    startEngineDownload,
    cancelEngineDownload,
    refreshHomeRecommendations,
    paintMemoryTidy,
    scheduleFollow,
    followState: () => ({ taskId: follow.taskId, text: follow.text, accepted: follow.accepted })
  };
})();
