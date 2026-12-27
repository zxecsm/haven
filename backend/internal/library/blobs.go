package library

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

// blobRow 是 library_blob 表的一行。
type blobRow struct {
	Hash      string
	QuickHash string
	Size      int64
	Mime      string
	CreatedAt int64
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(buf)
}

func cleanMime(mime string) string {
	part := mime
	if i := strings.IndexByte(part, ';'); i >= 0 {
		part = part[:i]
	}
	part = strings.TrimSpace(part)
	if part == "" {
		return "application/octet-stream"
	}
	runes := []rune(part)
	if len(runes) > 120 {
		part = string(runes[:120])
	}
	if part == "" {
		return "application/octet-stream"
	}
	return part
}

// BlobPath 返回内容寻址 blob 路径；哈希格式不合法返回 400 业务错误。
func (s *Service) BlobPath(hash string) (string, error) {
	if !IsBlobHash(hash) {
		return "", apperr.BadRequest("文件哈希格式不正确")
	}
	return s.Paths.BlobPath(hash), nil
}

func blobFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func (s *Service) blobExists(hash string) (*blobRow, error) {
	var row blobRow
	err := s.DB.SQL.QueryRowContext(context.Background(),
		"SELECT hash, quick_hash, size, mime, created_at FROM library_blob WHERE hash = ?", hash).
		Scan(&row.Hash, &row.QuickHash, &row.Size, &row.Mime, &row.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *Service) blobByHash(ctx context.Context, hash string) (*blobRow, error) {
	var row blobRow
	err := s.DB.SQL.QueryRowContext(ctx,
		"SELECT hash, quick_hash, size, mime, created_at FROM library_blob WHERE hash = ?", hash).
		Scan(&row.Hash, &row.QuickHash, &row.Size, &row.Mime, &row.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *Service) blobByQuick(ctx context.Context, quickHash string, size int64) (*blobRow, error) {
	var row blobRow
	err := s.DB.SQL.QueryRowContext(ctx,
		`SELECT hash, quick_hash, size, mime, created_at FROM library_blob
		 WHERE quick_hash = ? AND size = ? ORDER BY created_at DESC LIMIT 1`, quickHash, size).
		Scan(&row.Hash, &row.QuickHash, &row.Size, &row.Mime, &row.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *Service) insertBlobIfAbsent(ctx context.Context, hash, quickHash string, size int64, mime string, now int64) error {
	_, err := s.DB.SQL.ExecContext(ctx,
		`INSERT INTO library_blob (hash, quick_hash, size, mime, created_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(hash) DO NOTHING`,
		hash, quickHash, size, cleanMime(mime), now)
	return err
}

func (s *Service) removeBlobRow(ctx context.Context, hash string) error {
	_, err := s.DB.SQL.ExecContext(ctx, "DELETE FROM library_blob WHERE hash = ?", hash)
	return err
}

func (s *Service) updateBlobMimeRow(ctx context.Context, hash, mime string) error {
	_, err := s.DB.SQL.ExecContext(ctx, "UPDATE library_blob SET mime = ? WHERE hash = ?", cleanMime(mime), hash)
	return err
}

func (s *Service) refCount(ctx context.Context, hash string) (int64, error) {
	var count int64
	if err := s.DB.SQL.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM library_ref WHERE blob_hash = ?", hash).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// RemoveRefByBlob 删除某类业务对指定 blob 的全部引用。
func (s *Service) RemoveRefByBlob(ctx context.Context, ownerType, blobHash string) (int64, error) {
	res, err := s.DB.SQL.ExecContext(ctx,
		"DELETE FROM library_ref WHERE owner_type = ? AND blob_hash = ?", ownerType, blobHash)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func copyFileToPath(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(target)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(target)
		return closeErr
	}
	return nil
}

// movePath 优先 rename；跨挂载点时退化为复制后删除。
func movePath(source, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	if err := os.Rename(source, target); err == nil {
		return nil
	}
	info, statErr := os.Lstat(source)
	if statErr != nil {
		return statErr
	}
	if info.IsDir() {
		if err := copyDirRecursive(source, target); err != nil {
			_ = os.RemoveAll(target)
			return err
		}
	} else if info.Mode()&os.ModeSymlink != 0 {
		link, err := os.Readlink(source)
		if err != nil {
			return err
		}
		if err := os.Symlink(link, target); err != nil {
			return err
		}
	} else {
		if err := copyFileToPath(source, target); err != nil {
			_ = os.Remove(target)
			return err
		}
	}
	return os.RemoveAll(source)
}

func copyDirRecursive(source, target string) error {
	if err := os.MkdirAll(target, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		src := filepath.Join(source, entry.Name())
		dst := filepath.Join(target, entry.Name())
		info, err := os.Lstat(src)
		if err != nil {
			return err
		}
		if info.IsDir() {
			if err := copyDirRecursive(src, dst); err != nil {
				return err
			}
		} else if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(src)
			if err != nil {
				return err
			}
			if err := os.Symlink(link, dst); err != nil {
				return err
			}
		} else if err := copyFileToPath(src, dst); err != nil {
			return err
		}
	}
	return nil
}

// placeExclusiveAtomic 把同目录临时文件原子放置到目标；目标已存在时返回 os.ErrExist。
func placeExclusiveAtomic(temp, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	if err := os.Link(temp, target); err == nil {
		_ = os.Remove(temp)
		return nil
	} else if errors.Is(err, fs.ErrExist) {
		_ = os.Remove(temp)
		return fs.ErrExist
	}
	if _, err := os.Stat(target); err == nil {
		_ = os.Remove(temp)
		return fs.ErrExist
	}
	if err := os.Rename(temp, target); err != nil {
		if _, statErr := os.Stat(target); statErr == nil {
			_ = os.Remove(temp)
			return fs.ErrExist
		}
		_ = os.Remove(temp)
		return err
	}
	return nil
}

func writeBufferExclusiveAtomic(target string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	temp := target + ".tmp-" + randomHex(8)
	if err := os.WriteFile(temp, data, 0o600); err != nil {
		_ = os.Remove(temp)
		return err
	}
	return placeExclusiveAtomic(temp, target)
}

// replaceFileAtomically 用同目录临时文件 + rename 补回缺失 blob。
func replaceFileAtomically(target string, write func(temp string) error) error {
	temp := target + ".repair-" + randomHex(6)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	if err := write(temp); err != nil {
		_ = os.Remove(temp)
		return err
	}
	if err := os.Rename(temp, target); err != nil {
		// Windows 上目标已存在时 rename 可能失败，先移除再重试。
		if removeErr := os.Remove(target); removeErr == nil {
			if retryErr := os.Rename(temp, target); retryErr == nil {
				return nil
			}
		}
		_ = os.Remove(temp)
		return err
	}
	return nil
}

func writeBufferToPath(temp string, data []byte) error {
	return os.WriteFile(temp, data, 0o600)
}

func copySourceToTemp(source, temp string) error {
	return copyFileToPath(source, temp)
}

func (s *Service) ensureBlobRow(ctx context.Context, hash, quickHash string, size int64, mime string) error {
	if err := s.insertBlobIfAbsent(ctx, hash, quickHash, size, mime, timeutil.NowMs()); err != nil {
		return err
	}
	row, err := s.blobByHash(ctx, hash)
	if err != nil {
		return err
	}
	if row == nil {
		return errors.New("写入文件库失败")
	}
	return nil
}

// HashFileInfo 计算文件完整/简单哈希与大小（不写入文件库）。
type HashFileInfo struct {
	Hash      string
	QuickHash string
	Size      int64
}

// HashBufferInfo 计算缓冲区完整/简单哈希与大小（不写入文件库）。
func HashBufferInfo(buf []byte) (*HashFileInfo, error) {
	if len(buf) == 0 {
		return nil, apperr.BadRequest("文件为空")
	}
	return &HashFileInfo{
		Hash:      FullHashBuffer(buf),
		QuickHash: QuickHashBuffer(buf),
		Size:      int64(len(buf)),
	}, nil
}

// StoreFile 把文件管理器现有文件复制进文件库，不修改源文件。
func (s *Service) StoreFile(ctx context.Context, sourcePath, mime string) (*StoredBlob, error) {
	info, err := os.Stat(sourcePath)
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size <= 0 {
		return nil, apperr.BadRequest("文件为空")
	}
	quickHash, err := QuickHashFile(sourcePath)
	if err != nil {
		return nil, err
	}
	hash, err := FullHashFile(sourcePath)
	if err != nil {
		return nil, err
	}
	return s.storePathWithHashes(ctx, sourcePath, mime, hash, quickHash, false)
}

// StoreTemp 把临时文件移入文件库并删除临时文件。
func (s *Service) StoreTemp(ctx context.Context, tempPath, mime string) (*StoredBlob, error) {
	info, err := os.Stat(tempPath)
	if err != nil {
		return nil, err
	}
	if info.Size() <= 0 {
		return nil, apperr.BadRequest("文件为空")
	}
	quickHash, err := QuickHashFile(tempPath)
	if err != nil {
		return nil, err
	}
	hash, err := FullHashFile(tempPath)
	if err != nil {
		return nil, err
	}
	return s.storePathWithHashes(ctx, tempPath, mime, hash, quickHash, true)
}

// PlaceTempWithHash 将服务端已算好哈希的临时文件登记到内容寻址存储。
// 哈希由调用方基于服务端接收并写入的同一份内容计算，这里不再整文件复验；
// 临时文件由调用方在引用和业务记录全部成功后自行清理，失败时可保留用于重试。
// 目标 blob 不存在时优先硬链接（同设备零拷贝），失败再回退为复制。
func (s *Service) PlaceTempWithHash(ctx context.Context, tempPath, mime, hash, quickHash string) (*StoredBlob, error) {
	if !IsBlobHash(hash) || !IsBlobHash(quickHash) {
		return nil, apperr.BadRequest("文件哈希格式不正确")
	}
	info, err := os.Stat(tempPath)
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size <= 0 {
		return nil, apperr.BadRequest("文件为空")
	}
	target, err := s.BlobPath(hash)
	if err != nil {
		return nil, err
	}
	blob, err := s.blobByHash(ctx, hash)
	if err != nil {
		return nil, err
	}
	if !blobFileExists(target) {
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return nil, err
		}
		if err := os.Link(tempPath, target); err != nil && !blobFileExists(target) {
			// 跨设备或不支持硬链接时回退复制。
			temp := target + ".copy-" + randomHex(8)
			if err := copyFileToPath(tempPath, temp); err != nil {
				_ = os.Remove(temp)
				return nil, err
			}
			if err := placeExclusiveAtomic(temp, target); err != nil && !errors.Is(err, fs.ErrExist) {
				_ = os.Remove(temp)
				return nil, err
			}
		}
	}
	if blob == nil {
		if err := s.ensureBlobRow(ctx, hash, quickHash, size, mime); err != nil {
			return nil, err
		}
	}
	return &StoredBlob{Hash: hash, QuickHash: quickHash, Size: size, Mime: cleanMime(mime)}, nil
}

func (s *Service) storePathWithHashes(ctx context.Context, sourcePath, mime, hash, quickHash string, removeSource bool) (*StoredBlob, error) {
	info, err := os.Stat(sourcePath)
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size <= 0 {
		return nil, apperr.BadRequest("文件为空")
	}
	target, err := s.BlobPath(hash)
	if err != nil {
		return nil, err
	}
	blob, err := s.blobByHash(ctx, hash)
	if err != nil {
		return nil, err
	}
	missing := !blobFileExists(target)
	if blob == nil || missing {
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return nil, err
		}
		if blob == nil {
			temp := target + ".copy-" + randomHex(8)
			if err := copyFileToPath(sourcePath, temp); err != nil {
				_ = os.Remove(temp)
				return nil, err
			}
			if err := placeExclusiveAtomic(temp, target); err != nil && !errors.Is(err, fs.ErrExist) {
				_ = os.Remove(temp)
				return nil, err
			}
			if err := s.ensureBlobRow(ctx, hash, quickHash, size, mime); err != nil {
				return nil, err
			}
		} else {
			if err := replaceFileAtomically(target, func(temp string) error {
				return copySourceToTemp(sourcePath, temp)
			}); err != nil {
				return nil, err
			}
		}
	}
	if removeSource {
		_ = os.Remove(sourcePath)
	}
	return &StoredBlob{Hash: hash, QuickHash: quickHash, Size: size, Mime: cleanMime(mime)}, nil
}

// UpdateBlobMime 更新 blob 的 MIME。
func (s *Service) UpdateBlobMime(ctx context.Context, hash, mime string) error {
	return s.updateBlobMimeRow(ctx, hash, mime)
}

// ClaimBookmarkIconPreview 记录书签图标预览临时引用。
func (s *Service) ClaimBookmarkIconPreview(ctx context.Context, userID, hash string) error {
	return s.claimIconPreview(ctx, userID, hash)
}

func (s *Service) claimIconPreview(ctx context.Context, userID, hash string) error {
	if !IsBlobHash(hash) {
		return nil
	}
	return s.SetRef(ctx, BookmarkIconPreviewOwner, BookmarkIconPreviewID(userID, hash), userID, hash)
}

// HasBookmarkIconPreview 判断用户是否拥有该图标预览引用。
func (s *Service) HasBookmarkIconPreview(ctx context.Context, userID, hash string) bool {
	if !IsBlobHash(hash) {
		return false
	}
	return s.RefHash(ctx, BookmarkIconPreviewOwner, BookmarkIconPreviewID(userID, hash)) == hash
}

// ReleaseBookmarkIconPreview 释放书签图标预览临时引用。
func (s *Service) ReleaseBookmarkIconPreview(ctx context.Context, userID, hash string) error {
	if !IsBlobHash(hash) {
		return nil
	}
	return s.RemoveRef(ctx, BookmarkIconPreviewOwner, BookmarkIconPreviewID(userID, hash))
}

// HasRefForUser 判断用户是否通过某类业务模块引用了该 blob。
func (s *Service) HasRefForUser(userID, hash string, ownerTypes []string) bool {
	if !IsBlobHash(hash) || len(ownerTypes) == 0 {
		return false
	}
	placeholders := make([]string, len(ownerTypes))
	args := make([]any, 0, len(ownerTypes)+2)
	args = append(args, userID, hash)
	for i, ownerType := range ownerTypes {
		placeholders[i] = "?"
		args = append(args, ownerType)
	}
	query := "SELECT 1 FROM library_ref WHERE user_id = ? AND blob_hash = ? AND owner_type IN (" +
		strings.Join(placeholders, ",") + ") LIMIT 1"
	var one int
	err := s.DB.SQL.QueryRowContext(context.Background(), query, args...).Scan(&one)
	return err == nil
}

// MaxUploadsBytes 返回各上传配置中的最大值（文件库动态上限）。
func MaxUploadsBytes(uploads config.UploadsConfig) int64 {
	values := []int64{
		uploads.FileManager, uploads.ChatImage, uploads.ChatVoice, uploads.ChatFile,
		uploads.ImageHost, uploads.Wallpaper, uploads.Avatar, uploads.Music,
		uploads.MusicCover, uploads.MusicVideo,
	}
	var max int64
	for _, value := range values {
		if value > max {
			max = value
		}
	}
	return max
}

// MaxLibraryBytes 返回当前文件库允许的最大单文件大小。
func (s *Service) MaxLibraryBytes(override ...int64) int64 {
	if len(override) > 0 && override[0] > 0 {
		return override[0]
	}
	if s.Config != nil {
		if max := MaxUploadsBytes(s.Config.Get().Uploads); max > 0 {
			return max
		}
	}
	return int64(10) * int64(config.GB)
}

// RemoveBlobThumbnails 删除按内容 hash 缓存的缩略图（包含音乐封面的任意尺寸缓存）。
func (s *Service) RemoveBlobThumbnails(hash string) {
	dirs := []string{
		filepath.Join(s.Paths.ThumbnailsDir, "chat"),
		filepath.Join(s.Paths.ThumbnailsDir, "image-host"),
		filepath.Join(s.Paths.ThumbnailsDir, "music"),
		filepath.Join(s.Paths.ThumbnailsDir, "wallpapers"),
	}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if strings.HasPrefix(name, hash+"-") {
				_ = os.Remove(filepath.Join(dir, name))
			}
		}
	}
}
