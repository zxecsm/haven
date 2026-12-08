/**
 * 带进度和取消的 XHR 表单上传。
 * fetch 拿不到上传进度，所以 multipart 上传统一走这里。
 */
export interface XhrUploadOptions {
  signal?: AbortSignal;
  onProgress?: (percent: number) => void;
}

export function abortError(): DOMException {
  return new DOMException('上传已取消', 'AbortError');
}

export function isAbortError(error: unknown): boolean {
  return (
    (error instanceof DOMException && error.name === 'AbortError') ||
    (typeof error === 'object' &&
      error !== null &&
      (error as { name?: string }).name === 'AbortError')
  );
}

function parseJson(text: string): unknown {
  if (!text) return undefined;
  try {
    return JSON.parse(text) as unknown;
  } catch {
    return undefined;
  }
}

export function xhrUpload<T = unknown>(
  url: string,
  form: FormData,
  options: XhrUploadOptions = {},
): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    if (options.signal?.aborted) {
      reject(abortError());
      return;
    }

    const xhr = new XMLHttpRequest();
    const onAbort = () => xhr.abort();

    xhr.open('POST', url);
    xhr.withCredentials = true;

    xhr.upload.onprogress = (event) => {
      if (!event.lengthComputable || !options.onProgress) return;
      options.onProgress(event.total > 0 ? event.loaded / event.total : 1);
    };

    xhr.onload = () => {
      const payload = parseJson(xhr.responseText) as
        { detail?: string; title?: string } | undefined;

      if (xhr.status >= 200 && xhr.status < 300) {
        resolve((payload ?? undefined) as T);
        return;
      }

      reject(new Error(payload?.detail || payload?.title || `上传失败（${xhr.status}）`));
    };

    xhr.onerror = () => reject(new Error('上传失败：网络错误'));
    xhr.onabort = () => reject(abortError());

    xhr.onloadend = () => {
      options.signal?.removeEventListener('abort', onAbort);
    };

    options.signal?.addEventListener('abort', onAbort, { once: true });
    xhr.send(form);
  });
}
