import { constants } from 'node:fs';
import { copyFile, cp, link, rename, rm, stat } from 'node:fs/promises';

/**
 * rename 在跨文件系统（不同挂载点）时会抛出这些错误码。
 *
 * 典型场景：配置目录 / 上传临时目录与用户文件目录不在同一个挂载卷上。
 * 例如超级管理员浏览的是挂载进来的磁盘目录，而上传临时文件落在
 * `<dataDir>/.h_config/uploads` 里，两者跨设备时 rename 就会失败。
 */
const CROSS_DEVICE_CODES = new Set(['EXDEV', 'ENOTSUP', 'EOPNOTSUPP']);

function isCrossDevice(error: unknown): boolean {
  const code = (error as NodeJS.ErrnoException | null)?.code;
  return typeof code === 'string' && CROSS_DEVICE_CODES.has(code);
}

export interface MovePathOptions {
  /**
   * 跨设备时使用的复制实现。
   * 默认用 `fs.cp` 递归复制（符号链接按链接本身复制，不跟随）。
   * 任务型调用可以传入带进度上报 / 可取消的实现。
   */
  copy?: (source: string, target: string) => Promise<void>;
}

/**
 * 移动文件或目录，等价于 shell 的 `mv`。
 *
 * 优先使用 `rename`：同一文件系统内是原子的 inode 操作，几乎没有额外开销。
 * 当源和目标位于不同挂载点时，`rename` 抛 EXDEV，此时自动退化为
 * 「复制 + 删除源」，与 `mv` 的跨设备行为一致。
 */
export async function movePath(
  source: string,
  target: string,
  options: MovePathOptions = {},
): Promise<void> {
  try {
    await rename(source, target);
    return;
  } catch (error) {
    if (!isCrossDevice(error)) throw error;
  }

  const copy = options.copy ?? defaultCopy;
  try {
    await copy(source, target);
  } catch (error) {
    // 复制失败：清掉写到一半的目标，避免留下残缺文件
    await rm(target, { recursive: true, force: true }).catch(() => undefined);
    throw error;
  }
  await rm(source, { recursive: true, force: true });
}

async function defaultCopy(source: string, target: string): Promise<void> {
  await cp(source, target, { recursive: true, force: true });
}

/**
 * 把临时文件落位到目标位置，且绝不覆盖已存在的目标。
 *
 * 优先用硬链接：目标已存在时原子返回 EEXIST，避免「先 stat 再 rename」的 TOCTOU 覆盖；
 * 文件系统不支持硬链接时退化为 COPYFILE_EXCL 独占复制，仍然不会覆盖已有文件。
 * 调用方负责在 EEXIST 时给用户返回冲突错误。
 */
export async function moveFileExclusive(
  source: string,
  target: string,
  copy?: (source: string, target: string) => Promise<void>,
): Promise<void> {
  let placed = false;
  try {
    await link(source, target);
    placed = true;
  } catch (error) {
    const code = (error as NodeJS.ErrnoException).code;
    if (code === 'EEXIST') throw error;
    if (
      code !== 'EXDEV' &&
      code !== 'EPERM' &&
      code !== 'ENOSYS' &&
      code !== 'ENOTSUP' &&
      code !== 'EOPNOTSUPP' &&
      code !== 'EACCES'
    ) {
      throw error;
    }
    if (copy) await copy(source, target);
    else await copyFile(source, target, constants.COPYFILE_EXCL);
    placed = true;
  }

  if (placed) await rm(source, { force: true });
}

/**
 * 判断两个路径是否位于同一文件系统（同一设备）。
 *
 * 上传落盘前用它预判：同设备走 rename（瞬时），跨设备才需要复制，
 * 从而把跨设备的大文件落盘交给后台任务、避免请求长时间阻塞。
 */
export async function sameDevice(a: string, b: string): Promise<boolean> {
  const [left, right] = await Promise.all([stat(a), stat(b)]);
  return left.dev === right.dev;
}
