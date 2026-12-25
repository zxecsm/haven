package library

import (
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strconv"
)

const (
	// QuickSampleBytes 是简单哈希采样长度（头/中/尾各 64KB）。
	QuickSampleBytes = 64 * 1024
	// QuickVersion 是简单哈希版本前缀。
	QuickVersion = "haven-library-quick-v1"
	// ChallengeBlockBytes 是秒传块挑战的单块大小。
	ChallengeBlockBytes int64 = 1024 * 1024
	// ChallengeBlockCount 是每次挑战最多抽查的块数。
	ChallengeBlockCount = 4
)

// QuickPrefix 返回简单哈希的前缀字节（对齐旧 quickPrefix）。
func QuickPrefix(size int64) []byte {
	return []byte(QuickVersion + ":" + strconv.FormatInt(size, 10) + ":")
}

// FullHashBuffer 返回缓冲区完整 BLAKE3（hex）。
func FullHashBuffer(buf []byte) string {
	h := newBLAKE3()
	h.update(buf)
	sum := h.sum()
	return hex.EncodeToString(sum[:])
}

// FullHashFile 流式计算文件完整 BLAKE3（hex）。
func FullHashFile(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := newBLAKE3()
	buf := make([]byte, 256*1024)
	for {
		n, readErr := f.Read(buf)
		if n > 0 {
			h.update(buf[:n])
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return "", readErr
		}
	}
	sum := h.sum()
	return hex.EncodeToString(sum[:]), nil
}

// QuickHashBuffer 返回缓冲区简单哈希（大小 + 头/中/尾采样，BLAKE3）。
func QuickHashBuffer(buf []byte) string {
	h := newBLAKE3()
	size := int64(len(buf))
	h.update(QuickPrefix(size))
	if size <= QuickSampleBytes*3 {
		h.update(buf)
	} else {
		h.update(buf[0:QuickSampleBytes])
		middle := size/2 - QuickSampleBytes/2
		if middle < 0 {
			middle = 0
		}
		h.update(buf[middle : middle+QuickSampleBytes])
		h.update(buf[size-QuickSampleBytes : size])
	}
	sum := h.sum()
	return hex.EncodeToString(sum[:])
}

// QuickHashFile 返回文件简单哈希（大小 + 头/中/尾采样，BLAKE3）。
func QuickHashFile(filePath string) (string, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return "", err
	}
	size := info.Size()
	h := newBLAKE3()
	h.update(QuickPrefix(size))
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	if size <= QuickSampleBytes*3 {
		if size > 0 {
			buf := make([]byte, size)
			n, readErr := f.ReadAt(buf, 0)
			if readErr != nil && !errors.Is(readErr, io.EOF) {
				return "", readErr
			}
			if n > 0 {
				h.update(buf[:n])
			}
		}
	} else {
		offsets := []int64{
			0,
			size/2 - QuickSampleBytes/2,
			size - QuickSampleBytes,
		}
		for _, offset := range offsets {
			if offset < 0 {
				offset = 0
			}
			buf := make([]byte, QuickSampleBytes)
			n, readErr := f.ReadAt(buf, offset)
			if readErr != nil && !errors.Is(readErr, io.EOF) {
				return "", readErr
			}
			if n > 0 {
				h.update(buf[:n])
			}
		}
	}
	sum := h.sum()
	return hex.EncodeToString(sum[:]), nil
}

// BlockChallengeHash 计算挑战块响应：BLAKE3(block + nonce + index)。
func BlockChallengeHash(filePath string, index int, blockSize int64, nonce string) (string, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return "", err
	}
	offset := int64(index) * blockSize
	length := info.Size() - offset
	if length > blockSize {
		length = blockSize
	}
	if length <= 0 {
		return "", nil
	}
	buf := make([]byte, length)
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	n, readErr := f.ReadAt(buf, offset)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return "", readErr
	}
	if n <= 0 {
		return "", nil
	}
	h := newBLAKE3()
	h.update(buf)
	h.update([]byte(nonce))
	h.update([]byte(strconv.Itoa(index)))
	sum := h.sum()
	return hex.EncodeToString(sum[:]), nil
}

// BlockCount 返回挑战块总数（至少 1）。
func BlockCount(size int64) int {
	if size <= 0 {
		return 1
	}
	n := (size + ChallengeBlockBytes - 1) / ChallengeBlockBytes
	if n < 1 {
		return 1
	}
	return int(n)
}
