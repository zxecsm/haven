import { beforeEach, describe, expect, it } from 'vitest';

import {
  cancelTask,
  getTask,
  resetTaskMemory,
  startTask,
  TaskCancelled,
} from '../src/modules/tasks/service.js';

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function waitStatus(id: string, statuses: string[]): Promise<string> {
  for (let attempt = 0; attempt < 200; attempt += 1) {
    const task = getTask('test-user', id);
    if (task && statuses.includes(task.status)) return task.status;
    await sleep(10);
  }
  return getTask('test-user', id)?.status ?? 'missing';
}

beforeEach(() => {
  resetTaskMemory();
});

describe('任务中心', () => {
  it('可以取消运行中的任务', async () => {
    const started = startTask(
      'test-user',
      { app: 'files', type: 'copy', title: '测试任务', ephemeral: true },
      async (context) => {
        context.add({ files: 1, bytes: 1024, detail: '正在复制 a.txt' });
        await new Promise<void>((resolve, reject) => {
          const timer = setTimeout(resolve, 5000);
          context.signal.addEventListener(
            'abort',
            () => {
              clearTimeout(timer);
              reject(new TaskCancelled());
            },
            { once: true },
          );
        });
        return { ok: true };
      },
    );

    expect(started.status).toBe('running');
    cancelTask('test-user', started.id);
    expect(await waitStatus(started.id, ['cancelled'])).toBe('cancelled');

    const view = getTask('test-user', started.id);
    expect(view?.filesDone).toBe(1);
    expect(view?.bytesDone).toBe(1024);
  });

  it('按用户限制同时运行 3 个任务，其余排队', async () => {
    const releases: Array<() => void> = [];
    const ids = Array.from(
      { length: 4 },
      (_, index) =>
        startTask(
          'test-user',
          { app: 'files', type: 'copy', title: `任务 ${index}`, ephemeral: true },
          () =>
            new Promise<void>((resolve) => {
              releases.push(resolve);
            }),
        ).id,
    );

    await sleep(20);
    const statuses = ids.map((id) => getTask('test-user', id)?.status);
    expect(statuses.filter((status) => status === 'running')).toHaveLength(3);
    expect(statuses.filter((status) => status === 'queued')).toHaveLength(1);

    for (const id of ids) cancelTask('test-user', id);
    for (const release of releases) release();
    await sleep(20);

    for (const id of ids) {
      const status = getTask('test-user', id)?.status;
      expect(['cancelled', 'done']).toContain(status);
    }
  });

  it('搜索/文件夹大小不占用 3 个重任务并发名额', async () => {
    const releases: Array<() => void> = [];
    const heavyIds = Array.from(
      { length: 3 },
      (_, index) =>
        startTask(
          'test-user',
          { app: 'files', type: 'copy', title: `重任务 ${index}`, ephemeral: true },
          () =>
            new Promise<void>((resolve) => {
              releases.push(resolve);
            }),
        ).id,
    );

    await sleep(20);
    expect(heavyIds.every((id) => getTask('test-user', id)?.status === 'running')).toBe(true);

    const light = startTask(
      'test-user',
      { app: 'files', type: 'size', title: '轻任务', ephemeral: true },
      async () => ({ ok: true }),
    );
    await sleep(20);
    expect(getTask('test-user', light.id)?.status).not.toBe('queued');

    for (const id of heavyIds) cancelTask('test-user', id);
    for (const release of releases) release();
    await sleep(20);
  });

  it('完成的任务保留结果，失败的任务记录错误', async () => {
    const done = startTask(
      'test-user',
      { app: 'files', type: 'size', title: '计算大小', ephemeral: true },
      async (context) => {
        context.add({ files: 2, bytes: 2048 });
        return { size: 2048, files: 2 };
      },
    );
    await waitStatus(done.id, ['done']);
    expect(getTask('test-user', done.id)?.result).toEqual({ size: 2048, files: 2 });

    const failed = startTask(
      'test-user',
      { app: 'files', type: 'copy', title: '失败任务', ephemeral: true },
      async () => {
        throw new Error('磁盘已满');
      },
    );
    await waitStatus(failed.id, ['error']);
    expect(getTask('test-user', failed.id)?.error).toBe('磁盘已满');
  });
});
