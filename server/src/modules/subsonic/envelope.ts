/**
 * Subsonic 响应信封。
 *
 * 协议要求所有方法（包括错误）都放在 `subsonic-response` 里，客户端先读
 * `status` 再决定是否继续；HTTP 状态码不参与业务判断。这里只负责把普通对象
 * 渲染成 JSON 或协议默认的 XML，路由本身不关心格式。
 */

export const API_VERSION = '1.16.1';
export const SERVER_TYPE = 'haven';
export const SERVER_VERSION = '1.0.0';

export const SUBSONIC_ERROR = {
  generic: 0,
  missingParameter: 10,
  clientTooOld: 20,
  serverTooOld: 30,
  wrongCredentials: 40,
  tokenAuthRefused: 41,
  unsupportedAuthMechanism: 42,
  conflictingAuthMechanisms: 43,
  invalidApiKey: 44,
  notAuthorized: 50,
  trialOver: 60,
  notFound: 70,
} as const;

export class SubsonicError extends Error {
  readonly code: number;

  constructor(code: number, message: string) {
    super(message);
    this.name = 'SubsonicError';
    this.code = code;
  }
}

export type SubsonicFormat = 'json' | 'xml';

export interface SubsonicEnvelope {
  status: 'ok' | 'failed';
  version: string;
  type: string;
  serverVersion: string;
  [field: string]: unknown;
}

export function ok(payload: Record<string, unknown> = {}): SubsonicEnvelope {
  return {
    status: 'ok',
    version: API_VERSION,
    type: SERVER_TYPE,
    serverVersion: SERVER_VERSION,
    ...payload,
  };
}

export function failed(code: number, message: string): SubsonicEnvelope {
  return {
    status: 'failed',
    version: API_VERSION,
    type: SERVER_TYPE,
    serverVersion: SERVER_VERSION,
    error: { code, message },
  };
}

/** 只有显式 `f=json` 才返回 JSON；协议默认是 XML。 */
export function parseFormat(value: string | null | undefined): SubsonicFormat {
  return value?.toLowerCase() === 'json' ? 'json' : 'xml';
}

export function render(
  envelope: SubsonicEnvelope,
  format: SubsonicFormat,
): { contentType: string; body: string } {
  if (format === 'json') {
    return {
      contentType: 'application/json; charset=utf-8',
      body: JSON.stringify({ 'subsonic-response': envelope }),
    };
  }

  return {
    contentType: 'application/xml; charset=utf-8',
    body: toXml(envelope),
  };
}

const ROOT = 'subsonic-response';
const NAMESPACE = 'http://subsonic.org/restapi';

type Fields = Array<[string, unknown]>;

function toXml(envelope: SubsonicEnvelope): string {
  return element(ROOT, [['xmlns', NAMESPACE], ...Object.entries(envelope)]);
}

function element(name: string, fields: Fields): string {
  const attributes = fields
    .filter(([, value]) => !isRecord(value) && !Array.isArray(value) && value != null)
    .map(([field, value]) => ` ${field}="${escape(String(value))}"`)
    .join('');

  const children = fields
    .filter(([, value]) => (isRecord(value) || Array.isArray(value)) && value != null)
    .map(([field, value]) =>
      asArray(value)
        .map((item) =>
          isRecord(item)
            ? element(field, Object.entries(item))
            : `<${field}>${escape(String(item))}</${field}>`,
        )
        .join(''),
    )
    .join('');

  return children === ''
    ? `<${name}${attributes}/>`
    : `<${name}${attributes}>${children}</${name}>`;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function asArray(value: unknown): unknown[] {
  return Array.isArray(value) ? value : [value];
}

function escape(value: string): string {
  return value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}
