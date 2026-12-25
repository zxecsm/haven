// Package library 提供阶段 1 最小可用的统一文件库存储（blob + ref）。
// 阶段 3 将替换为完整 libraryService（GC、秒传、清理、缩略图等）。
package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

// Service 是内容寻址 blob 与引用表的最小实现。
type Service struct {
	DB    *db.DB
	Paths config.Paths
}

// StoredBlob 是入库结果。
type StoredBlob struct {
	Hash      string
	QuickHash string
	Size      int64
	Mime      string
}

// HashBuffer 返回内容 SHA-256（hex）。
func HashBuffer(buf []byte) string {
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:])
}

// IsBlobHash 判断是否为 64 位小写十六进制 SHA-256。
func IsBlobHash(value string) bool {
	if len(value) != 64 {
		return false
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') {
			continue
		}
		return false
	}
	return true
}

// StoreBuffer 将内容写入内容寻址 blob 并登记 library_blob。
func (s *Service) StoreBuffer(ctx context.Context, buf []byte, mime string) (*StoredBlob, error) {
	if len(buf) == 0 {
		return nil, errors.New("文件为空")
	}
	hash := HashBuffer(buf)
	quick := sha256.Sum256([]byte(hash))
	quickHash := hex.EncodeToString(quick[:16])
	target := s.Paths.BlobPath(hash)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return nil, err
	}
	if _, err := os.Stat(target); err != nil {
		tmp := target + ".tmp-" + timeutil.NowMsString()
		if err := os.WriteFile(tmp, buf, 0o600); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp, target); err != nil {
			_ = os.Remove(tmp)
			if _, statErr := os.Stat(target); statErr != nil {
				return nil, err
			}
		}
	}
	now := timeutil.NowMs()
	if _, err := s.DB.SQL.ExecContext(ctx,
		`INSERT INTO library_blob (hash, quick_hash, size, mime, created_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(hash) DO UPDATE SET mime = excluded.mime`,
		hash, quickHash, len(buf), mime, now); err != nil {
		return nil, err
	}
	return &StoredBlob{Hash: hash, QuickHash: quickHash, Size: int64(len(buf)), Mime: mime}, nil
}

// SetRef 建立或更新业务对象对 blob 的引用。
func (s *Service) SetRef(ctx context.Context, ownerType, ownerID, userID, blobHash string) error {
	var exists int
	if err := s.DB.SQL.QueryRowContext(ctx, "SELECT COUNT(*) FROM library_blob WHERE hash = ?", blobHash).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return errors.New("文件库内容不存在")
	}
	_, err := s.DB.SQL.ExecContext(ctx,
		`INSERT INTO library_ref (owner_type, owner_id, user_id, blob_hash, created_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(owner_type, owner_id)
		 DO UPDATE SET blob_hash = excluded.blob_hash, user_id = excluded.user_id, created_at = excluded.created_at`,
		ownerType, ownerID, userID, blobHash, timeutil.NowMs())
	return err
}

// RemoveRef 删除业务对象引用。
func (s *Service) RemoveRef(ctx context.Context, ownerType, ownerID string) error {
	_, err := s.DB.SQL.ExecContext(ctx,
		"DELETE FROM library_ref WHERE owner_type = ? AND owner_id = ?", ownerType, ownerID)
	return err
}

// RefHash 返回业务对象引用的 blob 哈希，不存在返回空串。
func (s *Service) RefHash(ctx context.Context, ownerType, ownerID string) string {
	var hash string
	err := s.DB.SQL.QueryRowContext(ctx,
		"SELECT blob_hash FROM library_ref WHERE owner_type = ? AND owner_id = ?", ownerType, ownerID).Scan(&hash)
	if err != nil {
		return ""
	}
	return hash
}

// BlobMime 返回 blob 的 MIME。
func (s *Service) BlobMime(ctx context.Context, hash string) string {
	var mime string
	err := s.DB.SQL.QueryRowContext(ctx, "SELECT mime FROM library_blob WHERE hash = ?", hash).Scan(&mime)
	if err != nil || mime == "" {
		return "application/octet-stream"
	}
	return mime
}
