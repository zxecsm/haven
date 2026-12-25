//go:build windows

package httpapi

import (
	"path/filepath"
	"strings"
)

func uploadSameDevice(a, b string) bool {
	volumeA := strings.ToLower(filepath.VolumeName(filepath.Clean(a)))
	volumeB := strings.ToLower(filepath.VolumeName(filepath.Clean(b)))
	return volumeA == volumeB
}
