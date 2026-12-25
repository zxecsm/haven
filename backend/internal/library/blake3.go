package library

import (
	"encoding/binary"
	"math/bits"
)

// 纯 Go 实现的 BLAKE3（仅需默认哈希模式，32 字节输出）。
// 旧 Node 服务端用 hash-wasm 的 createBLAKE3()，这里保持逐字节一致的摘要算法，
// 避免引入额外依赖。

const (
	b3BlockLen       = 64
	b3ChunkLen       = 1024
	b3FlagChunkStart = 1 << 0
	b3FlagChunkEnd   = 1 << 1
	b3FlagParent     = 1 << 2
	b3FlagRoot       = 1 << 3
)

var b3IV = [8]uint32{
	0x6A09E667, 0xBB67AE85, 0x3C6EF372, 0xA54FF53A,
	0x510E527F, 0x9B05688C, 0x1F83D9AB, 0x5BE0CD19,
}

var b3MsgPermutation = [16]uint8{2, 6, 3, 10, 7, 0, 4, 13, 1, 11, 12, 5, 9, 14, 15, 8}

func b3G(state *[16]uint32, a, b, c, d int, mx, my uint32) {
	state[a] = state[a] + state[b] + mx
	state[d] = bits.RotateLeft32(state[d]^state[a], -16)
	state[c] = state[c] + state[d]
	state[b] = bits.RotateLeft32(state[b]^state[c], -12)
	state[a] = state[a] + state[b] + my
	state[d] = bits.RotateLeft32(state[d]^state[a], -8)
	state[c] = state[c] + state[d]
	state[b] = bits.RotateLeft32(state[b]^state[c], -7)
}

func b3Round(state *[16]uint32, m *[16]uint32) {
	b3G(state, 0, 4, 8, 12, m[0], m[1])
	b3G(state, 1, 5, 9, 13, m[2], m[3])
	b3G(state, 2, 6, 10, 14, m[4], m[5])
	b3G(state, 3, 7, 11, 15, m[6], m[7])
	b3G(state, 0, 5, 10, 15, m[8], m[9])
	b3G(state, 1, 6, 11, 12, m[10], m[11])
	b3G(state, 2, 7, 8, 13, m[12], m[13])
	b3G(state, 3, 4, 9, 14, m[14], m[15])
}

func b3Permute(m [16]uint32) [16]uint32 {
	var out [16]uint32
	for i, src := range b3MsgPermutation {
		out[i] = m[src]
	}
	return out
}

func b3Compress(cv [8]uint32, blockWords [16]uint32, counter uint64, blockLen uint32, flags uint32) [16]uint32 {
	state := [16]uint32{
		cv[0], cv[1], cv[2], cv[3], cv[4], cv[5], cv[6], cv[7],
		b3IV[0], b3IV[1], b3IV[2], b3IV[3],
		uint32(counter), uint32(counter >> 32), blockLen, flags,
	}
	msg := blockWords
	for round := 0; round < 7; round++ {
		b3Round(&state, &msg)
		if round < 6 {
			msg = b3Permute(msg)
		}
	}
	for i := 0; i < 8; i++ {
		state[i] ^= state[i+8]
		state[i+8] ^= cv[i]
	}
	return state
}

func b3WordsFromBytes(block []byte) [16]uint32 {
	var words [16]uint32
	for i := 0; i < 16; i++ {
		off := i * 4
		if off+4 <= len(block) {
			words[i] = binary.LittleEndian.Uint32(block[off : off+4])
		}
	}
	return words
}

type b3Output struct {
	inputCV    [8]uint32
	blockWords [16]uint32
	counter    uint64
	blockLen   uint32
	flags      uint32
}

func (o b3Output) chainingValue() [8]uint32 {
	out := b3Compress(o.inputCV, o.blockWords, o.counter, o.blockLen, o.flags)
	var cv [8]uint32
	copy(cv[:], out[:8])
	return cv
}

func (o b3Output) rootBytes() [32]byte {
	out := b3Compress(o.inputCV, o.blockWords, 0, o.blockLen, o.flags|b3FlagRoot)
	var digest [32]byte
	for i := 0; i < 8; i++ {
		binary.LittleEndian.PutUint32(digest[i*4:i*4+4], out[i])
	}
	return digest
}

func b3ChunkOutput(data []byte, chunkCounter uint64, flags uint32) b3Output {
	cv := b3IV
	if len(data) == 0 {
		return b3Output{
			inputCV:  cv,
			counter:  chunkCounter,
			blockLen: 0,
			flags:    flags | b3FlagChunkStart | b3FlagChunkEnd,
		}
	}
	numBlocks := (len(data) + b3BlockLen - 1) / b3BlockLen
	for i := 0; i < numBlocks-1; i++ {
		block := data[i*b3BlockLen : (i+1)*b3BlockLen]
		words := b3WordsFromBytes(block)
		blockFlags := flags
		if i == 0 {
			blockFlags |= b3FlagChunkStart
		}
		out := b3Compress(cv, words, chunkCounter, b3BlockLen, blockFlags)
		copy(cv[:], out[:8])
	}
	lastIdx := numBlocks - 1
	lastData := data[lastIdx*b3BlockLen:]
	var block [b3BlockLen]byte
	copy(block[:], lastData)
	words := b3WordsFromBytes(block[:])
	blockFlags := flags | b3FlagChunkEnd
	if lastIdx == 0 {
		blockFlags |= b3FlagChunkStart
	}
	return b3Output{
		inputCV:    cv,
		blockWords: words,
		counter:    chunkCounter,
		blockLen:   uint32(len(lastData)),
		flags:      blockFlags,
	}
}

func b3ParentOutput(left, right [8]uint32, flags uint32) b3Output {
	var words [16]uint32
	copy(words[:8], left[:])
	copy(words[8:], right[:])
	return b3Output{
		inputCV:    b3IV,
		blockWords: words,
		counter:    0,
		blockLen:   b3BlockLen,
		flags:      flags | b3FlagParent,
	}
}

type blake3Hasher struct {
	flags        uint32
	chunkBuf     [b3ChunkLen]byte
	chunkLen     int
	chunkCounter uint64
	cvStack      [54][8]uint32
	cvStackLen   int
}

func newBLAKE3() *blake3Hasher {
	return &blake3Hasher{}
}

func (h *blake3Hasher) addChunkCV(cv [8]uint32, totalChunks uint64) {
	for totalChunks&1 == 0 {
		h.cvStackLen--
		left := h.cvStack[h.cvStackLen]
		cv = b3ParentOutput(left, cv, h.flags).chainingValue()
		totalChunks >>= 1
	}
	h.cvStack[h.cvStackLen] = cv
	h.cvStackLen++
}

func (h *blake3Hasher) finalizeChunk() {
	out := b3ChunkOutput(h.chunkBuf[:h.chunkLen], h.chunkCounter, h.flags)
	cv := out.chainingValue()
	total := h.chunkCounter + 1
	h.addChunkCV(cv, total)
	h.chunkCounter++
	h.chunkLen = 0
}

func (h *blake3Hasher) update(p []byte) {
	for len(p) > 0 {
		if h.chunkLen == b3ChunkLen {
			h.finalizeChunk()
		}
		n := copy(h.chunkBuf[h.chunkLen:], p)
		h.chunkLen += n
		p = p[n:]
	}
}

func (h *blake3Hasher) sum() [32]byte {
	out := b3ChunkOutput(h.chunkBuf[:h.chunkLen], h.chunkCounter, h.flags)
	for i := h.cvStackLen - 1; i >= 0; i-- {
		out = b3ParentOutput(h.cvStack[i], out.chainingValue(), h.flags)
	}
	return out.rootBytes()
}
