package httpapi

import "fmt"

// 缩略图统一只生成各自固定尺寸，避免客户端指定任意尺寸造成缓存与 CPU 放大。
const (
	thumbnailSizeAvatar     = 128
	thumbnailSizeList       = 320
	thumbnailSizeWallpaper  = 480
	thumbnailSizeMusicCover = 320
)

// thumbnailFixedSizeQuery 解析仅允许固定值的缩略图尺寸参数；未传返回 false。
func thumbnailFixedSizeQuery(obj map[string]any, field string, expected int) (bool, error) {
	value, present := obj[field]
	if !present {
		return false, nil
	}
	minValue := float64(expected)
	maxValue := float64(expected)
	if _, err := noteParseCoercedNumber(field, value, true, &minValue, true, &maxValue); err != nil {
		return true, fieldError(field, fmt.Sprintf("缩略图尺寸仅支持 %d", expected))
	}
	return true, nil
}
