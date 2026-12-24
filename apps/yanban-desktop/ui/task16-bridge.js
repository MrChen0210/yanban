// Task 16 front-end bridge: B01–B11, B33, B34.
// Rust owns every effect and persistent state; this layer only reflects the
// backend's real results and never invents "success" states.
(() => {
  'use strict';
  const tauri = window.__TAURI__;
  if (!tauri || !tauri.core) return;
  const invoke = (cmd, args) => tauri.core.invoke(cmd, args);
  const $ = (selector, root) => (root || document).querySelector(selector);
  const $$ = (selector, root) => Array.from((root || document).querySelectorAll(selector));
  const toast = (message) => { if (typeof window.toast === 'function') window.toast(String(message)); };

  const prefs = () => (window.__task6 && window.__task6.prefs ? window.__task6.prefs() : null);
  let systemDark = null;
  let currentFileStatus = null;
  let recommendationTimer = null;
  let recommendationShown = false;
  let lastRecommendationKey = '';
  const cleanups = [];

  /* ---------------- B01: settings/menu/dialog English UI ---------------- */

  const EN = {
    '设置': 'Settings', '关闭设置': 'Close settings', '搜索设置项': 'Search settings',
    '设置组': 'Settings', '功能': 'Features', '数据与安全': 'Data & security',
    '通用': 'General', '个人主页': 'Profile', '外观': 'Appearance', '个性化': 'Personalization',
    '记忆与进化': 'Memory & Evolution', '智能体': 'Agents', '模型': 'Models', '助理': 'Assistants',
    '浏览器': 'Browser', '设备连接': 'Devices', '对话流': 'Conversation flow', '数据管理': 'Data management',
    '关于': 'About', '获取帮助': 'Help', '设置（占位）': 'Settings', '设置菜单': 'Settings menu',
    '常规': 'General', '权限': 'Permissions', '通知': 'Notifications',
    '语言': 'Language', '界面主题': 'Appearance theme', '选择应用程序的显示主题。': 'Choose how Yanban looks.',
    '字体大小': 'Font size', '第 5、6 档仅适用于对话区域。': 'Levels 5 and 6 only enlarge the conversation area.',
    '链接打开方式': 'Link opening', '设置研伴对话中链接的默认打开策略。': 'Choose how links in conversations open.',
    '将研伴设为文件默认打开方式': 'Set Yanban as the default app for files',
    '已设置 1 类': '1 file type', '全部文件类型': 'All file types', '未设置': 'Not set',
    '关闭按钮行为': 'Close button behavior', '每次询问': 'Ask every time', '最小化到托盘': 'Minimize to tray', '直接关闭': 'Quit directly',
    '允许锁屏运行': 'Keep running when locked', '运行时防止系统休眠': 'Prevent sleep while running',
    '开机自动启动': 'Start with Windows', '网络代理': 'Network proxy', '自动安装可信技能': 'Auto-install trusted skills',
    '技能自动更新': 'Auto-update skills', '套件自动更新': 'Auto-update kits', '专家与技能推荐': 'Expert and skill suggestions',
    '桌面通知': 'Desktop notifications', '提示音': 'Notification sound', '定时任务产物通知': 'Scheduled task notifications',
    '前往系统设置': 'Open system settings', '试听': 'Preview',
    '简体中文': 'Simplified Chinese', 'English': 'English', '浅色': 'Light', '深色': 'Dark', '跟随系统': 'Follow system',
    '智能打开': 'Smart', '浏览器打开': 'Browser', '应用内打开': 'In-app', '关闭': 'Off', '启用': 'On', '允许': 'Allow',
    '直接连接': 'Direct', '系统代理': 'System proxy', '手动代理': 'Manual proxy', '清脆': 'Crisp', '柔和': 'Soft', '铃声': 'Bell',
    '小': 'Small', '默认': 'Default', '大': 'Large', '已保存到本机 · 重启后保持': 'Saved locally · persists after restart',
    '字体大小已保存': 'Font size saved', '请填写代理地址后点「保存代理地址」，校验通过才会生效': 'Enter the proxy address, then click Save proxy address',
    '代理地址已保存并应用': 'Proxy address saved and applied', '保存代理地址': 'Save proxy address',
    '保存关闭偏好失败，已恢复原设置': 'Failed to save close preference; the previous setting was restored',
    '数据管理': 'Data management', '清除对话历史': 'Clear conversation history', '删除全部对话历史': 'Delete all conversation history',
    '清除': 'Clear', '归档任务': 'Archived tasks', '暂无归档任务': 'No archived tasks', '恢复': 'Restore', '删除': 'Delete',
    '数据迁移': 'Data migration', '导出数据': 'Export data', '导入数据': 'Import data',
    '将设置、个性化与记忆等数据导出为文件，可迁移到另一台电脑。': 'Export settings, personalization, memories and more as a file.',
    '从导出的文件恢复数据，导入后将覆盖当前设置。': 'Restore data from an exported file; imports overwrite current settings.',
    '在首页根据你的使用习惯，推荐可以一键开始的任务。': 'Suggest one-click tasks under the home input based on your usage.',
    '任务完成后，结合对话上下文预测你接下来想问什么，以灰字显示在输入框中，按 Tab 即可采纳，Esc 取消。': 'After a reply, predict the next request from the conversation, show it as ghost text, press Tab to accept or Esc to dismiss.',
    '本地预测模型': 'Local prediction model', '未下载': 'Not downloaded', '下载中': 'Downloading', '校验中': 'Verifying',
    '已就绪': 'Ready', '下载失败': 'Download failed', '下载模型': 'Download model', '删除模型': 'Delete model',
    '重新下载': 'Retry download', '继续下载': 'Resume download', '已下载 · 引擎未就绪': 'Downloaded · engine missing',
    '立即整理': 'Tidy now', '查看报告': 'View reports', '尚未整理': 'Not tidied yet',
    '备份数据': 'Back up data', '清空全部数据': 'Clear all data', '取消': 'Cancel', '确定': 'OK', '保存': 'Save',
    '隐私脱敏': 'Privacy redaction', '发送前脱敏': 'Pre-send redaction', '已强制开启': 'Always on',
    '关闭主窗口时如何处理：每次询问、最小化到托盘后台继续，或直接退出研伴。': 'Choose whether closing asks, minimizes to the tray, or quits Yanban.',
    '选择锁屏后的运行方式，保障远程控制与后台 Agent 任务持续执行。': 'Choose how Yanban runs while the screen is locked so background tasks and remote control keep working.',
    '在研伴运行任务时，让电脑保持唤醒状态。': 'Keep the computer awake while Yanban is running a task.',
    '开启后研伴会在你登录电脑后自动启动。': 'Start Yanban automatically after you sign in to Windows.',
    '网络异常时可切换连接方式；手动代理填写地址后保存，保存前会校验地址格式，修改后立即生效。': 'Switch connection modes if the network fails. A manual proxy is validated before saving and applies immediately.',
    '安全检测通过后自动安装，高风险项始终要求手动确认。': 'Install automatically after a clean security scan; high-risk skills always require manual confirmation.',
    '开启后将自动更新已安装的技能为最新版本，不会更新你在研伴中编辑过的技能': 'Automatically update installed skills, while leaving locally edited skills untouched.',
    '开启后将自动更新已安装的套件为最新版本。': 'Automatically update installed kits to the latest version.',
    '每次启动新任务时，为你推荐适合完成任务的专家与技能。': 'Suggest experts and skills that fit each new task.',
    '新手引导': 'Onboarding', '重新运行引导': 'Rerun onboarding',
    '重新运行「登录 → 助理 → 模型」引导流程；已保存的数据不会删除。': 'Rerun the sign-in → assistant → model onboarding. Saved data is kept.',
    '任务完成或有新消息时，将会通过系统弹窗提醒你。': 'Show a Windows notification when a task finishes or a new message arrives.',
    '任务运行完成时播放的提示音。': 'Sound played when a task finishes.',
    '定时任务的产物生成后，将会通过系统弹窗提醒你。': 'Show a Windows notification when a scheduled task produces output.',
    '设置研伴对话中链接的默认打开策略。': 'Choose how links in conversations open.',
    '第 5、6 档仅适用于对话区域。': 'Levels 5 and 6 only enlarge the conversation area.',
    '选择应用程序的显示主题。': 'Choose how Yanban looks.',
    '每次启动新任务时，为你推荐适合完成任务的专家与技能。': 'Suggest experts and skills that fit each new task.',
    '前往系统设置': 'Open system settings',
    '重新运行「登录 → 助理 → 模型」引导流程；已保存的数据不会删除。': 'Rerun the sign-in → assistant → model onboarding. Saved data is kept.'
  };
  Object.assign(EN, {
    '新建': 'New', '项目': 'Projects', '知识库': 'Knowledge', '插件': 'Plugins', '最近使用': 'Recent',
    '查看全部': 'View all', '搜索': 'Search', '还没有对话': 'No conversations yet',
    '今天，想一起完成什么？': 'What would you like to accomplish today?',
    '模型用量': 'Model usage', '发现新版本': 'Update available',
    '个人资料': 'Profile', '照片': 'Photo', '昵称': 'Nickname', '电子邮件': 'Email', '绑定的账号': 'Linked accounts',
    '手机号': 'Phone number', '微信': 'WeChat', '更换照片': 'Change photo', '登录 / 注册': 'Sign in / Register',
    '登录后可修改': 'Sign in to edit', '登录后管理': 'Manage after signing in', '主题': 'Theme', '强调色': 'Accent color',
    '浅色、深色，或跟随系统外观。': 'Light, dark, or follow the system appearance.',
    '用于运行状态、标记等强调位置。': 'Used for running states, marks and other accent positions.',
    '基础设置': 'Basic settings', '回复风格': 'Reply style', '首页任务推荐': 'Home task suggestions',
    '对话后续推荐': 'Follow-up suggestions', '给研伴的指令': 'Instructions for Yanban', '人设设定': 'Persona',
    '长期记忆': 'Long-term memory', '研伴对你的称呼': 'What Yanban calls you', '研伴的名字': 'Yanban name',
    '选择研伴回复的默认语气。': 'Choose the default reply tone.', '简洁': 'Concise', '详细': 'Detailed', '活泼': 'Lively', '严谨': 'Rigorous',
    '在首页输入框下方展示任务示例，帮助你快速开始。': 'Show task examples under the home input to help you start.',
    '结合对话上下文，在回复的内容下方推荐可继续执行的任务。': 'Suggest follow-up tasks below a reply using the conversation context.',
    '写下你希望研伴一直遵守的要求，之后每次对话和任务都会默认生效。': 'Write requirements Yanban should always follow in every conversation and task.',
    '设定研伴的身份、性格与表达风格，对所有回复生效。': 'Set Yanban\'s identity, personality and tone for all replies.',
    '跨会话保存的重要信息与结论，可随时查看和修改。': 'Important information and conclusions saved across sessions; view and edit anytime.',
    '云端记忆': 'Cloud memory', '本地记忆与技能': 'Local memory and skills', '对话自动入库': 'Auto-ingest conversations',
    '记住对话中的重要信息，让后续回答更贴合你。': 'Remember important information from conversations so later answers fit you better.',
    '记录有长期价值的项目成果和约定，支持用户级和项目级。': 'Record long-term project results and agreements at user or project level.',
    '从新对话抽取明确的长期偏好、决定与项目事实；冲突会标为待确认，不静默覆盖。': 'Extract clear long-term preferences, decisions and project facts; conflicts are marked for confirmation instead of silently overwritten.',
    '管理记忆': 'Manage memory', '脱敏记录': 'Redaction log', '暂无脱敏记录': 'No redaction records yet',
    '发生脱敏后，这里只显示类型、数量和时间，不显示原文。': 'After redaction, only type, count and time appear here; originals are never shown.',
    '智能体团队管理': 'Agent team management', '经济模式': 'Economy mode', 'Agent全应用搜索': 'Agent-wide search',
    '电脑应用操控': 'Computer control', '电脑操控': 'Computer control', '禁止研伴操作的应用': 'Apps Yanban may not control',
    '添加应用': 'Add app', '尚未添加应用': 'No apps added', '执行层会强制拒绝列表内应用的操控请求。': 'The execution layer rejects control requests for listed apps.',
    '开启后，复杂任务会自动拆给多个智能体协作完成。专家团任务不受此设置影响。（自动编排依赖 6.1，本任务仅保存开关）': 'When enabled, complex tasks are split among multiple agents. Expert-team tasks are unaffected.',
    '开启后在模型选择时优先低价通道，并把默认模型切到实际可用的低价模型。': 'Prefer low-cost channels and switch the default model to an actually available low-cost model.',
    '统一搜索本地知识库、资料库与已连接连接器（如腾讯文档）的资料内容，汇总相关信息并标注来源。 了解更多': 'Search local knowledge, library and connected sources (such as Tencent Docs), summarize results and cite sources. Learn more',
    '安装成功后，研伴可使用电脑操控能力，你可以随时停止。使用过程中可能会截屏或读取窗口内容，相关权限可在系统设置中收回。': 'After installation Yanban can control the computer; you can stop at any time. Screenshots or window contents may be captured; permissions can be revoked in system settings.',
    '电脑操控插件未接入 · 待接入（本任务提供禁止列表强制拦截层，不伪装已安装版本）': 'Computer-control plugin not integrated yet (only the blocklist enforcement layer is active; no fake installed version).',
    '模型': 'Models', '添加提供方': 'Add provider', '自定义供应商': 'Custom providers', '自选提供方': 'Choose a provider',
    '尚未添加自定义供应商': 'No custom providers yet', '刚刚检查': 'Just checked', '当前版本': 'Current version',
    '通过 GitHub 官方通道检查是否有新版本。': 'Check for a new version via the official GitHub channel.',
    '构建时注入的真实版本号，不写死。': 'Real version injected at build time, never hard-coded.',
    '检查更新': 'Check for updates', '版本 1.1.0 · stable 通道': 'Version 1.1.0 · stable channel',
    '助手': 'Assistants', '助理': 'Assistants', '配对总控': 'Pairing control',
    '让主力 AI 助理接入研伴，获得全部接口权限，帮你完成对话与任务。': 'Connect primary AI assistants to Yanban with full API permissions.',
    '生成配对码': 'Generate pairing code', '重新生成配对码': 'Regenerate pairing code', '已连接的助理': 'Connected assistants',
    '尚未配对任何助理，连接后可管理接口权限。': 'No assistant paired yet; API permissions are manageable after connecting.',
    '接口权限': 'API permissions', '已连接的助理可调用的接口范围，可随时关闭。': 'API scope available to connected assistants; can be disabled anytime.',
    '查看状态和任务': 'View status and tasks', '新建派发任务': 'Create dispatched task', '选择智能体和模型': 'Select agents and models',
    '调用专家、技能与连接器': 'Use experts, skills and connectors', '读写资料库': 'Read/write library', '设定时任务': 'Set scheduled tasks',
    '连接后，助理可作为总控调度研伴的智能体、专家、技能与连接器。': 'After connecting, the assistant can orchestrate Yanban\'s agents, experts, skills and connectors.',
    '自定义助理（MCP）': 'Custom assistant (MCP)', '小豆': 'Xiaodou', '登录状态': 'Sign-in status', '未登录': 'Not signed in',
    '未登录：本地功能可用，云端数据不可见': 'Not signed in: local features work, cloud data is hidden.',
    '浏览器': 'Browser', '浏览器插件': 'Browser plugin', '安装': 'Install', '安装遇到问题？': 'Installation help?',
    '安装后即可操作内置浏览器；操作 Chrome、Edge 等外部浏览器需再装对应扩展程序': 'Control the built-in browser after installing; Chrome, Edge and other external browsers need their own extension.',
    '连接外部浏览器': 'Connect external browsers', '打开': 'Open', '安装此扩展程序，连接到 Chrome 浏览器（仅心跳到达后显示已连接）': 'Install this extension to connect Chrome (connected only after heartbeat arrives).',
    '安装此扩展程序，连接到 Edge 浏览器（仅心跳到达后显示已连接）': 'Install this extension to connect Edge (connected only after heartbeat arrives).',
    '安装此扩展程序，连接到 QQ 浏览器（仅心跳到达后显示已连接）': 'Install this extension to connect QQ Browser (connected only after heartbeat arrives).',
    '设备连接': 'Devices', '允许移动设备远程连接': 'Allow mobile devices to connect remotely', '远程控制': 'Remote control',
    '安装插件后，可在手机上实时查看并操控这台电脑，可随时断开': 'After installing the plugin, view and control this computer from your phone; disconnect anytime.',
    '远程控制插件 (研伴 Remote)V1.1.0.98': 'Remote-control plugin (Yanban Remote) v1.1.0.98', '添加设备': 'Add device',
    '扫码或输入配对码，连接手机与服务器。': 'Scan or enter the pairing code to connect a phone or server.', '已连接设备': 'Connected devices',
    '当前设备': 'This device', '同账号移动设备连接后，可同步查看任务、会话与产物': 'Mobile devices signed in to the same account can view tasks, conversations and outputs.',
    '在手机或服务器上输入此配对码完成连接 · 180 秒后失效': 'Enter this pairing code on the phone or server · expires in 180 seconds',
    '对话流': 'Conversation flow', '欢迎语': 'Welcome message', '显示文件修改过程': 'Show file-change process',
    '队列发送方式': 'Queue send mode', '对话过程展示方式': 'Process display', '排队': 'Queue',
    '当对话加载较慢时，用一句问候陪你等待。': 'Show a greeting while a slow conversation loads.',
    '开启后，研伴会逐步展示每次文件改动的过程与结果。': 'Show each file change and its result step by step.',
    '队列消息在 Agent 执行期间的发送方式可设置为默认排队或立即发送。': 'Choose whether messages sent while an Agent runs are queued or injected immediately.',
    '可设置对话流在运行过程中工具的展示方式': 'Choose how tool calls are shown while a conversation runs.',
    '关于': 'About', '获取帮助': 'Help', '帮助与支持': 'Help and support', '帮助中心': 'Help center',
    '打开帮助中心': 'Open help center', '打开随安装包打包的离线帮助页，覆盖主要功能入口。': 'Open the offline help page bundled with the installer.',
    '帮助中心为本地打包文档，断网也可查看。遇到问题时先生成诊断包，再通过反馈渠道发送给支持团队。': 'The help center is bundled locally and works offline. Generate diagnostics before contacting support.',
    '生成诊断包': 'Generate diagnostics', '生成诊断包（日志脱敏 + 版本 + 系统信息）并打开反馈渠道，由你确认后发送。': 'Generate a redacted diagnostics bundle (logs, version, system info) and open the feedback channel for you to send.',
    '诊断包只在本机生成，不会自动上传；打开反馈页后由你确认发送。': 'Diagnostics are generated locally and never uploaded automatically.',
    '联系支持': 'Contact support', '编辑': 'Edit', '更换手机号需要登录后输入账号密码二次验证。': 'Changing the phone number requires signing in and entering the password for verification.',
    '邮箱保存在云端；点击发送验证邮件，验证链接生效后才更新。': 'Email is stored in the cloud; it changes only after the verification link is used.',
    '发送验证邮件': 'Send verification email', '解绑微信前必须先设置账号密码，避免无法登录。': 'Set an account password before unlinking WeChat to avoid losing access.',
    '本地即时生效，登录后同步云端（冲突以云端较新者为准并提示）。': 'Applies locally now; syncs to the cloud after sign-in (the newer cloud value wins with a prompt).',
    '同步字段仅限记忆内容/来源/层级/项目/时间；密码、令牌与密钥永不同步。': 'Only memory content/source/level/project/time sync; passwords, tokens and keys never sync.',
    '登录后同步': 'Sync after sign-in', '立即同步': 'Sync now', '无待确认冲突': 'No pending conflicts',
    '本机 SQLite 记忆库与当前账号的云端记忆；可直接导入、编辑、删除，冲突条目在弹窗内标「待确认」。': 'Local SQLite memory and the current account\'s cloud memory; import, edit and delete directly; conflicts are marked for confirmation.',
    '选图后自动裁剪为方图并保存到本机；登录后同步云端。': 'The image is cropped to a square and saved locally; it syncs after sign-in.',
    '用于账号密码登录；微信自动创建的账号可在此设置密码。': 'Used for password sign-in; WeChat-created accounts can set a password here.',
    '数据迁移': 'Data migration', '备份数据（原始格式）': 'Back up data (raw format)',
    '删除全部对话、项目与本地记忆；设置、备份与审计日志写在本地。': 'Delete all conversations, projects and local memories; settings, backups and audit logs stay local.',
    '删除全部对话历史；清除前自动备份到 backups 目录，项目、设置、记忆与知识库保留。': 'Delete all conversation history; a backup is written to backups first, while projects, settings, memories and knowledge stay.',
    '将 SQLite、设置与全部对话导出为 zip，可解压审计。': 'Export SQLite, settings and all conversations to an auditable zip.',
    '将设置、个性化、记忆、项目、会话、技能与知识库导出为 zip，可迁移到另一台电脑。': 'Export settings, personalization, memories, projects, conversations, skills and knowledge as a zip.',
    '从导出的 zip 恢复数据；导入先校验、预览覆盖项并自动备份当前数据。': 'Restore from an exported zip; imports validate, preview overwritten items and back up current data first.',
    '所有出站模型请求强制在本机识别并替换密钥、密码、手机号、邮箱、身份证号、银行卡号；原文不出本机，没有关闭开关。': 'All outbound model requests are scanned locally and secrets, passwords, phone numbers, emails, IDs and bank cards are replaced; originals never leave this machine.',
    '前往系统设置': 'Open system settings', '试听': 'Preview', '自动安装可信技能': 'Auto-install trusted skills',
    'Chrome · 研伴扩展程序': 'Chrome · Yanban extension', 'Edge · 研伴扩展程序': 'Edge · Yanban extension', 'QQ · 研伴扩展程序': 'QQ · Yanban extension',
    '恢复上次标签': 'Restore last tabs', '未连接': 'Not connected', '连接': 'Connect', '账号': 'Account',
    '正在探测本机 CLI…': 'Detecting local CLIs…',
    '重启研伴后恢复上次打开的浏览器标签页（默认开启）。': 'Restore the browser tabs from the last session after restart (on by default).',
    '统一搜索本地知识库、资料库与已连接连接器（如腾讯文档）的资料内容，汇总相关信息并标注来源。 了解更多': 'Search local knowledge, library and connected sources (such as Tencent Docs), summarize results and cite sources. Learn more',
    '对话、项目、插件、定时任务、资料库、设置、托盘与更新说明。': 'Conversations, projects, plugins, schedules, library, settings, tray and update notes.',
    '远程控制插件 (研伴 Remote)V1.1.0.98': 'Remote-control plugin (Yanban Remote) v1.1.0.98',
    '前往系统设置': 'Open system settings', '试听': 'Preview', '自动安装可信技能': 'Auto-install trusted skills',
    '技能自动更新': 'Auto-update skills', '套件自动更新': 'Auto-update kits', '专家与技能推荐': 'Expert and skill suggestions',
    '桌面通知': 'Desktop notifications', '提示音': 'Notification sound', '定时任务产物通知': 'Scheduled task notifications',
    '网络代理': 'Network proxy', '开机自动启动': 'Start with Windows', '运行时防止系统休眠': 'Prevent sleep while running',
    '允许锁屏运行': 'Keep running when locked', '关闭按钮行为': 'Close button behavior', '界面主题': 'Appearance theme',
    '字体大小': 'Font size', '链接打开方式': 'Link opening', '语言': 'Language', '常规': 'General', '权限': 'Permissions', '通知': 'Notifications',
    '关闭': 'Off', '开启': 'On', '直接连接': 'Direct', '系统代理': 'System proxy', '手动代理': 'Manual proxy', '浅色': 'Light', '深色': 'Dark',
    '跟随系统': 'Follow system', '每次询问': 'Ask every time', '最小化到托盘': 'Minimize to tray', '直接关闭': 'Quit directly',
    '智能打开': 'Smart', '浏览器打开': 'Browser', '应用内打开': 'In-app', '全部文件类型': 'All file types', '未设置': 'Not set',
    '清除': 'Clear', '清除对话历史': 'Clear conversation history', '数据管理': 'Data management', '归档任务': 'Archived tasks',
    '暂无归档任务': 'No archived tasks', '恢复': 'Restore', '删除': 'Delete', '高级': 'Advanced', '导出数据': 'Export data',
    '导入数据': 'Import data', '清空全部数据': 'Clear all data', '清空数据': 'Clear data', '隐私脱敏': 'Privacy redaction',
    '发送前脱敏': 'Pre-send redaction', '已强制开启': 'Always on', '新手引导': 'Onboarding', '重新运行引导': 'Rerun onboarding',
    '引导': 'Onboarding', '默认': 'Default', '大': 'Large', '小': 'Small', '清脆': 'Crisp', '柔和': 'Soft', '铃声': 'Bell'
  });

  const ATTRS = ['placeholder', 'title', 'aria-label'];
  const originalText = new WeakMap();
  const originalAttrs = new WeakMap();

  function translateString(source) {
    const text = source.trim();
    if (!text) return source;
    if (EN[text]) return source.replace(text, EN[text]);
    return source;
  }

  function translateRoot(root) {
    if (!root) return;
    const p = prefs();
    if (!p || p.language !== 'en') return;
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT, {
      acceptNode(node) {
        const parent = node.parentElement;
        if (!parent) return NodeFilter.FILTER_REJECT;
        if (['SCRIPT', 'STYLE', 'TEXTAREA', 'INPUT'].includes(parent.tagName)) return NodeFilter.FILTER_REJECT;
        if (parent.closest('[contenteditable="true"]')) return NodeFilter.FILTER_REJECT;
        return NodeFilter.FILTER_ACCEPT;
      }
    });
    const nodes = [];
    while (walker.nextNode()) nodes.push(walker.currentNode);
    for (const node of nodes) {
      if (!originalText.has(node)) originalText.set(node, node.nodeValue);
      const original = originalText.get(node);
      const translated = translateString(original);
      if (node.nodeValue !== translated) node.nodeValue = translated;
    }
    for (const element of [root, ...root.querySelectorAll('*')]) {
      for (const attr of ATTRS) {
        if (!element.hasAttribute(attr)) continue;
        let map = originalAttrs.get(element);
        if (!map) { map = {}; originalAttrs.set(element, map); }
        if (!(attr in map)) map[attr] = element.getAttribute(attr);
        element.setAttribute(attr, translateString(map[attr]));
      }
    }
  }

  function restoreRoot(root) {
    if (!root) return;
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT, null);
    while (walker.nextNode()) {
      const node = walker.currentNode;
      if (originalText.has(node) && node.nodeValue !== originalText.get(node)) node.nodeValue = originalText.get(node);
    }
    for (const element of [root, ...root.querySelectorAll('*')]) {
      const map = originalAttrs.get(element);
      if (!map) continue;
      for (const [attr, value] of Object.entries(map)) element.setAttribute(attr, value);
    }
  }

  const i18nRoots = () => ['#settingsOverlay', '#settingsMenu', '#nav', '#composer-menu', '#task-menu', '#task-submenu', '#recent-popup',
    '#confirmOverlay', '#projOverlay', '#memOverlay', '#loginOverlay', '#setupOverlay', '#asstGuideOverlay', '#provOverlay', '.settings-overlay',
    '#recentHead', '#viewAll', '#sideSearchInput', '.side-search', '.greeting']
    .flatMap((selector) => $$(selector));

  function applyLanguage() {
    const p = prefs();
    const roots = i18nRoots();
    if (p && p.language === 'en') roots.forEach(translateRoot);
    else roots.forEach(restoreRoot);
  }

  const languageObserver = new MutationObserver(() => applyLanguage());
  // Observe only settings and overlay regions, never the conversation body.
  ['#settingsOverlay', '#settingsMenu', '#nav', '#confirmOverlay', '#projOverlay', '#memOverlay', '#loginOverlay', '#setupOverlay', '#asstGuideOverlay'].forEach((selector) => {
    const node = $(selector);
    if (node) languageObserver.observe(node, { childList: true, subtree: true, characterData: true });
  });

  /* ---------------- B02/B03: visual preferences ---------------- */

  const ACCENTS = { dai: '#274B73', lake: '#2F7FE0', pine: '#12805C', crimson: '#B3261E', amber: '#D97706', violet: '#7C5CBF' };

  function applyVisuals() {
    const p = prefs();
    if (!p) return;
    const step = Math.max(1, Math.min(6, Number(p.font_scale) || 2));
    const uiScale = [0.94, 1, 1.035, 1.07][Math.min(step, 4) - 1];
    document.documentElement.dataset.fontStep = String(step);
    document.documentElement.style.setProperty('--font-scale', String(uiScale));
    document.body.style.zoom = String(uiScale);
    const chatScale = step === 5 ? 1.15 : step === 6 ? 1.21 : uiScale;
    document.documentElement.style.setProperty('--yanban-chat-scale', String(chatScale));
    const accent = ACCENTS[p.accent] || ACCENTS.dai;
    document.documentElement.style.setProperty('--accent', accent);
    document.documentElement.style.setProperty('--run-accent', accent);
    applyThemePrecise();
  }

  function applyThemePrecise() {
    const p = prefs();
    if (!p) return;
    const dark = p.appearance === 'dark' || (p.appearance === 'system' && (systemDark !== null ? systemDark : (window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches)));
    document.documentElement.dataset.theme = dark ? 'dark' : 'light';
    document.documentElement.style.colorScheme = dark ? 'dark' : 'light';
  }

  // Keep the prototype's global hook working even when system mode is driven by
  // the Rust registry watcher rather than matchMedia.
  const originalApplyTheme = window.applyTheme;
  window.applyTheme = function () {
    if (prefs()) applyThemePrecise();
    else if (typeof originalApplyTheme === 'function') originalApplyTheme();
  };

  tauri.event.listen('yanban://theme/changed', (event) => {
    const payload = event && event.payload;
    if (!payload) return;
    systemDark = !!payload.dark;
    applyThemePrecise();
  }).catch(() => {});

  tauri.event.listen('yanban://system/lock-changed', (event) => {
    const p = prefs();
    if (!p) return;
    const locked = !!(event && event.payload && event.payload.locked);
    document.documentElement.dataset.sessionLocked = locked ? '1' : '0';
if (locked && p.lock_run === 'off') {
      $$('.task-badge[data-state="running"]').forEach((badge) => {
        if (!badge.dataset.lockOriginal) badge.dataset.lockOriginal = badge.textContent;
        badge.dataset.lockPaused = '1';
        badge.textContent = p.language === 'en' ? 'Paused · locked' : '已暂停·锁屏';
        badge.title = p.language === 'en' ? 'Paused · screen locked' : '已暂停·锁屏';
      });
    } else {
      $$('.task-badge[data-lock-paused="1"]').forEach((badge) => {
        delete badge.dataset.lockPaused;
        if (badge.dataset.lockOriginal) { badge.textContent = badge.dataset.lockOriginal; delete badge.dataset.lockOriginal; }
        badge.removeAttribute('title');
      });
    }
  }).catch(() => {});

  /* ---------------- B04: link opening ---------------- */

  async function openPanelForUrl(url) {
    try {
      if (window.__yanbanBrowserPanel && window.__yanbanBrowserPanel.open) {
        await window.__yanbanBrowserPanel.open();
        window.__yanbanBrowserPanel.navigate(url);
      } else {
        await invoke('link_open_browser', { url });
      }
    } catch (error) { toast(String(error)); }
  }

  async function handleLink(url, event) {
    let decision;
    try { decision = await invoke('link_open', { url }); }
    catch (error) { toast(String(error)); return; }
    if (decision.action === 'browser') return;
    if (decision.action === 'inapp') { await openPanelForUrl(decision.url); return; }
    if (decision.action === 'ask') {
      const rect = event && event.target && event.target.getBoundingClientRect ? event.target.getBoundingClientRect() : null;
      const choice = window.__yanbanLinkAskMenu
        ? await window.__yanbanLinkAskMenu(decision.url, rect)
        : ((typeof window.showModal === 'function' ? await window.showModal({ title: '打开链接', text: '选择用系统浏览器打开，取消则在内置浏览器面板打开。', okText: '系统浏览器' }) : true) ? 'system' : 'inapp');
      if (choice === 'system') await invoke('link_open_browser', { url: decision.url }).catch((error) => toast(String(error)));
      else if (choice !== 'cancel') await openPanelForUrl(decision.url);
    }
  }

  document.addEventListener('click', (event) => {
    const link = event.target.closest && event.target.closest('#chat a[href], .message-body a[href]');
    if (!link) return;
    if (!/^(https?:|file:|mailto:|javascript:|data:)/i.test(link.getAttribute('href') || '')) return;
    event.preventDefault();
    event.stopImmediatePropagation();
    handleLink(link.href, event);
  }, true);

  /* ---------------- B05: file association ---------------- */

  async function refreshFileAssociation() {
    try {
      currentFileStatus = await invoke('file_assoc_status');
      if (typeof wbGeneral !== 'undefined') {
        const p = prefs();
        const stored = p && p.file_open;
        if (!stored || stored === 'one_type' && currentFileStatus.registered_count !== 1) {
          wbGeneral.file = currentFileStatus.registered_count === 0 ? '未设置'
            : currentFileStatus.registered_count >= currentFileStatus.supported.length ? '全部文件类型'
              : '已设置 1 类';
        }
      }
      return currentFileStatus;
    } catch (error) {
      toast(String(error));
      return null;
    }
  }

  window.__task16SetFileAssociation = setFileAssociation;
  async function setFileAssociation(displayValue) {
    const scope = displayValue === '全部文件类型' ? 'all' : displayValue === '未设置' ? 'none' : 'one_type';
    try {
const status = await invoke('file_assoc_set', { scope });
      currentFileStatus = status;
      const label = status.registered_count === 0 ? '未设置' : status.registered_count >= status.supported.length ? '全部文件类型' : '已设置 ' + status.registered_count + ' 类';
      if (typeof wbGeneral !== 'undefined') wbGeneral.file = label;
      const selected = $(`#settingsMain .wb-opt[data-wb-key="file"][data-wb-val="${displayValue}"]`);
      $$('#settingsMain .wb-opt[data-wb-key="file"]').forEach((node) => node.classList.toggle('sel', node === selected));
      toast(status.conflicts.length ? '文件关联已写入；部分类型已被其他程序占用：' + status.conflicts.join('；') : '文件默认打开方式已更新');
    } catch (error) { toast(String(error)); }
  }

// The generic settings layer routes the file-association row through
  // `window.__task16SetFileAssociation` (real HKCU registration + status).

  /* ---------------- B11: notification + recommendation + startup files ---------------- */

  tauri.event.listen('yanban://notification/action', (event) => {
    const taskId = event && event.payload && event.payload.task_id;
    if (!taskId) return;
    const row = document.querySelector('.recent-row[data-id="' + Number(taskId) + '"] .task-item');
    if (row) row.click();
    else if (window.openRecent) window.openRecent('');
  }).catch(() => {});

  tauri.event.listen('yanban://file/open', (event) => {
    const paths = (event && event.payload && event.payload.paths) || [];
    if (!paths.length) return;
    attachFilePaths(paths);
  }).catch(() => {});

  async function attachFilePaths(paths) {
    for (const path of paths) {
      try {
        const result = await invoke('file_assoc_open_chat', { path });
        if (window.__yanbanAddAttachment) window.__yanbanAddAttachment(result);
        if (window.showView) window.showView('home');
        if (window.setActiveNav) window.setActiveNav('new');
        toast('已引用文件：' + result.name);
      } catch (error) { toast(String(error)); }
    }
    if (window.focusComposer) window.focusComposer();
  }

  function ensureRecommendationBars() {
    ['#homeComposerWrap', '#dockComposerWrap'].forEach((selector) => {
      const wrap = $(selector);
      if (!wrap || wrap.querySelector('.task16-recommend')) return;
      const bar = document.createElement('div');
      bar.className = 'task16-recommend hidden';
      bar.setAttribute('role', 'list');
      wrap.insertBefore(bar, wrap.querySelector('.composer'));
    });
  }

  function hideRecommendations() {
    $$('.task16-recommend').forEach((bar) => { bar.classList.add('hidden'); bar.replaceChildren(); });
  }

  function renderRecommendations(items) {
    hideRecommendations();
    if (!items || !items.length) return;
    const bar = $('.composer-wrap:not([hidden]) .task16-recommend') || $('.task16-recommend');
    if (!bar) return;
    bar.replaceChildren();
    items.forEach((item) => {
      const button = document.createElement('button');
      button.type = 'button';
      button.className = 'task16-rec';
      button.setAttribute('role', 'listitem');
      button.innerHTML = '<span class="task16-rec-emoji"></span><span class="task16-rec-main"><span class="task16-rec-name"></span><span class="task16-rec-sub"></span></span>';
      button.querySelector('.task16-rec-emoji').textContent = item.emoji || (item.kind === 'expert' ? '专' : '技');
      button.querySelector('.task16-rec-name').textContent = item.name;
      button.querySelector('.task16-rec-sub').textContent = item.subtitle || (item.kind === 'expert' ? '专家' : '技能');
      button.title = item.description || '';
      button.onclick = async () => {
        try {
          await invoke('recommendation_apply', { kind: item.kind, id: item.id });
          if (window.__yanbanSelection) {
            if (item.kind === 'expert') window.__yanbanSelection.expertId = item.id;
            else if (!window.__yanbanSelection.skillIds.includes(item.id)) window.__yanbanSelection.skillIds.push(item.id);
          }
          hideRecommendations();
          toast(item.kind === 'expert' ? '已召唤专家：' + item.name : '已选择技能：' + item.name);
        } catch (error) { toast(String(error)); }
      };
      bar.appendChild(button);
    });
    bar.classList.remove('hidden');
  }

  function scheduleRecommendation(text) {
    const p = prefs();
    if (!p || !p.recommend_experts) { hideRecommendations(); return; }
    const prompt = String(text || '').trim();
    if (!prompt) { hideRecommendations(); return; }
    if (recommendationShown) return;
    clearTimeout(recommendationTimer);
    recommendationTimer = setTimeout(async () => {
      try {
        const result = await invoke('recommend_for_prompt', { prompt });
        if (!result.items || !result.items.length) { hideRecommendations(); return; }
        const key = prompt + '|' + result.items.map((item) => item.id).join(',');
        if (key === lastRecommendationKey) return;
        lastRecommendationKey = key;
        recommendationShown = true;
        renderRecommendations(result.items);
      } catch (error) { /* local recommendation is best-effort, not an error surface */ }
    }, 800);
  }

  function bindComposerRecommendations() {
    ensureRecommendationBars();
    $$('.composer textarea').forEach((textarea) => {
      if (textarea.dataset.task16RecommendBound) return;
      textarea.dataset.task16RecommendBound = '1';
      textarea.addEventListener('input', (event) => scheduleRecommendation(event.target.value));
    });
    const navNew = $('.nav-item[data-id="new"]');
    if (navNew) navNew.addEventListener('click', () => { recommendationShown = false; lastRecommendationKey = ''; hideRecommendations(); });
  }

  /* ---------------- data page B33/B34 ---------------- */

  const baseDataHtml = window.smDataHtml;
  const baseInitDataUI = window.initDataUI;
  window.smDataHtml = function () {
    return '<div class="sm-section"><h3>数据管理</h3>' +
      smRow('清除对话历史', '删除全部对话历史；清除前会自动备份，项目、设置、记忆与知识库保留。', '<button class="sm-btn danger btn btn-danger" id="task16HistoryClear">清除</button>') +
      '</div>' +
      '<div class="sm-section"><div class="wb-cap">归档任务</div>' +
      '<div class="wb-card" id="archList">' + archivedListHtml() + '</div></div>' +
      '<div class="sm-section data-migrate"><div class="wb-cap">数据迁移</div><div class="wb-card">' +
      wbRowHtml('导出数据', '将设置、个性化、记忆、项目、会话、技能与知识库导出为压缩包，可迁移到另一台电脑。点击后自选保存位置和文件名。', '<button class="wb-btn-outline btn btn-secondary" id="task16DataExport">导出数据</button>') +
      wbRowHtml('导入数据', '从导出的压缩包恢复数据；导入先校验、预览覆盖项并自动备份当前数据。', '<button class="wb-btn-outline btn btn-secondary" id="task16DataImport">导入数据</button>' +
        '<input type="file" id="task16ImportFile" accept=".zip" hidden aria-label="选择要导入的数据文件">') +
      '</div></div>' +
      '<div class="sm-section"><h3>隐私脱敏</h3>' +
      smRow('发送前脱敏', '所有出站模型请求强制在本机识别并替换密钥、密码、手机号、邮箱、身份证号、银行卡号；原文不出本机，没有关闭开关。', '<span class="sm-value">已强制开启</span>') +
      '<div class="wb-card" id="redactionLogCard"><div class="wb-cap">脱敏记录</div><div id="redactionLogList"><div class="wb-row"><div><div class="wb-label">读取中</div><div class="wb-desc">只显示类型、数量和时间。</div></div></div></div></div>' +
      '</div>' +
      '<div class="sm-section"><div class="wb-cap">高级</div><div class="wb-card">' +
      wbRowHtml('清空全部数据', '删除全部对话、项目与本地记忆；设置、备份与审计日志写在本地。', '<button class="sm-btn danger btn btn-danger" id="task6DataClear">清空数据</button>') +
      '<div class="wb-row"><div><div class="wb-label">备份数据（原始格式）</div><div class="wb-desc">将设置与全部对话导出为压缩包，可自行解压查看。点击后自选保存位置。</div></div>' +
      '<div class="wb-ctrl"><button class="sm-btn btn btn-secondary" id="task6DataExport">导出数据</button></div></div>' +
      '</div></div>';
  };

  window.initDataUI = function (root) {
    if (typeof baseInitDataUI === 'function') baseInitDataUI(root);
    const clear = $('#task16HistoryClear', root);
    if (clear) clear.onclick = async () => {
      const answer = typeof window.showModal === 'function'
        ? await window.showModal({ title: '清除对话历史？', text: '将删除全部对话与附件引用，并先自动备份。请输入「清除」确认。', input: true, okText: '确认清除', danger: true })
        : (window.prompt('请输入「清除」确认') || '');
      if (answer === null || answer === undefined) return;
      if (String(answer).trim() !== '清除') { toast('未输入「清除」，已取消'); return; }
      try {
        const result = await invoke('history_clear', { scope: 'all', confirm: '清除', deleteAttachments: true });
        toast('已清除 ' + result.removed_tasks + ' 个对话；备份：' + result.backup_path);
        window.archivedTasks = [];
        refreshArchivedList(document);
        setTimeout(() => window.location.reload(), 800);
      } catch (error) { toast(String(error)); }
    };
    const exportButton = $('#task16DataExport', root);
    if (exportButton) exportButton.onclick = async () => {
      exportButton.disabled = true;
      try {
        const now = new Date(); const pad = (n) => String(n).padStart(2, '0');
        const defaultFileName = '研伴数据-' + now.getFullYear() + pad(now.getMonth() + 1) + pad(now.getDate()) + '.zip';
        let path;
        try { path = await invoke('data_export_full_dialog', { defaultFileName }); }
        catch (error) {
          if (String(error).includes('未选择')) { toast('已取消导出'); return; }
          if (!/not found|unknown|未找到|不存在/i.test(String(error))) throw error;
          path = await invoke('data_export_full');
          toast('数据已导出到默认位置：' + path + '（自选位置需后端保存对话框命令）');
          return;
        }
        toast('数据已导出：' + path);
      }
      catch (error) { toast(String(error)); }
      finally { exportButton.disabled = false; }
    };
    const importButton = $('#task16DataImport', root);
    const importFile = $('#task16ImportFile', root);
    if (importButton && importFile) {
      importButton.onclick = () => importFile.click();
      importFile.onchange = async () => {
        const file = importFile.files && importFile.files[0];
        importFile.value = '';
        if (!file) return;
        try {
          const bytes = Array.from(new Uint8Array(await file.arrayBuffer()));
          const preview = await invoke('data_import_preview_bytes', { bytes });
          const cover = (preview.overwrite || []).join('、') || '无';
          const accepted = typeof window.showModal === 'function'
            ? await window.showModal({
              title: '导入数据？',
              text: '文件版本：' + preview.source_version + '；包含 ' + preview.file_count + ' 个文件。将覆盖：' + cover + '。导入前会自动备份当前数据，导入后研伴将自动重启。',
              okText: '导入并重启', danger: true
            })
            : window.confirm('导入并覆盖当前数据？');
          if (!accepted) return;
          const result = await invoke('data_import_apply', { token: preview.token });
          toast('已备份当前数据：' + result.backup_path + '；正在重启导入…');
        } catch (error) { toast(String(error)); }
      };
    }
  };

  /* ---------------- skill update status (B09) ---------------- */

  window.__task16SkillUpdate = async () => {
    try { const rows = await invoke('skill_update_check', { force: true }); toast('技能更新检查完成：' + rows.length + ' 个'); return rows; }
    catch (error) { toast(String(error)); throw error; }
  };

  /* ---------------- boot / refresh hooks ---------------- */

function refreshAll() {
    applyLanguage();
    applyVisuals();
    bindComposerRecommendations();
    refreshFileAssociation();
    const p = prefs();
    if (p && !p.recommend_experts) hideRecommendations();
  }

  async function waitTask6() {
    for (let i = 0; i < 40; i += 1) {
      if (window.__task6 && window.__task6.prefs && window.__task6.prefs()) break;
      await new Promise((resolve) => setTimeout(resolve, 150));
    }
    refreshAll();
    try { await invoke('startup_open_files_command').then((paths) => { if (paths && paths.length) attachFilePaths(paths); }); } catch (_) { }
  }

  document.addEventListener('pointerup', (event) => {
    if (event.target.closest('#wbFontSlider') || event.target.closest('#settingsOverlay .wb-slider')) setTimeout(applyVisuals, 40);
  }, true);
  document.addEventListener('keyup', (event) => {
    if (event.target.id === 'wbFontSlider' && ['ArrowLeft','ArrowRight','ArrowUp','ArrowDown','Home','End'].includes(event.key)) setTimeout(applyVisuals, 40);
  }, true);

  document.addEventListener('click', (event) => {
    if (event.target.closest('#notificationSettingsBtn')) {
      event.preventDefault();
      invoke('notification_open_system_settings').then(() => toast('已打开 Windows 通知设置')).catch((error) => toast(String(error)));
    }
    if (event.target.closest('#settingsOverlay [data-wb-key], #settingsOverlay [data-wb-toggle], #settingsOverlay [data-theme-val], #settingsOverlay [data-accent]')) {
      setTimeout(() => { applyLanguage(); applyVisuals(); refreshFileAssociation(); }, 120);
    }
  }, true);

  const style = document.createElement('style');
  style.textContent = `
    .task16-recommend{display:flex;gap:8px;flex-wrap:wrap;margin:0 0 10px;position:relative;z-index:3}
    .task16-recommend.hidden{display:none}
    .task16-rec{display:flex;align-items:center;gap:8px;height:40px;padding:0 12px;border:1px solid var(--border);border-radius:12px;background:var(--card);color:var(--ink);font:inherit;cursor:pointer;box-shadow:0 2px 8px rgba(0,0,0,.04);transition:background .12s ease,border-color .12s ease}
    .task16-rec:hover{background:var(--hover);border-color:var(--border-strong)}
    .task16-rec-emoji{width:24px;height:24px;border-radius:8px;background:var(--pill);display:flex;align-items:center;justify-content:center;font-size:13px}
    .task16-rec-main{display:flex;flex-direction:column;align-items:flex-start;line-height:1.2}
    .task16-rec-name{font-size:13px}
    .task16-rec-sub{font-size:11px;color:var(--sub)}
    html[data-font-step="5"] .msg-user,html[data-font-step="5"] .msg-asst{font-size:17px!important}
    html[data-font-step="6"] .msg-user,html[data-font-step="6"] .msg-asst{font-size:18px!important}
    .task-badge[data-lock-paused="1"]{color:var(--sub);border-color:var(--border)}
  `;
  document.head.appendChild(style);

  // Re-apply whenever task 6 re-reads preferences.
  const reload = window.__task6 && window.__task6.reloadPreferences;
  if (reload) {
    window.__task6.reloadPreferences = async function () {
      const value = await reload.apply(window.__task6, arguments);
      refreshAll();
      return value;
    };
  }

waitTask6();
  setInterval(() => { if (prefs()) applyVisuals(); }, 2000);

  tauri.event.listen('yanban://preferences/changed', () => {
    if (window.__task6 && window.__task6.reloadPreferences) {
      setTimeout(() => { window.__task6.reloadPreferences().catch(() => {}); }, 40);
    } else {
      setTimeout(refreshAll, 40);
    }
  }).catch(() => {});
})();
