import { join } from 'node:path';

/**
 * 上传文件的磁盘分片规则。
 *
 * 用户上传的图片 / 音乐 / 壁纸文件名是随机 ULID，如果全部平铺在
 * `<dataDir>/images/<userId>/` 里，文件一多，单目录几十万项时：
 * - `ls`、备份、同步都会变慢；
 * - 部分文件系统对单目录项数也有压力。
 *
 * 因此按日期分三级目录：`2026/11/29/<id>.jpg`。
 * 用服务器本地时间（容器默认 TZ=Asia/Shanghai），方便直接翻数据目录。
 * 路径以 `/` 分隔存进数据库，换到 Windows / Linux 都能用 `path.join` 还原。
 */
export function dateShard(at: number = Date.now()): string {
  const date = new Date(at);
  const year = date.getFullYear();
  const month = String(date.getMonth() + 1).padStart(2, '0');
  const day = String(date.getDate()).padStart(2, '0');
  return `${year}/${month}/${day}`;
}

/** 把相对路径（统一用 /）还原成绝对路径 */
export function resolveRelative(root: string, relative: string): string {
  return join(root, ...relative.split('/'));
}
