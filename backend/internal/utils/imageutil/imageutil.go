// Package imageutil 提供纯 Go 的图片格式嗅探、元数据读取与缩略图生成。
package imageutil

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"strings"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

// SniffedImage 是按文件头识别出的图片格式。
type SniffedImage struct {
	Mime string
	Ext  string
}

const textHeadBytes = 4096

func hasPrefixAt(buf []byte, offset int, want ...byte) bool {
	if len(buf) < offset+len(want) {
		return false
	}
	for i, b := range want {
		if buf[offset+i] != b {
			return false
		}
	}
	return true
}

func asciiAt(buf []byte, offset, length int) string {
	if len(buf) < offset+length {
		return ""
	}
	return string(buf[offset : offset+length])
}

func looksLikeSvg(buf []byte) bool {
	head := buf
	if len(head) > textHeadBytes {
		head = head[:textHeadBytes]
	}
	text := strings.TrimPrefix(string(bytes.ToValidUTF8(head, []byte(""))), "\uFEFF")
	trimmed := strings.TrimLeft(text, " \t\r\n")
	if !strings.HasPrefix(trimmed, "<") {
		return false
	}
	lower := strings.ToLower(text)
	idx := -1
	for _, marker := range []string{"<svg ", "<svg>", "<svg\t", "<svg\n", "<svg\r"} {
		if i := strings.Index(lower, marker); i >= 0 && (idx < 0 || i < idx) {
			idx = i
		}
	}
	return idx >= 0 && idx < textHeadBytes
}

// Sniff 按内容识别图片格式，认不出返回 nil。
func Sniff(buf []byte) *SniffedImage {
	if len(buf) < 4 {
		return nil
	}
	if hasPrefixAt(buf, 0, 0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a) {
		return &SniffedImage{Mime: "image/png", Ext: "png"}
	}
	if hasPrefixAt(buf, 0, 0xff, 0xd8, 0xff) {
		return &SniffedImage{Mime: "image/jpeg", Ext: "jpg"}
	}
	if sig := asciiAt(buf, 0, 6); sig == "GIF87a" || sig == "GIF89a" {
		return &SniffedImage{Mime: "image/gif", Ext: "gif"}
	}
	if asciiAt(buf, 0, 4) == "RIFF" && asciiAt(buf, 8, 4) == "WEBP" {
		return &SniffedImage{Mime: "image/webp", Ext: "webp"}
	}
	if asciiAt(buf, 4, 4) == "ftyp" {
		brand := asciiAt(buf, 8, 4)
		if brand == "avif" || brand == "avis" {
			return &SniffedImage{Mime: "image/avif", Ext: "avif"}
		}
	}
	if hasPrefixAt(buf, 0, 0x00, 0x00, 0x01, 0x00) || hasPrefixAt(buf, 0, 0x00, 0x00, 0x02, 0x00) {
		return &SniffedImage{Mime: "image/x-icon", Ext: "ico"}
	}
	if asciiAt(buf, 0, 2) == "BM" {
		return &SniffedImage{Mime: "image/bmp", Ext: "bmp"}
	}
	if looksLikeSvg(buf) {
		return &SniffedImage{Mime: "image/svg+xml", Ext: "svg"}
	}
	return nil
}

// NormalizeImageMime 归一化客户端声明的图片 MIME。
func NormalizeImageMime(mime string) string {
	part := mime
	if i := strings.IndexByte(part, ';'); i >= 0 {
		part = part[:i]
	}
	part = strings.ToLower(strings.TrimSpace(part))
	if part == "image/jpg" || part == "image/pjpeg" {
		return "image/jpeg"
	}
	return part
}

// DetectedFormat 是由内容识别出的标准格式。
type DetectedFormat struct {
	Ext  string
	Mime string
}

var detectedByExt = map[string]DetectedFormat{
	"jpg":  {Ext: "jpg", Mime: "image/jpeg"},
	"jpeg": {Ext: "jpg", Mime: "image/jpeg"},
	"png":  {Ext: "png", Mime: "image/png"},
	"gif":  {Ext: "gif", Mime: "image/gif"},
	"webp": {Ext: "webp", Mime: "image/webp"},
	"bmp":  {Ext: "bmp", Mime: "image/bmp"},
	"avif": {Ext: "avif", Mime: "image/avif"},
	"ico":  {Ext: "ico", Mime: "image/x-icon"},
	"svg":  {Ext: "svg", Mime: "image/svg+xml"},
}

// HostedMime 返回应用托管图片格式允许的 MIME 与扩展名。
// 仅允许 JPEG/PNG/GIF/WebP/BMP；AVIF/SVG/ICO/HEIC 等不受支持。
func HostedMime(ext string) (DetectedFormat, bool) {
	normalized := strings.ToLower(strings.TrimPrefix(ext, "."))
	if normalized == "jpeg" {
		normalized = "jpg"
	}
	f, ok := detectedByExt[normalized]
	if !ok {
		return DetectedFormat{}, false
	}
	if f.Ext == "avif" || f.Ext == "ico" || f.Ext == "svg" {
		return DetectedFormat{}, false
	}
	return f, true
}

// FormatFromSniff 把嗅探结果映射为标准格式。
func FormatFromSniff(s *SniffedImage) (DetectedFormat, bool) {
	if s == nil {
		return DetectedFormat{}, false
	}
	f, ok := detectedByExt[strings.ToLower(s.Ext)]
	return f, ok
}

// ImageMeta 是图片尺寸与内容识别出的短格式名。
type ImageMeta struct {
	Width  int
	Height int
	Type   string
}

// ErrUnrecognized 表示内容无法按受支持的图片解码。
var ErrUnrecognized = errors.New("unrecognized image")

// ReadImageMeta 读取图片尺寸（支持 JPEG/PNG/GIF/WebP/BMP，JPEG 按 EXIF Orientation 交换宽高）。
func ReadImageMeta(buf []byte) (*ImageMeta, error) {
	if len(buf) == 0 {
		return nil, ErrUnrecognized
	}
	sniffed := Sniff(buf)
	if sniffed == nil {
		return nil, ErrUnrecognized
	}
	format, ok := FormatFromSniff(sniffed)
	if !ok || format.Ext == "avif" || format.Ext == "ico" || format.Ext == "svg" {
		return nil, ErrUnrecognized
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(buf))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, ErrUnrecognized
	}
	width, height := cfg.Width, cfg.Height
	if format.Ext == "jpg" {
		if orientation := jpegOrientation(buf); orientation >= 5 && orientation <= 8 {
			width, height = height, width
		}
	}
	return &ImageMeta{Width: width, Height: height, Type: format.Ext}, nil
}

// DetectFormatFromFile 读取文件头部按内容识别格式。
func DetectFormatFromFile(data []byte) *DetectedFormat {
	sniffed := Sniff(data)
	if sniffed == nil {
		return nil
	}
	f, ok := FormatFromSniff(sniffed)
	if !ok {
		return nil
	}
	return &f
}

// jpegOrientation 解析 JPEG APP1 Exif 中的 Orientation（1-8），解析失败返回 0。
func jpegOrientation(buf []byte) int {
	if len(buf) < 4 || buf[0] != 0xff || buf[1] != 0xd8 {
		return 0
	}
	pos := 2
	for pos+4 <= len(buf) {
		if buf[pos] != 0xff {
			break
		}
		marker := buf[pos+1]
		if marker == 0xd8 || marker == 0x01 || (marker >= 0xd0 && marker <= 0xd7) {
			pos += 2
			continue
		}
		if marker == 0xda || marker == 0xd9 {
			break
		}
		if pos+4 > len(buf) {
			break
		}
		segLen := int(binary.BigEndian.Uint16(buf[pos+2 : pos+4]))
		if segLen < 2 || pos+2+segLen > len(buf) {
			break
		}
		segment := buf[pos+4 : pos+2+segLen]
		if marker == 0xe1 && len(segment) > 6 && string(segment[:6]) == "Exif\x00\x00" {
			return parseExifOrientation(segment[6:])
		}
		pos += 2 + segLen
	}
	return 0
}

// jpegOrientationFromReader 以流式方式扫描 JPEG 头部 APP1 段读取 Exif Orientation。
// 只读取标记段头部，不会把整张图片读入内存；读取完成后由调用方重新 Seek。
func jpegOrientationFromReader(r io.ReadSeeker) int {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 0
	}
	br := bufio.NewReaderSize(r, 8192)
	var soi [2]byte
	if _, err := io.ReadFull(br, soi[:]); err != nil || soi[0] != 0xff || soi[1] != 0xd8 {
		return 0
	}
	for {
		b, err := br.ReadByte()
		if err != nil {
			return 0
		}
		if b != 0xff {
			return 0
		}
		marker, err := br.ReadByte()
		if err != nil {
			return 0
		}
		for marker == 0xff {
			marker, err = br.ReadByte()
			if err != nil {
				return 0
			}
		}
		if marker == 0xd8 || marker == 0x01 || (marker >= 0xd0 && marker <= 0xd7) {
			continue
		}
		if marker == 0xda || marker == 0xd9 {
			return 0
		}
		var lenBuf [2]byte
		if _, err := io.ReadFull(br, lenBuf[:]); err != nil {
			return 0
		}
		segLen := int(binary.BigEndian.Uint16(lenBuf[:]))
		if segLen < 2 {
			return 0
		}
		payloadLen := segLen - 2
		if marker == 0xe1 && payloadLen >= 6 {
			payload := make([]byte, payloadLen)
			if _, err := io.ReadFull(br, payload); err != nil {
				return 0
			}
			if string(payload[:6]) == "Exif\x00\x00" {
				if orientation := parseExifOrientation(payload[6:]); orientation != 0 {
					return orientation
				}
			}
			continue
		}
		if payloadLen > 0 {
			if _, err := br.Discard(payloadLen); err != nil {
				return 0
			}
		}
	}
}

func parseExifOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 0
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}
	if order.Uint16(tiff[2:4]) != 42 {
		return 0
	}
	ifdOffset := int(order.Uint32(tiff[4:8]))
	if ifdOffset < 8 || ifdOffset+2 > len(tiff) {
		return 0
	}
	count := int(order.Uint16(tiff[ifdOffset : ifdOffset+2]))
	pos := ifdOffset + 2
	for i := 0; i < count; i++ {
		if pos+12 > len(tiff) {
			return 0
		}
		tag := order.Uint16(tiff[pos : pos+2])
		if tag == 0x0112 {
			typ := order.Uint16(tiff[pos+2 : pos+4])
			if typ == 3 {
				return int(order.Uint16(tiff[pos+8 : pos+10]))
			}
			return 0
		}
		pos += 12
	}
	return 0
}
