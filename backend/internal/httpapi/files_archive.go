package httpapi

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

const (
	fileMaxUnzipFiles      = 20000
	fileMaxUnzipBytes      = int64(20) * 1024 * 1024 * 1024
	fileMaxUnzipRatio      = 200
	fileMaxUnzipRatioSlack = int64(32) * 1024 * 1024
)

var fileDriveSegmentPattern = regexp.MustCompile(`^[A-Za-z]:`)

// archiveEntrySegments 做与存储位置无关的路径安全校验与拆分，本地文件与 SFTP 解压共用。
func archiveEntrySegments(entryPath string) ([]string, error) {
	if entryPath == "" || strings.ContainsRune(entryPath, '\x00') {
		return nil, apperr.BadRequest("压缩包内包含非法路径")
	}
	raw := strings.ReplaceAll(entryPath, "\\", "/")
	if strings.HasPrefix(entryPath, "/") || strings.HasPrefix(entryPath, "\\") ||
		strings.HasPrefix(raw, "/") || fileDriveSegmentPattern.MatchString(entryPath) {
		return nil, apperr.BadRequest("压缩包包含非法路径")
	}
	segments := make([]string, 0)
	for _, seg := range strings.Split(raw, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return nil, apperr.BadRequest("压缩包包含路径穿越")
		}
		segments = append(segments, seg)
	}
	for _, seg := range segments {
		if fileDriveSegmentPattern.MatchString(seg) {
			return nil, apperr.BadRequest("压缩包包含非法路径")
		}
	}
	return segments, nil
}

func fileSafeEntrySegments(entryPath string) ([]string, error) {
	segments, err := archiveEntrySegments(entryPath)
	if err != nil {
		return nil, err
	}
	if len(segments) > 0 && fileIsReservedName(segments[0]) {
		return nil, apperr.BadRequest("压缩包包含系统保留目录")
	}
	for _, seg := range segments {
		if err := fileAssertValidName(seg); err != nil {
			return nil, apperr.BadRequest("压缩包内包含非法文件名")
		}
	}
	return segments, nil
}

func fileZipEntryIsDir(fh *zip.FileHeader) bool {
	mode := fh.Mode()
	if mode.IsDir() {
		return true
	}
	return strings.HasSuffix(fh.Name, "/")
}

func fileZipEntryIsSpecial(fh *zip.FileHeader) bool {
	mode := fh.Mode()
	if mode&(os.ModeNamedPipe|os.ModeSocket|os.ModeDevice|os.ModeCharDevice|os.ModeIrregular) != 0 {
		return true
	}
	// 符号链接条目（0o120000）解压时按普通文件写出其目标路径文本，不创建真实链接；
	// 与旧版行为一致，也与 /api/files/zip 生成的条目保持自洽。
	return false
}

func fileZipAddTree(ctx *taskRunContext, zw *zip.Writer, abs, entryName string) error {
	if err := ctx.ThrowIfAborted(); err != nil {
		return err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return apperr.NotFound("要压缩的文件已不存在：" + entryName)
		}
		return err
	}
	if info == nil {
		return apperr.NotFound("要压缩的文件已不存在：" + entryName)
	}
	if fileInfoIsSymlink(info) {
		target, err := os.Readlink(abs)
		if err != nil {
			return err
		}
		if target == "" {
			return apperr.BadRequest("无法读取符号链接目标：" + entryName)
		}
		fh := &zip.FileHeader{Name: entryName, Method: zip.Store}
		fh.SetMode(os.ModeSymlink | 0o777)
		w, err := zw.CreateHeader(fh)
		if err != nil {
			return err
		}
		if _, err := w.Write([]byte(target)); err != nil {
			return err
		}
		ctx.Add(taskProgressAdd{Files: 1, Bytes: int64(len(target)), Detail: taskStrPtr("正在压缩 " + entryName)})
		return nil
	}
	if info.Mode().IsRegular() {
		src, err := os.Open(abs)
		if err != nil {
			return err
		}
		defer src.Close()
		fh := &zip.FileHeader{Name: entryName, Method: zip.Deflate}
		fh.Modified = info.ModTime()
		fh.SetMode(info.Mode())
		w, err := zw.CreateHeader(fh)
		if err != nil {
			return err
		}
		buf := make([]byte, 128*1024)
		for {
			if err := ctx.ThrowIfAborted(); err != nil {
				return err
			}
			n, readErr := src.Read(buf)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					return werr
				}
				ctx.Add(taskProgressAdd{Bytes: int64(n), Detail: taskStrPtr("正在压缩 " + entryName)})
			}
			if readErr != nil {
				if errors.Is(readErr, io.EOF) {
					break
				}
				return readErr
			}
		}
		ctx.Add(taskProgressAdd{Files: 1, Detail: taskStrPtr("正在压缩 " + entryName)})
		return nil
	}
	if info.IsDir() {
		entries, err := os.ReadDir(abs)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			name := entryName
			if !strings.HasSuffix(name, "/") {
				name += "/"
			}
			fh := &zip.FileHeader{Name: name, Method: zip.Store}
			fh.Modified = info.ModTime()
			fh.SetMode(os.ModeDir | info.Mode().Perm())
			if _, err := zw.CreateHeader(fh); err != nil {
				return err
			}
			ctx.Add(taskProgressAdd{Files: 1, Detail: taskStrPtr("正在压缩 " + entryName)})
			return nil
		}
		for _, entry := range entries {
			if err := ctx.ThrowIfAborted(); err != nil {
				return err
			}
			if err := fileZipAddTree(ctx, zw, filepath.Join(abs, entry.Name()), entryName+"/"+entry.Name()); err != nil {
				return err
			}
		}
	}
	return nil
}

// fileResolveUniqueArchiveTarget 在父目录内按 name、name (2)、name (3) 寻找不存在的归档目标；
// folder=true 时编号追加在末尾（文件夹），否则保留最后一个扩展名（.zip）。
func (s *serverState) fileResolveUniqueArchiveTarget(ctx context.Context, userID, parentRel, name string, allowConfigDir, folder bool) (*fileResolved, error) {
	for index := 1; index <= 1000; index++ {
		candidate := name
		if index > 1 {
			if folder {
				candidate = fmt.Sprintf("%s (%d)", name, index)
			} else {
				candidate = fileIndexedName(name, index)
			}
		}
		rel, err := fileJoinRelWith(parentRel, candidate, allowConfigDir)
		if err != nil {
			return nil, err
		}
		target, err := s.fileResolveNewTarget(ctx, userID, rel)
		if err != nil {
			return nil, err
		}
		_, statErr := os.Lstat(target.Abs)
		if statErr == nil {
			continue
		}
		if os.IsNotExist(statErr) {
			return target, nil
		}
		return nil, statErr
	}
	return nil, apperr.BadRequest("同名文件过多，无法生成唯一名称")
}

func (s *serverState) fileZipPaths(ctx context.Context, userID string, rels []string, destRel, name string, tctx *taskRunContext) (map[string]any, error) {
	if err := fileAssertValidName(name); err != nil {
		return nil, err
	}
	if !strings.HasSuffix(strings.ToLower(name), ".zip") {
		name += ".zip"
	}
	dest, err := s.fileResolveExistingDir(ctx, userID, destRel)
	if err != nil {
		return nil, err
	}
	if err := fileAssertCanCreateAtWith(dest.Rel, name, dest.AllowConfigDir); err != nil {
		return nil, err
	}
	rels, err = fileNormalizeBatchRels(rels, dest.AllowConfigDir)
	if err != nil {
		return nil, err
	}
	if len(rels) == 0 {
		return nil, apperr.BadRequest("请选择要压缩的文件")
	}
	target, err := s.fileResolveUniqueArchiveTarget(ctx, userID, dest.Rel, name, dest.AllowConfigDir, false)
	if err != nil {
		return nil, err
	}

	temp, err := s.fileNewTempPath(userID, "zip")
	if err != nil {
		return nil, err
	}
	output, err := os.OpenFile(temp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			_ = os.Remove(temp)
		}
	}()
	zw := zip.NewWriter(output)
	tctx.Set(taskProgressUpdate{Detail: taskStrPtr("正在压缩 " + name)})
	usedNames := map[string]bool{}
	for _, rel := range rels {
		if err := tctx.ThrowIfAborted(); err != nil {
			_ = zw.Close()
			_ = output.Close()
			return nil, err
		}
		source, err := s.fileDescribeEntry(ctx, userID, rel)
		if err != nil {
			_ = zw.Close()
			_ = output.Close()
			return nil, err
		}
		if source.Rel == "/" {
			_ = zw.Close()
			_ = output.Close()
			return nil, apperr.BadRequest("不能压缩根目录")
		}
		baseName := fileBaseNameWith(source.Rel, source.AllowConfigDir)
		entryName := baseName
		// 从不同目录选中的同名项需要重命名顶层条目，否则压缩包内会出现重复路径而无法解压。
		isDir := fileInfoIsRealDir(source.Stat)
		for index := 2; usedNames[strings.ToLower(entryName)]; index++ {
			if isDir {
				entryName = fmt.Sprintf("%s (%d)", baseName, index)
			} else {
				entryName = fileIndexedName(baseName, index)
			}
		}
		usedNames[strings.ToLower(entryName)] = true
		if err := fileZipAddTree(tctx, zw, source.Abs, entryName); err != nil {
			_ = zw.Close()
			_ = output.Close()
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		_ = output.Close()
		return nil, err
	}
	if err := output.Close(); err != nil {
		return nil, err
	}
	if err := tctx.ThrowIfAborted(); err != nil {
		return nil, err
	}
	moved := false
	for attempt := 0; attempt < 100; attempt++ {
		err = fileMoveFileExclusive(temp, target.Abs, nil)
		if err == nil {
			moved = true
			break
		}
		if !fileIsExistsErr(err) {
			return nil, err
		}
		// 并发任务占用了同名目标时，重新取下一个可用编号。
		target, err = s.fileResolveUniqueArchiveTarget(ctx, userID, dest.Rel, name, dest.AllowConfigDir, false)
		if err != nil {
			return nil, err
		}
	}
	if !moved {
		return nil, apperr.Conflict("同名文件过多，无法生成唯一名称")
	}
	success = true
	s.fileMarkChanged(userID, target.Rel)
	tctx.Set(taskProgressUpdate{
		FilesDone: taskI64Ptr(1), FilesTotal: taskI64Ptr(1),
		Detail: taskStrPtr("压缩完成"),
	})
	return map[string]any{"path": target.Rel}, nil
}

func fileUnzipRatioLimit(archiveSize, maxBytes int64, ratio int) int64 {
	if archiveSize < 0 {
		archiveSize = 0
	}
	if ratio <= 0 {
		ratio = fileMaxUnzipRatio
	}
	if maxBytes < fileMaxUnzipRatioSlack {
		return maxBytes
	}
	if archiveSize > (maxBytes-fileMaxUnzipRatioSlack)/int64(ratio) {
		return maxBytes
	}
	limit := archiveSize*int64(ratio) + fileMaxUnzipRatioSlack
	if limit > maxBytes {
		limit = maxBytes
	}
	return limit
}

func (s *serverState) fileUnzipFile(ctx context.Context, userID, rel string, destRel *string, tctx *taskRunContext) (result map[string]any, retErr error) {
	source, err := s.fileResolveExisting(ctx, userID, rel)
	if err != nil {
		return nil, err
	}
	if source.TargetStat == nil || !source.TargetStat.Mode().IsRegular() {
		return nil, apperr.BadRequest("只能解压文件")
	}
	if !strings.HasSuffix(strings.ToLower(rel), ".zip") {
		return nil, apperr.BadRequest("只支持 zip 压缩包")
	}
	allowConfigDir := source.AllowConfigDir
	var parentRel, folder string
	if destRel != nil && strings.TrimSpace(*destRel) != "" {
		normalized, err := fileNormalizeRelReadWith(strings.TrimSpace(*destRel), allowConfigDir)
		if err != nil {
			return nil, err
		}
		if normalized == "/" {
			return nil, apperr.BadRequest("目标路径无效")
		}
		parentRel, err = fileParentRelWith(normalized, allowConfigDir)
		if err != nil {
			return nil, err
		}
		folder = fileBaseNameWith(normalized, allowConfigDir)
		if folder == "" {
			return nil, apperr.BadRequest("目标路径无效")
		}
	} else {
		folder = fileBaseNameWith(source.Rel, allowConfigDir)
		if len(folder) >= 4 && strings.EqualFold(folder[len(folder)-4:], ".zip") {
			folder = folder[:len(folder)-4]
		}
		if folder == "" {
			folder = "解压文件"
		}
		parentRel, err = fileParentRelWith(source.Rel, allowConfigDir)
		if err != nil {
			return nil, err
		}
	}
	parent, err := s.fileResolveExistingDir(ctx, userID, parentRel)
	if err != nil {
		return nil, err
	}
	allowConfigDir = parent.AllowConfigDir
	var target *fileResolved
	createdTarget := false
	for attempt := 0; attempt < 100; attempt++ {
		target, err = s.fileResolveUniqueArchiveTarget(ctx, userID, parent.Rel, folder, allowConfigDir, true)
		if err != nil {
			return nil, err
		}
		if err := os.Mkdir(target.Abs, 0o755); err != nil {
			if fileIsExistsErr(err) || os.IsExist(err) {
				continue
			}
			return nil, err
		}
		createdTarget = true
		break
	}
	if !createdTarget {
		return nil, apperr.Conflict("同名文件夹过多，无法生成唯一名称")
	}
	created := true
	defer func() {
		if created {
			if cleanupErr := os.RemoveAll(target.Abs); cleanupErr != nil {
				retErr = errors.Join(retErr, fmt.Errorf("解压失败且清理临时目录失败: %w", cleanupErr))
			}
		}
	}()

	reader, err := zip.OpenReader(source.Real)
	if err != nil {
		return nil, apperr.BadRequest("压缩包格式不正确")
	}
	defer reader.Close()
	files := reader.File
	maxUnzipFiles, maxUnzipBytes, maxUnzipRatio := s.fileUnzipLimits()
	if len(files) > maxUnzipFiles {
		return nil, apperr.BadRequest(fmt.Sprintf("压缩包内文件数量超过上限（%d）", maxUnzipFiles))
	}
	var declaredBytes uint64
	maxDeclared := uint64(maxUnzipBytes)
	for _, fh := range files {
		if fh.UncompressedSize64 > maxDeclared || declaredBytes > maxDeclared-fh.UncompressedSize64 {
			return nil, apperr.BadRequest("压缩包解压后体积超过上限")
		}
		declaredBytes += fh.UncompressedSize64
	}
	archiveSize := source.TargetStat.Size()
	if archiveSize < 0 {
		archiveSize = 0
	}
	ratioLimit := fileUnzipRatioLimit(archiveSize, maxUnzipBytes, maxUnzipRatio)
	if declaredBytes > uint64(ratioLimit) {
		return nil, apperr.BadRequest("压缩包压缩比异常，已拒绝解压")
	}

	var processed, totalBytes int64
	for _, fh := range files {
		if err := tctx.ThrowIfAborted(); err != nil {
			return nil, err
		}
		segments, err := fileSafeEntrySegments(fh.Name)
		if err != nil {
			return nil, err
		}
		if len(segments) == 0 {
			continue
		}
		if fileZipEntryIsSpecial(&fh.FileHeader) {
			return nil, apperr.BadRequest("压缩包包含不支持的文件类型（如设备、管道等特殊文件）")
		}
		destination := target.Abs
		for _, seg := range segments {
			destination = filepath.Join(destination, seg)
		}
		if !fileIsWithinRoot(target.Abs, destination) {
			return nil, apperr.BadRequest("压缩包包含路径穿越")
		}
		if fileZipEntryIsDir(&fh.FileHeader) {
			if err := os.MkdirAll(destination, 0o755); err != nil {
				return nil, err
			}
		} else {
			if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
				return nil, err
			}
			in, err := fh.Open()
			if err != nil {
				return nil, apperr.BadRequest("压缩包文件损坏")
			}
			out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if err != nil {
				_ = in.Close()
				if fileIsExistsErr(err) || os.IsExist(err) {
					return nil, apperr.Conflict("压缩包内存在重复条目")
				}
				return nil, err
			}
			buf := make([]byte, 128*1024)
			copyErr := error(nil)
			for {
				if abortErr := tctx.ThrowIfAborted(); abortErr != nil {
					copyErr = abortErr
					break
				}
				n, readErr := in.Read(buf)
				if n > 0 {
					totalBytes += int64(n)
					if totalBytes > maxUnzipBytes {
						copyErr = apperr.BadRequest("压缩包解压后体积超过上限")
						break
					}
					if totalBytes > ratioLimit {
						copyErr = apperr.BadRequest("压缩包压缩比异常，已拒绝解压")
						break
					}
					if _, werr := out.Write(buf[:n]); werr != nil {
						copyErr = werr
						break
					}
				}
				if readErr != nil {
					if errors.Is(readErr, io.EOF) {
						break
					}
					copyErr = apperr.BadRequest("压缩包文件损坏")
					break
				}
			}
			_ = in.Close()
			closeErr := out.Close()
			if copyErr != nil {
				return nil, copyErr
			}
			if closeErr != nil {
				return nil, closeErr
			}
		}
		processed++
		tctx.Set(taskProgressUpdate{
			FilesDone: taskI64Ptr(processed), FilesTotal: taskI64Ptr(int64(len(files))),
			Detail: taskStrPtr("正在解压 " + fh.Name),
		})
	}
	tctx.Set(taskProgressUpdate{
		FilesDone: taskI64Ptr(int64(len(files))), FilesTotal: taskI64Ptr(int64(len(files))),
		Detail: taskStrPtr("解压完成"),
	})
	s.fileMarkChanged(userID, target.Rel)
	created = false
	return map[string]any{"path": target.Rel}, nil
}
