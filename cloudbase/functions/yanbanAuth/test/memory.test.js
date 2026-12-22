'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { createTestService, ok } = require('./helpers');

function item(overrides) {
  return Object.assign({
    sync_id: 'sync-1',
    content: '默认记忆',
    source: 'manual',
    level: 'user',
    project_id: '',
    updated_at_ms: 1,
    deleted: false,
    base_revision: 0
  }, overrides || {});
}

test('记忆增量上行/下拉与同 id 双改冲突保留', async () => {
  const { service } = createTestService();
  const session = await ok(service, 'register', { account: 'mem@example.com', password: 'Passw0rd!23' });
  const token = session.access_token;
  const first = await ok(service, 'memory_push', { access_token: token, items: [item()] });
  assert.equal(first.accepted.length, 1);
  assert.equal(first.accepted[0].revision, 1);
  const pull = await ok(service, 'memory_pull', { access_token: token, since_revision: 0 });
  assert.equal(pull.items.length, 1);
  assert.equal(pull.items[0].content, '默认记忆');
  const second = await ok(service, 'memory_push', { access_token: token, items: [item({ content: '本机改过', base_revision: 1 })] });
  assert.equal(second.accepted[0].revision, 2);
  const stale = await ok(service, 'memory_push', { access_token: token, items: [item({ content: '另一台改过', base_revision: 1 })] });
  assert.equal(stale.conflicts.length, 1);
  assert.equal(stale.conflicts[0].content, '本机改过');
  const pullSince = await ok(service, 'memory_pull', { access_token: token, since_revision: 1 });
  assert.equal(pullSince.items.length, 1);
});

test('同步载荷字段白名单拒绝 token/未知字段', async () => {
  const { service } = createTestService();
  const session = await ok(service, 'register', { account: 'white@example.com', password: 'Passw0rd!23' });
  const secret = await service.handle({ action: 'memory_push', access_token: session.access_token, items: [item({ access_token: 'leak' })] }, {});
  assert.equal(secret.ok, false);
  assert.equal(secret.error.code, 'SYNC_SECRET_FIELD');
  const unknown = await service.handle({ action: 'memory_push', access_token: session.access_token, items: [item({ extra: 'x' })] }, {});
  assert.equal(unknown.ok, false);
  assert.equal(unknown.error.code, 'SYNC_FIELD_REJECTED');
});
