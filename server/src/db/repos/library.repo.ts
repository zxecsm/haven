import { stmt } from '../client.js';

export interface LibraryBlobRow {
  hash: string;
  quick_hash: string;
  size: number;
  mime: string;
  created_at: number;
}

export interface LibraryItemRow {
  id: string;
  user_id: string;
  blob_hash: string;
  name: string;
  mime: string;
  size: number;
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

  countItems(hash: string): number {
    const row = stmt<[string], { count: number }>(
      'SELECT COUNT(*) AS count FROM library_item WHERE blob_hash = ?',
    ).get(hash);
    return row?.count ?? 0;
  },

  remove(hash: string): void {
    stmt<[string]>('DELETE FROM library_blob WHERE hash = ?').run(hash);
  },
};

export const libraryItemRepo = {
  listByUser(userId: string): LibraryItemRow[] {
    return stmt<[string], LibraryItemRow>(
      `SELECT * FROM library_item
       WHERE user_id = ?
       ORDER BY created_at DESC, id DESC`,
    ).all(userId);
  },

  findOwned(userId: string, id: string): LibraryItemRow | null {
    return (
      stmt<[string, string], LibraryItemRow>(
        'SELECT * FROM library_item WHERE user_id = ? AND id = ?',
      ).get(userId, id) ?? null
    );
  },

  create(input: {
    id: string;
    userId: string;
    blobHash: string;
    name: string;
    mime: string;
    size: number;
    now: number;
  }): LibraryItemRow {
    stmt<[string, string, string, string, string, number, number]>(
      `INSERT INTO library_item (id, user_id, blob_hash, name, mime, size, created_at)
       VALUES (?, ?, ?, ?, ?, ?, ?)`,
    ).run(input.id, input.userId, input.blobHash, input.name, input.mime, input.size, input.now);

    const row = this.findOwned(input.userId, input.id);
    if (!row) throw new Error('写入文件库条目失败');
    return row;
  },

  remove(userId: string, id: string): number {
    return stmt<[string, string]>('DELETE FROM library_item WHERE user_id = ? AND id = ?').run(
      userId,
      id,
    ).changes;
  },

  stats(userId: string): {
    items: number;
    logicalSize: number;
    blobs: number;
    physicalSize: number;
  } {
    const items = stmt<[string], { count: number; size: number | null }>(
      'SELECT COUNT(*) AS count, COALESCE(SUM(size), 0) AS size FROM library_item WHERE user_id = ?',
    ).get(userId);

    const blobs = stmt<[string], { count: number; size: number | null }>(
      `SELECT COUNT(*) AS count, COALESCE(SUM(size), 0) AS size
       FROM (
         SELECT DISTINCT b.hash, b.size
         FROM library_blob b
         JOIN library_item i ON i.blob_hash = b.hash
         WHERE i.user_id = ?
       )`,
    ).get(userId);

    return {
      items: items?.count ?? 0,
      logicalSize: items?.size ?? 0,
      blobs: blobs?.count ?? 0,
      physicalSize: blobs?.size ?? 0,
    };
  },
};
