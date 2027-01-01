'use strict';
const { createService } = require('../lib/service');
const hasher = require('../lib/hasher');

function createMemoryStore() {
  const users = new Map();
  const sessions = new Map();
  const scenes = new Map();
  const emails = new Map();
  const memories = new Map();
  const shares = new Map();
  const relayFrames = new Map();
  const mcpRoutes = new Map();
  const msyncs = new Map();
  const tasks = new Map();
  let relaySeq = 0;
  let userSeq = 0;
  return {
    users, sessions, scenes, emails, memories, shares, relayFrames, mcpRoutes, msyncs, tasks,
    async code2session(code) {
      if (!code || code === 'invalid-code') throw new Error('invalid code');
      return { openid: 'openid-' + code };
    },
    async msyncUpsert(docs) {
      for (const doc of docs) msyncs.set(doc._id, { ...doc });
    },
    async msyncPull(userId, kinds, sinceMs, includeDeleted) {
      return Array.from(msyncs.values())
        .filter((doc) => doc.user_id === userId && doc.kind === 'msync' && (includeDeleted || doc.deleted !== true))
        .filter((doc) => !kinds || !kinds.length || kinds.includes(doc.sync_kind))
        .filter((doc) => !(Number(sinceMs) > 0) || Number(doc.updated_at_ms) > Number(sinceMs))
        .sort((a, b) => Number(b.updated_at_ms) - Number(a.updated_at_ms))
        .slice(0, 200)
        .map((doc) => ({
          kind: doc.sync_kind,
          sync_id: doc.sync_id,
          payload: doc.payload,
          updated_at_ms: Number(doc.updated_at_ms) || 0,
          ...(includeDeleted ? { deleted: doc.deleted === true } : {})
        }));
    },
    async saveTask(doc) {
      tasks.set(doc._id, { ...doc });
    },
    async listTasks(userId, limit) {
      return Array.from(tasks.values())
        .filter((doc) => doc.user_id === userId && doc.kind === 'mtask')
        .sort((a, b) => Number(b.created_at_ms) - Number(a.created_at_ms))
        .slice(0, limit);
    },
    async getTask(userId, taskId) {
      const task = tasks.get(taskId);
      return task && task.user_id === userId && task.kind === 'mtask' ? task : null;
    },
    async mtaskClaimPending(userId, device, nowMs) {
      const claimed = [];
      const pending = Array.from(tasks.values())
        .filter((doc) => doc.user_id === userId && doc.kind === 'mtask' && doc.status === 'pending')
        .sort((a, b) => Number(a.created_at_ms) - Number(b.created_at_ms))
        .slice(0, 20);
      for (const doc of pending) {
        doc.status = 'claimed';
        doc.claimed_at_ms = nowMs;
        doc.device = device;
        doc.updated_at_ms = nowMs;
        claimed.push({ ...doc });
      }
      return claimed;
    },
    async updateTask(taskId, patch) {
      const task = tasks.get(taskId);
      if (task) Object.assign(task, patch);
    },
    async findUserByAccount(account) {
      for (const user of users.values()) if (user.account && user.account === account) return user;
      return null;
    },
    async findUserByOpenid(openid) {
      for (const user of users.values()) if (user.openid && user.openid === openid) return user;
      return null;
    },
    async findUserByEmail(email) {
      for (const user of users.values()) if (user.email && String(user.email).toLowerCase() === String(email).toLowerCase()) return user;
      return null;
    },
    async getUser(id) { return users.get(id) || null; },
    async createUser(data) {
      const id = 'user-' + (++userSeq);
      const user = { _id: id, ...data };
      users.set(id, user);
      return user;
    },
    async updateUser(id, patch) {
      const user = users.get(id);
      if (!user) return null;
      Object.assign(user, patch);
      return user;
    },
    async saveScene(doc) { scenes.set(doc._id, { ...doc }); },
    async getScene(scene) { return scenes.get(scene) || null; },
    async updateScene(scene, patch) { Object.assign(scenes.get(scene), patch); },
    async createSession(doc) { sessions.set(doc.access_hash, { ...doc }); },
    async getSessionByAccessHash(hash) { return sessions.get(hash) || null; },
    async getSessionByRefreshHash(hash) {
      for (const session of sessions.values()) if (session.refresh_hash === hash) return session;
      return null;
    },
    async deleteSession(refreshHash) {
      for (const [key, session] of sessions) if (session.refresh_hash === refreshHash) sessions.delete(key);
    },
    async createEmailToken(doc) { emails.set(doc._id, { ...doc }); },
    async getEmailToken(hash) { return emails.get(hash) || null; },
    async updateEmailToken(hash, patch) { Object.assign(emails.get(hash), patch); },
    async deleteEmailToken(hash) { emails.delete(hash); },
    async pullMemories(userId, since) {
      return Array.from(memories.values()).filter((item) => item.userId === userId && item.revision > since);
    },
    async getMemory(userId, syncId) {
      for (const item of memories.values()) if (item.userId === userId && item.sync_id === syncId) return item;
      return null;
    },
    async upsertMemory(userId, item, revision) {
      memories.set(userId + '_' + item.sync_id, { ...item, userId, revision });
    },
    async saveArtifactShare(doc) { shares.set(doc.token, { ...doc }); },
    async getArtifactShare(token) { return shares.get(token) || null; },
    async revokeArtifactShare(userId, artifactId) {
      for (const share of shares.values()) if (share.user_id === userId && share.artifact_id === artifactId) share.enabled = false;
    },
    async uploadAvatar(userId, extension, buffer) { return 'cloud://avatar/' + userId + '.' + extension + '/' + buffer.length; },
    async downloadAvatar() { return Buffer.from('fake-avatar-bytes'); },
    async relayPut(doc) {
      const id = 'relay-' + (++relaySeq);
      relayFrames.set(id, { _id: id, ...doc });
      return id;
    },
    async relayPoll(box, side, nowMs) {
      const from = side === 'h' ? 'c' : 'h';
      return Array.from(relayFrames.values())
        .filter((doc) => doc.kind === 'frame' && doc.box === box && doc.from === from && doc.expire_at_ms > nowMs && !doc.acked)
        .sort((a, b) => (Number(a.seq) || 0) - (Number(b.seq) || 0));
    },
    async relayAck(box, ids) {
      let removed = 0;
      for (const id of ids) {
        const doc = relayFrames.get(id);
        if (doc && doc.box === box && doc.kind === 'frame') {
          relayFrames.delete(id);
          removed += 1;
        }
      }
      return removed;
    },
    async relayPresence(box, side, nowMs, ttlMs) {
      const peerSide = side === 'h' ? 'c' : 'h';
      const peerId = box + '_' + peerSide;
      relayFrames.set(box + '_' + side, {
        _id: box + '_' + side, kind: 'presence', box, side,
        updated_at_ms: nowMs, expire_at_ms: nowMs + ttlMs
      });
      const peer = relayFrames.get(peerId);
      return Boolean(peer && peer.kind === 'presence' && peer.side === peerSide && Number(peer.updated_at_ms) > nowMs - 8000);
    },
    async relayCleanup(nowMs) {
      for (const [id, doc] of relayFrames) {
        if (Number(doc.expire_at_ms) <= nowMs) relayFrames.delete(id);
      }
    },
    async getMcpRoute(routeHash) { return mcpRoutes.get(routeHash) || null; },
    async saveMcpRoute(doc) { mcpRoutes.set(doc.route_hash, { ...doc }); },
    async deleteMcpRoute(routeHash) { mcpRoutes.delete(routeHash); },
    async createMiniProgramCode(scene) { return Buffer.from('mini-code-' + scene); }
  };
}

function createFakeMailer() {
  return {
    configured: true,
    sent: [],
    async send(message) { this.sent.push(message); }
  };
}

function createTestService() {
  const store = createMemoryStore();
  const mailer = createFakeMailer();
  const service = createService({ store, hasher, mailer, publicBaseUrl: 'https://example.test' });
  return { store, mailer, service };
}

async function ok(service, action, payload, context) {
  const result = await service.handle({ action, ...(payload || {}) }, context || {});
  if (!result.ok) throw new Error('expected ok, got ' + JSON.stringify(result));
  return result.data;
}

module.exports = { createMemoryStore, createFakeMailer, createTestService, ok };
