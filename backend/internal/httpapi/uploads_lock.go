package httpapi

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// 上传会话锁分两层：
// 1. 进程内 keyedMutex，避免同进程内无谓地争抢文件锁；
// 2. <uploadsDir>/.locks 下的固定分片文件锁，保证多实例共享上传目录时也互斥。
// 分片锁文件永不删除，避免删除锁文件后新老 inode 各持一把锁的竞态。
const uploadLockShardCount = 256

type uploadLockEntry struct {
	mu   sync.Mutex
	refs int
}

var (
	uploadLocksMu sync.Mutex
	uploadLocks   = map[string]*uploadLockEntry{}
)

func uploadLockKey(uploadsDir, userID, uploadID string) string {
	return uploadsDir + "\x00" + userID + ":" + uploadID
}

func uploadAcquireLocalLock(key string) func() {
	uploadLocksMu.Lock()
	entry := uploadLocks[key]
	if entry == nil {
		entry = &uploadLockEntry{}
		uploadLocks[key] = entry
	}
	entry.refs++
	uploadLocksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		uploadLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(uploadLocks, key)
		}
		uploadLocksMu.Unlock()
	}
}

func uploadOpenShardLockFile(uploadsDir, key string) (*os.File, error) {
	lockDir := filepath.Join(uploadsDir, ".locks")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(key))
	shard := binary.BigEndian.Uint32(sum[:4]) % uploadLockShardCount
	name := fmt.Sprintf("%03d.lock", shard)
	return os.OpenFile(filepath.Join(lockDir, name), os.O_CREATE|os.O_RDWR, 0o600)
}

func uploadOpenQuotaLockFile(uploadsDir string) (*os.File, error) {
	lockDir := filepath.Join(uploadsDir, ".locks")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(lockDir, "quota.lock"), os.O_CREATE|os.O_RDWR, 0o600)
}

// uploadAcquireQuotaLock 获取上传配额账本的全局跨进程锁，多实例共享上传目录时串行校验与创建会话。
func (s *serverState) uploadAcquireQuotaLock() (func(), error) {
	key := "quota\x00" + s.paths.UploadsDir
	releaseLocal := uploadAcquireLocalLock(key)
	file, err := uploadOpenQuotaLockFile(s.paths.UploadsDir)
	if err != nil {
		releaseLocal()
		return nil, err
	}
	if err := uploadLockFile(file); err != nil {
		_ = file.Close()
		releaseLocal()
		return nil, err
	}
	return func() {
		_ = uploadUnlockFile(file)
		_ = file.Close()
		releaseLocal()
	}, nil
}

// uploadAcquireLock 获取上传会话的跨进程排他锁。
// 返回的释放函数必须调用，且同一会话的追加、完成、取消、过期清理必须共用这把锁。
func (s *serverState) uploadAcquireLock(userID, uploadID string) (func(), error) {
	key := uploadLockKey(s.paths.UploadsDir, userID, uploadID)
	releaseLocal := uploadAcquireLocalLock(key)

	file, err := uploadOpenShardLockFile(s.paths.UploadsDir, key)
	if err != nil {
		releaseLocal()
		return nil, err
	}
	if err := uploadLockFile(file); err != nil {
		_ = file.Close()
		releaseLocal()
		return nil, err
	}
	return func() {
		_ = uploadUnlockFile(file)
		_ = file.Close()
		releaseLocal()
	}, nil
}
