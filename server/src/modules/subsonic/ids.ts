import { isUlid } from '../../utils/id.js';

/** Subsonic 客户端只把 id 当不透明字符串，这里统一加类型前缀避免不同实体撞 id。 */
export const ROOT_ID = '-1';

export function trackId(ulid: string): string {
  return `tr-${ulid}`;
}

export function parseTrackId(raw: string): string | null {
  if (!raw.startsWith('tr-')) return null;
  const id = raw.slice(3);
  return isUlid(id) ? id : null;
}

export function playlistId(ulid: string): string {
  return `pl-${ulid}`;
}

export function parsePlaylistId(raw: string): string | null {
  if (!raw.startsWith('pl-')) return null;
  const id = raw.slice(3);
  return isUlid(id) ? id : null;
}

export function artistId(artist: string): string {
  return `ar-${hexEncode(artist)}`;
}

export function albumId(artist: string, album: string): string {
  return `al-${hexEncode(artist)}-${hexEncode(album)}`;
}

export function parseArtistId(raw: string): string | null {
  if (!raw.startsWith('ar-')) return null;
  return hexDecode(raw.slice(3));
}

export function parseAlbumId(raw: string): { artist: string; album: string } | null {
  if (!raw.startsWith('al-')) return null;
  const rest = raw.slice(3);
  const split = rest.indexOf('-');
  if (split < 0) return null;
  const artist = hexDecode(rest.slice(0, split));
  const album = hexDecode(rest.slice(split + 1));
  if (artist === null || album === null) return null;
  return { artist, album };
}

/**
 * 用十六进制而不是 base64url 编码名称：部分客户端只接受 `[a-zA-Z0-9-]` 作为 id，
 * base64url 里的 `_` 会让它们把 id 当成 URL 或直接拒绝。十六进制稍长，但稳定可靠。
 */
function hexEncode(value: string): string {
  return Buffer.from(value, 'utf8').toString('hex');
}

function hexDecode(value: string): string | null {
  if (value.length % 2 !== 0 || !/^[0-9a-f]*$/i.test(value)) return null;
  try {
    return Buffer.from(value, 'hex').toString('utf8');
  } catch {
    return null;
  }
}
