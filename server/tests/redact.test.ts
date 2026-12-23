import { describe, expect, it } from 'vitest';

import { redactUrl } from '../src/utils/redact.js';

describe('日志脱敏', () => {
  it('分享和收信 token 不出现在路径里', () => {
    expect(redactUrl('/s/share-token-123')).toBe('/s/[redacted]');
    expect(redactUrl('/api/public/shares/share-token-123?page=1')).toBe(
      '/api/public/shares/[redacted]?page=1',
    );
    expect(redactUrl('/api/s/receive-token-123')).toBe('/api/s/[redacted]');
    for (const prefix of [
      '/api/chat/file/',
      '/api/chat/thumb/',
      '/api/chat/avatar/',
      '/api/bookmarks/icons/',
      '/api/search/icons/',
    ]) {
      expect(redactUrl(`${prefix}${'a'.repeat(64)}`)).toBe(`${prefix}[redacted]`);
    }
  });

  it('查询参数里的敏感字段仍然脱敏', () => {
    expect(redactUrl('/api/files/list?token=abc&q=hello')).toBe(
      '/api/files/list?token=redacted&q=hello',
    );
  });
});
