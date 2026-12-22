'use strict';
const {
  CloudError, sha256Hex, randomHex, maskEmail, maskPhone,
  validateEmail, validateAccount, validatePassword, requireString
} = require('./util');

const SYNC_FIELDS = new Set(['sync_id', 'content', 'source', 'level', 'project_id', 'updated_at_ms', 'deleted', 'base_revision']);
const FORBIDDEN_FIELD_MARKERS = ['password', 'token', 'secret', 'api_key', 'apikey', 'credential', 'openid', 'private_key', 'authorization'];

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
    wechat_bound: Boolean(user.wechat_openid),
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
      if (buffer && buffer.length) qrImage = 'data:image/png;base64,' + Buffer.from(buffer).toString('base64');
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

  async function sceneConfirm(context, event) {
    const sceneValue = String(event.qr_scene || event.scene || '').trim();
    if (!sceneValue) throw new CloudError('SCENE_EXPIRED', '二维码参数缺失');
    const openid = context && (context.OPENID || context.openid);
    if (!openid) throw new CloudError('SCENE_EXPIRED', '未取得微信 openid（请从小程序内调用）');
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
    const link = publicBaseUrl.replace(/\/$/, '') + '/yanbanAuth?action=email_confirm&token=' + tokenValue;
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
    const hash = String(event.sha256 || '').toLowerCase();
    if (!/^[0-9a-f]{64}$/.test(hash)) throw new CloudError('INVALID_AVATAR', '头像哈希无效');
    const buffer = Buffer.from(String(event.bytes_base64 || ''), 'base64');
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
    return { revision: Number(user.memory_revision || 0), items };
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
    return { url: base + '/yanbanAuth?action=share_view&token=' + encodeURIComponent(token), token, expires_at_ms: expiresAt };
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
        default: throw new CloudError('UNKNOWN_ACTION', '未知操作：' + action);
      }
      return { ok: true, data };
    } catch (error) {
      if (error instanceof CloudError) return { ok: false, error: { code: error.code, message: error.message } };
      return { ok: false, error: { code: 'INTERNAL', message: '云端处理失败' } };
    }
  }

  return { handle, publicUser };
}

module.exports = { createService, validateSyncItem, publicUser, SYNC_FIELDS };
