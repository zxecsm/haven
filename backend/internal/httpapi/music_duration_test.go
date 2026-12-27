package httpapi

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func writeTempAudio(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertDuration(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 0.02 {
		t.Fatalf("duration=%v want≈%v", got, want)
	}
}

func TestMusicParseDurationFormats(t *testing.T) {
	t.Run("wav", func(t *testing.T) {
		path := writeTempAudio(t, "tone.wav", musicTestWAV(2, 1))
		assertDuration(t, musicParseDuration(path), 2)
	})

	t.Run("flac", func(t *testing.T) {
		buf := make([]byte, 4+4+34)
		copy(buf[0:4], "fLaC")
		buf[4] = 0x80 // last metadata block, STREAMINFO
		buf[5], buf[6], buf[7] = 0x00, 0x00, 34
		data := buf[8:]
		sr := uint32(44100)
		total := uint64(88200)
		data[10] = byte(sr >> 12)
		data[11] = byte(sr >> 4)
		data[12] = byte(sr << 4)
		data[13] = byte((total >> 32) & 0x0f)
		data[14] = byte(total >> 24)
		data[15] = byte(total >> 16)
		data[16] = byte(total >> 8)
		data[17] = byte(total)
		path := writeTempAudio(t, "tone.flac", buf)
		assertDuration(t, musicParseDuration(path), 2)
	})

	t.Run("mp3 cbr with id3v2", func(t *testing.T) {
		path := writeTempAudio(t, "tone.mp3", mp3TestBytes(10))
		assertDuration(t, musicParseDuration(path), float64(10*1152)/44100)
	})

	t.Run("mp3 vbr xing", func(t *testing.T) {
		frame := make([]byte, 417)
		frame[0], frame[1], frame[2], frame[3] = 0xFF, 0xFB, 0x90, 0x00
		xingPos := 4 + 32
		copy(frame[xingPos:xingPos+4], "Xing")
		binary.BigEndian.PutUint32(frame[xingPos+4:xingPos+8], 0x01)
		binary.BigEndian.PutUint32(frame[xingPos+8:xingPos+12], 100)
		path := writeTempAudio(t, "vbr.mp3", frame)
		assertDuration(t, musicParseDuration(path), float64(100*1152)/44100)
	})

	t.Run("m4a", func(t *testing.T) {
		ftyp := []byte{0, 0, 0, 16, 'f', 't', 'y', 'p', 'M', '4', 'A', ' ', 0, 0, 0, 0}
		mvhd := make([]byte, 12+100)
		binary.BigEndian.PutUint32(mvhd[0:4], uint32(len(mvhd)))
		copy(mvhd[4:8], "mvhd")
		payload := mvhd[8:]
		binary.BigEndian.PutUint32(payload[12:16], 1000)
		binary.BigEndian.PutUint32(payload[16:20], 5000)
		moov := make([]byte, 8+len(mvhd))
		binary.BigEndian.PutUint32(moov[0:4], uint32(len(moov)))
		copy(moov[4:8], "moov")
		copy(moov[8:], mvhd)
		buf := append(append([]byte{}, ftyp...), moov...)
		path := writeTempAudio(t, "tone.m4a", buf)
		assertDuration(t, musicParseDuration(path), 5)
	})

	t.Run("ogg vorbis", func(t *testing.T) {
		buf := oggTestFile("vorbis", 44100, 0, 44100)
		path := writeTempAudio(t, "tone.ogg", buf)
		assertDuration(t, musicParseDuration(path), 1)
	})

	t.Run("ogg opus", func(t *testing.T) {
		buf := oggTestFile("opus", 48000, 312, 48000+312)
		path := writeTempAudio(t, "tone.opus", buf)
		assertDuration(t, musicParseDuration(path), 1)
	})

	t.Run("webm", func(t *testing.T) {
		buf := []byte{0x1A, 0x45, 0xDF, 0xA3, 0x80}
		buf = append(buf, 0x18, 0x53, 0x80, 0x67, 0xFF) // Segment unknown size
		info := []byte{0x2A, 0xD7, 0xB1, 0x84, 0x00, 0x0F, 0x42, 0x40}
		dur := []byte{0x44, 0x89, 0x84, 0, 0, 0, 0}
		binary.BigEndian.PutUint32(dur[3:7], math.Float32bits(2000))
		info = append(info, dur...)
		buf = append(buf, 0x15, 0x49, 0xA9, 0x66, byte(0x80|len(info)))
		buf = append(buf, info...)
		path := writeTempAudio(t, "tone.webm", buf)
		assertDuration(t, musicParseDuration(path), 2)
	})

	t.Run("aac adts", func(t *testing.T) {
		frame := adtsTestFrame(100)
		var buf []byte
		for i := 0; i < 10; i++ {
			buf = append(buf, frame...)
		}
		path := writeTempAudio(t, "tone.aac", buf)
		assertDuration(t, musicParseDuration(path), float64(10*1024)/44100)
	})
}

func mp3TestBytes(frames int) []byte {
	id3 := make([]byte, 10+16)
	copy(id3[0:3], "ID3")
	id3[3] = 3
	id3[9] = 16 // synchsafe size 16
	frame := make([]byte, 417)
	frame[0], frame[1], frame[2], frame[3] = 0xFF, 0xFB, 0x90, 0x00
	var mp3 []byte
	mp3 = append(mp3, id3...)
	for i := 0; i < frames; i++ {
		mp3 = append(mp3, frame...)
	}
	return mp3
}

func TestMusicUploadMP3Duration(t *testing.T) {
	e := musicTestNewEnv(t)
	res := e.multipartWithMime("/api/music/upload", e.adminCookie, nil, "file", "tone.mp3", "audio/mpeg", mp3TestBytes(10))
	if res.code != 201 {
		t.Fatalf("upload mp3 failed: %d %s", res.code, res.body)
	}
	created := res.jsonMap(t)
	assertDuration(t, created["duration"].(float64), float64(10*1152)/44100)
}

func oggTestFile(kind string, sampleRate int, preSkip uint16, lastGranule uint64) []byte {
	var firstPayload []byte
	if kind == "opus" {
		firstPayload = make([]byte, 19)
		copy(firstPayload, "OpusHead")
		firstPayload[8] = 1
		firstPayload[9] = 2
		binary.LittleEndian.PutUint16(firstPayload[10:12], preSkip)
		binary.LittleEndian.PutUint32(firstPayload[12:16], uint32(sampleRate))
	} else {
		firstPayload = make([]byte, 30)
		copy(firstPayload, "\x01vorbis")
		firstPayload[11] = 2
		binary.LittleEndian.PutUint32(firstPayload[12:16], uint32(sampleRate))
	}
	page := func(granule uint64, headerType byte, payload []byte) []byte {
		hdr := make([]byte, 27)
		copy(hdr, "OggS")
		hdr[5] = headerType
		binary.LittleEndian.PutUint64(hdr[6:14], granule)
		binary.LittleEndian.PutUint32(hdr[14:18], 1) // serial
		hdr[26] = 1
		out := append(hdr, byte(len(payload)))
		return append(out, payload...)
	}
	buf := page(0, 2, firstPayload)
	buf = append(buf, page(lastGranule, 4, []byte{1, 2, 3})...)
	return buf
}

func adtsTestFrame(frameLen int) []byte {
	frame := make([]byte, frameLen)
	frame[0] = 0xFF
	frame[1] = 0xF1
	frame[2] = 0x50 // AAC-LC, 44100Hz
	frame[3] = 0x80 | byte((frameLen>>11)&0x03)
	frame[4] = byte((frameLen >> 3) & 0xFF)
	frame[5] = byte((frameLen&0x07)<<5) | 0x1F
	frame[6] = 0xFC
	return frame
}
