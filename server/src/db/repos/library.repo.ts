import { stmt } from '../client.js';

export interface LibraryBlobRow {
  hash: string;
  quick_hash: string;
  size: number;
  mime: string;
  created_at: number;
}

export interface LibraryRefRow {
  owner_type: string;
  owner_id: string;
  user_id: string;
  blob_hash: string;
  created_at: number;
}

export const libraryRefRepo = {
  find(ownerType: string, ownerId: string): LibraryRefRow | null {
    return (
      stmt<[string, string], LibraryRefRow>(
        'SELECT * FROM library_ref WHERE owner_type = ? AND owner_id = ?',
      ).get(ownerType, ownerId) ?? null
    );
  },

  add(input: {
    ownerType: string;
    ownerId: string;
    userId: string;
    blobHash: string;
    now: number;
  }): void {
    stmt<[string, string, string, string, number]>(
      `INSERT INTO library_ref (owner_type, owner_id, user_id, blob_hash, created_at)
       VALUES (?, ?, ?, ?, ?)
       ON CONFLICT (owner_type, owner_id)
       DO UPDATE SET blob_hash = excluded.blob_hash, user_id = excluded.user_id, created_at = excluded.created_at`,
    ).run(input.ownerType, input.ownerId, input.userId, input.blobHash, input.now);
  },

  remove(ownerType: string, ownerId: string): number {
    return stmt<[string, string]>(
      'DELETE FROM library_ref WHERE owner_type = ? AND owner_id = ?',
    ).run(ownerType, ownerId).changes;
  },

  /** 删除某一类业务对指定 blob 的全部引用（例如聊天附件按用户拆分的上传引用） */
  removeByBlob(ownerType: string, blobHash: string): number {
    return stmt<[string, string]>(
      'DELETE FROM library_ref WHERE owner_type = ? AND blob_hash = ?',
    ).run(ownerType, blobHash).changes;
  },

  count(hash: string): number {
    const row = stmt<[string], { count: number }>(
      'SELECT COUNT(*) AS count FROM library_ref WHERE blob_hash = ?',
    ).get(hash);
    return row?.count ?? 0;
  },
};

export const libraryBlobRepo = {
  findByHash(hash: string): LibraryBlobRow | null {
    return (
      stmt<[string], LibraryBlobRow>('SELECT * FROM library_blob WHERE hash = ?').get(hash) ?? null
    );
  },

  findByQuick(quickHash: string, size: number): LibraryBlobRow | null {
    return (
      stmt<[string, number], LibraryBlobRow>(
        'SELECT * FROM library_blob WHERE quick_hash = ? AND size = ? ORDER BY created_at DESC LIMIT 1',
      ).get(quickHash, size) ?? null
    );
  },

  create(input: {
    hash: string;
    quickHash: string;
    size: number;
    mime: string;
    now: number;
  }): LibraryBlobRow {
    stmt<[string, string, number, string, number]>(
      `INSERT INTO library_blob (hash, quick_hash, size, mime, created_at)
       VALUES (?, ?, ?, ?, ?)`,
    ).run(input.hash, input.quickHash, input.size, input.mime, input.now);

    const row = this.findByHash(input.hash);
    if (!row) throw new Error('写入文件库失败');
    return row;
  },

  updateMime(hash: string, mime: string): void {
    stmt<[string, string]>('UPDATE library_blob SET mime = ? WHERE hash = ?').run(mime, hash);
  },

  remove(hash: string): void {
    stmt<[string]>('DELETE FROM library_blob WHERE hash = ?').run(hash);
  },
};
