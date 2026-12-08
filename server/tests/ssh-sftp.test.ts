import { describe, expect, it } from 'vitest';

import { isProbablyText, joinPath, normalizePath, sanitizeName } from '../src/modules/ssh/sftp.js';

describe('SFTP 路径工具', () => {
  it('规范化绝对路径并限制文件名', () => {
    expect(normalizePath('')).toBe('/');
    expect(normalizePath('/tmp/../etc')).toBe('/etc');
    expect(normalizePath('home/user')).toBe('/home/user');
    expect(joinPath('/home', 'user')).toBe('/home/user');
    expect(joinPath('/', 'root')).toBe('/root');
    expect(sanitizeName(' a.txt ')).toBe('a.txt');
    expect(() => sanitizeName('../x')).toThrow();
    expect(() => sanitizeName('a/b')).toThrow();
    expect(() => sanitizeName('')).toThrow();
  });

  it('识别文本和二进制内容', () => {
    expect(isProbablyText(Buffer.from('haven\nworld'))).toBe(true);
    expect(isProbablyText(Buffer.from([0, 1, 2, 3]))).toBe(false);
  });
});
