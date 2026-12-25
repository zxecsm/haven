package httpapi

import (
	"encoding/binary"
	"io"
	"os"
	"strings"

	"github.com/dhowden/tag"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/imageutil"
)

type musicAudioMeta struct {
	Title    string
	Artist   string
	Album    string
	Lyrics   string
	Duration float64
	Picture  *musicCoverPicture
}

type musicCoverPicture struct {
	Ext      string
	MimeType string
	Data     []byte
}

var musicAudioExt = map[string]bool{
	"mp3": true, "flac": true, "wav": true, "ogg": true,
	"m4a": true, "aac": true, "opus": true, "webm": true,
}

var musicAudioMimeExt = map[string]string{
	"audio/mpeg":   "mp3",
	"audio/mp3":    "mp3",
	"audio/flac":   "flac",
	"audio/x-flac": "flac",
	"audio/wav":    "wav",
	"audio/x-wav":  "wav",
	"audio/ogg":    "ogg",
	"audio/mp4":    "m4a",
	"audio/aac":    "aac",
	"audio/webm":   "webm",
	"audio/opus":   "opus",
}

var musicAudioMimeByExt = map[string]string{
	"mp3":  "audio/mpeg",
	"flac": "audio/flac",
	"wav":  "audio/wav",
	"ogg":  "audio/ogg",
	"m4a":  "audio/mp4",
	"aac":  "audio/aac",
	"opus": "audio/opus",
	"webm": "audio/webm",
}

var musicSafeAudioMimes = map[string]bool{
	"audio/mpeg": true, "audio/flac": true, "audio/wav": true, "audio/ogg": true,
	"audio/mp4": true, "audio/aac": true, "audio/opus": true, "audio/webm": true,
}

var musicCoverMimes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/webp": true,
	"image/avif": true, "image/gif": true, "image/bmp": true,
}

var musicCoverExtMime = map[string]string{
	"png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg",
	"webp": "image/webp", "avif": "image/avif", "gif": "image/gif", "bmp": "image/bmp",
}

func musicExtensionFor(filename, mime string) (string, error) {
	fromName := ""
	if dot := strings.LastIndexByte(filename, '.'); dot >= 0 && dot < len(filename)-1 {
		fromName = strings.ToLower(filename[dot+1:])
	} else if dot >= 0 {
		fromName = ""
	}
	if musicAudioExt[fromName] {
		return fromName, nil
	}
	base := mime
	if idx := strings.IndexByte(base, ';'); idx >= 0 {
		base = base[:idx]
	}
	base = strings.ToLower(strings.TrimSpace(base))
	if fromMime := musicAudioMimeExt[base]; fromMime != "" {
		return fromMime, nil
	}
	return "", apperr.BadRequest("只支持 mp3/flac/wav/ogg/m4a 等音频格式")
}

func musicCoverExtension(ext, mime string) string {
	value := strings.ToLower(ext + " " + mime)
	if strings.Contains(value, "png") {
		return "png"
	}
	if strings.Contains(value, "webp") {
		return "webp"
	}
	return "jpg"
}

func musicParseWAVDuration(path string) float64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0
	}
	fileSize := info.Size()
	header := make([]byte, 12)
	if _, err := io.ReadFull(f, header); err != nil {
		return 0
	}
	if string(header[0:4]) != "RIFF" || string(header[8:12]) != "WAVE" {
		return 0
	}
	offset := int64(12)
	var byteRate uint32
	var channels uint16
	var sampleRate uint32
	var bitsPerSample uint16
	var dataSize int64
	haveFmt := false
	haveData := false
	for offset+8 <= fileSize {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			break
		}
		chunkHeader := make([]byte, 8)
		if _, err := io.ReadFull(f, chunkHeader); err != nil {
			break
		}
		id := string(chunkHeader[0:4])
		size := int64(binary.LittleEndian.Uint32(chunkHeader[4:8]))
		payload := offset + 8
		if payload > fileSize {
			break
		}
		remaining := fileSize - payload
		if size > remaining {
			size = remaining
		}
		switch id {
		case "fmt ":
			bufLen := size
			if bufLen > 16 {
				bufLen = 16
			}
			if bufLen >= 16 {
				buf := make([]byte, bufLen)
				if _, err := io.ReadFull(f, buf); err == nil {
					channels = binary.LittleEndian.Uint16(buf[2:4])
					sampleRate = binary.LittleEndian.Uint32(buf[4:8])
					byteRate = binary.LittleEndian.Uint32(buf[8:12])
					bitsPerSample = binary.LittleEndian.Uint16(buf[14:16])
					haveFmt = true
				}
			}
		case "data":
			dataSize = size
			haveData = true
		}
		if haveFmt && haveData {
			break
		}
		offset = payload + size
		if size%2 == 1 {
			offset++
		}
	}
	if !haveFmt || !haveData || dataSize <= 0 {
		return 0
	}
	if byteRate > 0 {
		return float64(dataSize) / float64(byteRate)
	}
	if sampleRate > 0 && channels > 0 && bitsPerSample > 0 {
		bytesPerSecond := float64(sampleRate) * float64(channels) * float64(bitsPerSample) / 8
		if bytesPerSecond > 0 {
			return float64(dataSize) / bytesPerSecond
		}
	}
	return 0
}

func musicParseFLACDuration(path string) float64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	header := make([]byte, 4)
	if _, err := io.ReadFull(f, header); err != nil {
		return 0
	}
	if string(header) != "fLaC" {
		return 0
	}
	blockHeader := make([]byte, 4)
	if _, err := io.ReadFull(f, blockHeader); err != nil {
		return 0
	}
	blockType := blockHeader[0] & 0x7f
	length := int(blockHeader[1])<<16 | int(blockHeader[2])<<8 | int(blockHeader[3])
	if blockType != 0 || length < 18 || length > 1<<20 {
		return 0
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(f, data); err != nil {
		return 0
	}
	if len(data) < 18 {
		return 0
	}
	sampleRate := uint32(data[10])<<12 | uint32(data[11])<<4 | uint32(data[12])>>4
	totalSamples := uint64(data[13]&0x0f)<<32 | uint64(data[14])<<24 | uint64(data[15])<<16 | uint64(data[16])<<8 | uint64(data[17])
	if sampleRate == 0 || totalSamples == 0 {
		return 0
	}
	return float64(totalSamples) / float64(sampleRate)
}

// musicParseAudioMeta 解析音频标签、内嵌歌词、封面与时长。
// 标签解析失败视为无标签，不阻断上传。
func musicParseAudioMeta(path string) *musicAudioMeta {
	meta := &musicAudioMeta{}
	func() {
		defer func() {
			if recover() != nil {
				meta = &musicAudioMeta{}
			}
		}()
		f, err := os.Open(path)
		if err != nil {
			return
		}
		defer f.Close()
		tags, readErr := tag.ReadFrom(f)
		if readErr == nil && tags != nil {
			meta.Title = tags.Title()
			meta.Artist = tags.Artist()
			meta.Album = tags.Album()
			meta.Lyrics = tags.Lyrics()
			if pic := tags.Picture(); pic != nil && len(pic.Data) > 0 {
				meta.Picture = &musicCoverPicture{
					Ext:      pic.Ext,
					MimeType: pic.MIMEType,
					Data:     pic.Data,
				}
			}
		}
		f.Close()
	}()
	// 时长：WAV 与 FLAC 独立解析，不依赖标签。
	meta.Duration = musicParseWAVDuration(path)
	if meta.Duration <= 0 {
		meta.Duration = musicParseFLACDuration(path)
	}
	return meta
}

func musicEmbeddedLyrics(meta *musicAudioMeta) string {
	if meta == nil {
		return ""
	}
	text := strings.TrimSpace(meta.Lyrics)
	if text != "" {
		return text
	}
	return ""
}

func musicValidateCoverMime(buffer []byte, rawMime string) (string, error) {
	detected := ""
	if meta, err := imageutil.ReadImageMeta(buffer); err == nil && meta != nil {
		detected = meta.Type
	} else {
		sniffed := imageutil.Sniff(buffer)
		if sniffed == nil {
			return "", apperr.BadRequest("无法识别封面图片")
		}
		detected = sniffed.Ext
	}
	rawType := imageutil.NormalizeImageMime(rawMime)
	resolved := ""
	if musicCoverMimes[rawType] {
		resolved = rawType
	} else {
		resolved = musicCoverExtMime[detected]
	}
	if resolved == "" {
		return "", apperr.BadRequest("封面只支持 PNG/JPG/WebP/AVIF/GIF/BMP")
	}
	return resolved, nil
}

func musicIsCoverMime(mime string) bool {
	return musicCoverMimes[strings.ToLower(strings.TrimSpace(mime))]
}
