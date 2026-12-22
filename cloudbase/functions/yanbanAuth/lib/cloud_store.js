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

  async function one(query) {
    const result = await query.limit(1).get();
    return result.data && result.data[0] ? result.data[0] : null;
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
    async getUser(id) {
      try {
        const result = await users.doc(id).get();
        return result.data || null;
      } catch (error) {
        return null;
      }
    },
    async createUser(data) {
      const result = await users.add({ data });
      return { _id: result._id, ...data };
    },
    async updateUser(id, patch) {
      await users.doc(id).update({ data: patch });
      return this.getUser(id);
    },
    async saveScene(doc) {
      await scenes.doc(doc._id).set({ data: doc });
    },
    async getScene(scene) {
      try {
        const result = await scenes.doc(scene).get();
        return result.data || null;
      } catch (error) {
        return null;
      }
    },
    async updateScene(scene, patch) {
      await scenes.doc(scene).update({ data: patch });
    },
    async createSession(doc) {
      await sessions.doc(doc.access_hash).set({ data: doc });
    },
    async getSessionByAccessHash(hash) {
      try { const result = await sessions.doc(hash).get(); return result.data || null; } catch (error) { return null; }
    },
    async getSessionByRefreshHash(hash) {
      return one(sessions.where({ refresh_hash: hash }));
    },
    async deleteSession(refreshHash) {
      try { await sessions.where({ refresh_hash: refreshHash }).remove(); } catch (error) { /* best effort */ }
    },
    async createEmailToken(doc) {
      await emails.doc(doc._id).set({ data: doc });
    },
    async getEmailToken(hash) {
      try { const result = await emails.doc(hash).get(); return result.data || null; } catch (error) { return null; }
    },
    async updateEmailToken(hash, patch) {
      await emails.doc(hash).update({ data: patch });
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
      await memories.doc(id).set({ data });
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
      await artifactShares.doc(doc.token).set({ data: doc });
    },
    async getArtifactShare(token) {
      try { const result = await artifactShares.doc(token).get(); return result.data || null; } catch (error) { return null; }
    },
    async revokeArtifactShare(userId, artifactId) {
      await artifactShares.where({ user_id: userId, artifact_id: String(artifactId), enabled: true }).update({ data: { enabled: false, revoked_at_ms: Date.now() } });
    },
    async createMiniProgramCode(scene) {
      if (!cloud.openapi || !cloud.openapi.wxacode) throw new Error('当前云环境未开放 wxacode.openapi');
      const result = await cloud.openapi.wxacode.getUnlimited({
        scene,
        page: 'pages/confirm/confirm',
        width: 280,
        checkPath: false
      });
      if (result && result.buffer) return result.buffer;
      if (result && result.errCode) throw new Error(result.errMsg || ('wxacode errCode ' + result.errCode));
      throw new Error('wxacode 返回为空');
    }
  };
}

module.exports = { createCloudStore };
