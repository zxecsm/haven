import { describe, expect, it } from 'vitest';

import { describeClientDevice, describeDevice } from '../src/utils/device.js';

describe('设备标签', () => {
  it('常见桌面浏览器', () => {
    expect(
      describeDevice(
        'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36',
      ),
    ).toBe('macOS · Chrome');
    expect(
      describeDevice(
        'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0',
      ),
    ).toBe('Windows · Edge');
    expect(
      describeDevice(
        'Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:133.0) Gecko/20100101 Firefox/133.0',
      ),
    ).toBe('macOS · Firefox');
    expect(
      describeDevice(
        'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15',
      ),
    ).toBe('macOS · Safari');
  });

  it('移动端不会被 Linux / macOS 规则抢先匹配', () => {
    expect(
      describeDevice(
        'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36',
      ),
    ).toBe('Android · Chrome');
    expect(
      describeDevice(
        'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1',
      ),
    ).toBe('iOS · Safari');
  });

  it('命令行工具与 Subsonic 客户端单独标注', () => {
    expect(describeDevice('curl/8.4.0')).toBe('curl');
    expect(describeDevice('DSub/5.5.3 (okhttp/4.9.0)')).toBe('DSub');
    expect(describeDevice('Symfonium/1.0 okhttp/4.12.0')).toBe('Symfonium');
  });

  it('爬虫和空 UA', () => {
    expect(
      describeDevice('Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)'),
    ).toBe('爬虫 / 脚本');
    expect(describeDevice('')).toBe('未知设备');
  });
});

describe('登录设备标签', () => {
  it('返回浏览器、系统与移动端标记', () => {
    expect(
      describeClientDevice(
        'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36',
      ),
    ).toEqual({ browser: 'Chrome', os: 'Windows', mobile: false, label: 'Chrome · Windows' });
    expect(
      describeClientDevice(
        'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1',
      ),
    ).toEqual({ browser: 'Safari', os: 'iOS', mobile: true, label: 'Safari · iOS' });
    expect(describeClientDevice('')).toEqual({
      browser: '未知浏览器',
      os: '未知系统',
      mobile: false,
      label: '未知浏览器 · 未知系统',
    });
  });
});
