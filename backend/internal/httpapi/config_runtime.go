package httpapi

import (
	"time"

	"github.com/zxecsm/haven/backend/internal/config"
)

const msPerDay int64 = 24 * 60 * 60 * 1000

func positiveInt(value, fallback int) int {
	if value > 0 {
		return value
	}
	return fallback
}

func positiveInt64(value, fallback int64) int64 {
	if value > 0 {
		return value
	}
	return fallback
}

func (s *serverState) retentionSettings() config.RetentionConfig {
	out := config.RetentionConfig{
		LibraryTrashDays:        7,
		FileTrashOrphanDays:     7,
		DraftOrphanGraceMinutes: int(fileContentGCGrace / time.Minute),
		StaleUploadDays:         7,
		RevokedShareDays:        30,
	}
	if s == nil || s.config == nil {
		return out
	}
	cur := s.config.Get().Retention
	out.LibraryTrashDays = positiveInt(cur.LibraryTrashDays, out.LibraryTrashDays)
	out.FileTrashOrphanDays = positiveInt(cur.FileTrashOrphanDays, out.FileTrashOrphanDays)
	out.DraftOrphanGraceMinutes = positiveInt(cur.DraftOrphanGraceMinutes, out.DraftOrphanGraceMinutes)
	out.StaleUploadDays = positiveInt(cur.StaleUploadDays, out.StaleUploadDays)
	out.RevokedShareDays = positiveInt(cur.RevokedShareDays, out.RevokedShareDays)
	return out
}

func (s *serverState) uploadRuntimeLimits() (minChunk, maxChunk, maxFile, staleMs int64) {
	minChunk = uploadMinChunkSize
	maxChunk = uploadMaxChunkSize
	maxFile = uploadMaxFileSize
	staleMs = uploadStaleMs
	if s == nil || s.config == nil {
		return
	}
	cur := s.config.Get().Uploads
	minChunk = positiveInt64(cur.ChunkMinSize, minChunk)
	maxChunk = positiveInt64(cur.ChunkMaxSize, maxChunk)
	if maxChunk < minChunk {
		maxChunk = minChunk
	}
	maxFile = positiveInt64(cur.MaxFileSize, maxFile)
	if maxFile < maxChunk {
		maxFile = maxChunk
	}
	staleMs = positiveInt64(int64(s.retentionSettings().StaleUploadDays)*msPerDay, staleMs)
	return
}

func (s *serverState) bookmarkSettings() config.BookmarksConfig {
	out := config.BookmarksConfig{
		MetadataTimeoutMs:       bmkDefaultPageTOMs,
		IconTimeoutMs:           bmkDefaultIconTOMs,
		MaxPageKb:               int(bmkMaxPageBytes / 1024),
		MaxIconKb:               int(bmkMaxIconBytes / 1024),
		IconCacheSuccessMinutes: int(bmkIconSuccessTTL / 60_000),
		IconCacheFailureMinutes: int(bmkIconFailureTTL / 60_000),
		FaviconCacheDays:        int(faviconIconTTLMs / (24 * 3600 * 1000)),
	}
	if s == nil || s.config == nil {
		return out
	}
	cur := s.config.Get().Bookmarks
	out.MetadataTimeoutMs = positiveInt(cur.MetadataTimeoutMs, out.MetadataTimeoutMs)
	out.IconTimeoutMs = positiveInt(cur.IconTimeoutMs, out.IconTimeoutMs)
	out.MaxPageKb = positiveInt(cur.MaxPageKb, out.MaxPageKb)
	out.MaxIconKb = positiveInt(cur.MaxIconKb, out.MaxIconKb)
	out.IconCacheSuccessMinutes = positiveInt(cur.IconCacheSuccessMinutes, out.IconCacheSuccessMinutes)
	out.IconCacheFailureMinutes = positiveInt(cur.IconCacheFailureMinutes, out.IconCacheFailureMinutes)
	out.FaviconCacheDays = positiveInt(cur.FaviconCacheDays, out.FaviconCacheDays)
	return out
}

func (s *serverState) chatSettings() config.ChatConfig {
	out := config.ChatConfig{
		FriendRequestTtlDays:        chatFriendRequestTTLDays,
		FriendRequestRetentionDays:  chatFriendRequestRetentionDays,
		NudgeCooldownSeconds:        int(chatNudgeCooldownMs / 1000),
		PresenceOfflineDelaySeconds: 15,
	}
	if s == nil || s.config == nil {
		return out
	}
	cur := s.config.Get().Chat
	out.FriendRequestTtlDays = positiveInt(cur.FriendRequestTtlDays, out.FriendRequestTtlDays)
	out.FriendRequestRetentionDays = positiveInt(cur.FriendRequestRetentionDays, out.FriendRequestRetentionDays)
	out.NudgeCooldownSeconds = positiveInt(cur.NudgeCooldownSeconds, out.NudgeCooldownSeconds)
	out.PresenceOfflineDelaySeconds = positiveInt(cur.PresenceOfflineDelaySeconds, out.PresenceOfflineDelaySeconds)
	return out
}

func (s *serverState) fileRevisionLimits() (maxCount int, maxFileBytes, maxUserBytes int64) {
	maxCount = fileRevisionMaxCount
	maxFileBytes = fileRevisionMaxBytesPerFile
	maxUserBytes = fileRevisionMaxBytesPerUser
	if s == nil || s.config == nil {
		return
	}
	cur := s.config.Get().Files
	maxCount = positiveInt(cur.RevisionMaxCount, maxCount)
	maxFileBytes = int64(positiveInt(cur.RevisionMaxFileMb, int(maxFileBytes/(1024*1024)))) * 1024 * 1024
	maxUserBytes = int64(positiveInt(cur.RevisionMaxUserMb, int(maxUserBytes/(1024*1024)))) * 1024 * 1024
	if maxUserBytes < maxFileBytes {
		maxUserBytes = maxFileBytes
	}
	return
}

func (s *serverState) fileUnzipLimits() (maxFiles int, maxBytes int64, ratio int) {
	maxFiles = fileMaxUnzipFiles
	maxBytes = fileMaxUnzipBytes
	ratio = fileMaxUnzipRatio
	if s == nil || s.config == nil {
		return
	}
	cur := s.config.Get().Limits.Files
	maxFiles = positiveInt(cur.UnzipMaxFiles, maxFiles)
	maxBytes = int64(positiveInt(cur.UnzipMaxGb, int(maxBytes/(1024*1024*1024)))) * 1024 * 1024 * 1024
	ratio = positiveInt(cur.UnzipMaxRatio, ratio)
	return
}

func (s *serverState) fileDraftOrphanGrace() time.Duration {
	minutes := s.retentionSettings().DraftOrphanGraceMinutes
	return time.Duration(minutes) * time.Minute
}

func (s *serverState) fileTrashOrphanRetentionMs() int64 {
	return int64(s.retentionSettings().FileTrashOrphanDays) * msPerDay
}

func (s *serverState) libraryTrashRetentionMs() int64 {
	return int64(s.retentionSettings().LibraryTrashDays) * msPerDay
}

func (s *serverState) revokedShareRetentionMs() int64 {
	return int64(s.retentionSettings().RevokedShareDays) * msPerDay
}

func (s *serverState) uploadStaleRetentionMs() int64 {
	_, _, _, staleMs := s.uploadRuntimeLimits()
	return staleMs
}
