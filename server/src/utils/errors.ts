/**
 * 业务错误。
 *
 * 响应格式遵循 RFC 9457（Problem Details for HTTP APIs），
 * 成功响应直接返回业务 JSON，不再套 `{ code, codeText, data }` 信封：
 * - 前端只处理一层数据；
 * - 错误统一走 HTTP 状态码 + problem+json，便于抓包和调试；
 * - `code` 是稳定的机器可读标识，`title/detail` 给人看。
 */
export class AppError extends Error {
  readonly code: string;
  readonly title: string;
  readonly status: number;
  readonly detail?: string;

  constructor(code: string, title: string, status: number, detail?: string) {
    super(detail ?? title);
    this.name = 'AppError';
    this.code = code;
    this.title = title;
    this.status = status;
    this.detail = detail;
  }

  static badRequest(detail: string, code = 'BAD_REQUEST'): AppError {
    return new AppError(code, '请求参数不合法', 400, detail);
  }

  static unauthorized(detail = '请先登录'): AppError {
    return new AppError('AUTH_REQUIRED', '未登录', 401, detail);
  }

  static forbidden(detail = '没有权限执行该操作'): AppError {
    return new AppError('FORBIDDEN', '禁止访问', 403, detail);
  }

  static notFound(detail = '资源不存在'): AppError {
    return new AppError('NOT_FOUND', '未找到', 404, detail);
  }

  static conflict(detail: string): AppError {
    return new AppError('CONFLICT', '资源冲突', 409, detail);
  }
}

/** RFC 9457 响应体 */
export interface ProblemDetails {
  /** 固定为 about:blank，表示错误类型由 code 字段表达 */
  type: 'about:blank';
  title: string;
  status: number;
  detail?: string;
  /** 发生错误的请求地址 */
  instance?: string;
  /** 机器可读错误码 */
  code: string;
  /** 请求 ID，方便对照服务端日志 */
  requestId?: string;
}
