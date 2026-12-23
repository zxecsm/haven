import type { Request, Response } from 'express';
import busboy from 'busboy';

import { AppError } from './errors.js';

export interface MultipartFile {
  field: string;
  filename: string;
  mime: string;
  buffer: Buffer;
}

export interface MultipartForm {
  fields: Record<string, string>;
  file?: MultipartFile;
  /** 客户端在上传过程中取消 */
  aborted: boolean;
}

export interface MultipartParserHandle {
  parser: ReturnType<typeof busboy>;
  isAborted: () => boolean;
  cleanup: () => void;
}

/**
 * 创建统一的 multipart 解析器，并集中监听客户端取消事件。
 * 调用方只负责业务字段/文件处理，不再各自重复维护 aborted / res.close 状态。
 */
export function createMultipartParser(
  req: Request,
  res: Response,
  limits: NonNullable<Parameters<typeof busboy>[0]>['limits'],
): MultipartParserHandle {
  let aborted = false;
  const onAborted = () => {
    aborted = true;
  };
  const onClose = () => {
    if (!res.writableEnded) aborted = true;
  };
  req.on('aborted', onAborted);
  res.on('close', onClose);

  const parser = busboy({ headers: req.headers, limits });
  const cleanup = () => {
    req.off('aborted', onAborted);
    res.off('close', onClose);
  };
  parser.once('close', cleanup);
  parser.once('error', cleanup);
  return { parser, isAborted: () => aborted, cleanup };
}

export interface SingleFileOptions {
  fileSize: number;
  maxFields?: number;
  sizeMessage: string;
  /** 返回 false 时忽略该文件并继续解析后续文件/字段 */
  fileFilter?: (field: string, mime: string, filename: string) => boolean;
}

/**
 * 读取单文件表单（字段 + 最多一个符合条件的文件）。
 * 客户端主动取消时返回 aborted 结果，路由不应再写响应。
 */
export function readMultipartSingleFile(
  req: Request,
  res: Response,
  options: SingleFileOptions,
): Promise<MultipartForm> {
  return new Promise((resolve, reject) => {
    const multipart = createMultipartParser(req, res, {
      files: 1,
      fields: options.maxFields ?? 10,
      fileSize: options.fileSize,
    });
    const { parser } = multipart;
    const fields: Record<string, string> = {};
    let file: MultipartFile | undefined;
    let accepted = false;
    let exceeded = false;
    let settled = false;

    const finish = (fn: () => void) => {
      if (settled) return;
      settled = true;
      multipart.cleanup();
      fn();
    };

    parser.on('field', (name, value) => {
      fields[name] = value;
    });

    parser.on('file', (name, stream, info) => {
      const mime = info.mimeType ?? '';
      const filename = info.filename ?? '';
      if (
        accepted ||
        (options.fileFilter && !options.fileFilter(name, mime, filename))
      ) {
        stream.resume();
        return;
      }
      accepted = true;
      const chunks: Buffer[] = [];
      stream.on('data', (chunk: Buffer) => {
        if (!exceeded) chunks.push(chunk);
      });
      stream.on('limit', () => {
        exceeded = true;
        chunks.length = 0;
      });
      stream.on('end', () => {
        if (!exceeded) file = { field: name, filename, mime, buffer: Buffer.concat(chunks) };
      });
    });

    parser.once('error', (error) => {
      finish(() => reject(error));
    });

    parser.once('close', () => {
      finish(() => {
        if (multipart.isAborted()) {
          resolve({ fields, aborted: true });
          return;
        }
        if (exceeded) {
          reject(AppError.badRequest(options.sizeMessage));
          return;
        }
        resolve({ fields, ...(file ? { file } : {}), aborted: false });
      });
    });

    req.pipe(parser);
  });
}
