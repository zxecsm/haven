package httpapi

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

const (
	fileRevisionMaxCount        = 20
	fileRevisionMaxBytesPerFile = int64(100 * 1024 * 1024)
	fileRevisionMaxBytesPerUser = int64(500 * 1024 * 1024)
	fileDraftContentDirPerm     = 0o700
	fileDraftContentFilePerm    = 0o600
)

// 草稿固定按“用户 + 路径”映射到一个文件，自动保存时原子覆盖，避免频繁产生垃圾文件。
func fileDraftContentKey(userID, path string) string {
	return library.FullHashBuffer([]byte(userID + "\x00" + path))
}

func (s *serverState) fileDraftContentPath(key string) string {
	return filepath.Join(s.paths.FileDraftsDir, key)
}

func (s *serverState) fileRevisionContentPath(hash string) (string, error) {
	if !library.IsBlobHash(hash) {
		return "", apperr.BadRequest("文件版本校验信息不正确")
	}
	return filepath.Join(s.paths.FileRevisionsDir, hash[:2], hash), nil
}

// fileContentWriteAtomic 先写同目录临时文件再改名，确保读取方看到完整内容。
func fileContentWriteAtomic(target string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(target), fileDraftContentDirPerm); err != nil {
		return err
	}
	tmp := target + ".tmp-" + id.New()
	if err := os.WriteFile(tmp, data, fileDraftContentFilePerm); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		// Windows 上覆盖已存在目标时 rename 可能失败，移除后重试一次。
		if removeErr := os.Remove(target); removeErr == nil {
			if retryErr := os.Rename(tmp, target); retryErr == nil {
				return nil
			}
		}
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// fileRevisionWriteBlob 按内容哈希落盘；相同内容已存在时直接复用。
func (s *serverState) fileRevisionWriteBlob(hash string, data []byte) error {
	target, err := s.fileRevisionContentPath(hash)
	if err != nil {
		return err
	}
	if info, statErr := os.Stat(target); statErr == nil && !info.IsDir() && info.Size() == int64(len(data)) {
		return nil
	}
	if err := fileContentWriteAtomic(target, data); err != nil {
		// 并发写入同一内容时目标可能已被另一方放置，内容寻址下可直接复用。
		if info, statErr := os.Stat(target); statErr == nil && !info.IsDir() && info.Size() == int64(len(data)) {
			return nil
		}
		return err
	}
	return nil
}

func (s *serverState) fileDraftReadContent(key string) ([]byte, error) {
	target := s.fileDraftContentPath(key)
	data, err := os.ReadFile(target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func (s *serverState) fileRevisionReadBlob(hash string) ([]byte, error) {
	target, err := s.fileRevisionContentPath(hash)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, apperr.NotFound("历史版本内容不存在")
	}
	return data, err
}
