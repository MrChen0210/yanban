'use strict';
const {
  CloudError, sha256Hex, randomHex, maskEmail, maskPhone,
  validateEmail, validateAccount, validatePassword, requireString
} = require('./util');
const mcp = require('./mcp');

const SYNC_FIELDS = new Set(['sync_id', 'content', 'source', 'level', 'project_id', 'updated_at_ms', 'deleted', 'base_revision']);
const FORBIDDEN_FIELD_MARKERS = ['password', 'token', 'secret', 'api_key', 'apikey', 'credential', 'openid', 'private_key', 'authorization'];
// 1.0.7: approval=桌面上报的待审批项；skill/expert/connector/schedule=桌面同步给手机「+」面板的目录。
const MSYNC_KINDS = new Set(['project', 'conversation', 'knowledge', 'artifact', 'device', 'model', 'setting', 'approval', 'skill', 'expert', 'connector', 'schedule']);
const MSYNC_ITEM_FIELDS = new Set(['kind', 'sync_id', 'payload', 'updated_at_ms', 'deleted']);
const MSYNC_MAX_ITEMS = 100;
const MSYNC_MAX_PAYLOAD_BYTES = 128 * 1024;
const MTASK_STATUSES = new Set(['running', 'done', 'failed', 'waiting_approval']);
const MTASK_RESULT_MAX = 16000;
const MTASK_LIST_SUMMARY_MAX = 2000;

function scanForbiddenKeys(value, path) {
  if (Array.isArray(value)) {
    for (let i = 0; i < value.length; i += 1) scanForbiddenKeys(value[i], path + '[' + i + ']');
    return;
  }
  if (!value || typeof value !== 'object') return;
  for (const key of Object.keys(value)) {
    const lower = key.toLowerCase();
    if (FORBIDDEN_FIELD_MARKERS.some((marker) => lower.includes(marker))) {
      throw new CloudError('MSYNC_SECRET_FIELD', '同步载荷含禁止的密钥字段：' + key);
    }
    scanForbiddenKeys(value[key], path ? path + '.' + key : key);
  }
}

function validateMsyncItem(item) {
  if (!item || typeof item !== 'object' || Array.isArray(item)) throw new CloudError('MSYNC_ITEM_INVALID', '同步记录格式无效');
  for (const key of Object.keys(item)) {
    if (!MSYNC_ITEM_FIELDS.has(key)) throw new CloudError('MSYNC_ITEM_INVALID', '同步记录含未知字段：' + key);
  }
  const kind = String(item.kind || '').trim();
  if (!MSYNC_KINDS.has(kind)) throw new CloudError('MSYNC_KIND_INVALID', '同步类型无效：' + kind);
  const syncId = requireString(item.sync_id, 'sync_id', 128);
  if (typeof item.payload !== 'string') throw new CloudError('MSYNC_PAYLOAD_INVALID', '同步载荷必须是 JSON 字符串');
  if (Buffer.byteLength(item.payload, 'utf8') > MSYNC_MAX_PAYLOAD_BYTES) {
    throw new CloudError('MSYNC_PAYLOAD_TOO_LARGE', '单条同步载荷超过 128KiB');
  }
  let parsed;
  try { parsed = JSON.parse(item.payload); } catch (error) {
    throw new CloudError('MSYNC_PAYLOAD_INVALID', '同步载荷不是有效 JSON');
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    throw new CloudError('MSYNC_PAYLOAD_INVALID', '同步载荷必须是 JSON 对象');
  }
  scanForbiddenKeys(parsed, '');
  const updatedAt = Number(item.updated_at_ms);
  if (!Number.isFinite(updatedAt) || updatedAt < 0) throw new CloudError('MSYNC_ITEM_INVALID', 'updated_at_ms 无效');
  return {
    kind,
    sync_id: syncId,
    payload: item.payload,
    updated_at_ms: Math.floor(updatedAt),
    deleted: item.deleted === true
  };
}

function publicTask(task) {
  return {
    task_id: task.task_id,
    title: task.title || '',
    content: task.content || '',
    project_sync_id: task.project_sync_id || '',
    status: task.status || 'pending',
    result: String(task.result == null ? '' : task.result),
    created_at_ms: Number(task.created_at_ms) || 0,
    updated_at_ms: Number(task.updated_at_ms) || 0,
    claimed_at_ms: Number(task.claimed_at_ms) || 0,
    started_at_ms: Number(task.started_at_ms) || 0,
    finished_at_ms: Number(task.finished_at_ms) || 0,
    device: task.device || '',
    model: task.model || '',
    conversation_sync_id: task.conversation_sync_id || '',
    task_kind: task.task_kind || 'task',
    parent_task_id: task.parent_task_id || '',
    retry_of: task.retry_of || '',
    thinking: task.thinking || '',
    permission: task.permission || '',
    approval_id: task.approval_id || '',
    steps: Array.isArray(task.steps) ? task.steps : []
  };
}

function validateSyncItem(item) {
  if (!item || typeof item !== 'object' || Array.isArray(item)) throw new CloudError('SYNC_FIELD_REJECTED', '同步记录格式无效');
  for (const key of Object.keys(item)) {
    const lower = key.toLowerCase();
    if (FORBIDDEN_FIELD_MARKERS.some((marker) => lower.includes(marker))) {
      throw new CloudError('SYNC_SECRET_FIELD', '同步载荷含禁止的密钥字段：' + key);
    }
    if (!SYNC_FIELDS.has(key)) throw new CloudError('SYNC_FIELD_REJECTED', '同步载荷含白名单外字段：' + key);
  }
  const syncId = requireString(item.sync_id, 'sync_id', 64);
  const content = String(item.content == null ? '' : item.content);
  if (content.length > 64 * 1024) throw new CloudError('SYNC_CONTENT_TOO_LARGE', '单条记忆超过 64KiB');
  const level = String(item.level || 'user');
  if (level !== 'user' && level !== 'project') throw new CloudError('SYNC_FIELD_REJECTED', '记忆层级无效');
  return {
    sync_id: syncId,
    content,
    source: String(item.source || 'manual').slice(0, 200),
    level,
    project_id: String(item.project_id || '').slice(0, 128),
    updated_at_ms: Number(item.updated_at_ms) || 0,
    deleted: item.deleted === true,
    base_revision: Number(item.base_revision) || 0
  };
}

function publicUser(user) {
  return {
    id: user._id,
    account: user.account || '',
    nickname: user.nickname || '',
    email_masked: maskEmail(user.email || ''),
    email_verified: Boolean(user.email_verified),
    phone_masked: user.phone_masked || '',
    password_set: Boolean(user.password_hash),
    wechat_bound: Boolean(user.openid),
    avatar_ref: user.avatar_ref || '',
    avatar_hash: user.avatar_hash || '',
    updated_at_ms: Number(user.updated_at_ms || 0)
  };
}

function createService(deps) {
  const store = deps.store;
  const hasher = deps.hasher;
  const mailer = deps.mailer;
  const now = deps.now || (() => Date.now());
  const random = deps.random || randomHex;
  const sleep = deps.sleep || ((ms) => new Promise((resolve) => setTimeout(resolve, ms)));
  // yanbanAuth 平台超时须配置为 60s（cloudbaserc.json）；等待桌面回帧留足响应余量。
  // 1.3.10 线上超时误为默认 3s，pair/status 等回帧时被平台杀掉，网关只能报上游无效。
  const mcpCallWaitMs = Number.isFinite(Number(deps.mcpCallWaitMs)) ? Number(deps.mcpCallWaitMs) : 20000;
  const mcpPairWaitMs = Number.isFinite(Number(deps.mcpPairWaitMs)) ? Number(deps.mcpPairWaitMs) : 12000;
  const publicBaseUrl = deps.publicBaseUrl || process.env.PUBLIC_BASE_URL || '';

  async function createSession(user) {
    const accessToken = random(32);
    const refreshToken = random(48);
    const accessExpires = now() + 2 * 60 * 60 * 1000;
    const refreshExpires = now() + 30 * 24 * 60 * 60 * 1000;
    await store.createSession({
      access_hash: sha256Hex(accessToken),
      refresh_hash: sha256Hex(refreshToken),
      user_id: user._id,
      access_expires_at_ms: accessExpires,
      refresh_expires_at_ms: refreshExpires,
      revoked: false,
      created_at_ms: now()
    });
    return { access_token: accessToken, refresh_token: refreshToken, expires_at_ms: accessExpires, user: publicUser(user) };
  }

  async function authenticate(token) {
    if (!token) throw new CloudError('INVALID_TOKEN', '缺少访问令牌', 401);
    const session = await store.getSessionByAccessHash(sha256Hex(token));
    if (!session || session.revoked || Number(session.access_expires_at_ms) <= now()) {
      throw new CloudError('SESSION_EXPIRED', '登录已过期，请重新登录', 401);
    }
    const user = await store.getUser(session.user_id);
    if (!user) throw new CloudError('SESSION_EXPIRED', '账号不存在', 401);
    return { user, session };
  }

  async function verifyUserPassword(user, password) {
    if (!user || !user.password_hash) throw new CloudError('PASSWORD_NOT_SET', '当前账号还没有设置账号密码');
    const ok = await hasher.verifyPassword(String(password || ''), user.password_hash);
    if (!ok) throw new CloudError('WRONG_PASSWORD', '密码错误');
    return true;
  }

  async function register(event) {
    const account = validateAccount(event.account);
    const normalized = account.toLowerCase();
    const password = validatePassword(event.password);
    if (await store.findUserByAccount(normalized)) throw new CloudError('ACCOUNT_EXISTS', '该账号已被注册');
    const passwordHash = await hasher.hashPassword(password);
    const user = await store.createUser({
      account: normalized,
      password_hash: passwordHash,
      nickname: String(event.nickname || account).slice(0, 60),
      email: '',
      email_verified: false,
      phone_masked: '',
      openid: '',
      avatar_ref: '',
      avatar_hash: '',
      memory_revision: 0,
      created_at_ms: now(),
      updated_at_ms: now()
    });
    return createSession(user);
  }

  async function loginWithPassword(event) {
    const account = String(event.account || '').trim().toLowerCase();
    const user = await store.findUserByAccount(account);
    if (!user) {
      // Equalise timing enough to avoid a trivial account-existence oracle.
      await hasher.verifyPassword(String(event.password || ''), '$argon2id$v=19$m=19456,t=3,p=1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA');
      throw new CloudError('ACCOUNT_NOT_FOUND', '账号不存在');
    }
    await verifyUserPassword(user, event.password);
    return createSession(user);
  }

  async function sceneCreate() {
    const scene = random(12);
    const pollToken = random(24);
    const expires = now() + 120000;
    let qrImage = null;
    let qrError = null;
    try {
      const buffer = await store.createMiniProgramCode(scene);
      if (buffer && buffer.length) {
        const bytes = Buffer.from(buffer);
        const mime = bytes[0] === 0xff && bytes[1] === 0xd8 ? 'image/jpeg' : 'image/png';
        qrImage = 'data:' + mime + ';base64,' + bytes.toString('base64');
      }
      else qrError = '小程序码生成失败：云函数未返回图片（请检查小程序绑定与 wxacode 权限）';
    } catch (error) {
      qrError = '小程序码生成失败：' + (error.message || String(error));
    }
    await store.saveScene({
      _id: scene,
      scene,
      poll_token_hash: sha256Hex(pollToken),
      status: 'pending',
      user_id: '',
      created_at_ms: now(),
      expires_at_ms: expires
    });
    return { qr_scene: scene, poll_token: pollToken, expires_at_ms: expires, qr_image: qrImage, qr_error: qrError };
  }

  async function findOrCreateWechatUser(openid) {
    let user = await store.findUserByOpenid(openid);
    if (!user) {
      user = await store.createUser({
        account: '', password_hash: '', nickname: '微信用户' + String(openid).slice(-4),
        email: '', email_verified: false, phone_masked: '', openid,
        avatar_ref: '', avatar_hash: '', memory_revision: 0,
        created_at_ms: now(), updated_at_ms: now()
      });
    }
    return user;
  }

  async function wechatLogin(event) {
    const loginCode = String(event.login_code || event.code || '').trim();
    if (!loginCode) throw new CloudError('WECHAT_LOGIN_FAILED', '缺少微信登录 code');
    if (!store.code2session) throw new CloudError('WECHAT_LOGIN_FAILED', '微信登录接口未配置');
    let wxSession;
    try { wxSession = await store.code2session(loginCode); }
    catch (error) {
      const reason = error && error.message ? error.message : String(error || '');
      throw new CloudError('WECHAT_LOGIN_FAILED', '微信登录校验失败：' + (reason || '请重试'));
    }
    const openid = wxSession && wxSession.openid;
    if (!openid) throw new CloudError('WECHAT_LOGIN_FAILED', '微信登录校验失败：未取得 openid');
    const user = await findOrCreateWechatUser(openid);
    return createSession(user);
  }

  async function sceneConfirm(context, event) {
    const sceneValue = String(event.qr_scene || event.scene || '').trim();
    if (!sceneValue) throw new CloudError('SCENE_EXPIRED', '二维码参数缺失');
    // Official mini-program login: wx.login code -> jscode2session openid.
    const loginCode = String(event.login_code || event.code || '').trim();
    if (!loginCode) throw new CloudError('SCENE_EXPIRED', '缺少微信登录 code（请从小程序内确认）');
    if (!store.code2session) throw new CloudError('SCENE_EXPIRED', '微信登录接口未配置');
    let wxSession;
    try { wxSession = await store.code2session(loginCode); }
    catch (error) { throw new CloudError('SCENE_EXPIRED', '微信登录校验失败，请重新扫码'); }
    const openid = wxSession && wxSession.openid;
    if (!openid) throw new CloudError('SCENE_EXPIRED', '微信登录校验失败');
    const contextOpenid = context && (context.OPENID || context.openid);
    if (contextOpenid && contextOpenid !== openid) throw new CloudError('SCENE_EXPIRED', '微信登录身份不一致');
    const scene = await store.getScene(sceneValue);
    if (!scene) throw new CloudError('SCENE_EXPIRED', '二维码不存在或已过期');
    if (scene.status === 'used') throw new CloudError('SCENE_USED', '二维码已使用');
    if (Number(scene.expires_at_ms) <= now()) {
      await store.updateScene(sceneValue, { status: 'expired' });
      throw new CloudError('SCENE_EXPIRED', '二维码已过期');
    }
    if (scene.status !== 'pending' && scene.status !== 'confirmed') throw new CloudError('SCENE_EXPIRED', '二维码状态无效');
    let user = await store.findUserByOpenid(openid);
    if (!user) {
      user = await store.createUser({
        account: '', password_hash: '', nickname: '微信用户' + String(openid).slice(-4),
        email: '', email_verified: false, phone_masked: '', openid,
        avatar_ref: '', avatar_hash: '', memory_revision: 0,
        created_at_ms: now(), updated_at_ms: now()
      });
    }
    await store.updateScene(sceneValue, { status: 'confirmed', user_id: user._id, confirmed_at_ms: now() });
    return { status: 'confirmed' };
  }

  async function scenePoll(event) {
    const sceneValue = String(event.qr_scene || '').trim();
    const scene = await store.getScene(sceneValue);
    if (!scene) throw new CloudError('SCENE_EXPIRED', '二维码不存在或已过期');
    if (sha256Hex(String(event.poll_token || '')) !== scene.poll_token_hash) {
      throw new CloudError('SCENE_EXPIRED', '二维码轮询令牌不匹配');
    }
    if (scene.status === 'used') throw new CloudError('SCENE_USED', '二维码已使用');
    if (Number(scene.expires_at_ms) <= now()) {
      await store.updateScene(sceneValue, { status: 'expired' });
      throw new CloudError('SCENE_EXPIRED', '二维码已过期');
    }
    if (scene.status === 'pending') return { status: 'pending' };
    if (scene.status !== 'confirmed' || !scene.user_id) throw new CloudError('SCENE_EXPIRED', '二维码状态无效');
    const user = await store.getUser(scene.user_id);
    if (!user) throw new CloudError('SCENE_EXPIRED', '二维码关联账号不存在');
    const session = await createSession(user);
    await store.updateScene(sceneValue, { status: 'used', used_at_ms: now() });
    return { status: 'confirmed', session };
  }

  async function refresh(event) {
    const refreshToken = String(event.refresh_token || '');
    if (!refreshToken) throw new CloudError('SESSION_EXPIRED', '缺少刷新令牌', 401);
    const session = await store.getSessionByRefreshHash(sha256Hex(refreshToken));
    if (!session || session.revoked || Number(session.refresh_expires_at_ms) <= now()) {
      throw new CloudError('SESSION_EXPIRED', '登录已过期，请重新登录', 401);
    }
    const user = await store.getUser(session.user_id);
    if (!user) throw new CloudError('SESSION_EXPIRED', '账号不存在', 401);
    await store.deleteSession(session.refresh_hash);
    return createSession(user);
  }

  async function logout(accessToken) {
    if (accessToken) {
      const session = await store.getSessionByAccessHash(sha256Hex(accessToken));
      if (session) await store.deleteSession(session.refresh_hash);
    }
    return { logged_out: true };
  }

  async function profileUpdate(token, event) {
    const { user } = await authenticate(token);
    const patch = { updated_at_ms: now() };
    if (event.nickname != null) {
      const nickname = String(event.nickname).trim();
      if (!nickname || nickname.length > 60) throw new CloudError('INVALID_NICKNAME', '昵称须为 1–60 个字符');
      patch.nickname = nickname;
    }
    if (event.avatar_ref != null) patch.avatar_ref = String(event.avatar_ref).slice(0, 512);
    if (event.avatar_hash != null) {
      const hash = String(event.avatar_hash);
      if (hash && !/^[0-9a-f]{64}$/i.test(hash)) throw new CloudError('INVALID_AVATAR', '头像哈希无效');
      patch.avatar_hash = hash.toLowerCase();
    }
    const updated = await store.updateUser(user._id, patch);
    return publicUser(updated);
  }

  async function emailRequest(token, event) {
    const { user } = await authenticate(token);
    const email = validateEmail(event.email);
    if (!mailer || !mailer.configured) throw new CloudError('EMAIL_NOT_CONFIGURED', '邮件服务未配置，未发送验证邮件');
    if (!publicBaseUrl) throw new CloudError('EMAIL_NOT_CONFIGURED', 'PUBLIC_BASE_URL 未配置，无法生成验证链接');
    const tokenValue = random(24);
    const expires = now() + 24 * 60 * 60 * 1000;
    await store.createEmailToken({
      _id: sha256Hex(tokenValue),
      user_id: user._id,
      new_email: email,
      expires_at_ms: expires,
      used: false,
      created_at_ms: now()
    });
    const link = publicBaseUrl.replace(/\/$/, '') + '/share.html?action=email_confirm&token=' + tokenValue;
    try {
      await mailer.send({
        to: email,
        subject: '研伴邮箱验证',
        text: '请在 24 小时内打开以下链接完成研伴邮箱验证：\n' + link,
        html: '<p>请在 24 小时内点击以下链接完成研伴邮箱验证：</p><p><a href="' + link + '">' + link + '</a></p>'
      });
    } catch (error) {
      throw new CloudError('EMAIL_SEND_FAILED', error.message || 'SMTP 发送失败');
    }
    return { masked_email: maskEmail(email), message: '验证邮件已发送，点击邮件中的链接后生效' };
  }

  async function sendMail(job) {
    // 发信走小白 Muse 邮箱：云函数只入队，Muse 邮箱 worker 取件发送（落款研伴）。
    // 若配置了 SMTP 则直发；两者皆无时明确报错，不假装已发。
    if (mailer && mailer.configured) { await mailer.send(job); return { queued: false }; }
    if (typeof store.enqueueMail === 'function') {
      const id = await store.enqueueMail({ ...job, from_name: '研伴', created_at_ms: now() });
      return { queued: true, id };
    }
    throw new CloudError('EMAIL_NOT_CONFIGURED', '邮件发送未配置，未发送');
  }
  async function mailQueuePoll(event) {
    const expected = process.env.MAIL_WORKER_TOKEN || '';
    if (!expected) throw new CloudError('MAIL_QUEUE_NOT_CONFIGURED', 'MAIL_WORKER_TOKEN 未配置');
    if (String(event.admin_token || '') !== expected) throw new CloudError('MAIL_QUEUE_FORBIDDEN', '发信 worker 令牌无效');
    const jobs = typeof store.listMailJobs === 'function' ? await store.listMailJobs(event.limit) : [];
    return { jobs: jobs.map((j) => ({ id: j._id, to: j.to, subject: j.subject, text: j.text, html: j.html, from_name: j.from_name || '研伴' })) };
  }
  async function mailQueueAck(event) {
    const expected = process.env.MAIL_WORKER_TOKEN || '';
    if (!expected) throw new CloudError('MAIL_QUEUE_NOT_CONFIGURED', 'MAIL_WORKER_TOKEN 未配置');
    if (String(event.admin_token || '') !== expected) throw new CloudError('MAIL_QUEUE_FORBIDDEN', '发信 worker 令牌无效');
    if (typeof store.ackMailJob === 'function') await store.ackMailJob(String(event.id || ''), event.ok === true, event.error);
    return { acked: true };
  }

  async function emailCodeRequest(token, event) {
    const { user } = await authenticate(token);
    const email = validateEmail(event.email);
    const code = String(Math.floor(100000 + Math.random() * 900000));
    const key = sha256Hex('email-code:' + user._id);
    await store.createEmailToken({
      _id: key, user_id: user._id, new_email: email,
      code_hash: sha256Hex(code + ':' + user._id),
      expires_at_ms: now() + 5 * 60 * 1000, used: false, attempts: 0, created_at_ms: now()
    });
    try {
      await sendMail({
        to: email,
        subject: '研伴邮箱验证码：' + code,
        text: '你的研伴邮箱验证码是 ' + code + '，5 分钟内有效。若非本人操作请忽略。',
        html: '<div style="font-family:sans-serif;max-width:520px;margin:auto"><h2>研伴邮箱验证</h2><p>你的验证码是：</p><p style="font-size:32px;letter-spacing:6px;font-weight:700">' + code + '</p><p style="color:#666">5 分钟内有效。若非本人操作请忽略本邮件。</p></div>'
      });
    } catch (error) {
      throw new CloudError('EMAIL_SEND_FAILED', error.message || '验证码发送失败');
    }
    return { masked_email: maskEmail(email), expires_in_seconds: 300, message: '验证码已发送，5 分钟内有效' };
  }

  async function emailCodeVerify(token, event) {
    const { user } = await authenticate(token);
    const code = String(event.code || '').trim();
    if (!/^\d{6}$/.test(code)) throw new CloudError('EMAIL_CODE_INVALID', '请输入 6 位数字验证码');
    const key = sha256Hex('email-code:' + user._id);
    const record = await store.getEmailToken(key);
    if (!record || record.used) throw new CloudError('EMAIL_CODE_EXPIRED', '验证码无效或已使用，请重新发送');
    if (Number(record.expires_at_ms) <= now()) {
      await store.deleteEmailToken(key);
      throw new CloudError('EMAIL_CODE_EXPIRED', '验证码已过期，请重新发送');
    }
    if (Number(record.attempts || 0) >= 5) throw new CloudError('EMAIL_CODE_LOCKED', '尝试次数过多，请重新发送验证码');
    if (record.code_hash !== sha256Hex(code + ':' + user._id)) {
      await store.updateEmailToken(key, { attempts: Number(record.attempts || 0) + 1 });
      throw new CloudError('EMAIL_CODE_INVALID', '验证码不正确');
    }
    await store.updateUser(user._id, { email: record.new_email, email_verified: true, updated_at_ms: now() });
    await store.updateEmailToken(key, { used: true });
    return { email_masked: maskEmail(record.new_email), verified: true, message: '邮箱绑定成功' };
  }

  // 找回密码：未登录状态凭邮箱验证码重置密码。
  // 无论邮箱是否已注册都返回同样的结果，避免暴露账号是否存在。
  async function passwordResetCode(event) {
    const email = validateEmail(event.email);
    const key = sha256Hex('pwd-reset:' + email);
    const user = typeof store.findUserByEmail === 'function' ? await store.findUserByEmail(email) : null;
    if (user && user._id) {
      const code = String(Math.floor(100000 + Math.random() * 900000));
      await store.createEmailToken({
        _id: key, user_id: user._id, new_email: email,
        code_hash: sha256Hex(code + ':' + user._id),
        expires_at_ms: now() + 5 * 60 * 1000, used: false, attempts: 0, created_at_ms: now()
      });
      try {
        await sendMail({
          to: email,
          subject: '研伴找回密码验证码：' + code,
          text: '你正在找回研伴账号的登录密码，验证码是 ' + code + '，5 分钟内有效。若非本人操作请忽略本邮件。',
          html: '<div style="font-family:sans-serif;max-width:520px;margin:auto"><h2>研伴找回密码</h2><p>你的验证码是：</p><p style="font-size:32px;letter-spacing:6px;font-weight:700">' + code + '</p><p style="color:#666">5 分钟内有效。若非本人操作请忽略本邮件。</p></div>'
        });
      } catch (error) {
        throw new CloudError('EMAIL_SEND_FAILED', error.message || '验证码发送失败');
      }
    }
    return { email_code_sent: true, expires_in_seconds: 300, message: '如果该邮箱已注册，验证码已发送，5 分钟内有效' };
  }

  async function passwordReset(event) {
    const email = validateEmail(event.email);
    const code = String(event.code || '').trim();
    if (!/^\d{6}$/.test(code)) throw new CloudError('EMAIL_CODE_INVALID', '请输入 6 位数字验证码');
    const password = validatePassword(event.password);
    const user = typeof store.findUserByEmail === 'function' ? await store.findUserByEmail(email) : null;
    if (!user || !user._id) throw new CloudError('EMAIL_CODE_INVALID', '验证码不正确，请核对后重试');
    const key = sha256Hex('pwd-reset:' + email);
    const record = await store.getEmailToken(key);
    if (!record || record.used) throw new CloudError('EMAIL_CODE_EXPIRED', '验证码无效或已使用，请重新发送');
    if (Number(record.expires_at_ms) <= now()) {
      await store.deleteEmailToken(key);
      throw new CloudError('EMAIL_CODE_EXPIRED', '验证码已过期，请重新发送');
    }
    if (Number(record.attempts || 0) >= 5) throw new CloudError('EMAIL_CODE_LOCKED', '尝试次数过多，请重新发送验证码');
    if (record.code_hash !== sha256Hex(code + ':' + user._id)) {
      await store.updateEmailToken(key, { attempts: Number(record.attempts || 0) + 1 });
      throw new CloudError('EMAIL_CODE_INVALID', '验证码不正确，请核对后重试');
    }
    const hash = await hasher.hashPassword(password);
    await store.updateUser(user._id, { password_hash: hash, updated_at_ms: now() });
    await store.updateEmailToken(key, { used: true });
    return { ok: true, message: '密码已重置，请使用新密码登录' };
  }

  async function releaseNotify(event) {
    const expected = process.env.RELEASE_NOTIFY_TOKEN || '';
    if (!expected) throw new CloudError('RELEASE_NOTIFY_NOT_CONFIGURED', 'RELEASE_NOTIFY_TOKEN 未配置，未发送更新邮件');
    if (String(event.admin_token || '') !== expected) throw new CloudError('RELEASE_NOTIFY_FORBIDDEN', '发布通知令牌无效');
    const version = String(event.version || '').trim();
    if (!/^\d+\.\d+\.\d+$/.test(version)) throw new CloudError('INVALID_VERSION', '版本号无效');
    const notes = String(event.notes || '').slice(0, 8000);
    const url = 'https://github.com/MrChen0210/yanban/releases/tag/v' + version;
    const users = typeof store.listVerifiedEmailUsers === 'function' ? await store.listVerifiedEmailUsers(1000) : [];
    const esc = (t) => t.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
    const html = '<div style="font-family:-apple-system,Segoe UI,sans-serif;max-width:600px;margin:auto;color:#171717">'
      + '<div style="padding:28px 0 8px"><span style="font-size:22px;font-weight:700">研伴</span> <span style="color:#666">新版本发布</span></div>'
      + '<h1 style="font-size:26px;margin:8px 0">研伴 v' + version + ' 已发布</h1>'
      + '<div style="background:#f5f5f5;border-radius:12px;padding:18px 20px;white-space:pre-wrap;line-height:1.7">' + esc(notes || '本次更新内容见下载页。') + '</div>'
      + '<p style="margin:24px 0"><a href="' + url + '" style="background:#171717;color:#fafafa;padding:12px 22px;border-radius:8px;text-decoration:none">下载新版本</a></p>'
      + '<p style="color:#888;font-size:13px">也可以在研伴里点更新直接升级。你收到这封邮件是因为已在研伴绑定并验证邮箱。</p></div>';
    let sent = 0; const failed = [];
    for (const u of users) {
      try {
        await sendMail({ to: u.email, subject: '研伴 v' + version + ' 已发布', text: '研伴 v' + version + ' 已发布。\n\n' + notes + '\n\n下载：' + url, html });
        sent += 1;
      } catch (error) { failed.push(maskEmail(u.email)); }
    }
    return { version, recipients: users.length, sent, failed };
  }

  async function emailConfirm(event) {
    const tokenValue = String(event.token || '');
    if (!tokenValue) throw new CloudError('EMAIL_TOKEN_EXPIRED', '验证链接无效');
    const hash = sha256Hex(tokenValue);
    const record = await store.getEmailToken(hash);
    if (!record) throw new CloudError('EMAIL_TOKEN_EXPIRED', '验证链接无效或已过期');
    if (record.used) throw new CloudError('EMAIL_TOKEN_USED', '验证链接已使用');
    if (Number(record.expires_at_ms) <= now()) {
      await store.deleteEmailToken(hash);
      throw new CloudError('EMAIL_TOKEN_EXPIRED', '验证链接已过期');
    }
    const user = await store.getUser(record.user_id);
    if (!user) throw new CloudError('EMAIL_TOKEN_EXPIRED', '账号不存在');
    await store.updateUser(user._id, { email: record.new_email, email_verified: true, updated_at_ms: now() });
    await store.updateEmailToken(hash, { used: true });
    return { email_masked: maskEmail(record.new_email), verified: true, html: '<h3>邮箱验证成功</h3><p>可以回到研伴继续使用。</p>' };
  }

  async function phoneChange(token, event) {
    const { user } = await authenticate(token);
    await verifyUserPassword(user, event.password);
    const phone = String(event.phone || '').replace(/\s+/g, '');
    if (phone.length < 6 || phone.length > 24) throw new CloudError('INVALID_PHONE', '手机号格式不正确');
    const updated = await store.updateUser(user._id, { phone_masked: maskPhone(phone), phone_hash: sha256Hex(phone), updated_at_ms: now() });
    return publicUser(updated);
  }

  async function wechatUnbind(token, event) {
    const { user } = await authenticate(token);
    if (!user.password_hash) throw new CloudError('PASSWORD_NOT_SET', '请先设置账号密码，避免解绑后无法登录');
    await verifyUserPassword(user, event.password);
    const updated = await store.updateUser(user._id, { openid: '', updated_at_ms: now() });
    return publicUser(updated);
  }

  async function accountBindPassword(token, event) {
    const { user } = await authenticate(token);
    if (user.password_hash) throw new CloudError('PASSWORD_ALREADY_SET', '账号密码已设置');
    const account = validateAccount(event.account).toLowerCase();
    const existing = await store.findUserByAccount(account);
    if (existing && existing._id !== user._id) throw new CloudError('ACCOUNT_EXISTS', '该账号已被注册');
    const hash = await hasher.hashPassword(validatePassword(event.password));
    const updated = await store.updateUser(user._id, { account, password_hash: hash, updated_at_ms: now() });
    return publicUser(updated);
  }

  async function avatarUpload(token, event) {
    const { user } = await authenticate(token);
    const ext = String(event.extension || '').toLowerCase();
    if (!['png', 'jpg', 'jpeg'].includes(ext)) throw new CloudError('INVALID_AVATAR', '头像格式仅支持 PNG/JPG');
    const buffer = Buffer.from(String(event.bytes_base64 || ''), 'base64');
    let hash = String(event.sha256 || '').toLowerCase();
    if (hash && !/^[0-9a-f]{64}$/.test(hash)) throw new CloudError('INVALID_AVATAR', '头像哈希无效');
    if (!hash && buffer.length) hash = require('crypto').createHash('sha256').update(buffer).digest('hex');
    if (!buffer.length || buffer.length > 6 * 1024 * 1024) throw new CloudError('INVALID_AVATAR', '头像文件超过 6MB 或为空');
    const fileId = await store.uploadAvatar(user._id, ext, buffer);
    const updated = await store.updateUser(user._id, { avatar_ref: fileId, avatar_hash: hash, avatar_ext: ext, updated_at_ms: now() });
    return publicUser(updated);
  }

  async function avatarDownload(token) {
    const { user } = await authenticate(token);
    if (!user.avatar_ref) throw new CloudError('INVALID_AVATAR', '云端没有头像');
    const buffer = await store.downloadAvatar(user.avatar_ref);
    return { extension: user.avatar_ext || 'png', sha256: user.avatar_hash || '', bytes_base64: Buffer.from(buffer).toString('base64') };
  }

  async function memoryPull(token, event) {
    const { user } = await authenticate(token);
    const since = Number(event.since_revision) || 0;
    const items = await store.pullMemories(user._id, since);
    // 单次上限 1000：满页时 revision 只推进到本页最后一条并标 has_more，
    // 客户端循环拉取补齐积压，不能直接标最新版本跳过中间条目。
    const full = items.length >= 1000;
    const lastRevision = items.length ? Number(items[items.length - 1].revision) || since : since;
    return { revision: full ? lastRevision : Number(user.memory_revision || 0), items, has_more: full };
  }

  async function memoryPush(token, event) {
    const { user } = await authenticate(token);
    if (!Array.isArray(event.items) || event.items.length > 500) throw new CloudError('SYNC_FIELD_REJECTED', '同步记录数量无效');
    const items = event.items.map(validateSyncItem);
    let userRevision = Number(user.memory_revision || 0);
    const accepted = [];
    const conflicts = [];
    for (const item of items) {
      const existing = await store.getMemory(user._id, item.sync_id);
      if (existing && Number(existing.revision) > item.base_revision &&
          (existing.content !== item.content || Boolean(existing.deleted) !== item.deleted)) {
        conflicts.push({
          sync_id: existing.sync_id, content: existing.content, source: existing.source || '',
          level: existing.level || 'user', project_id: existing.project_id || '',
          updated_at_ms: Number(existing.updated_at_ms) || 0, deleted: Boolean(existing.deleted),
          revision: Number(existing.revision)
        });
        continue;
      }
      const revision = Math.max(userRevision, Number(existing && existing.revision) || 0, item.base_revision) + 1;
      await store.upsertMemory(user._id, item, revision);
      userRevision = revision;
      accepted.push({ sync_id: item.sync_id, revision });
    }
    if (userRevision !== Number(user.memory_revision || 0)) {
      await store.updateUser(user._id, { memory_revision: userRevision });
    }
    return { revision: userRevision, accepted, conflicts };
  }

  function escapeHtml(text) {
    return String(text == null ? '' : text).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));
  }
  function shareErrorPage(message) {
    return '<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>分享已失效</title><style>body{font-family:"Microsoft YaHei",sans-serif;background:#EEF3FA;margin:0;padding:60px 20px;color:#1F1F1F}main{max-width:560px;margin:0 auto;background:#fff;border-radius:18px;padding:36px}button{height:40px;padding:0 18px;border:none;border-radius:10px;background:#274B73;color:#fff;font-size:15px}</style></head><body><main><h1>分享已失效</h1><p>' + escapeHtml(message) + '</p></main></body></html>';
  }
  async function shareCreate(rawToken, event) {
    const { user } = await authenticate(rawToken);
    const artifact = event.artifact && typeof event.artifact === 'object' ? event.artifact : null;
    if (!artifact) throw new CloudError('SHARE_ARTIFACT_REQUIRED', '缺少要分享的产物');
    const title = String(artifact.title || '产物').slice(0, 120);
    const kind = String(artifact.kind || 'doc').slice(0, 20);
    const content = String(artifact.content == null ? '' : artifact.content);
    if (content.length > 512 * 1024) throw new CloudError('SHARE_CONTENT_TOO_LARGE', '分享内容超过 512KiB');
    const days = Number(event.days) || 0;
    if (![0, 7, 30].includes(days)) throw new CloudError('SHARE_DAYS_INVALID', '有效期仅支持 7 天、30 天或长期');
    const code = String(event.code || '').trim().toUpperCase();
    if (code && !/^[A-Z0-9]{4}$/.test(code)) throw new CloudError('SHARE_CODE_INVALID', '提取码须为 4 位字母或数字');
    const token = randomHex(24);
    const expiresAt = days ? now() + days * 24 * 60 * 60 * 1000 : 0;
    const base = publicBaseUrl.replace(/\/$/, '');
    if (!base) throw new CloudError('SHARE_NOT_CONFIGURED', '分享服务未配置 PUBLIC_BASE_URL');
    await store.saveArtifactShare({
      token,
      user_id: user._id,
      artifact_id: String(artifact.id || ''),
      title,
      kind,
      version: Number(artifact.version) || 0,
      content,
      code_hash: code ? sha256Hex(code) : '',
      enabled: true,
      created_at_ms: now(),
      expires_at_ms: expiresAt
    });
    return { url: base + '/share.html?action=share_view&token=' + encodeURIComponent(token), token, expires_at_ms: expiresAt };
  }
  async function shareRevoke(rawToken, event) {
    const { user } = await authenticate(rawToken);
    const artifactId = String(event.artifact_id || '');
    if (!artifactId) throw new CloudError('SHARE_ARTIFACT_REQUIRED', '缺少产物标识');
    await store.revokeArtifactShare(user._id, artifactId);
    return { revoked: true };
  }
  async function shareView(event) {
    const token = String(event.token || event.share_token || '');
    if (!token) return { html: shareErrorPage('链接不完整') };
    const share = await store.getArtifactShare(token);
    if (!share || !share.enabled) return { html: shareErrorPage('链接已关闭或不存在') };
    if (Number(share.expires_at_ms) && Number(share.expires_at_ms) <= now()) return { html: shareErrorPage('链接已过期') };
    if (share.code_hash) {
      const code = String(event.code || '').trim().toUpperCase();
      if (!code) {
        return { html: '<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>' + escapeHtml(share.title) + '</title><style>body{font-family:"Microsoft YaHei",sans-serif;background:#EEF3FA;margin:0;padding:60px 20px;color:#1F1F1F}main{max-width:560px;margin:0 auto;background:#fff;border-radius:18px;padding:36px}input{height:42px;border:1px solid #D4D4D1;border-radius:10px;padding:0 12px;font-size:16px;width:180px;margin-right:10px}button{height:42px;padding:0 18px;border:none;border-radius:10px;background:#274B73;color:#fff;font-size:15px}</style></head><body><main><h1>' + escapeHtml(share.title) + '</h1><p>这个分享需要提取码。</p><form method="get"><input type="hidden" name="action" value="share_view"><input type="hidden" name="token" value="' + escapeHtml(token) + '"><input name="code" maxlength="4" placeholder="4 位提取码"><button type="submit">查看</button></form></main></body></html>' };
      }
      if (sha256Hex(code) !== share.code_hash) return { html: shareErrorPage('提取码错误') };
    }
    return { html: '<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>' + escapeHtml(share.title) + '</title><style>body{font-family:"Microsoft YaHei",sans-serif;background:#EEF3FA;margin:0;padding:40px 20px;color:#1F1F1F}main{max-width:900px;margin:0 auto;background:#fff;border-radius:18px;padding:32px}h1{font-size:24px;margin-top:0}pre{white-space:pre-wrap;word-break:break-word;font:14px/1.8 "Microsoft YaHei",monospace}</style></head><body><main><h1>' + escapeHtml(share.title) + '</h1><pre>' + escapeHtml(share.content) + '</pre></main></body></html>' };
  }

  const USAGE_EVENT_FIELDS = new Set(['id', 'channel_id', 'model', 'task_id', 'input_tokens', 'output_tokens', 'total_tokens', 'success', 'duration_ms', 'at_ms']);
  function usageInt(value, name, min, max, nullable) {
    if (value == null) {
      if (nullable) return null;
      throw new CloudError('USAGE_FIELD_INVALID', name + ' 缺失');
    }
    if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < min || value > max) {
      throw new CloudError('USAGE_FIELD_INVALID', name + ' 无效');
    }
    return value;
  }
  function usageString(value, name, maxLen) {
    if (typeof value !== 'string' || !value.trim() || value.length > maxLen || /[\u0000-\u001f\u007f]/.test(value)) {
      throw new CloudError('USAGE_FIELD_INVALID', name + ' 无效');
    }
    return value;
  }
  function validateUsageEvent(item) {
    if (!item || typeof item !== 'object' || Array.isArray(item)) throw new CloudError('USAGE_FIELD_INVALID', '用量事件格式无效');
    for (const key of Object.keys(item)) {
      if (!USAGE_EVENT_FIELDS.has(key)) throw new CloudError('USAGE_FIELD_REJECTED', '用量事件含白名单外字段：' + key);
    }
    if (typeof item.success !== 'boolean') throw new CloudError('USAGE_FIELD_INVALID', 'success 无效');
    const atMs = usageInt(item.at_ms, 'at_ms', 1577836800000, now() + 7 * 24 * 60 * 60 * 1000, false);
    return {
      event_id: usageInt(item.id, 'id', 1, Number.MAX_SAFE_INTEGER, false),
      channel_id: usageString(item.channel_id, 'channel_id', 128),
      model: usageString(item.model, 'model', 256),
      task_id: usageInt(item.task_id, 'task_id', 0, Number.MAX_SAFE_INTEGER, true),
      input_tokens: usageInt(item.input_tokens, 'input_tokens', 0, 1000000000000, true),
      output_tokens: usageInt(item.output_tokens, 'output_tokens', 0, 1000000000000, true),
      total_tokens: usageInt(item.total_tokens, 'total_tokens', 0, 1000000000000, true),
      success: item.success,
      duration_ms: usageInt(item.duration_ms, 'duration_ms', 0, 30 * 24 * 60 * 60 * 1000, false),
      at_ms: atMs
    };
  }
  async function usageUpload(token, event) {
    const { user } = await authenticate(token);
    if (event.schema_version != null && event.schema_version !== 1) {
      throw new CloudError('USAGE_SCHEMA_UNSUPPORTED', '用量上行 schema_version 仅支持 1');
    }
    const client = usageString(event.client == null ? 'yanban-desktop' : event.client, 'client', 64);
    if (!/^[A-Za-z0-9._-]+$/.test(client)) throw new CloudError('USAGE_FIELD_INVALID', 'client 无效');
    if (!Array.isArray(event.events) || event.events.length > 100) {
      throw new CloudError('USAGE_BATCH_INVALID', '用量事件数量无效（单批最多 100 条）');
    }
    if (JSON.stringify(event.events).length > 256 * 1024) {
      throw new CloudError('USAGE_BATCH_TOO_LARGE', '用量上行载荷超过 256KiB');
    }
    const items = event.events.map(validateUsageEvent);
    // 幂等键：用户+客户端+本地事件 id+事件内容哈希。桌面端 id 是本机自增，
    // 同一用户多台电脑 id 会撞号，只用 id 会误吞另一台的事件；内容哈希使
    // 真重复（同机重传）去重、不同事件（内容/at_ms 不同）各记一条。
    const docsById = new Map();
    let duplicates = 0;
    for (const item of items) {
      const contentKey = [item.event_id, item.channel_id, item.model, item.task_id, item.input_tokens,
        item.output_tokens, item.total_tokens, item.success, item.duration_ms, item.at_ms].join('|');
      const docId = sha256Hex(user._id + '|' + client + '|' + contentKey);
      if (docsById.has(docId)) { duplicates += 1; continue; }
      docsById.set(docId, {
        _id: docId, user_id: user._id, client, schema_version: 1,
        ...item, uploaded_at_ms: now()
      });
    }
    const docs = Array.from(docsById.values());
    const existing = new Set(await store.getExistingUsageIds(docs.map((d) => d._id)));
    const fresh = docs.filter((d) => !existing.has(d._id));
    duplicates += docs.length - fresh.length;
    if (fresh.length) await store.saveUsageEvents(fresh);
    return {
      accepted: fresh.length,
      duplicates,
      received: items.length,
      cursor: items.reduce((max, item) => Math.max(max, item.event_id), 0)
    };
  }
  async function msyncPush(token, event) {
    const { user } = await authenticate(token);
    if (!Array.isArray(event.items) || event.items.length > MSYNC_MAX_ITEMS) {
      throw new CloudError('MSYNC_BATCH_INVALID', '同步批次无效（单批最多 100 条）');
    }
    const items = event.items.map(validateMsyncItem);
    const syncedAt = now();
    const docs = items.map((item) => ({
      _id: sha256Hex(user._id + '|' + item.kind + '|' + item.sync_id).slice(0, 32),
      kind: 'msync',
      sync_kind: item.kind,
      sync_id: item.sync_id,
      user_id: user._id,
      payload: item.payload,
      updated_at_ms: item.updated_at_ms,
      deleted: item.deleted,
      synced_at_ms: syncedAt
    }));
    if (docs.length) await store.msyncUpsert(docs);
    return { accepted: docs.length, synced_at_ms: syncedAt };
  }

  async function msyncPull(token, event) {
    const { user } = await authenticate(token);
    let kinds = null;
    if (event.kinds != null) {
      if (!Array.isArray(event.kinds) || event.kinds.length > 8) throw new CloudError('MSYNC_KINDS_INVALID', '同步类型无效');
      const cleaned = event.kinds.map((value) => String(value || '').trim());
      for (const kind of cleaned) {
        if (!MSYNC_KINDS.has(kind)) throw new CloudError('MSYNC_KINDS_INVALID', '同步类型无效：' + kind);
      }
      kinds = cleaned;
    }
    const since = Number(event.since_ms);
    if (event.since_ms != null && (!Number.isFinite(since) || since < 0)) {
      throw new CloudError('MSYNC_SINCE_INVALID', 'since_ms 无效');
    }
    const includeDeleted = event.include_deleted === true;
    const items = await store.msyncPull(user._id, kinds, Number.isFinite(since) ? since : 0, includeDeleted);
    return { items, server_time_ms: now() };
  }

  function validateTaskTitle(value) {
    const title = String(value == null ? '' : value).trim();
    if (!title || title.length > 120 || /[\u0000-\u001f\u007f]/.test(title)) {
      throw new CloudError('MTASK_TITLE_INVALID', '任务标题须为 1–120 个字符');
    }
    return title;
  }

  function validateTaskContent(value) {
    const content = String(value == null ? '' : value);
    if (content.length > 8000) throw new CloudError('MTASK_CONTENT_TOO_LARGE', '任务内容超过 8000 字');
    if (content.includes('\u0000')) throw new CloudError('MTASK_CONTENT_INVALID', '任务内容包含无效字符');
    return content;
  }

  async function mtaskCreate(token, event) {
    const { user } = await authenticate(token);
    const title = validateTaskTitle(event.title);
    const content = validateTaskContent(event.content);
    const projectSyncId = String(event.project_sync_id == null ? '' : event.project_sync_id).trim().slice(0, 128);
    const model = String(event.model == null ? '' : event.model).trim().slice(0, 128);
    const conversationSyncId = String(event.conversation_sync_id == null ? '' : event.conversation_sync_id).trim().slice(0, 128);
    const taskKind = event.task_kind === 'followup' ? 'followup' : 'task';
    const parentTaskId = String(event.parent_task_id == null ? (event.followup_of == null ? '' : event.followup_of) : event.parent_task_id).trim().slice(0, 128);
    const thinking = ['low', 'medium', 'high', 'max'].includes(event.thinking) ? event.thinking : '';
    const permission = ['ask', 'session', 'auto', 'readonly'].includes(event.permission) ? event.permission : '';
    const taskId = random(16);
    const ts = now();
    const task = {
      task_id: taskId,
      title,
      content,
      project_sync_id: projectSyncId,
      status: 'pending',
      created_at_ms: ts,
      updated_at_ms: ts,
      result: '',
      claimed_at_ms: 0,
      started_at_ms: 0,
      finished_at_ms: 0,
      device: '',
      model,
      conversation_sync_id: conversationSyncId,
      task_kind: taskKind,
      parent_task_id: parentTaskId,
      retry_of: '',
      thinking,
      permission,
      approval_id: '',
      steps: []
    };
    await store.saveTask({ _id: taskId, kind: 'mtask', user_id: user._id, ...task });
    return { task: publicTask(task) };
  }

  async function mtaskList(token, event) {
    const { user } = await authenticate(token);
    const limitRaw = Number(event && event.limit);
    const limit = Number.isFinite(limitRaw) ? Math.min(100, Math.max(1, Math.floor(limitRaw))) : 50;
    let docs = (await store.listTasks(user._id, limit)).filter((doc) => doc.status !== 'deleted');
    const conv = String((event && event.conversation_sync_id) || '').trim();
    if (conv) docs = docs.filter((doc) => (doc.conversation_sync_id || '') === conv);
    const statusFilter = String((event && event.status) || '').trim();
    if (statusFilter) docs = docs.filter((doc) => (doc.status || '') === statusFilter);
    return {
      items: docs.map((doc) => {
        const task = publicTask(doc);
        const wantFull = event && event.task_id && String(event.task_id) === task.task_id;
        task.result_truncated = !wantFull && task.result.length > MTASK_LIST_SUMMARY_MAX;
        if (!wantFull) task.result = task.result.slice(0, MTASK_LIST_SUMMARY_MAX);
        return task;
      })
    };
  }

  async function mtaskPoll(token, event) {
    const { user } = await authenticate(token);
    const device = String(event.device == null ? '' : event.device).trim().slice(0, 120);
    const claimed = await store.mtaskClaimPending(user._id, device, now());
    return { items: claimed.map(publicTask) };
  }

  async function mtaskUpdate(token, event) {
    const { user } = await authenticate(token);
    const taskId = String(event.task_id == null ? '' : event.task_id).trim();
    if (!taskId || taskId.length > 64) throw new CloudError('MTASK_NOT_FOUND', '任务不存在');
    const status = String(event.status || '').trim();
    if (!MTASK_STATUSES.has(status)) throw new CloudError('MTASK_STATUS_INVALID', '任务状态无效');
    const result = String(event.result == null ? '' : event.result);
    if (result.length > MTASK_RESULT_MAX) throw new CloudError('MTASK_RESULT_TOO_LARGE', '任务结果超过 16000 字');
    const existing = await store.getTask(user._id, taskId);
    if (!existing) throw new CloudError('MTASK_NOT_FOUND', '任务不存在或不属于当前账号');
    const ts = now();
    const patch = { status, result, updated_at_ms: ts };
    if (event.approval_id != null) patch.approval_id = String(event.approval_id).trim().slice(0, 128);
    if (event.steps != null) {
      if (!Array.isArray(event.steps) || event.steps.length > 50) throw new CloudError('MTASK_STEPS_INVALID', '执行步骤无效（最多 50 步）');
      patch.steps = event.steps.map((step) => {
        const item = step && typeof step === 'object' ? step : {};
        return {
          label: String(item.label == null ? '' : item.label).slice(0, 120),
          status: ['pending', 'running', 'done', 'failed', 'waiting'].includes(item.status) ? item.status : 'pending',
          detail: String(item.detail == null ? '' : item.detail).slice(0, 500)
        };
      }).filter((step) => step.label);
    }
    if (status === 'running' || status === 'waiting_approval') {
      if (!existing.started_at_ms) patch.started_at_ms = ts;
    } else {
      patch.finished_at_ms = ts;
    }
    await store.updateTask(taskId, patch);
    return { task: publicTask({ ...existing, ...patch }) };
  }


  // ---- 小程序完整版（1.0.6）：项目增删改 / 追问 / 取消重试 / 收藏 / 设备 / 设置 ----
  function msyncDocId(userId, kind, syncId) {
    return sha256Hex(userId + '|' + kind + '|' + syncId).slice(0, 32);
  }
  async function msyncGetPayload(userId, kind, syncId) {
    if (typeof store.msyncGet !== 'function') return null;
    const doc = await store.msyncGet(userId, kind, syncId);
    if (!doc || doc.deleted) return null;
    try { return { doc, payload: JSON.parse(doc.payload || '{}') }; } catch (error) { return { doc, payload: {} }; }
  }
  async function msyncWritePayload(userId, kind, syncId, payload, deleted) {
    const ts = now();
    const doc = {
      _id: msyncDocId(userId, kind, syncId),
      kind: 'msync', sync_kind: kind, sync_id: syncId, user_id: userId,
      payload: JSON.stringify(payload), updated_at_ms: ts,
      deleted: deleted === true, synced_at_ms: ts
    };
    await store.msyncUpsert([doc]);
    return doc;
  }
  async function mprojectSave(token, event) {
    const { user } = await authenticate(token);
    const name = String(event.name == null ? '' : event.name).trim();
    if (!name || name.length > 60 || /[\u0000-\u001f\u007f]/.test(name)) {
      throw new CloudError('MPROJECT_NAME_INVALID', '项目名称须为 1–60 个字符');
    }
    const description = String(event.description == null ? '' : event.description).trim().slice(0, 500);
    let syncId = String(event.sync_id == null ? '' : event.sync_id).trim().slice(0, 128);
    const existing = syncId ? await msyncGetPayload(user._id, 'project', syncId) : null;
    if (!syncId) syncId = 'mini-' + random(12);
    const payload = Object.assign({}, existing ? existing.payload : {}, {
      name, description, origin: existing && existing.payload.origin ? existing.payload.origin : 'mini',
      updated_at_ms: now()
    });
    if (payload.task_count == null) payload.task_count = 0;
    await msyncWritePayload(user._id, 'project', syncId, payload, false);
    return { project: { sync_id: syncId, name, description, task_count: payload.task_count || 0, updated_at_ms: payload.updated_at_ms } };
  }
  async function mprojectDelete(token, event) {
    const { user } = await authenticate(token);
    const syncId = String(event.sync_id == null ? '' : event.sync_id).trim().slice(0, 128);
    if (!syncId) throw new CloudError('MPROJECT_NOT_FOUND', '项目不存在');
    const existing = await msyncGetPayload(user._id, 'project', syncId);
    if (!existing) throw new CloudError('MPROJECT_NOT_FOUND', '项目不存在或已删除');
    await msyncWritePayload(user._id, 'project', syncId, existing.payload, true);
    return { deleted: true, sync_id: syncId };
  }
  async function mconversationFollowup(token, event) {
    const content = validateTaskContent(event.content);
    if (!content.trim()) throw new CloudError('MTASK_CONTENT_INVALID', '追问内容不能为空');
    const conversationSyncId = String(event.conversation_sync_id == null ? '' : event.conversation_sync_id).trim().slice(0, 128);
    const titleRaw = String(event.title == null ? '' : event.title).trim().slice(0, 100);
    const title = validateTaskTitle(titleRaw ? '追问：' + titleRaw : '追问：' + content.trim().slice(0, 40));
    return mtaskCreate(token, {
      title, content,
      project_sync_id: event.project_sync_id,
      model: event.model,
      thinking: event.thinking,
      permission: event.permission,
      conversation_sync_id: conversationSyncId,
      task_kind: 'followup'
    });
  }
  async function mtaskCancel(token, event) {
    const { user } = await authenticate(token);
    const taskId = String(event.task_id == null ? '' : event.task_id).trim();
    const existing = taskId ? await store.getTask(user._id, taskId) : null;
    if (!existing) throw new CloudError('MTASK_NOT_FOUND', '任务不存在或不属于当前账号');
    if (existing.status === 'done' || existing.status === 'failed' || existing.status === 'cancelled') {
      throw new CloudError('MTASK_NOT_CANCELLABLE', '任务已结束，不能取消');
    }
    const ts = now();
    const patch = { status: 'cancelled', updated_at_ms: ts, finished_at_ms: ts };
    await store.updateTask(taskId, patch);
    return { task: publicTask({ ...existing, ...patch }) };
  }
  async function mtaskRetry(token, event) {
    const { user } = await authenticate(token);
    const taskId = String(event.task_id == null ? '' : event.task_id).trim();
    const existing = taskId ? await store.getTask(user._id, taskId) : null;
    if (!existing) throw new CloudError('MTASK_NOT_FOUND', '任务不存在或不属于当前账号');
    if (existing.status !== 'failed' && existing.status !== 'cancelled') {
      throw new CloudError('MTASK_NOT_RETRYABLE', '只有失败或已取消的任务可以重试');
    }
    const created = await mtaskCreate(token, {
      title: existing.title, content: existing.content,
      project_sync_id: existing.project_sync_id, model: existing.model,
      conversation_sync_id: existing.conversation_sync_id,
      thinking: existing.thinking || '',
      permission: existing.permission || '',
      task_kind: existing.task_kind || 'task',
      parent_task_id: existing.parent_task_id || ''
    });
    await store.updateTask(created.task.task_id, { retry_of: taskId });
    created.task.retry_of = taskId;
    return created;
  }
  async function martifactFavorite(token, event) {
    const { user } = await authenticate(token);
    const syncId = String(event.sync_id == null ? '' : event.sync_id).trim().slice(0, 128);
    if (!syncId) throw new CloudError('MARTIFACT_NOT_FOUND', '产物不存在');
    const existing = await msyncGetPayload(user._id, 'artifact', syncId);
    if (!existing) throw new CloudError('MARTIFACT_NOT_FOUND', '产物不存在或尚未同步');
    const favorite = event.favorite === true;
    const payload = Object.assign({}, existing.payload, { favorite });
    await msyncWritePayload(user._id, 'artifact', syncId, payload, false);
    return { sync_id: syncId, favorite };
  }
  async function mdeviceList(token) {
    const { user } = await authenticate(token);
    const items = await store.msyncPull(user._id, ['device'], 0);
    const ts = now();
    const devices = items.map((item) => {
      let payload = {};
      try { payload = JSON.parse(item.payload || '{}'); } catch (error) { payload = {}; }
      const lastSeen = Number(payload.last_seen_ms || item.updated_at_ms || 0);
      return {
        sync_id: item.sync_id,
        name: payload.name || '桌面电脑',
        platform: payload.platform || '',
        app_version: payload.app_version || '',
        last_seen_ms: lastSeen,
        online: lastSeen > 0 && ts - lastSeen <= 5 * 60 * 1000
      };
    }).sort((a, b) => b.last_seen_ms - a.last_seen_ms);
    return { items: devices, server_time_ms: ts };
  }
  async function msettingsGet(token) {
    const { user } = await authenticate(token);
    const existing = await msyncGetPayload(user._id, 'setting', 'mini-settings');
    const payload = existing ? existing.payload : {};
    return { settings: { notify: payload.notify !== false, sync: payload.sync !== false } };
  }
  async function msettingsSave(token, event) {
    const { user } = await authenticate(token);
    const settings = { notify: event.notify !== false, sync: event.sync !== false, updated_at_ms: now() };
    await msyncWritePayload(user._id, 'setting', 'mini-settings', settings, false);
    return { settings: { notify: settings.notify, sync: settings.sync } };
  }

  // ---- 小程序 1.0.7：排队编辑/删除 + 审批直批 ----
  // 审批数据来源：桌面研伴经 msync_push(kind=approval) 上报，payload 含
  // {title, detail, task_id, conversation_sync_id, status:'pending', created_at_ms}。
  // 手机决定写回同一条 approval 记录，桌面经 msync_pull(kinds=['approval']) 读回执行。
  // 桌面未上报时列表为空，手机如实显示空态，不造假。
  async function mtaskEdit(token, event) {
    const { user } = await authenticate(token);
    const taskId = String(event.task_id == null ? '' : event.task_id).trim();
    const existing = taskId ? await store.getTask(user._id, taskId) : null;
    if (!existing || existing.status === 'deleted') throw new CloudError('MTASK_NOT_FOUND', '任务不存在或不属于当前账号');
    if (existing.status !== 'pending') throw new CloudError('MTASK_NOT_EDITABLE', '只有排队中的任务可以编辑');
    const patch = { updated_at_ms: now() };
    if (event.title != null) patch.title = validateTaskTitle(event.title);
    if (event.content != null) {
      patch.content = validateTaskContent(event.content);
      if (!patch.content.trim()) throw new CloudError('MTASK_CONTENT_INVALID', '任务内容不能为空');
    }
    await store.updateTask(taskId, patch);
    return { task: publicTask({ ...existing, ...patch }) };
  }
  async function mtaskDelete(token, event) {
    const { user } = await authenticate(token);
    const taskId = String(event.task_id == null ? '' : event.task_id).trim();
    const existing = taskId ? await store.getTask(user._id, taskId) : null;
    if (!existing || existing.status === 'deleted') throw new CloudError('MTASK_NOT_FOUND', '任务不存在或不属于当前账号');
    if (existing.status === 'running' || existing.status === 'claimed' || existing.status === 'waiting_approval') {
      throw new CloudError('MTASK_NOT_DELETABLE', '任务执行中，请先取消再删除');
    }
    if (typeof store.deleteTask === 'function') await store.deleteTask(taskId);
    else await store.updateTask(taskId, { status: 'deleted', updated_at_ms: now() });
    return { deleted: true, task_id: taskId };
  }
  function publicApproval(syncId, payload, updatedAtMs) {
    return {
      approval_id: syncId,
      title: String(payload.title || '待审批操作').slice(0, 160),
      detail: String(payload.detail || '').slice(0, 2000),
      task_id: String(payload.task_id || ''),
      conversation_sync_id: String(payload.conversation_sync_id || ''),
      status: String(payload.status || 'pending'),
      feedback: String(payload.feedback || ''),
      created_at_ms: Number(payload.created_at_ms) || Number(updatedAtMs) || 0,
      decided_at_ms: Number(payload.decided_at_ms) || 0,
      source: 'desktop'
    };
  }
  async function mapprovalList(token, event) {
    const { user } = await authenticate(token);
    const items = await store.msyncPull(user._id, ['approval'], 0);
    const conv = String((event && event.conversation_sync_id) || '').trim();
    const list = items.map((item) => {
      let payload = {};
      try { payload = JSON.parse(item.payload || '{}'); } catch (error) { payload = {}; }
      return publicApproval(item.sync_id, payload, item.updated_at_ms);
    }).filter((a) => !conv || a.conversation_sync_id === conv)
      .sort((a, b) => {
        const rank = (x) => (x.status === 'pending' ? 0 : 1);
        return rank(a) - rank(b) || b.created_at_ms - a.created_at_ms;
      });
    return { items: list, server_time_ms: now() };
  }
  async function mapprovalDecide(token, event) {
    const { user } = await authenticate(token);
    const approvalId = String(event.approval_id == null ? '' : event.approval_id).trim().slice(0, 128);
    const decision = String(event.decision || '').trim();
    if (!['once', 'session', 'reject'].includes(decision)) throw new CloudError('MAPPROVAL_DECISION_INVALID', '审批决定无效');
    const feedback = String(event.feedback == null ? '' : event.feedback).trim().slice(0, 200);
    const existing = approvalId ? await msyncGetPayload(user._id, 'approval', approvalId) : null;
    if (!existing) throw new CloudError('MAPPROVAL_NOT_FOUND', '审批项不存在或尚未同步');
    if (String(existing.payload.status || 'pending') !== 'pending') {
      throw new CloudError('MAPPROVAL_DECIDED', '这条审批已经处理过了');
    }
    const status = decision === 'once' ? 'approved_once' : decision === 'session' ? 'approved_session' : 'rejected';
    const payload = Object.assign({}, existing.payload, {
      status, feedback, decided_at_ms: now(), decided_via: 'mini'
    });
    await msyncWritePayload(user._id, 'approval', approvalId, payload, false);
    return { approval: publicApproval(approvalId, payload, payload.decided_at_ms) };
  }

  const RELAY_BOX = /^[0-9a-f]{32}$/;
  // 旧帧 sid 为 8–32 位 hex；远程 MCP 帧用 mcp+hex 前缀区分，总长不超过 32。
  const RELAY_SID = /^(?:[0-9a-f]{8,32}|mcp[0-9a-f]{4,29})$/;
  const RELAY_SIDES = new Set(['h', 'c']);
  const RELAY_TTL_MS = 10 * 60 * 1000;
  function relayBox(value) {
    const box = String(value == null ? '' : value).trim();
    if (!RELAY_BOX.test(box)) throw new CloudError('RELAY_BOX_INVALID', '中继信箱标识无效');
    return box;
  }
  function relaySide(value) {
    const side = String(value == null ? '' : value).trim();
    if (!RELAY_SIDES.has(side)) throw new CloudError('RELAY_SIDE_INVALID', '中继端标识无效');
    return side;
  }
  async function relayPut(event) {
    const box = relayBox(event.box);
    const from = relaySide(event.from);
    const data = requireString(event.data, 'data', 700 * 1024);
    if (!/^[A-Za-z0-9+/]+={0,2}$/.test(data)) throw new CloudError('RELAY_DATA_INVALID', '中继帧编码无效');
    const sid = String(event.sid == null ? '' : event.sid).trim();
    if (sid && !RELAY_SID.test(sid)) throw new CloudError('RELAY_SID_INVALID', '中继会话标识无效');
    const seq = Math.max(0, Number(event.seq) || 0);
    const ts = now();
    const expireAt = ts + RELAY_TTL_MS;
    await store.relayPut({
      kind: 'frame', box, from, sid, seq, data,
      created_at_ms: ts, expire_at_ms: expireAt, acked: false
    });
    return { stored: true, expire_at_ms: expireAt };
  }
  async function relayPoll(event) {
    const box = relayBox(event.box);
    const side = relaySide(event.side);
    const ts = now();
    await store.relayCleanup(ts);
    const peerOnline = await store.relayPresence(box, side, ts, 60000);
    const docs = await store.relayPoll(box, side, ts);
    return {
      frames: docs.map((doc) => ({
        id: String(doc._id), from: doc.from, sid: doc.sid || '', seq: Number(doc.seq) || 0, data: doc.data
      })),
      peer_online: peerOnline,
      server_time_ms: ts
    };
  }
  async function relayAck(event) {
    const box = relayBox(event.box);
    const ids = Array.isArray(event.ids)
      ? event.ids.slice(0, 64).map((id) => String(id || '')).filter(Boolean)
      : [];
    const acked = await store.relayAck(box, ids);
    return { acked };
  }
  async function relayClaim(event) {
    const box = relayBox(event.box);
    const side = relaySide(event.side);
    const ts = now();
    await store.relayCleanup(ts);
    const peerOnline = await store.relayPresence(box, side, ts, 60000);
    return { claimed: true, peer_online: peerOnline, server_time_ms: ts };
  }
  async function relayPing(event) {
    const ts = now();
    await store.relayCleanup(ts);
    let peerOnline = false;
    if (event.box && event.side) {
      const box = relayBox(event.box);
      const side = relaySide(event.side);
      peerOnline = await store.relayPresence(box, side, ts, 60000);
    }
    return { alive: true, peer_online: peerOnline, server_time_ms: ts };
  }
  const ROUTE_HASH = /^[0-9a-f]{64}$/;
  const ROUTE_BOX = /^[0-9a-f]{32}$/;
  function routeHashOf(value) {
    const hash = String(value == null ? '' : value).trim().toLowerCase();
    if (!ROUTE_HASH.test(hash)) throw new CloudError('MCP_ROUTE_HASH_INVALID', '远程 MCP 路由标识无效');
    return hash;
  }
  function routeBoxOf(value) {
    const box = String(value == null ? '' : value).trim().toLowerCase();
    if (!ROUTE_BOX.test(box)) throw new CloudError('MCP_ROUTE_BOX_INVALID', '远程 MCP 信箱标识无效');
    return box;
  }
  function routeAssistantOf(value, required) {
    const name = String(value == null ? '' : value).trim();
    if (!name && !required) return '';
    if (!name || name.length > 48 || /[\u0000-\u001f\u007f]/.test(name)) {
      throw new CloudError('MCP_ROUTE_ASSISTANT_INVALID', '助理名称无效');
    }
    return name;
  }
  async function mcpRouteRegister(event) {
    const routeHash = routeHashOf(event.route_hash);
    const box = routeBoxOf(event.box);
    const bound = event.bound === true;
    const assistant = routeAssistantOf(event.assistant, bound);
    const expiresRaw = Number(event.expires != null ? event.expires : event.expires_ms);
    if (!bound && (!Number.isFinite(expiresRaw) || expiresRaw <= now())) {
      throw new CloudError('MCP_ROUTE_EXPIRED', '远程 MCP 路由有效期无效');
    }
    const existing = await store.getMcpRoute(routeHash);
    if (existing && existing.box !== box) throw new CloudError('MCP_ROUTE_CONFLICT', '远程 MCP 路由已存在');
    const isBound = bound || Boolean(existing && existing.bound === true);
    const doc = {
      kind: 'mcp_route',
      route_hash: routeHash,
      box,
      bound: isBound,
      assistant: assistant || (existing && existing.assistant) || '',
      expires_at_ms: isBound ? 0 : Math.floor(expiresRaw),
      created_at_ms: existing ? Number(existing.created_at_ms) || now() : now(),
      updated_at_ms: now()
    };
    await store.saveMcpRoute(doc);
    return { registered: true, bound: isBound, expires_at_ms: doc.expires_at_ms };
  }
  async function mcpRouteBind(event) {
    const routeHash = routeHashOf(event.route_hash);
    const box = routeBoxOf(event.box);
    const assistant = routeAssistantOf(event.assistant, true);
    const existing = await store.getMcpRoute(routeHash);
    if (!existing || existing.box !== box) throw new CloudError('MCP_ROUTE_NOT_FOUND', '远程 MCP 路由不存在');
    if (existing.bound !== true && Number(existing.expires_at_ms) <= now()) {
      throw new CloudError('MCP_ROUTE_EXPIRED', '远程 MCP 邀请已过期');
    }
    await store.saveMcpRoute({
      ...existing,
      kind: 'mcp_route',
      bound: true,
      assistant,
      expires_at_ms: 0,
      updated_at_ms: now()
    });
    return { bound: true, assistant };
  }
  async function mcpRouteRevoke(event) {
    const routeHash = routeHashOf(event.route_hash);
    const box = routeBoxOf(event.box);
    const existing = await store.getMcpRoute(routeHash);
    if (!existing) return { revoked: false };
    if (existing.box !== box) throw new CloudError('MCP_ROUTE_FORBIDDEN', '远程 MCP 路由校验失败');
    await store.deleteMcpRoute(routeHash);
    return { revoked: true };
  }
  async function lookupMcpRoute(token) {
    if (!token) throw new CloudError('MCP_UNAUTHORIZED', '缺少远程 MCP 连接令牌', 401);
    const routeHash = sha256Hex(token);
    const route = await store.getMcpRoute(routeHash);
    if (!route) throw new CloudError('MCP_UNAUTHORIZED', '远程 MCP 连接未注册或已被撤销/拒绝作废，请在研伴重新生成连接后再试', 401);
    if (route.bound !== true && Number(route.expires_at_ms) <= now()) {
      try { await store.deleteMcpRoute(routeHash); } catch (error) { /* best effort */ }
      throw new CloudError('MCP_UNAUTHORIZED', '远程 MCP 连接邀请已过期（尚未配对成功），请在研伴重新生成连接后再试', 401);
    }
    return route;
  }
  async function mcpForwardTool(route, name, args) {
    const sid = 'mcp' + random(8);
    const reqId = random(12);
    const ts = now();
    const data = Buffer.from(JSON.stringify({ req_id: reqId, name, arguments: args }), 'utf8').toString('base64');
    const frameId = await store.relayPut({
      kind: 'frame', box: route.box, from: 'c', sid, seq: 1, data,
      created_at_ms: ts, expire_at_ms: ts + RELAY_TTL_MS, acked: false
    });
    const waitMs = name === 'pair' ? mcpPairWaitMs : mcpCallWaitMs;
    // Poll deadline uses wall-clock so injected fixed test clocks do not hang the wait loop.
    const deadline = Date.now() + waitMs;
    let peerOnline = false;
    let lastHousekeeping = 0;
    while (true) {
      const tick = now();
      // 清理与在线探测降频：每轮只做一次 poll 查询，避免三连 DB 操作拖慢回帧感知。
      if (tick - lastHousekeeping >= 4000) {
        lastHousekeeping = tick;
        await store.relayCleanup(tick);
        const online = await store.relayPresence(route.box, 'c', tick, 60000);
        if (online) peerOnline = true;
      }
      const docs = await store.relayPoll(route.box, 'c', tick);
      const consumed = [];
      for (const doc of docs) {
        if ((doc.sid || '') !== sid) {
          // 清理上一次超时调用遗留的桌面回帧，避免占满 32 帧窗口。
          if (Number(doc.created_at_ms) && tick - Number(doc.created_at_ms) > 16000) consumed.push(doc._id);
          continue;
        }
        consumed.push(doc._id);
        let parsed = null;
        try {
          parsed = JSON.parse(Buffer.from(String(doc.data || ''), 'base64').toString('utf8'));
        } catch (error) { parsed = null; }
        if (parsed && parsed.req_id === reqId) {
          if (consumed.length) await store.relayAck(route.box, consumed);
          if (parsed.error != null) {
            return { content: [{ type: 'text', text: String(parsed.error) }], isError: true };
          }
          const text = parsed.result === undefined ? '' : JSON.stringify(parsed.result);
          return { content: [{ type: 'text', text }], isError: false };
        }
      }
      if (consumed.length) await store.relayAck(route.box, consumed);
      if (Date.now() >= deadline) break;
      await sleep(Math.min(150, Math.max(0, deadline - Date.now())));
    }
    if (name === 'pair') {
      // 区分桌面已收到待批准（帧已被桌面取走）与尚未收到（帧还在信箱/桌面不在线）。
      let received = peerOnline;
      if (typeof store.relayFrameExists === 'function') {
        try { received = !(await store.relayFrameExists(route.box, frameId)); } catch (error) { /* keep peerOnline */ }
      }
      return {
        content: [{
          type: 'text',
          text: received
            ? '桌面研伴已收到连接请求，正在等待用户点「允许」；点完后再次调用 pair 即完成配对'
            : '连接请求尚未被桌面研伴收到（桌面可能未运行或不在线），请确认研伴已打开后重试 pair'
        }],
        isError: true
      };
    }
    // 非 pair 请求桌面未取走时撤回，避免桌面稍后上线执行过期指令。
    try { await store.relayAck(route.box, [frameId]); } catch (error) { /* best effort */ }
    return {
      content: [{
        type: 'text',
        text: peerOnline ? '等待研伴执行超时，请确认研伴正在运行后重试' : '桌面端不在线，请确认研伴已运行后重试'
      }],
      isError: true
    };
  }
  function mcpRpcError(id, code, message) {
    return { jsonrpc: '2.0', id: id === undefined ? null : id, error: { code, message } };
  }
  function mcpResponse(statusCode, payload, extraHeaders) {
    const headers = { 'content-type': 'application/json; charset=utf-8', 'cache-control': 'no-store', ...(extraHeaders || {}) };
    return { statusCode, headers, body: payload === null ? '' : JSON.stringify(payload) };
  }
  async function mcpHttp(request) {
    const method = String((request && request.method) || 'POST').toUpperCase();
    if (method !== 'POST') {
      return { statusCode: 405, headers: { allow: 'POST', 'content-type': 'application/json; charset=utf-8' }, body: JSON.stringify(mcpRpcError(null, -32000, 'Method not allowed')) };
    }
    const query = (request && request.query) || {};
    const token = String((request && request.token) || query.t || '').trim();
    let route;
    try {
      route = await lookupMcpRoute(token);
    } catch (error) {
      if (error instanceof CloudError) return mcpResponse(error.status || 401, mcpRpcError(null, -32001, error.message));
      return mcpResponse(401, mcpRpcError(null, -32001, '远程 MCP 连接校验失败'));
    }
    if (request && request.parseError) return mcpResponse(400, mcpRpcError(null, -32700, 'Parse error'));
    const body = request && request.body;
    if (!body || typeof body !== 'object' || Array.isArray(body)) {
      return mcpResponse(400, mcpRpcError(null, -32600, 'Invalid Request'));
    }
    const id = body.id;
    const rpcMethod = typeof body.method === 'string' ? body.method : '';
    if (body.jsonrpc !== '2.0' || !rpcMethod) {
      return mcpResponse(200, mcpRpcError(id === undefined ? null : id, -32600, 'Invalid Request'));
    }
    if (id === undefined || rpcMethod.startsWith('notifications/')) {
      return { statusCode: 202, headers: { 'cache-control': 'no-store' }, body: '' };
    }
    const params = body.params && typeof body.params === 'object' ? body.params : {};
    if (rpcMethod === 'initialize') {
      const requested = params.protocolVersion;
      const version = mcp.PROTOCOL_VERSIONS.includes(requested) ? requested : mcp.PROTOCOL_VERSIONS[mcp.PROTOCOL_VERSIONS.length - 1];
      const result = {
        protocolVersion: version,
        capabilities: { tools: { listChanged: false } },
        serverInfo: { name: mcp.SERVER_NAME, version: mcp.SERVER_VERSION }
      };
      return mcpResponse(200, { jsonrpc: '2.0', id, result }, { 'mcp-session-id': random(16) });
    }
    if (rpcMethod === 'ping') return mcpResponse(200, { jsonrpc: '2.0', id, result: {} });
    if (rpcMethod === 'tools/list') return mcpResponse(200, { jsonrpc: '2.0', id, result: { tools: mcp.tools() } });
    if (rpcMethod === 'tools/call') {
      const name = typeof params.name === 'string' ? params.name : '';
      const args = params.arguments && typeof params.arguments === 'object' && !Array.isArray(params.arguments) ? params.arguments : {};
      if (!mcp.toolNames().includes(name)) {
        return mcpResponse(200, { jsonrpc: '2.0', id, result: { content: [{ type: 'text', text: '未知工具' }], isError: true } });
      }
      if (route.bound !== true && name !== 'pair') {
        return mcpResponse(200, {
          jsonrpc: '2.0', id,
          result: {
            content: [{ type: 'text', text: '尚未完成配对，请先在连接器调用 pair（只带助理名称与 confirm=true，不需要配对码），并在研伴界面点「允许」' }],
            isError: true
          }
        });
      }
      if (name === 'wait_complete') {
        // 短轮询：云端普通调用约 20 秒超时，单次等待压到 12 秒，超时回仍在运行而非失败。
        const want = Number(args.timeout_ms);
        args.timeout_ms = Number.isFinite(want) && want > 0 ? Math.min(want, 12000) : 12000;
      }
      const result = await mcpForwardTool(route, name, args);
      return mcpResponse(200, { jsonrpc: '2.0', id, result });
    }
    return mcpResponse(200, mcpRpcError(id, -32601, 'Method not found'));
  }
  async function mcpHttpAction(event) {
    const method = String(event.http_method || event.httpMethod || 'POST').toUpperCase();
    const token = String(event.token || '').trim();
    let rpcBody = null;
    let parseError = false;
    const rpc = event.rpc;
    if (typeof rpc === 'string') {
      const trimmed = rpc.trim();
      if (trimmed) {
        try { rpcBody = JSON.parse(trimmed); } catch (error) { parseError = true; }
      }
    } else if (rpc && typeof rpc === 'object') {
      rpcBody = rpc;
    }
    const result = await mcpHttp({
      method,
      token,
      query: token ? { t: token } : {},
      body: rpcBody,
      parseError
    });
    return { status: result.statusCode, body: result.body };
  }
  async function handle(event, context) {
    try {
      const action = String(event.action || '').trim();
      const bearer = (event.headers && (event.headers.authorization || event.headers.Authorization) || event.access_token || '').replace(/^Bearer\s+/i, '');
      let data;
      switch (action) {
        case 'register': data = await register(event); break;
        case 'login_password': data = await loginWithPassword(event); break;
        case 'wechat_scene_create': data = await sceneCreate(); break;
        case 'wechat_confirm': data = await sceneConfirm(context, event); break;
        case 'wechat_poll': data = await scenePoll(event); break;
        case 'refresh': data = await refresh(event); break;
        case 'logout': data = await logout(bearer); break;
        case 'session': { const { user } = await authenticate(bearer); data = publicUser(user); break; }
        case 'profile_update': data = await profileUpdate(bearer, event); break;
        case 'email_request': data = await emailRequest(bearer, event); break;
        case 'email_code_request': data = await emailCodeRequest(bearer, event); break;
        case 'email_code_verify': data = await emailCodeVerify(bearer, event); break;
        case 'password_reset_code': data = await passwordResetCode(event); break;
        case 'password_reset': data = await passwordReset(event); break;
        case 'release_notify': data = await releaseNotify(event); break;
        case 'mail_queue_poll': data = await mailQueuePoll(event); break;
        case 'mail_queue_ack': data = await mailQueueAck(event); break;
        case 'email_confirm': data = await emailConfirm(event); break;
        case 'phone_change': data = await phoneChange(bearer, event); break;
        case 'wechat_unbind': data = await wechatUnbind(bearer, event); break;
        case 'account_bind_password': data = await accountBindPassword(bearer, event); break;
        case 'avatar_upload': data = await avatarUpload(bearer, event); break;
        case 'avatar_download': data = await avatarDownload(bearer); break;
        case 'memory_pull': data = await memoryPull(bearer, event); break;
        case 'memory_push': data = await memoryPush(bearer, event); break;
        case 'share_create': data = await shareCreate(event.token || bearer, event); break;
        case 'share_revoke': data = await shareRevoke(event.token || bearer, event); break;
        case 'share_view': data = await shareView(event); break;
        case 'usage_upload': data = await usageUpload(bearer, event); break;
        case 'msync_push': data = await msyncPush(bearer, event); break;
        case 'msync_pull': data = await msyncPull(bearer, event); break;
        case 'mtask_create': data = await mtaskCreate(bearer, event); break;
        case 'mtask_list': data = await mtaskList(bearer, event); break;
        case 'mtask_poll': data = await mtaskPoll(bearer, event); break;
        case 'mtask_update': data = await mtaskUpdate(bearer, event); break;
        case 'mproject_save': data = await mprojectSave(bearer, event); break;
        case 'mproject_delete': data = await mprojectDelete(bearer, event); break;
        case 'mconversation_followup': data = await mconversationFollowup(bearer, event); break;
        case 'mtask_cancel': data = await mtaskCancel(bearer, event); break;
        case 'mtask_retry': data = await mtaskRetry(bearer, event); break;
        case 'martifact_favorite': data = await martifactFavorite(bearer, event); break;
        case 'mdevice_list': data = await mdeviceList(bearer); break;
        case 'msettings_get': data = await msettingsGet(bearer); break;
        case 'msettings_save': data = await msettingsSave(bearer, event); break;
        case 'mtask_edit': data = await mtaskEdit(bearer, event); break;
        case 'mtask_delete': data = await mtaskDelete(bearer, event); break;
        case 'mapproval_list': data = await mapprovalList(bearer, event); break;
        case 'mapproval_decide': data = await mapprovalDecide(bearer, event); break;
        case 'wechat_login': data = await wechatLogin(event); break;
        case 'relay_ping': data = await relayPing(event); break;
        case 'relay_put': data = await relayPut(event); break;
        case 'relay_poll': data = await relayPoll(event); break;
        case 'relay_ack': data = await relayAck(event); break;
        case 'relay_claim': data = await relayClaim(event); break;
        case 'mcp_route_register': data = await mcpRouteRegister(event); break;
        case 'mcp_route_bind': data = await mcpRouteBind(event); break;
        case 'mcp_route_revoke': data = await mcpRouteRevoke(event); break;
        case 'mcp_http': data = await mcpHttpAction(event); break;
        default: throw new CloudError('UNKNOWN_ACTION', '未知操作：' + action);
      }
      if (action === 'usage_upload') return { ok: true, accepted: data.accepted, duplicates: data.duplicates, data };
      return { ok: true, data };
    } catch (error) {
      if (error instanceof CloudError) return { ok: false, error: { code: error.code, message: error.message } };
      console.error('yanbanAuth internal error:', error && error.stack || error); return { ok: false, error: { code: 'INTERNAL', message: '云端处理失败：' + (error && error.message || String(error)) } };
    }
  }

  return { handle, publicUser, mcpHttp };
}

module.exports = { createService, validateSyncItem, validateMsyncItem, publicUser, SYNC_FIELDS, MSYNC_KINDS };
