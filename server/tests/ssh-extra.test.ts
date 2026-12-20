import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'ssh-extra-pass-123';
let app: Express;
let dataDir: string;
let agent: ReturnType<typeof request.agent>;

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-ssh-extra-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();
  agent = request.agent(app);
  await agent.post('/api/auth/login').send({ username: 'admin', password: PASSWORD });
  await agent.put('/api/admin/config').send({ allowRegister: true }).expect(200);
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('SSH 快捷命令与历史', () => {
  it('创建分组和命令、排序、移动、删除', async () => {
    let list = await agent.get('/api/ssh/quick');
    expect(list.status).toBe(200);
    expect(list.body.groups).toHaveLength(0);

    const groupA = await agent.post('/api/ssh/quick/groups').send({ title: '运维' });
    expect(groupA.status).toBe(201);
    const groupAId = groupA.body.id as string;

    const groupB = await agent.post('/api/ssh/quick/groups').send({ title: '测试' });
    expect(groupB.status).toBe(201);
    const groupBId = groupB.body.id as string;

    const command = await agent
      .post('/api/ssh/quick/commands')
      .send({ groupId: groupAId, title: '看负载', command: 'uptime', enter: true });
    expect(command.status).toBe(201);
    expect(command.body.enter).toBe(true);

    list = await agent.get('/api/ssh/quick');
    const target = list.body.groups.find((item: { id: string }) => item.id === groupAId);
    expect(target.commands).toHaveLength(1);
    expect(target.commands[0].title).toBe('看负载');

    await agent
      .patch(`/api/ssh/quick/commands/${command.body.id}`)
      .send({ title: '负载', command: 'uptime -p' })
      .expect(200);

    await agent
      .post(`/api/ssh/quick/commands/${command.body.id}/move`)
      .send({ groupId: groupBId })
      .expect(200);

    list = await agent.get('/api/ssh/quick');
    const moved = list.body.groups.find((item: { id: string }) => item.id === groupBId);
    expect(moved.commands).toHaveLength(1);
    expect(moved.commands[0].command).toBe('uptime -p');

    await agent.delete(`/api/ssh/quick/groups/${groupAId}`).expect(204);

    list = await agent.get('/api/ssh/quick');
    expect(list.body.groups.some((item: { id: string }) => item.id === groupAId)).toBe(false);
  });

  it('批量移动、排序和删除快捷命令', async () => {
    const groupA = await agent.post('/api/ssh/quick/groups').send({ title: '批量甲' });
    const groupB = await agent.post('/api/ssh/quick/groups').send({ title: '批量乙' });
    const groupC = await agent.post('/api/ssh/quick/groups').send({ title: '批量丙' });
    const a = groupA.body.id as string;
    const b = groupB.body.id as string;
    const c = groupC.body.id as string;

    await agent
      .post('/api/ssh/quick/groups/batch/position')
      .send({ ids: [c], beforeId: a })
      .expect(200);
    let list = await agent.get('/api/ssh/quick');
    let order = list.body.groups.map((group: { id: string }) => group.id);
    expect(order.indexOf(c)).toBeLessThan(order.indexOf(a));

    // 自身作为锚点时静默忽略，不报错也不改顺序
    await agent
      .post('/api/ssh/quick/groups/batch/position')
      .send({ ids: [c], beforeId: c })
      .expect(200);
    list = await agent.get('/api/ssh/quick');
    expect(list.body.groups.map((group: { id: string }) => group.id)).toEqual(order);

    const first = await agent
      .post('/api/ssh/quick/commands')
      .send({ groupId: a, title: '命令一', command: 'echo one' });
    const second = await agent
      .post('/api/ssh/quick/commands')
      .send({ groupId: a, title: '命令二', command: 'echo two' });
    const ids = [first.body.id as string, second.body.id as string];

    await agent.post('/api/ssh/quick/commands/batch/move').send({ ids, groupId: b }).expect(200);
    list = await agent.get('/api/ssh/quick');
    let target = list.body.groups.find((group: { id: string }) => group.id === b);
    expect(target.commands).toHaveLength(2);

    await agent
      .post('/api/ssh/quick/commands/batch/position')
      .send({ groupId: b, ids: [ids[1]], beforeId: ids[0] })
      .expect(200);
    list = await agent.get('/api/ssh/quick');
    target = list.body.groups.find((group: { id: string }) => group.id === b);
    expect(target.commands[0].id).toBe(ids[1]);

    await agent
      .post('/api/ssh/quick/commands/batch/position')
      .send({ groupId: b, ids: [ids[1]], beforeId: ids[1] })
      .expect(200);
    list = await agent.get('/api/ssh/quick');
    target = list.body.groups.find((group: { id: string }) => group.id === b);
    expect(target.commands.map((item: { id: string }) => item.id)).toEqual([ids[1], ids[0]]);

    const removedCommands = await agent.post('/api/ssh/quick/commands/batch/delete').send({ ids });
    expect(removedCommands.body).toEqual({ removed: 2 });

    const removedGroups = await agent
      .post('/api/ssh/quick/groups/batch/delete')
      .send({ ids: [a, b, c] });
    expect(removedGroups.body).toEqual({ removed: 3 });
  });

  it('限制分组嵌套深度', async () => {
    let parentId: string | null = null;
    const created: string[] = [];
    for (let depth = 0; depth < 4; depth += 1) {
      const result = await agent
        .post('/api/ssh/groups')
        .send({ name: `层级 ${depth + 1}`, parentId });
      expect(result.status).toBe(201);
      created.push(result.body.id as string);
      parentId = result.body.id as string;
    }

    await agent.post('/api/ssh/groups').send({ name: '层级 5', parentId }).expect(400);

    await agent.delete(`/api/ssh/groups/${created[0]}`).expect(204);
  });

  it('主机和分组批量排序、移动与删除', async () => {
    const groupA = await agent.post('/api/ssh/groups').send({ name: '排序甲' });
    const groupB = await agent.post('/api/ssh/groups').send({ name: '排序乙' });
    const a = groupA.body.id as string;
    const b = groupB.body.id as string;

    const hostPayload = (title: string, groupId: string | null) => ({
      title,
      host: '127.0.0.1',
      port: 22,
      username: 'root',
      authType: 'password',
      password: 'secret',
      groupId,
    });

    const first = await agent.post('/api/ssh/hosts').send(hostPayload('主机一', a));
    const second = await agent.post('/api/ssh/hosts').send(hostPayload('主机二', a));
    const firstId = first.body.id as string;
    const secondId = second.body.id as string;

    await agent
      .post('/api/ssh/hosts/batch/position')
      .send({ ids: [secondId], groupId: a, beforeId: firstId })
      .expect(200);
    let tree = await agent.get('/api/ssh/tree');
    let groupAHosts = tree.body.hosts
      .filter((host: { groupId: string | null }) => host.groupId === a)
      .map((host: { id: string }) => host.id);
    expect(groupAHosts[0]).toBe(secondId);

    await agent
      .post('/api/ssh/hosts/batch/position')
      .send({ ids: [firstId, secondId], groupId: b })
      .expect(200);
    tree = await agent.get('/api/ssh/tree');
    const groupBHosts = tree.body.hosts.filter(
      (host: { groupId: string | null }) => host.groupId === b,
    );
    expect(groupBHosts).toHaveLength(2);
    const groupBOrder = groupBHosts.map((host: { id: string }) => host.id);

    await agent
      .post('/api/ssh/hosts/batch/position')
      .send({ ids: [firstId], groupId: b, afterId: firstId })
      .expect(200);
    tree = await agent.get('/api/ssh/tree');
    expect(
      tree.body.hosts
        .filter((host: { groupId: string | null }) => host.groupId === b)
        .map((host: { id: string }) => host.id),
    ).toEqual(groupBOrder);

    await agent
      .post('/api/ssh/groups/batch/position')
      .send({ ids: [b], parentId: a })
      .expect(200);
    tree = await agent.get('/api/ssh/tree');
    expect(tree.body.groups.find((group: { id: string }) => group.id === b).parentId).toBe(a);

    await agent
      .post('/api/ssh/groups/batch/position')
      .send({ ids: [b], parentId: a, beforeId: b })
      .expect(200);
    await agent
      .post('/api/ssh/groups/batch/position')
      .send({ ids: [b], parentId: b })
      .expect(200);
    tree = await agent.get('/api/ssh/tree');
    expect(tree.body.groups.find((group: { id: string }) => group.id === b).parentId).toBe(a);

    // 不能把父分组移动到自己的子分组
    await agent
      .post('/api/ssh/groups/batch/position')
      .send({ ids: [a], parentId: b })
      .expect(400);

    const removedHosts = await agent
      .post('/api/ssh/hosts/batch/delete')
      .send({ ids: [firstId, secondId] });
    expect(removedHosts.body).toEqual({ removed: 2 });

    const removedGroups = await agent.post('/api/ssh/groups/batch/delete').send({ ids: [a] });
    expect(removedGroups.body).toEqual({ removed: 1 });
  });

  it('主机详情返回解密后的凭据，且仅本人可见', async () => {
    const created = await agent.post('/api/ssh/hosts').send({
      title: '详情主机',
      host: '127.0.0.1',
      port: 22,
      username: 'root',
      authType: 'password',
      password: 'detail-secret',
    });
    const id = created.body.id as string;

    const detail = await agent.get(`/api/ssh/hosts/${id}`).expect(200);
    expect(detail.headers['cache-control']).toBe('no-store');
    expect(detail.body.password).toBe('detail-secret');

    const tree = await agent.get('/api/ssh/tree');
    const listed = tree.body.hosts.find((host: { id: string }) => host.id === id);
    expect(listed).toBeTruthy();
    expect(listed).not.toHaveProperty('password');

    const other = request.agent(app);
    await other
      .post('/api/auth/register')
      .send({ username: 'ssh_detail_other', password: 'other-pass-123' })
      .expect(201);
    await other.get(`/api/ssh/hosts/${id}`).expect(404);

    await agent.delete(`/api/ssh/hosts/${id}`).expect(204);
  });

  it('同一主机可同时保存密码和私钥，并按当前认证方式连接', async () => {
    const created = await agent.post('/api/ssh/hosts').send({
      title: '双凭据主机',
      host: '127.0.0.1',
      port: 22,
      username: 'root',
      authType: 'password',
      password: 'both-password',
      privateKey: 'both-private-key',
      passphrase: 'both-passphrase',
    });
    expect(created.status).toBe(201);
    const id = created.body.id as string;

    const detail = await agent.get(`/api/ssh/hosts/${id}`).expect(200);
    expect(detail.body.authType).toBe('password');
    expect(detail.body.password).toBe('both-password');
    expect(detail.body.privateKey).toBe('both-private-key');
    expect(detail.body.passphrase).toBe('both-passphrase');

    const { userRepo } = await import('../src/db/repos/user.repo.js');
    const userId = userRepo.findByUsername('admin')?.id ?? '';
    const { sshService } = await import('../src/modules/ssh/service.js');

    const passwordConfig = sshService.connectionForUser(userId, id);
    expect(passwordConfig.password).toBe('both-password');
    expect(passwordConfig.privateKey).toBeUndefined();

    // 只切换认证方式，不需要重新提交凭据
    await agent.patch(`/api/ssh/hosts/${id}`).send({ authType: 'key' }).expect(200);
    const keyDetail = await agent.get(`/api/ssh/hosts/${id}`).expect(200);
    expect(keyDetail.body.authType).toBe('key');
    expect(keyDetail.body.password).toBe('both-password');
    expect(keyDetail.body.privateKey).toBe('both-private-key');
    expect(keyDetail.body.passphrase).toBe('both-passphrase');

    const keyConfig = sshService.connectionForUser(userId, id);
    expect(keyConfig.password).toBeUndefined();
    expect(keyConfig.privateKey).toBe('both-private-key');
    expect(keyConfig.passphrase).toBe('both-passphrase');

    await agent.patch(`/api/ssh/hosts/${id}`).send({ authType: 'password' }).expect(200);
    const switchedBack = sshService.connectionForUser(userId, id);
    expect(switchedBack.password).toBe('both-password');
    expect(switchedBack.privateKey).toBeUndefined();

    // 切换回密码模式后清除未使用的私钥，不应影响密码登录
    await agent.patch(`/api/ssh/hosts/${id}`).send({ privateKey: '', passphrase: '' }).expect(200);
    const cleared = await agent.get(`/api/ssh/hosts/${id}`).expect(200);
    expect(cleared.body.privateKey).toBe('');
    expect(cleared.body.password).toBe('both-password');

    // 切到没有保存凭据的模式会被拒绝
    await agent.patch(`/api/ssh/hosts/${id}`).send({ authType: 'key' }).expect(400);

    const exported = await agent
      .get('/api/ssh/export')
      .query({ scope: 'hosts', includeSecrets: 'true' })
      .expect(200);
    const exportedHost = exported.body.hosts.items.find(
      (host: { title: string }) => host.title === '双凭据主机',
    );
    expect(exportedHost.password).toBe('both-password');

    await agent.delete(`/api/ssh/hosts/${id}`).expect(204);
  });

  it('导出并导入主机和快捷命令配置', async () => {
    const source = request.agent(app);
    await source
      .post('/api/auth/register')
      .send({ username: 'ssh_export_source', password: 'source-pass-123' })
      .expect(201);

    const group = await source.post('/api/ssh/groups').send({ name: '导出分组' });
    const groupId = group.body.id as string;
    await source
      .post('/api/ssh/hosts')
      .send({
        title: '导出主机',
        host: '127.0.0.1',
        port: 2222,
        username: 'demo',
        authType: 'password',
        password: 'secret-password',
        groupId,
      })
      .expect(201);

    const quickGroup = await source.post('/api/ssh/quick/groups').send({ title: '导出命令' });
    const quickGroupId = quickGroup.body.id as string;
    await source
      .post('/api/ssh/quick/commands')
      .send({ groupId: quickGroupId, title: '查看负载', command: 'uptime', enter: true })
      .expect(201);

    const exported = await source.get('/api/ssh/export').expect(200);
    expect(exported.headers['content-disposition']).toContain('attachment');
    expect(exported.body.format).toBe('haven-ssh');
    expect(exported.body.version).toBe(1);
    expect(exported.body.hosts.items).toHaveLength(1);
    // 默认导出不包含明文密钥
    expect(exported.body.hosts.items[0].password).toBeUndefined();
    expect(exported.body.hosts.items[0].groupPath).toEqual(['导出分组']);
    expect(exported.body.quickCommands.groups[0].commands[0].command).toBe('uptime');

    const exportedWithSecrets = await source
      .get('/api/ssh/export')
      .query({ includeSecrets: 'true' })
      .expect(200);
    expect(exportedWithSecrets.body.hosts.items[0].password).toBe('secret-password');

    const hostsOnly = await source.get('/api/ssh/export').query({ scope: 'hosts' }).expect(200);
    expect(hostsOnly.body.hosts.items).toHaveLength(1);
    expect(hostsOnly.body.quickCommands).toBeUndefined();
    const quickOnly = await source.get('/api/ssh/export').query({ scope: 'quick' }).expect(200);
    expect(quickOnly.body.quickCommands.groups).toHaveLength(1);
    expect(quickOnly.body.hosts).toBeUndefined();

    const target = request.agent(app);
    await target
      .post('/api/auth/register')
      .send({ username: 'ssh_import_target', password: 'target-pass-123' })
      .expect(201);
    const imported = await target
      .post('/api/ssh/import')
      .send(exportedWithSecrets.body)
      .expect(200);
    expect(imported.body.hostsImported).toBe(1);
    expect(imported.body.groupsCreated).toBe(1);
    expect(imported.body.commandsImported).toBe(1);

    const tree = await target.get('/api/ssh/tree').expect(200);
    expect(tree.body.groups.some((item: { name: string }) => item.name === '导出分组')).toBe(true);
    expect(tree.body.hosts[0].title).toBe('导出主机');
    const quick = await target.get('/api/ssh/quick').expect(200);
    expect(quick.body.groups[0].commands[0].command).toBe('uptime');

    // 没有凭据的主机会被跳过（默认导出的脱敏配置本身不含密码）
    const noSecret = JSON.parse(JSON.stringify(exported.body)) as typeof exported.body;
    delete noSecret.hosts.items[0].password;
    const skipTarget = request.agent(app);
    await skipTarget
      .post('/api/auth/register')
      .send({ username: 'ssh_import_skip', password: 'skip-pass-123' })
      .expect(201);
    const skipped = await skipTarget.post('/api/ssh/import').send(noSecret).expect(200);
    expect(skipped.body.hostsImported).toBe(0);
    expect(skipped.body.hostsSkipped).toBe(1);
  });

  it('历史命令去重并保留最新', async () => {
    await agent.post('/api/ssh/history').send({ command: 'ls -la' }).expect(200);
    let history = await agent.get('/api/ssh/history');
    expect(history.body.items).toEqual(['ls -la']);

    await agent.post('/api/ssh/history').send({ command: 'pwd' }).expect(200);
    await agent.post('/api/ssh/history').send({ command: 'ls -la' }).expect(200);

    history = await agent.get('/api/ssh/history');
    expect(history.body.items[0]).toBe('ls -la');
    expect(history.body.items).toHaveLength(2);
  });

  it('内网地址 SSRF 限制对超级管理员放行，对普通成员生效', async () => {
    const member = request.agent(app);
    await member
      .post('/api/auth/register')
      .send({ username: 'ssh_ssrf_member', password: 'member-pass-123' })
      .expect(201);

    const { userRepo } = await import('../src/db/repos/user.repo.js');
    const { sshService } = await import('../src/modules/ssh/service.js');
    const adminId = userRepo.findByUsername('admin')?.id ?? '';
    const memberId = userRepo.findByUsername('ssh_ssrf_member')?.id ?? '';

    const hostInput = {
      title: '内网主机',
      host: '10.0.0.1',
      port: 22,
      username: 'root',
      authType: 'password' as const,
      password: 'secret',
    };
    const adminHost = sshService.createHost(adminId, hostInput);
    const memberHost = sshService.createHost(memberId, hostInput);

    const adminConfig = await sshService.resolveConnectConfig(adminId, adminHost.id);
    expect(adminConfig.host).toBe('10.0.0.1');

    await expect(sshService.resolveConnectConfig(memberId, memberHost.id)).rejects.toThrow(
      '目标地址不允许访问',
    );
    await expect(sshService.testInput(memberId, hostInput)).rejects.toThrow('目标地址不允许访问');

    sshService.removeHost(adminId, adminHost.id);
    sshService.removeHost(memberId, memberHost.id);
  });
});
