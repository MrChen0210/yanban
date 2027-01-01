'use strict';
// CloudBase database/cloud-storage adapter. All reads/writes happen server-side;
// database security rules deny direct client access (see cloudbase/README.md).
function createCloudStore(db, cloud) {
  const _ = db.command;
  const users = db.collection('yanban_users');
  const sessions = db.collection('yanban_sessions');
  const scenes = db.collection('yanban_login_scenes');
  const emails = db.collection('yanban_email_tokens');
  const memories = db.collection('yanban_memories');
  const artifactShares = db.collection('yanban_artifact_shares');
  const usage = db.collection('yanban_usage');
  const relayFrames = db.collection('yanban_memories') /* relay frames share existing collection; pgdoc env cannot create collections via CLI, docs distinguished by kind/box fields, 10min expiry */;

  async function one(query) {
    const result = await query.limit(1).get();
    return result.data && result.data[0] ? result.data[0] : null;
  }
  function updatedCount(result) {
    if (!result) return 0;
    if (result.stats) {
      const value = result.stats.updated != null ? result.stats.updated : result.stats.modified;
      return Number(value) || 0;
    }
    if (result.updated != null) return Number(result.updated) || 0;
    if (result.updatedCount != null) return Number(result.updatedCount) || 0;
    return 0;
  }
  // @cloudbase/node-sdk doc(id).get() returns data as an array ([doc] or []),
  // unlike wx-server-sdk which returns the document object directly.
  function docData(result) {
    const data = result && result.data;
    if (Array.isArray(data)) return data[0] || null;
    return data || null;
  }

  return {
    async findUserByAccount(account) {
      if (!account) return null;
      return one(users.where({ account }));
    },
    async findUserByOpenid(openid) {
      if (!openid) return null;
      return one(users.where({ openid }));
    },
    async findUserByEmail(email) {
      if (!email) return null;
      return one(users.where({ email }));
    },
    async getUser(id) {
      try {
        const result = await users.doc(id).get();
        return docData(result);
      } catch (error) {
        return null;
      }
    },
    async createUser(data) {
      // Mint the id here and set() by doc id, same pattern as scenes/sessions.
      const id = require('crypto').randomBytes(16).toString('hex');
      await users.doc(id).set(data);
      return { _id: id, ...data };
    },
    async updateUser(id, patch) {
      await users.doc(id).update(patch);
      return this.getUser(id);
    },
    async saveScene(doc) {
      const { _id, ...rest } = doc; await scenes.doc(_id).set(rest);
    },
    async getScene(scene) {
      try {
        const result = await scenes.doc(scene).get();
        return docData(result);
      } catch (error) {
        return null;
      }
    },
    async updateScene(scene, patch) {
      await scenes.doc(scene).update(patch);
    },
    async createSession(doc) {
      await sessions.doc(doc.access_hash).set(doc);
    },
    async getSessionByAccessHash(hash) {
      try { const result = await sessions.doc(hash).get(); return docData(result); } catch (error) { return null; }
    },
    async getSessionByRefreshHash(hash) {
      return one(sessions.where({ refresh_hash: hash }));
    },
    async deleteSession(refreshHash) {
      try { await sessions.where({ refresh_hash: refreshHash }).remove(); } catch (error) { /* best effort */ }
    },
    async enqueueMail(job) {
      const id = 'mail_' + require('crypto').randomBytes(12).toString('hex');
      await memories.doc(id).set({ kind: 'mail_job', status: 'pending', ...job });
      return id;
    },
    async listMailJobs(limit) {
      const result = await memories.where({ kind: 'mail_job', status: 'pending' }).limit(Math.min(limit || 50, 200)).get();
      return result.data || [];
    },
    async ackMailJob(id, ok, error) {
      try { await memories.doc(id).update({ status: ok ? 'sent' : 'failed', error: String(error || ''), sent_at_ms: Date.now() }); } catch (e) {}
    },
    async listVerifiedEmailUsers(limit) {
      const result = await users.where({ email_verified: true }).limit(Math.min(limit || 500, 1000)).get();
      return (result.data || []).filter((u) => u && u.email);
    },
    async createEmailToken(doc) {
      const { _id, ...rest } = doc; await emails.doc(_id).set(rest);
    },
    async getEmailToken(hash) {
      try { const result = await emails.doc(hash).get(); return docData(result); } catch (error) { return null; }
    },
    async updateEmailToken(hash, patch) {
      await emails.doc(hash).update(patch);
    },
    async deleteEmailToken(hash) {
      try { await emails.doc(hash).remove(); } catch (error) { /* best effort */ }
    },
    async pullMemories(userId, since) {
      const query = memories.where({ userId, revision: _.gt(Number(since) || 0) }).orderBy('revision', 'asc').limit(1000);
      const result = await query.get();
      return (result.data || []).map(({ userId: _userId, ...item }) => item);
    },
    async getMemory(userId, syncId) {
      return one(memories.where({ userId, sync_id: syncId }));
    },
    async upsertMemory(userId, item, revision) {
      const id = userId + '_' + item.sync_id;
      const data = { ...item, userId, revision, synced_at_ms: Date.now() };
      await memories.doc(id).set(data);
    },
    async uploadAvatar(userId, extension, buffer) {
      const cloudPath = 'avatars/' + userId + '/avatar.' + extension;
      const result = await cloud.uploadFile({ cloudPath, fileContent: buffer });
      return result.fileID;
    },
    async downloadAvatar(fileID) {
      const result = await cloud.downloadFile({ fileID });
      return result.fileContent;
    },
    async saveArtifactShare(doc) {
      await artifactShares.doc(doc.token).set(doc);
    },
    async getArtifactShare(token) {
      try { const result = await artifactShares.doc(token).get(); return docData(result); } catch (error) { return null; }
    },
    async revokeArtifactShare(userId, artifactId) {
      await artifactShares.where({ user_id: userId, artifact_id: String(artifactId), enabled: true }).update({ enabled: false, revoked_at_ms: Date.now() });
    },

    async getExistingUsageIds(ids) {
      if (!ids.length) return [];
      const result = await usage.where({ _id: _.in(ids) }).limit(ids.length).get();
      return (result.data || []).map((doc) => doc._id);
    },
    async saveUsageEvents(docs) {
      // doc id 为幂等键，set 覆盖同内容无副作用；分批并行控制在 3 秒超时内。
      for (let i = 0; i < docs.length; i += 25) {
        await Promise.all(docs.slice(i, i + 25).map((doc) => {
          const { _id, ...rest } = doc;
          return usage.doc(_id).set(rest);
        }));
      }
    },
    async msyncUpsert(docs) {
      for (let i = 0; i < docs.length; i += 25) {
        await Promise.all(docs.slice(i, i + 25).map((doc) => {
          const { _id, ...rest } = doc;
          return memories.doc(_id).set(rest);
        }));
      }
    },
    async msyncPull(userId, kinds, sinceMs, includeDeleted) {
      const where = { user_id: userId, kind: 'msync' };
      if (!includeDeleted) where.deleted = _.neq(true);
      if (Array.isArray(kinds) && kinds.length) where.sync_kind = _.in(kinds);
      if (Number(sinceMs) > 0) where.updated_at_ms = _.gt(Number(sinceMs));
      const result = await memories.where(where).orderBy('updated_at_ms', 'desc').limit(200).get();
      return (result.data || []).map((doc) => ({
        kind: doc.sync_kind,
        sync_id: doc.sync_id,
        payload: doc.payload,
        updated_at_ms: Number(doc.updated_at_ms) || 0,
        ...(includeDeleted ? { deleted: doc.deleted === true } : {})
      }));
    },
    async msyncGet(userId, kind, syncId) {
      return one(memories.where({ user_id: userId, kind: 'msync', sync_kind: kind, sync_id: syncId }));
    },
    async saveTask(doc) {
      const { _id, ...rest } = doc;
      await memories.doc(_id).set(rest);
    },
    async listTasks(userId, limit) {
      const result = await memories
        .where({ user_id: userId, kind: 'mtask' })
        .orderBy('created_at_ms', 'desc')
        .limit(limit)
        .get();
      return result.data || [];
    },
    async getTask(userId, taskId) {
      return one(memories.where({ _id: taskId, user_id: userId, kind: 'mtask' }));
    },
    async mtaskClaimPending(userId, device, nowMs) {
      const pending = await memories
        .where({ user_id: userId, kind: 'mtask', status: 'pending' })
        .orderBy('created_at_ms', 'asc')
        .limit(20)
        .get();
      const claimed = [];
      for (const doc of (pending.data || [])) {
        const patch = { status: 'claimed', claimed_at_ms: nowMs, device, updated_at_ms: nowMs };
        try {
          const result = await memories
            .where({ _id: doc._id, user_id: userId, kind: 'mtask', status: 'pending' })
            .update(patch);
          if (updatedCount(result) > 0) claimed.push({ ...doc, ...patch });
        } catch (error) {
          // Another desktop worker claimed it first; skip without failing the batch.
        }
      }
      return claimed;
    },
    async updateTask(taskId, patch) {
      await memories.doc(taskId).update(patch);
    },
    async deleteTask(taskId) {
      await memories.doc(taskId).remove();
    },
    async code2session(code) {
      const appid = process.env.WECHAT_APPID;
      const secret = process.env.WECHAT_APPSECRET;
      if (!appid || !secret) throw new Error('未配置 WECHAT_APPID/WECHAT_APPSECRET');
      const url = 'https://api.weixin.qq.com/sns/jscode2session?appid=' + encodeURIComponent(appid)
        + '&secret=' + encodeURIComponent(secret)
        + '&js_code=' + encodeURIComponent(code)
        + '&grant_type=authorization_code';
      const res = await fetch(url);
      const data = await res.json();
      if (!data || !data.openid) throw new Error('jscode2session 失败：' + ((data && (data.errmsg || data.errcode)) || '无 openid'));
      // session_key stays server-side only and is never stored or returned.
      return { openid: data.openid, unionid: data.unionid || '' };
    },
    async relayPut(doc) {
      const id = require('crypto').randomBytes(16).toString('hex');
      await relayFrames.doc(id).set(doc);
      return id;
    },
    async relayPoll(box, side, nowMs) {
      const from = side === 'h' ? 'c' : 'h';
      const result = await relayFrames
        .where({ box, kind: 'frame', from, expire_at_ms: _.gt(nowMs) })
        .orderBy('seq', 'asc')
        .limit(32)
        .get();
      return (result.data || []).filter((doc) => !doc.acked);
    },
    async relayAck(box, ids) {
      if (!ids.length) return 0;
      let removed = 0;
      for (const id of ids) {
        try {
          const result = await relayFrames.where({ _id: id, box, kind: 'frame' }).remove();
          removed += result && result.deleted != null ? Number(result.deleted) || 0 : (result && result.stats ? Number(result.stats.removed) || 0 : 0);
        } catch (error) { /* already gone */ }
      }
      return removed;
    },
    async relayFrameExists(box, id) {
      try {
        const doc = docData(await relayFrames.doc(id).get());
        return Boolean(doc && doc.kind === 'frame' && doc.box === box && !doc.acked);
      } catch (error) { return false; }
    },
    async relayPresence(box, side, nowMs, ttlMs) {
      const peerSide = side === 'h' ? 'c' : 'h';
      const peerId = box + '_' + peerSide;
      try {
        await relayFrames.doc(box + '_' + side).set({ kind: 'presence', box, side, updated_at_ms: nowMs, expire_at_ms: nowMs + ttlMs });
      } catch (error) { /* best effort */ }
      let peer = null;
      try { peer = docData(await relayFrames.doc(peerId).get()); } catch (error) { peer = null; }
      return Boolean(peer && peer.kind === 'presence' && peer.side === peerSide && Number(peer.updated_at_ms) > nowMs - 8000);
    },
    async relayCleanup(nowMs) {
      try { await relayFrames.where({ expire_at_ms: _.lte(nowMs) }).remove(); } catch (error) { /* best effort */ }
    },
    async getMcpRoute(routeHash) {
      try {
        const doc = docData(await memories.doc(routeHash).get());
        return doc && doc.kind === 'mcp_route' ? doc : null;
      } catch (error) { return null; }
    },
    async saveMcpRoute(doc) {
      const { _id, ...rest } = doc;
      await memories.doc(doc.route_hash).set(rest);
    },
    async deleteMcpRoute(routeHash) {
      try { await memories.doc(routeHash).remove(); } catch (error) { /* already gone */ }
    },
    async createMiniProgramCode(scene) {
      const appid = process.env.WECHAT_APPID;
      const secret = process.env.WECHAT_APPSECRET;
      if (appid && secret) {
        const tokenRes = await fetch('https://api.weixin.qq.com/cgi-bin/token?grant_type=client_credential&appid=' + encodeURIComponent(appid) + '&secret=' + encodeURIComponent(secret));
        const tokenData = await tokenRes.json();
        if (!tokenData.access_token) throw new Error('微信 access_token 获取失败：' + (tokenData.errmsg || tokenData.errcode));
        const codeRes = await fetch('https://api.weixin.qq.com/wxa/getwxacodeunlimit?access_token=' + encodeURIComponent(tokenData.access_token), {
          method: 'POST',
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify({ scene, page: 'pages/confirm/confirm', width: 280, check_path: false })
        });
        const buffer = Buffer.from(await codeRes.arrayBuffer());
        if (buffer.length && (buffer[0] === 0x89 || (buffer[0] === 0xff && buffer[1] === 0xd8))) return buffer;
        const firstError = buffer.toString('utf8').slice(0, 200);
        // 个人主体未认证时 getwxacodeunlimit 返回 85412，回退有限数量接口 getwxacode（scene 走 path 参数）
        const codeRes2 = await fetch('https://api.weixin.qq.com/wxa/getwxacode?access_token=' + encodeURIComponent(tokenData.access_token), {
          method: 'POST',
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify({ path: 'pages/confirm/confirm?scene=' + encodeURIComponent(scene), width: 280 })
        });
        const buffer2 = Buffer.from(await codeRes2.arrayBuffer());
        if (buffer2.length && (buffer2[0] === 0x89 || (buffer2[0] === 0xff && buffer2[1] === 0xd8))) return buffer2;
        throw new Error('小程序码生成失败：' + firstError + '；getwxacode：' + buffer2.toString('utf8').slice(0, 200));
      }
      if (!cloud.openapi || !cloud.openapi.wxacode) throw new Error('未配置 WECHAT_APPID/WECHAT_APPSECRET，且当前云环境未开放 wxacode.openapi');
      const result = await cloud.openapi.wxacode.getUnlimited({ scene, page: 'pages/confirm/confirm', width: 280, checkPath: false });
      if (result && result.buffer) return result.buffer;
      if (result && result.errCode) throw new Error(result.errMsg || ('wxacode errCode ' + result.errCode));
      throw new Error('wxacode 返回为空');
    }
  };
}

module.exports = { createCloudStore };
