// Package library 提供统一文件库存储（内容寻址 blob + 引用）、秒传挑战、
// 回收清理与缩略图缓存清理。
package library

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const (
	// BookmarkIconPreviewOwner 是书签图标预览临时引用的 owner_type。
	BookmarkIconPreviewOwner = "bookmark_icon_preview"
	// InstantPinOwner 是秒传消费到业务落库/后台复制完成之间的临时保护引用。
	InstantPinOwner = "instant_pin"
)

// Service 是内容寻址 blob 与引用表的实现。
type Service struct {
	DB    *db.DB
	Paths config.Paths
	// Config 可选；设置后文件库大小上限跟随上传配置动态变化。
	Config *config.Store
}

// StoredBlob 是入库结果。
type StoredBlob struct {
	Hash      string
	QuickHash string
	Size      int64
	Mime      string
}

// BookmarkIconPreviewID 返回预览引用的 owner_id（userId:hash）。
func BookmarkIconPreviewID(userID, hash string) string {
	return userID + ":" + hash
}

// HashBuffer 返回内容完整 BLAKE3（hex）。
func HashBuffer(buf []byte) string {
	return FullHashBuffer(buf)
}

// IsBlobHash 判断是否为 64 位小写十六进制哈希。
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
		return nil, apperr.BadRequest("文件为空")
	}
	hash := FullHashBuffer(buf)
	quickHash := QuickHashBuffer(buf)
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
			if err := writeBufferExclusiveAtomic(target, buf); err != nil && !errors.Is(err, os.ErrExist) {
				// 目标已存在视为并发写入完成
				if _, statErr := os.Stat(target); statErr != nil {
					return nil, err
				}
			}
			if err := s.ensureBlobRow(ctx, hash, quickHash, int64(len(buf)), mime); err != nil {
				return nil, err
			}
		} else {
			if err := replaceFileAtomically(target, func(temp string) error {
				return writeBufferToPath(temp, buf)
			}); err != nil {
				return nil, err
			}
		}
	}
	return &StoredBlob{
		Hash:      hash,
		QuickHash: quickHash,
		Size:      int64(len(buf)),
		Mime:      cleanMime(mime),
	}, nil
}

type refQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func setRefOn(ctx context.Context, q refQueryer, ownerType, ownerID, userID, blobHash string) error {
	var one int
	err := q.QueryRowContext(ctx, "SELECT 1 FROM library_blob WHERE hash = ?", blobHash).Scan(&one)
	if err == sql.ErrNoRows {
		return apperr.BadRequest("文件库内容不存在")
	}
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx,
		`INSERT INTO library_ref (owner_type, owner_id, user_id, blob_hash, created_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(owner_type, owner_id)
		 DO UPDATE SET blob_hash = excluded.blob_hash, user_id = excluded.user_id, created_at = excluded.created_at`,
		ownerType, ownerID, userID, blobHash, timeutil.NowMs())
	return err
}

func removeRefOn(ctx context.Context, q refQueryer, ownerType, ownerID string) error {
	_, err := q.ExecContext(ctx,
		"DELETE FROM library_ref WHERE owner_type = ? AND owner_id = ?", ownerType, ownerID)
	return err
}

// SetRef 建立或更新业务对象对 blob 的引用。
func (s *Service) SetRef(ctx context.Context, ownerType, ownerID, userID, blobHash string) error {
	return setRefOn(ctx, s.DB.SQL, ownerType, ownerID, userID, blobHash)
}

// SetRefTx 在调用方事务内建立或更新业务对象对 blob 的引用。
func (s *Service) SetRefTx(ctx context.Context, tx *sql.Tx, ownerType, ownerID, userID, blobHash string) error {
	return setRefOn(ctx, tx, ownerType, ownerID, userID, blobHash)
}

// RemoveRef 删除业务对象引用。
func (s *Service) RemoveRef(ctx context.Context, ownerType, ownerID string) error {
	return removeRefOn(ctx, s.DB.SQL, ownerType, ownerID)
}

// RemoveRefTx 在调用方事务内删除业务对象引用。
func (s *Service) RemoveRefTx(ctx context.Context, tx *sql.Tx, ownerType, ownerID string) error {
	return removeRefOn(ctx, tx, ownerType, ownerID)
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
	if s == nil || s.DB == nil {
		return "application/octet-stream"
	}
	err := s.DB.SQL.QueryRowContext(ctx, "SELECT mime FROM library_blob WHERE hash = ?", hash).Scan(&mime)
	if err != nil || mime == "" {
		return "application/octet-stream"
	}
	return mime
}
