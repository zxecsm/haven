package httpapi

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/bits"
	"os"
	"path/filepath"
	"sync"
)

// 纯 Go 的 BLAKE3 增量实现，与 internal/library 的完整摘要逐字节一致；
// 额外支持把内部状态序列化到 <uploadId>.hash，供服务重启后断点续传恢复。

const (
	uploadB3BlockLen       = 64
	uploadB3ChunkLen       = 1024
	uploadB3FlagChunkStart = 1 << 0
	uploadB3FlagChunkEnd   = 1 << 1
	uploadB3FlagParent     = 1 << 2
	uploadB3FlagRoot       = 1 << 3
)

var uploadB3IV = [8]uint32{
	0x6A09E667, 0xBB67AE85, 0x3C6EF372, 0xA54FF53A,
	0x510E527F, 0x9B05688C, 0x1F83D9AB, 0x5BE0CD19,
}

var uploadB3MsgPermutation = [16]uint8{2, 6, 3, 10, 7, 0, 4, 13, 1, 11, 12, 5, 9, 14, 15, 8}

func uploadB3G(state *[16]uint32, a, b, c, d int, mx, my uint32) {
	state[a] = state[a] + state[b] + mx
	state[d] = bits.RotateLeft32(state[d]^state[a], -16)
	state[c] = state[c] + state[d]
	state[b] = bits.RotateLeft32(state[b]^state[c], -12)
	state[a] = state[a] + state[b] + my
	state[d] = bits.RotateLeft32(state[d]^state[a], -8)
	state[c] = state[c] + state[d]
	state[b] = bits.RotateLeft32(state[b]^state[c], -7)
}

func uploadB3Round(state *[16]uint32, m *[16]uint32) {
	uploadB3G(state, 0, 4, 8, 12, m[0], m[1])
	uploadB3G(state, 1, 5, 9, 13, m[2], m[3])
	uploadB3G(state, 2, 6, 10, 14, m[4], m[5])
	uploadB3G(state, 3, 7, 11, 15, m[6], m[7])
	uploadB3G(state, 0, 5, 10, 15, m[8], m[9])
	uploadB3G(state, 1, 6, 11, 12, m[10], m[11])
	uploadB3G(state, 2, 7, 8, 13, m[12], m[13])
	uploadB3G(state, 3, 4, 9, 14, m[14], m[15])
}

func uploadB3Permute(m [16]uint32) [16]uint32 {
	var out [16]uint32
	for i, src := range uploadB3MsgPermutation {
		out[i] = m[src]
	}
	return out
}

func uploadB3Compress(cv [8]uint32, blockWords [16]uint32, counter uint64, blockLen uint32, flags uint32) [16]uint32 {
	state := [16]uint32{
		cv[0], cv[1], cv[2], cv[3], cv[4], cv[5], cv[6], cv[7],
		uploadB3IV[0], uploadB3IV[1], uploadB3IV[2], uploadB3IV[3],
		uint32(counter), uint32(counter >> 32), blockLen, flags,
	}
	msg := blockWords
	for round := 0; round < 7; round++ {
		uploadB3Round(&state, &msg)
		if round < 6 {
			msg = uploadB3Permute(msg)
		}
	}
	for i := 0; i < 8; i++ {
		state[i] ^= state[i+8]
		state[i+8] ^= cv[i]
	}
	return state
}

func uploadB3WordsFromBytes(block []byte) [16]uint32 {
	var words [16]uint32
	for i := 0; i < 16; i++ {
		off := i * 4
		if off+4 <= len(block) {
			words[i] = binary.LittleEndian.Uint32(block[off : off+4])
		}
	}
	return words
}

type uploadB3Output struct {
	inputCV    [8]uint32
	blockWords [16]uint32
	counter    uint64
	blockLen   uint32
	flags      uint32
}

func (o uploadB3Output) chainingValue() [8]uint32 {
	out := uploadB3Compress(o.inputCV, o.blockWords, o.counter, o.blockLen, o.flags)
	var cv [8]uint32
	copy(cv[:], out[:8])
	return cv
}

func (o uploadB3Output) rootBytes() [32]byte {
	out := uploadB3Compress(o.inputCV, o.blockWords, 0, o.blockLen, o.flags|uploadB3FlagRoot)
	var digest [32]byte
	for i := 0; i < 8; i++ {
		binary.LittleEndian.PutUint32(digest[i*4:i*4+4], out[i])
	}
	return digest
}

func uploadB3ChunkOutput(data []byte, chunkCounter uint64, flags uint32) uploadB3Output {
	cv := uploadB3IV
	if len(data) == 0 {
		return uploadB3Output{
			inputCV:  cv,
			counter:  chunkCounter,
			blockLen: 0,
			flags:    flags | uploadB3FlagChunkStart | uploadB3FlagChunkEnd,
		}
	}
	numBlocks := (len(data) + uploadB3BlockLen - 1) / uploadB3BlockLen
	for i := 0; i < numBlocks-1; i++ {
		block := data[i*uploadB3BlockLen : (i+1)*uploadB3BlockLen]
		words := uploadB3WordsFromBytes(block)
		blockFlags := flags
		if i == 0 {
			blockFlags |= uploadB3FlagChunkStart
		}
		out := uploadB3Compress(cv, words, chunkCounter, uploadB3BlockLen, blockFlags)
		copy(cv[:], out[:8])
	}
	lastIdx := numBlocks - 1
	lastData := data[lastIdx*uploadB3BlockLen:]
	var block [uploadB3BlockLen]byte
	copy(block[:], lastData)
	words := uploadB3WordsFromBytes(block[:])
	blockFlags := flags | uploadB3FlagChunkEnd
	if lastIdx == 0 {
		blockFlags |= uploadB3FlagChunkStart
	}
	return uploadB3Output{
		inputCV:    cv,
		blockWords: words,
		counter:    chunkCounter,
		blockLen:   uint32(len(lastData)),
		flags:      blockFlags,
	}
}

func uploadB3ParentOutput(left, right [8]uint32, flags uint32) uploadB3Output {
	var words [16]uint32
	copy(words[:8], left[:])
	copy(words[8:], right[:])
	return uploadB3Output{
		inputCV:    uploadB3IV,
		blockWords: words,
		counter:    0,
		blockLen:   uploadB3BlockLen,
		flags:      flags | uploadB3FlagParent,
	}
}

type uploadB3Hasher struct {
	flags        uint32
	chunkBuf     [uploadB3ChunkLen]byte
	chunkLen     int
	chunkCounter uint64
	cvStack      [54][8]uint32
	cvStackLen   int
}

func uploadNewB3() *uploadB3Hasher {
	return &uploadB3Hasher{}
}

func (h *uploadB3Hasher) addChunkCV(cv [8]uint32, totalChunks uint64) {
	for totalChunks&1 == 0 {
		h.cvStackLen--
		left := h.cvStack[h.cvStackLen]
		cv = uploadB3ParentOutput(left, cv, h.flags).chainingValue()
		totalChunks >>= 1
	}
	h.cvStack[h.cvStackLen] = cv
	h.cvStackLen++
}

func (h *uploadB3Hasher) finalizeChunk() {
	out := uploadB3ChunkOutput(h.chunkBuf[:h.chunkLen], h.chunkCounter, h.flags)
	cv := out.chainingValue()
	total := h.chunkCounter + 1
	h.addChunkCV(cv, total)
	h.chunkCounter++
	h.chunkLen = 0
}

func (h *uploadB3Hasher) update(p []byte) {
	for len(p) > 0 {
		if h.chunkLen == uploadB3ChunkLen {
			h.finalizeChunk()
		}
		n := copy(h.chunkBuf[h.chunkLen:], p)
		h.chunkLen += n
		p = p[n:]
	}
}

func (h *uploadB3Hasher) sum() [32]byte {
	out := uploadB3ChunkOutput(h.chunkBuf[:h.chunkLen], h.chunkCounter, h.flags)
	for i := h.cvStackLen - 1; i >= 0; i-- {
		out = uploadB3ParentOutput(h.cvStack[i], out.chainingValue(), h.flags)
	}
	return out.rootBytes()
}

func (h *uploadB3Hasher) digestHex() string {
	sum := h.sum()
	return hex.EncodeToString(sum[:])
}

func (h *uploadB3Hasher) marshalState() []byte {
	buf := make([]byte, 0, 20+h.cvStackLen*32+h.chunkLen)
	var tmp [8]byte
	binary.LittleEndian.PutUint32(tmp[:4], h.flags)
	buf = append(buf, tmp[:4]...)
	binary.LittleEndian.PutUint32(tmp[:4], uint32(h.chunkLen))
	buf = append(buf, tmp[:4]...)
	binary.LittleEndian.PutUint64(tmp[:], h.chunkCounter)
	buf = append(buf, tmp[:]...)
	binary.LittleEndian.PutUint32(tmp[:4], uint32(h.cvStackLen))
	buf = append(buf, tmp[:4]...)
	for i := 0; i < h.cvStackLen; i++ {
		for j := 0; j < 8; j++ {
			binary.LittleEndian.PutUint32(tmp[:4], h.cvStack[i][j])
			buf = append(buf, tmp[:4]...)
		}
	}
	buf = append(buf, h.chunkBuf[:h.chunkLen]...)
	return buf
}

func uploadUnmarshalB3State(data []byte) (*uploadB3Hasher, error) {
	if len(data) < 20 {
		return nil, errors.New("invalid blake3 state")
	}
	h := uploadNewB3()
	h.flags = binary.LittleEndian.Uint32(data[0:4])
	h.chunkLen = int(binary.LittleEndian.Uint32(data[4:8]))
	h.chunkCounter = binary.LittleEndian.Uint64(data[8:16])
	h.cvStackLen = int(binary.LittleEndian.Uint32(data[16:20]))
	if h.chunkLen < 0 || h.chunkLen > uploadB3ChunkLen || h.cvStackLen < 0 || h.cvStackLen > len(h.cvStack) {
		return nil, errors.New("invalid blake3 state sizes")
	}
	offset := 20
	expected := offset + h.cvStackLen*32 + h.chunkLen
	if len(data) != expected {
		return nil, errors.New("invalid blake3 state length")
	}
	for i := 0; i < h.cvStackLen; i++ {
		for j := 0; j < 8; j++ {
			h.cvStack[i][j] = binary.LittleEndian.Uint32(data[offset : offset+4])
			offset += 4
		}
	}
	copy(h.chunkBuf[:h.chunkLen], data[offset:])
	return h, nil
}

type uploadHashSession struct {
	hasher *uploadB3Hasher
	offset int64
	// trusted 表示哈希从未落盘的当前进程 0 偏移状态连续算到当前，无需完成时整文件复验。
	// 从 .hash 文件恢复的会话保持 false。
	trusted bool
}

type uploadHashStateFile struct {
	Offset *int64 `json:"offset"`
	State  string `json:"state"`
}

var (
	uploadHashCacheMu sync.Mutex
	uploadHashCache   = map[string]*uploadHashSession{}
)

func uploadHashCacheGet(key string) *uploadHashSession {
	uploadHashCacheMu.Lock()
	defer uploadHashCacheMu.Unlock()
	return uploadHashCache[key]
}

func uploadHashCacheSet(key string, session *uploadHashSession) {
	uploadHashCacheMu.Lock()
	uploadHashCache[key] = session
	uploadHashCacheMu.Unlock()
}

func uploadHashCacheDelete(key string) {
	uploadHashCacheMu.Lock()
	delete(uploadHashCache, key)
	uploadHashCacheMu.Unlock()
}

func uploadClearHashCache() {
	uploadHashCacheMu.Lock()
	uploadHashCache = map[string]*uploadHashSession{}
	uploadHashCacheMu.Unlock()
}

func (s *serverState) uploadHashStatePath(userID, uploadID string) (string, error) {
	dir, err := s.uploadUserDir(userID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, uploadID+".hash"), nil
}

func (s *serverState) uploadSaveHashState(userID, uploadID string, session *uploadHashSession) error {
	target, err := s.uploadHashStatePath(userID, uploadID)
	if err != nil {
		return err
	}
	payload := uploadHashStateFile{
		Offset: &session.offset,
		State:  base64.StdEncoding.EncodeToString(session.hasher.marshalState()),
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	temp := target + ".tmp"
	if err := os.WriteFile(temp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(temp, target); err != nil {
		// Windows 上目标已存在时 rename 可能失败，移除后重试。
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

func (s *serverState) uploadLoadHashState(userID, uploadID string) *uploadHashSession {
	target, err := s.uploadHashStatePath(userID, uploadID)
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		return nil
	}
	var parsed uploadHashStateFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	if parsed.Offset == nil || parsed.State == "" {
		return nil
	}
	stateBytes, err := base64.StdEncoding.DecodeString(parsed.State)
	if err != nil {
		return nil
	}
	hasher, err := uploadUnmarshalB3State(stateBytes)
	if err != nil {
		return nil
	}
	return &uploadHashSession{hasher: hasher, offset: *parsed.Offset, trusted: false}
}

func uploadEnsureHashSession(s *serverState, userID, uploadID, partPath string) (*uploadHashSession, error) {
	key := userID + ":" + uploadID
	session := uploadHashCacheGet(key)
	if session == nil {
		session = s.uploadLoadHashState(userID, uploadID)
	}
	if session == nil {
		session = &uploadHashSession{hasher: uploadNewB3(), offset: 0, trusted: true}
	}
	current := uploadSizeOf(partPath)
	if session.offset > current {
		session = &uploadHashSession{hasher: uploadNewB3(), offset: 0, trusted: true}
	}
	if session.offset < current {
		f, err := os.Open(partPath)
		if err != nil {
			return nil, err
		}
		if _, err := f.Seek(session.offset, io.SeekStart); err != nil {
			_ = f.Close()
			return nil, err
		}
		buf := make([]byte, 256*1024)
		for {
			n, readErr := f.Read(buf)
			if n > 0 {
				session.hasher.update(buf[:n])
			}
			if readErr != nil {
				if errors.Is(readErr, io.EOF) {
					break
				}
				_ = f.Close()
				return nil, readErr
			}
		}
		_ = f.Close()
		session.offset = current
	}
	uploadHashCacheSet(key, session)
	return session, nil
}
