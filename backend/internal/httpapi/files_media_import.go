package httpapi

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

type fileMediaImportInput struct {
	Path          string
	Kind          string
	Recursive     bool
	Visibility    string
	WallpaperType string
	PlaylistID    *string
	KeepOriginal  bool
}

type fileMediaImportCandidate struct {
	Rel  string
	Abs  string
	Name string
	Size int64
}

var (
	fileMediaImportAudioExt = map[string]bool{
		"mp3": true, "flac": true, "wav": true, "ogg": true,
		"m4a": true, "aac": true, "opus": true, "webm": true,
	}
	fileMediaImportImageExt = map[string]bool{
		"jpg": true, "jpeg": true, "png": true, "webp": true,
		"avif": true, "gif": true, "bmp": true,
	}
)

func fileMediaImportEnum(obj map[string]any, field, def string, allowed ...string) (string, error) {
	raw, present, err := zString(obj, field, false)
	if err != nil {
		return "", err
	}
	if !present {
		return def, nil
	}
	for _, value := range allowed {
		if raw == value {
			return raw, nil
		}
	}
	return "", fieldError(field, `无效选项：期望以下之一 "`+strings.Join(allowed, `"|"`)+`"`)
}

func parseFileMediaImportInput(obj map[string]any) (fileMediaImportInput, error) {
	var input fileMediaImportInput
	pathValue, err := fileBodyStringRequired(obj, "path", 1, 1024, false)
	if err != nil {
		return input, err
	}
	kind, err := fileMediaImportEnum(obj, "kind", "", "music", "wallpaper")
	if err != nil {
		return input, err
	}
	if kind == "" {
		return input, invalidTypeError("kind", "string", nil, false)
	}
	recursive, err := fileBodyBoolDefault(obj, "recursive", true)
	if err != nil {
		return input, err
	}
	visibility, err := fileMediaImportEnum(obj, "visibility", "private", "private", "public")
	if err != nil {
		return input, err
	}
	wallpaperType, err := fileMediaImportEnum(obj, "wallpaperType", "auto", "auto", "desktop", "mobile")
	if err != nil {
		return input, err
	}
	keepOriginal, err := fileBodyBoolDefault(obj, "keepOriginal", true)
	if err != nil {
		return input, err
	}
	playlistRaw, err := fileBodyOptionalString(obj, "playlistId", 64, false)
	if err != nil {
		return input, err
	}
	var playlistID *string
	if playlistRaw != nil {
		if !id.IsUlid(*playlistRaw) {
			return input, fieldError("playlistId", "歌单 ID 不正确")
		}
		playlistID = playlistRaw
	}
	input = fileMediaImportInput{
		Path: pathValue, Kind: kind, Recursive: recursive, Visibility: visibility,
		WallpaperType: wallpaperType, PlaylistID: playlistID, KeepOriginal: keepOriginal,
	}
	return input, nil
}

func (s *serverState) fileMediaImportValidateTarget(ctx context.Context, userID, rel string) (*fileResolved, error) {
	root, err := s.fileResolveExistingDir(ctx, userID, rel)
	if err != nil {
		return nil, err
	}
	if root.Rel == "/"+fileHiddenDirName || strings.HasPrefix(root.Rel, "/"+fileHiddenDirName+"/") {
		return nil, apperr.BadRequest("不能扫描系统目录")
	}
	return root, nil
}

func (s *serverState) handleFileImportMedia(c *gin.Context) {
	user := currentUserFrom(c)
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := parseFileMediaImportInput(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	root, err := s.fileMediaImportValidateTarget(c.Request.Context(), user.ID, input.Path)
	if err != nil {
		abortWithError(c, err)
		return
	}
	targetName := fileBaseNameWith(root.Rel, root.AllowConfigDir)
	if targetName == "" {
		targetName = "根目录"
	}
	kindLabel := "图片"
	if input.Kind == "music" {
		kindLabel = "音乐"
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "files", Type: "media-import", Title: "扫描" + kindLabel + "：" + targetName,
	}, func(tctx *taskRunContext) (any, error) {
		return s.fileMediaImportRun(tctx, user.ID, input)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) fileMediaImportRun(tctx *taskRunContext, userID string, input fileMediaImportInput) (map[string]any, error) {
	ctx := context.Background()
	if tctx != nil && tctx.Context != nil {
		ctx = tctx.Context
	}
	root, err := s.fileMediaImportValidateTarget(ctx, userID, input.Path)
	if err != nil {
		return nil, err
	}
	extSet := fileMediaImportImageExt
	if input.Kind == "music" {
		extSet = fileMediaImportAudioExt
	}
	var playlistSortStart *int64
	if input.Kind == "music" && input.PlaylistID != nil {
		m := s.musicDB()
		playlist, findErr := m.musicFindPlaylist(ctx, userID, *input.PlaylistID)
		if findErr != nil {
			return nil, findErr
		}
		if playlist == nil {
			return nil, apperr.BadRequest("歌单不存在")
		}
	}
	candidates, err := s.fileMediaImportCollect(ctx, userID, root, input.Recursive, extSet, tctx)
	if err != nil {
		return nil, err
	}
	if input.Kind == "music" && input.PlaylistID != nil {
		start, err := s.musicPlaylistHeadSortStart(ctx, s.musicDB(), *input.PlaylistID, len(candidates))
		if err != nil {
			return nil, err
		}
		playlistSortStart = &start
	}
	total := int64(len(candidates))
	if tctx != nil {
		tctx.Set(taskProgressUpdate{
			ItemsTotal: taskI64Ptr(total), FilesTotal: taskI64Ptr(total),
			Detail: taskStrPtr("开始导入"),
		})
	}
	imported, duplicates, skipped, failed, moved := 0, 0, 0, 0, 0
	defer func() {
		if imported == 0 && duplicates == 0 {
			return
		}
		if input.Kind == "music" {
			s.musicPublishLibrary(userID)
			if input.PlaylistID != nil {
				s.musicPublishPlaylists(userID)
			}
			return
		}
		s.notifyWallpaperLibrary(userID)
	}()
	errorsList := make([]string, 0)
	cfg := s.config.Get()
	sizeLimit := cfg.Uploads.Wallpaper
	if input.Kind == "music" {
		sizeLimit = cfg.Uploads.Music
	}
	errorLimit := cfg.Limits.Files.ScanErrors
	if errorLimit <= 0 {
		errorLimit = 12
	}
	safeError := func(err error) string {
		if err == nil {
			return ""
		}
		msg := strings.ReplaceAll(err.Error(), s.paths.DataDir, "[data]")
		return truncateString(msg, 500)
	}
	for index, candidate := range candidates {
		if err := tctx.ThrowIfAborted(); err != nil {
			return nil, err
		}
		rel := candidate.Rel
		if candidate.Size <= 0 || candidate.Size > sizeLimit {
			skipped++
			if tctx != nil {
				tctx.Add(taskProgressAdd{Items: 1, Files: 1, Detail: &rel})
			}
			continue
		}
		importedOK := false
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					failed++
					if len(errorsList) < errorLimit {
						errorsList = append(errorsList, rel+"："+"导入失败")
					}
				}
			}()
			if input.Kind == "music" {
				buffer, readErr := os.ReadFile(candidate.Abs)
				if readErr != nil {
					failed++
					if len(errorsList) < errorLimit {
						errorsList = append(errorsList, rel+"："+safeError(readErr))
					}
					return
				}
				track, importErr := s.musicSaveUpload(ctx, userID, buffer, candidate.Name, fileMimeOf(candidate.Name), "", input.Visibility, musicSaveUploadOptions{SuppressRealtime: true})
				if importErr != nil {
					failed++
					if len(errorsList) < errorLimit {
						errorsList = append(errorsList, rel+"："+safeError(importErr))
					}
					return
				}
				if track.Duplicate != nil && *track.Duplicate {
					duplicates++
				} else {
					imported++
				}
				if input.PlaylistID != nil && track.ID != "" {
					var sortOrder *int64
					if playlistSortStart != nil {
						order := *playlistSortStart + int64(index)*1024
						sortOrder = &order
					}
					if _, addErr := s.musicAddPlaylistTrackWithSort(ctx, userID, *input.PlaylistID, track.ID, sortOrder, false); addErr != nil {
						failed++
						if len(errorsList) < errorLimit {
							errorsList = append(errorsList, rel+"："+safeError(addErr))
						}
					}
				}
			} else {
				buffer, readErr := os.ReadFile(candidate.Abs)
				if readErr != nil {
					failed++
					if len(errorsList) < errorLimit {
						errorsList = append(errorsList, rel+"："+safeError(readErr))
					}
					return
				}
				title := strings.TrimSuffix(candidate.Name, filepath.Ext(candidate.Name))
				var typeArg *string
				if input.WallpaperType != "auto" {
					value := input.WallpaperType
					typeArg = &value
				}
				wallpaper, saveErr := s.mediaWallpaperSave(ctx, userID, buffer, fileMimeOf(candidate.Name), title, typeArg, input.Visibility)
				if saveErr != nil {
					failed++
					if len(errorsList) < errorLimit {
						errorsList = append(errorsList, rel+"："+safeError(saveErr))
					}
					return
				}
				if wallpaper.Duplicate {
					duplicates++
				} else {
					imported++
				}
			}
			importedOK = true
		}()
		if importedOK && !input.KeepOriginal {
			if removeErr := s.fileMediaImportRemoveOriginal(ctx, userID, candidate); removeErr != nil {
				if len(errorsList) < errorLimit {
					errorsList = append(errorsList, "移除原文件失败 "+rel+"："+safeError(removeErr))
				}
			} else {
				moved++
			}
		}
		if tctx != nil {
			tctx.Add(taskProgressAdd{Items: 1, Files: 1, Bytes: candidate.Size, Detail: &rel})
		}
	}
	return map[string]any{
		"kind": input.Kind, "scanned": len(candidates), "imported": imported,
		"duplicates": duplicates, "skipped": skipped, "failed": failed,
		"moved": moved, "errors": errorsList,
	}, nil
}

func (s *serverState) fileMediaImportRemoveOriginal(ctx context.Context, userID string, candidate fileMediaImportCandidate) error {
	if err := os.Remove(candidate.Abs); err != nil && !os.IsNotExist(err) {
		return err
	}
	s.fileRevokeShares(ctx, userID, candidate.Rel)
	fileRemoveExtrasForPath(ctx, s, userID, candidate.Rel)
	s.fileMarkChanged(userID, candidate.Rel)
	return nil
}

func (s *serverState) fileMediaImportCollect(ctx context.Context, userID string, root *fileResolved, recursive bool, extensions map[string]bool, tctx *taskRunContext) ([]fileMediaImportCandidate, error) {
	out := make([]fileMediaImportCandidate, 0)
	stack := []*fileResolved{root}
	scanLimit := s.config.Get().Limits.Files.ScanFiles
	if scanLimit <= 0 {
		scanLimit = 5000
	}
	for len(stack) > 0 {
		if err := tctx.ThrowIfAborted(); err != nil {
			return nil, err
		}
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if tctx != nil {
			tctx.Set(taskProgressUpdate{Detail: taskStrPtr("扫描 " + dir.Rel)})
		}
		entries, err := os.ReadDir(dir.Abs)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if err := tctx.ThrowIfAborted(); err != nil {
				return nil, err
			}
			name := entry.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			child, childErr := s.fileDescribeChild(ctx, userID, dir, name)
			if childErr != nil || child == nil || child.External || child.Stat == nil || fileInfoIsSymlink(child.Stat) {
				continue
			}
			if child.Stat.IsDir() {
				if recursive {
					stack = append(stack, child)
				}
				continue
			}
			if !child.Stat.Mode().IsRegular() {
				continue
			}
			ext := fileExtensionOf(name)
			if !extensions[ext] {
				continue
			}
			out = append(out, fileMediaImportCandidate{
				Rel: child.Rel, Abs: child.Abs, Name: name, Size: child.Stat.Size(),
			})
			if len(out) > scanLimit {
				return nil, apperr.BadRequest("一次最多扫描 " + strconv.Itoa(scanLimit) + " 个文件，请缩小目录范围")
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return fileCompareLocale(out[i].Rel, out[j].Rel) < 0
	})
	return out, nil
}
