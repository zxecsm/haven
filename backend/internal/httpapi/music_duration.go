package httpapi

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"os"
)

// musicParseDuration 根据文件内容解析常见音频格式的时长（秒）。
// 支持 WAV/FLAC/MP3/M4A/MP4/OGG(Vorbis·Opus·FLAC)/WebM/AAC(ADTS)。
// 解析失败返回 0，不阻断上传。
func musicParseDuration(path string) float64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() <= 0 {
		return 0
	}
	size := info.Size()
	offset := musicSkipID3(f, size)
	head := make([]byte, 16)
	n, _ := f.ReadAt(head, offset)
	head = head[:n]
	if len(head) >= 12 && string(head[0:4]) == "RIFF" && string(head[8:12]) == "WAVE" {
		return musicParseWAVDuration(path)
	}
	if len(head) >= 4 && string(head[0:4]) == "fLaC" {
		return musicParseFLACDurationAt(f, offset)
	}
	if len(head) >= 4 && string(head[0:4]) == "OggS" {
		return musicParseOggDuration(f, size, offset)
	}
	if len(head) >= 12 && musicLooksLikeMP4(head) {
		return musicParseMP4Duration(f, size)
	}
	if len(head) >= 4 && head[0] == 0x1A && head[1] == 0x45 && head[2] == 0xDF && head[3] == 0xA3 {
		return musicParseWebMDuration(f, size)
	}
	if d := musicParseMP3Duration(f, size, offset); d > 0 {
		return d
	}
	if len(head) >= 7 && musicIsADTSHeader(head) {
		if d := musicParseADTSDuration(f, size, offset); d > 0 {
			return d
		}
	}
	return 0
}

// musicSkipID3 返回跳过开头一个或多个 ID3v2 标签后的偏移。
func musicSkipID3(f *os.File, size int64) int64 {
	pos := int64(0)
	var hdr [10]byte
	for pos+10 <= size {
		if _, err := f.ReadAt(hdr[:], pos); err != nil {
			break
		}
		if hdr[0] != 'I' || hdr[1] != 'D' || hdr[2] != '3' {
			break
		}
		if hdr[6]&0x80 != 0 || hdr[7]&0x80 != 0 || hdr[8]&0x80 != 0 || hdr[9]&0x80 != 0 {
			break
		}
		tagSize := int64(hdr[6]&0x7f)<<21 | int64(hdr[7]&0x7f)<<14 | int64(hdr[8]&0x7f)<<7 | int64(hdr[9]&0x7f)
		pos += 10 + tagSize
		if hdr[5]&0x10 != 0 {
			pos += 10
		}
		if pos > size {
			return size
		}
	}
	return pos
}

func musicParseFLACDurationAt(f *os.File, offset int64) float64 {
	var header [4]byte
	if _, err := f.ReadAt(header[:], offset); err != nil || string(header[:]) != "fLaC" {
		return 0
	}
	var blockHeader [4]byte
	if _, err := f.ReadAt(blockHeader[:], offset+4); err != nil {
		return 0
	}
	blockType := blockHeader[0] & 0x7f
	length := int(blockHeader[1])<<16 | int(blockHeader[2])<<8 | int(blockHeader[3])
	if blockType != 0 || length < 18 || length > 1<<20 {
		return 0
	}
	data := make([]byte, length)
	if _, err := f.ReadAt(data, offset+8); err != nil {
		return 0
	}
	sampleRate := uint32(data[10])<<12 | uint32(data[11])<<4 | uint32(data[12])>>4
	totalSamples := uint64(data[13]&0x0f)<<32 | uint64(data[14])<<24 | uint64(data[15])<<16 | uint64(data[16])<<8 | uint64(data[17])
	if sampleRate == 0 || totalSamples == 0 {
		return 0
	}
	return float64(totalSamples) / float64(sampleRate)
}

func musicLooksLikeMP4(head []byte) bool {
	if len(head) < 8 {
		return false
	}
	// 顶层 box 的 4 字节类型；常见起始 box 为 ftyp，部分文件以 free/wide/moov/mdat 开头。
	switch string(head[4:8]) {
	case "ftyp", "free", "wide", "skip", "moov", "mdat":
		return true
	}
	return false
}

type mp3FrameHeader struct {
	version    int
	layer      int
	bitrate    int
	sampleRate int
	channels   int
	samples    int
	frameLen   int
}

var mp3Bitrates = map[int][3][16]int{
	1: {
		{0, 32, 64, 96, 128, 160, 192, 224, 256, 288, 320, 352, 384, 416, 448, 0}, // Layer I
		{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384, 0},    // Layer II
		{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0},     // Layer III
	},
	2: {
		{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256, 0},
		{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0},
		{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0},
	},
}

func musicParseMP3Header(b []byte) (mp3FrameHeader, bool) {
	var h mp3FrameHeader
	if len(b) < 4 || b[0] != 0xFF || b[1]&0xE0 != 0xE0 {
		return h, false
	}
	versionBits := (b[1] >> 3) & 0x03
	var versionKey int
	switch versionBits {
	case 3:
		h.version = 1
		versionKey = 1
	case 2:
		h.version = 2
		versionKey = 2
	case 0:
		h.version = 25
		versionKey = 2
	default:
		return h, false
	}
	layerBits := (b[1] >> 1) & 0x03
	if layerBits == 0 {
		return h, false
	}
	h.layer = 4 - int(layerBits)
	bitrateIdx := int(b[2] >> 4)
	if bitrateIdx == 0 || bitrateIdx == 15 {
		return h, false
	}
	srIdx := int((b[2] >> 2) & 0x03)
	if srIdx == 3 {
		return h, false
	}
	bitrate := mp3Bitrates[versionKey][h.layer-1][bitrateIdx]
	if bitrate <= 0 {
		return h, false
	}
	h.bitrate = bitrate * 1000
	baseSR := []int{44100, 48000, 32000}[srIdx]
	switch h.version {
	case 2:
		baseSR /= 2
	case 25:
		baseSR /= 4
	}
	h.sampleRate = baseSR
	padding := int((b[2] >> 1) & 1)
	switch h.layer {
	case 1:
		h.samples = 384
		h.frameLen = (12*h.bitrate/h.sampleRate + padding) * 4
	case 2:
		h.samples = 1152
		h.frameLen = 144*h.bitrate/h.sampleRate + padding
	case 3:
		if h.version == 1 {
			h.samples = 1152
			h.frameLen = 144*h.bitrate/h.sampleRate + padding
		} else {
			h.samples = 576
			h.frameLen = 72*h.bitrate/h.sampleRate + padding
		}
	}
	if h.frameLen < 4 || h.sampleRate <= 0 {
		return h, false
	}
	channelMode := (b[3] >> 6) & 0x03
	if channelMode == 3 {
		h.channels = 1
	} else {
		h.channels = 2
	}
	return h, true
}

func musicParseMP3Duration(f *os.File, size, offset int64) float64 {
	// 在 ID3 标签后定位第一个有效帧（容忍少量垃圾字节）。
	start := offset
	var hdrBuf [4]byte
	found := false
	limit := offset + 64*1024
	if limit > size {
		limit = size
	}
	for pos := offset; pos+4 <= limit; pos++ {
		if _, err := f.ReadAt(hdrBuf[:], pos); err != nil {
			break
		}
		if _, ok := musicParseMP3Header(hdrBuf[:]); ok {
			start = pos
			found = true
			break
		}
	}
	if !found {
		return 0
	}
	if _, err := f.ReadAt(hdrBuf[:], start); err != nil {
		return 0
	}
	hdr, ok := musicParseMP3Header(hdrBuf[:])
	if !ok {
		return 0
	}

	// Xing / Info / VBRI 头（VBR 时长）。
	sideInfo := 32
	if hdr.version != 1 {
		sideInfo = 17
	}
	if hdr.channels == 1 {
		if hdr.version == 1 {
			sideInfo = 17
		} else {
			sideInfo = 9
		}
	}
	xingOffset := int64(4 + sideInfo)
	probe := make([]byte, 64)
	if n, _ := f.ReadAt(probe, start+xingOffset); n >= 8 {
		tag := string(probe[0:4])
		if tag == "Xing" || tag == "Info" {
			flags := binary.BigEndian.Uint32(probe[4:8])
			if flags&0x01 != 0 && n >= 12 {
				frames := binary.BigEndian.Uint32(probe[8:12])
				if frames > 0 && hdr.samples > 0 && hdr.sampleRate > 0 {
					return float64(uint64(frames)*uint64(hdr.samples)) / float64(hdr.sampleRate)
				}
			}
		}
	}
	vbriOffset := int64(4 + 32)
	if n, _ := f.ReadAt(probe, start+vbriOffset); n >= 18 && string(probe[0:4]) == "VBRI" {
		frames := binary.BigEndian.Uint32(probe[14:18])
		if frames > 0 && hdr.samples > 0 && hdr.sampleRate > 0 {
			return float64(uint64(frames)*uint64(hdr.samples)) / float64(hdr.sampleRate)
		}
	}

	// 逐帧扫描，兼容 CBR 与无 Xing 头的 VBR。
	reader := bufio.NewReaderSize(io.NewSectionReader(f, start, size-start), 64*1024)
	var totalSamples uint64
	sampleRate := hdr.sampleRate
	var frameBuf [4]byte
	for {
		if _, err := io.ReadFull(reader, frameBuf[:]); err != nil {
			break
		}
		frame, ok := musicParseMP3Header(frameBuf[:])
		if !ok || frame.frameLen < 4 {
			break
		}
		if _, err := io.CopyN(io.Discard, reader, int64(frame.frameLen-4)); err != nil {
			break
		}
		totalSamples += uint64(frame.samples)
		sampleRate = frame.sampleRate
	}
	if totalSamples == 0 || sampleRate <= 0 {
		return 0
	}
	return float64(totalSamples) / float64(sampleRate)
}

func musicParseMP4Duration(f *os.File, size int64) float64 {
	for pos := int64(0); pos+8 <= size; {
		var hdr [16]byte
		if _, err := f.ReadAt(hdr[:8], pos); err != nil {
			break
		}
		atomSize := int64(binary.BigEndian.Uint32(hdr[0:4]))
		typ := string(hdr[4:8])
		headerLen := int64(8)
		if atomSize == 1 {
			if _, err := f.ReadAt(hdr[8:16], pos+8); err != nil {
				break
			}
			atomSize = int64(binary.BigEndian.Uint64(hdr[8:16]))
			headerLen = 16
		} else if atomSize == 0 {
			atomSize = size - pos
		}
		if atomSize < headerLen || pos+atomSize > size {
			// 部分文件 size 字段异常时按文件尾处理 moov。
			if typ == "moov" {
				atomSize = size - pos
			} else {
				break
			}
		}
		if typ == "moov" {
			return musicParseMP4Moov(f, pos+headerLen, pos+atomSize)
		}
		pos += atomSize
	}
	return 0
}

func musicParseMP4Moov(f *os.File, start, end int64) float64 {
	for pos := start; pos+8 <= end; {
		var hdr [8]byte
		if _, err := f.ReadAt(hdr[:], pos); err != nil {
			break
		}
		atomSize := int64(binary.BigEndian.Uint32(hdr[0:4]))
		typ := string(hdr[4:8])
		headerLen := int64(8)
		if atomSize == 1 {
			var ext [8]byte
			if _, err := f.ReadAt(ext[:], pos+8); err != nil {
				break
			}
			atomSize = int64(binary.BigEndian.Uint64(ext[:]))
			headerLen = 16
		} else if atomSize == 0 {
			atomSize = end - pos
		}
		if atomSize < headerLen || pos+atomSize > end {
			break
		}
		if typ == "mvhd" {
			payload := make([]byte, 32)
			n, _ := f.ReadAt(payload, pos+headerLen)
			payload = payload[:n]
			if len(payload) < 20 {
				return 0
			}
			version := payload[0]
			var timescale uint32
			var duration uint64
			if version == 1 {
				if len(payload) < 32 {
					return 0
				}
				timescale = binary.BigEndian.Uint32(payload[20:24])
				duration = binary.BigEndian.Uint64(payload[24:32])
			} else {
				timescale = binary.BigEndian.Uint32(payload[12:16])
				d := binary.BigEndian.Uint32(payload[16:20])
				if d == math.MaxUint32 {
					return 0
				}
				duration = uint64(d)
			}
			if timescale == 0 || duration == 0 || duration == math.MaxUint64 {
				return 0
			}
			return float64(duration) / float64(timescale)
		}
		pos += atomSize
	}
	return 0
}

type oggPageInfo struct {
	granule    int64
	serial     uint32
	headerType byte
	payloadPos int64
	payloadLen int64
	next       int64
}

func musicReadOggPageInfo(f *os.File, pos, size int64) (oggPageInfo, bool) {
	var info oggPageInfo
	var hdr [27]byte
	if pos < 0 || pos+27 > size {
		return info, false
	}
	if _, err := f.ReadAt(hdr[:], pos); err != nil {
		return info, false
	}
	if string(hdr[0:4]) != "OggS" || hdr[4] != 0 {
		return info, false
	}
	info.headerType = hdr[5]
	info.granule = int64(binary.LittleEndian.Uint64(hdr[6:14]))
	info.serial = binary.LittleEndian.Uint32(hdr[14:18])
	segCount := int(hdr[26])
	if segCount == 0 || pos+27+int64(segCount) > size {
		return info, false
	}
	segTable := make([]byte, segCount)
	if _, err := f.ReadAt(segTable, pos+27); err != nil {
		return info, false
	}
	var payloadLen int64
	for _, v := range segTable {
		payloadLen += int64(v)
	}
	payloadPos := pos + 27 + int64(segCount)
	next := payloadPos + payloadLen
	if next > size {
		return info, false
	}
	info.payloadPos = payloadPos
	info.payloadLen = payloadLen
	info.next = next
	return info, true
}

func musicFindLastOggGranule(f *os.File, size int64, serial uint32) (int64, bool) {
	pattern := []byte("OggS")
	const chunkSize = 64 * 1024
	end := size
	for end > 0 {
		start := end - chunkSize
		if start < 0 {
			start = 0
		}
		readStart := start - 3
		if readStart < 0 {
			readStart = 0
		}
		buf := make([]byte, end-readStart)
		if _, err := f.ReadAt(buf, readStart); err != nil && len(buf) == 0 {
			break
		}
		searchEnd := len(buf)
		for {
			idx := bytes.LastIndex(buf[:searchEnd], pattern)
			if idx < 0 {
				break
			}
			pos := readStart + int64(idx)
			if info, ok := musicReadOggPageInfo(f, pos, size); ok {
				if serial == 0 || info.serial == serial {
					if info.granule >= 0 {
						return info.granule, true
					}
				}
			}
			if idx == 0 {
				break
			}
			searchEnd = idx
		}
		if start == 0 {
			break
		}
		end = start
	}
	return 0, false
}

func musicParseOggDuration(f *os.File, size, offset int64) float64 {
	first, ok := musicReadOggPageInfo(f, offset, size)
	if !ok {
		return 0
	}
	payload := make([]byte, first.payloadLen)
	if int64(len(payload)) > 1<<20 {
		return 0
	}
	if _, err := f.ReadAt(payload, first.payloadPos); err != nil {
		return 0
	}
	sampleRate := 0
	preSkip := uint64(0)
	opus := false
	directDuration := float64(0)
	switch {
	case len(payload) >= 16 && string(payload[0:7]) == "\x01vorbis":
		sampleRate = int(binary.LittleEndian.Uint32(payload[12:16]))
	case len(payload) >= 12 && string(payload[0:8]) == "OpusHead":
		opus = true
		sampleRate = 48000
		preSkip = uint64(binary.LittleEndian.Uint16(payload[10:12]))
	case len(payload) >= 51 && string(payload[0:5]) == "\x7fFLAC":
		// Ogg FLAC 映射：首个包内嵌 STREAMINFO。
		data := payload[17:]
		if len(data) >= 18 {
			sr := uint32(data[10])<<12 | uint32(data[11])<<4 | uint32(data[12])>>4
			total := uint64(data[13]&0x0f)<<32 | uint64(data[14])<<24 | uint64(data[15])<<16 | uint64(data[16])<<8 | uint64(data[17])
			if sr > 0 && total > 0 {
				directDuration = float64(total) / float64(sr)
			}
		}
	}
	if directDuration > 0 {
		return directDuration
	}
	if sampleRate <= 0 {
		return 0
	}
	lastGranule, ok := musicFindLastOggGranule(f, size, first.serial)
	if !ok || lastGranule <= 0 {
		return 0
	}
	if opus {
		g := uint64(lastGranule)
		if g <= preSkip {
			return 0
		}
		return float64(g-preSkip) / 48000
	}
	return float64(lastGranule) / float64(sampleRate)
}

type ebmlElement struct {
	id       uint32
	dataPos  int64
	dataSize int64
	next     int64
	unknown  bool
}

func musicReadEBMLHeader(f *os.File, pos, limit int64) (ebmlElement, bool) {
	var el ebmlElement
	if pos < 0 || pos >= limit {
		return el, false
	}
	buf := make([]byte, 12)
	n, _ := f.ReadAt(buf, pos)
	if n < 2 {
		return el, false
	}
	buf = buf[:n]
	// 元素 ID
	first := buf[0]
	idLen := 0
	switch {
	case first&0x80 != 0:
		idLen = 1
	case first&0x40 != 0:
		idLen = 2
	case first&0x20 != 0:
		idLen = 3
	case first&0x10 != 0:
		idLen = 4
	default:
		return el, false
	}
	if n < idLen+1 {
		return el, false
	}
	var id uint32
	for i := 0; i < idLen; i++ {
		id = id<<8 | uint32(buf[i])
	}
	el.id = id
	// 元素大小 vint
	sizeFirst := buf[idLen]
	marker := byte(0x80)
	sizeLen := 1
	for sizeLen <= 8 && sizeFirst&marker == 0 {
		marker >>= 1
		sizeLen++
	}
	if sizeLen > 8 || n < idLen+sizeLen {
		return el, false
	}
	var dataSize uint64
	dataSize = uint64(sizeFirst & (marker - 1))
	allOnes := dataSize == uint64(marker-1)
	for i := 1; i < sizeLen; i++ {
		b := buf[idLen+i]
		dataSize = dataSize<<8 | uint64(b)
		allOnes = allOnes && b == 0xFF
	}
	el.dataPos = pos + int64(idLen+sizeLen)
	if el.dataPos > limit {
		return el, false
	}
	if allOnes {
		el.unknown = true
		el.dataSize = limit - el.dataPos
		el.next = limit
	} else {
		if dataSize > uint64(limit-el.dataPos) {
			return el, false
		}
		el.dataSize = int64(dataSize)
		el.next = el.dataPos + el.dataSize
	}
	return el, true
}

func musicParseWebMDuration(f *os.File, size int64) float64 {
	segmentStart, segmentEnd := int64(-1), int64(0)
	for pos := int64(0); pos < size; {
		el, ok := musicReadEBMLHeader(f, pos, size)
		if !ok {
			break
		}
		if el.id == 0x18538067 {
			segmentStart, segmentEnd = el.dataPos, el.next
			break
		}
		if el.next <= pos {
			break
		}
		pos = el.next
	}
	if segmentStart < 0 {
		return 0
	}
	for pos := segmentStart; pos < segmentEnd; {
		el, ok := musicReadEBMLHeader(f, pos, segmentEnd)
		if !ok {
			break
		}
		if el.id == 0x1549A966 {
			return musicParseWebMInfo(f, el.dataPos, el.dataPos+el.dataSize)
		}
		if el.next <= pos {
			break
		}
		pos = el.next
	}
	return 0
}

func musicParseWebMInfo(f *os.File, start, end int64) float64 {
	timecodeScale := uint64(1000000)
	duration := float64(0)
	haveDuration := false
	for pos := start; pos < end; {
		el, ok := musicReadEBMLHeader(f, pos, end)
		if !ok {
			break
		}
		switch el.id {
		case 0x2AD7B1: // TimecodeScale
			if el.dataSize > 0 && el.dataSize <= 8 {
				buf := make([]byte, el.dataSize)
				if _, err := f.ReadAt(buf, el.dataPos); err == nil {
					var v uint64
					for _, b := range buf {
						v = v<<8 | uint64(b)
					}
					if v > 0 {
						timecodeScale = v
					}
				}
			}
		case 0x4489: // Duration
			if el.dataSize == 4 {
				var buf [4]byte
				if _, err := f.ReadAt(buf[:], el.dataPos); err == nil {
					duration = float64(math.Float32frombits(binary.BigEndian.Uint32(buf[:])))
					haveDuration = true
				}
			} else if el.dataSize == 8 {
				var buf [8]byte
				if _, err := f.ReadAt(buf[:], el.dataPos); err == nil {
					duration = math.Float64frombits(binary.BigEndian.Uint64(buf[:]))
					haveDuration = true
				}
			}
		}
		if el.next <= pos {
			break
		}
		pos = el.next
	}
	if !haveDuration || duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return 0
	}
	return duration * float64(timecodeScale) / 1e9
}

func musicIsADTSHeader(b []byte) bool {
	if len(b) < 7 {
		return false
	}
	if b[0] != 0xFF || b[1]&0xF6 != 0xF0 {
		return false
	}
	sfIdx := (b[2] >> 2) & 0x0F
	if sfIdx > 12 {
		return false
	}
	frameLen := int(b[3]&0x03)<<11 | int(b[4])<<3 | int(b[5]>>5)
	return frameLen >= 7
}

func musicParseADTSDuration(f *os.File, size, offset int64) float64 {
	reader := bufio.NewReaderSize(io.NewSectionReader(f, offset, size-offset), 64*1024)
	sampleRates := []int{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}
	var totalSamples uint64
	sampleRate := 0
	var hdr [7]byte
	for {
		if _, err := io.ReadFull(reader, hdr[:]); err != nil {
			break
		}
		if !musicIsADTSHeader(hdr[:]) {
			break
		}
		sfIdx := int((hdr[2] >> 2) & 0x0F)
		rate := sampleRates[sfIdx]
		frameLen := int(hdr[3]&0x03)<<11 | int(hdr[4])<<3 | int(hdr[5]>>5)
		if frameLen < 7 {
			break
		}
		if _, err := io.CopyN(io.Discard, reader, int64(frameLen-7)); err != nil {
			break
		}
		blocks := int(hdr[6]&0x03) + 1
		totalSamples += uint64(1024 * blocks)
		sampleRate = rate
	}
	if totalSamples == 0 || sampleRate <= 0 {
		return 0
	}
	return float64(totalSamples) / float64(sampleRate)
}
