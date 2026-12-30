package httpapi

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/pkg/sftp"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

const sshSFTPArchiveChunkSize = 128 * 1024

// sshSFTPUniqueDirTarget 在目录内寻找不冲突的目录名：name、name (2)、name (3)……
func sshSFTPUniqueDirTarget(sftpClient *sftp.Client, parentDir, name string) (string, string, error) {
	for index := 1; index <= 1000; index++ {
		candidate := name
		if index > 1 {
			candidate = fmt.Sprintf("%s (%d)", name, index)
		}
		full := sshSFTPJoinPath(parentDir, candidate)
		_, err := sftpClient.Lstat(full)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return full, candidate, nil
			}
			return "", "", err
		}
	}
	return "", "", apperr.Conflict("同名文件夹过多，无法生成唯一名称")
}

func sshSFTPArchiveEntryName(sourcePath string) (string, error) {
	base := path.Base(strings.TrimSuffix(sshSFTPNormalizePath(sourcePath), "/"))
	if base == "" || base == "." || base == "/" {
		return "", apperr.BadRequest("无效的源路径")
	}
	return base, nil
}

func sshSFTPZipAddTree(tctx *taskRunContext, sftpClient *sftp.Client, zw *zip.Writer, src, entryName, skipPath string) error {
	if err := tctx.ThrowIfAborted(); err != nil {
		return err
	}
	src = sshSFTPNormalizePath(src)
	if skipPath != "" && src == sshSFTPNormalizePath(skipPath) {
		return nil
	}
	info, err := sftpClient.Lstat(src)
	if err != nil {
		return sshSFTPTaskError(tctx, err)
	}
	mode := info.Mode()
	if mode&os.ModeSymlink != 0 {
		linkTarget, err := sftpClient.ReadLink(src)
		if err != nil {
			return sshSFTPTaskError(tctx, err)
		}
		if linkTarget == "" {
			return nil
		}
		fh := &zip.FileHeader{Name: entryName, Method: zip.Store}
		fh.SetMode(os.ModeSymlink | 0o777)
		w, err := zw.CreateHeader(fh)
		if err != nil {
			return err
		}
		if _, err := w.Write([]byte(linkTarget)); err != nil {
			return err
		}
		tctx.Add(taskProgressAdd{Files: 1, Bytes: int64(len(linkTarget)), Detail: taskStrPtr("正在压缩 " + entryName)})
		return nil
	}
	if info.Mode().IsRegular() {
		srcFile, err := sftpClient.Open(src)
		if err != nil {
			return sshSFTPTaskError(tctx, err)
		}
		defer srcFile.Close()
		fh := &zip.FileHeader{Name: entryName, Method: zip.Deflate}
		fh.Modified = info.ModTime()
		fh.SetMode(info.Mode())
		w, err := zw.CreateHeader(fh)
		if err != nil {
			return err
		}
		buf := make([]byte, sshSFTPArchiveChunkSize)
		for {
			if err := tctx.ThrowIfAborted(); err != nil {
				return err
			}
			n, readErr := srcFile.Read(buf)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					return werr
				}
				tctx.Add(taskProgressAdd{Bytes: int64(n), Detail: taskStrPtr("正在压缩 " + entryName)})
			}
			if readErr != nil {
				if errors.Is(readErr, io.EOF) {
					break
				}
				return sshSFTPTaskError(tctx, readErr)
			}
		}
		tctx.Add(taskProgressAdd{Files: 1, Detail: taskStrPtr("正在压缩 " + entryName)})
		return nil
	}
	if info.IsDir() {
		entries, err := sftpClient.ReadDir(src)
		if err != nil {
			return sshSFTPTaskError(tctx, err)
		}
		names := make([]string, 0, len(entries))
		children := make(map[string]string, len(entries))
		for _, entry := range entries {
			name := entry.Name()
			if name == "" || name == "." || name == ".." || sshSFTPIsInternalArtifactName(name) {
				continue
			}
			full := sshSFTPJoinPath(src, name)
			if skipPath != "" && full == sshSFTPNormalizePath(skipPath) {
				continue
			}
			names = append(names, name)
			children[name] = full
		}
		if len(names) == 0 {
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
			tctx.Add(taskProgressAdd{Files: 1, Detail: taskStrPtr("正在压缩 " + entryName)})
			return nil
		}
		for _, name := range names {
			if err := tctx.ThrowIfAborted(); err != nil {
				return err
			}
			if err := sshSFTPZipAddTree(tctx, sftpClient, zw, children[name], entryName+"/"+name, skipPath); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *serverState) sshSFTPZipTask(userID, sessionID string, paths []string, destDir, name string, tctx *taskRunContext) (map[string]any, error) {
	sess, mgr, err := s.sshSFTPTaskSession(userID, sessionID)
	if err != nil {
		return nil, err
	}
	defer mgr.endActivity(sess)
	sftpClient := sess.sftp

	cleanName, err := sshSFTPSanitizeName(name)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(strings.ToLower(cleanName), ".zip") {
		cleanName += ".zip"
	}
	cleanName, err = sshSFTPSanitizeName(cleanName)
	if err != nil {
		return nil, apperr.BadRequest("压缩包名称过长")
	}

	dir := sshSFTPNormalizePath(destDir)
	dirInfo, err := sftpClient.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !dirInfo.IsDir() {
		return nil, apperr.BadRequest("目标路径不是目录")
	}

	for _, raw := range paths {
		if sshSFTPNormalizePath(raw) == "/" {
			return nil, apperr.BadRequest("不能压缩根目录")
		}
	}
	sources := sshSFTPNormalizeBatchPaths(paths)
	if len(sources) == 0 {
		return nil, apperr.BadRequest("请先选择要压缩的文件或文件夹")
	}
	sourceInfos := make(map[string]os.FileInfo, len(sources))
	for _, source := range sources {
		info, err := sftpClient.Lstat(source)
		if err != nil {
			return nil, err
		}
		sourceInfos[source] = info
	}

	target, finalName, err := sshSFTPUniqueTarget(sftpClient, dir, cleanName)
	if err != nil {
		return nil, err
	}
	tmp := sshSFTPTempPath(target)
	out, err := sftpClient.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return nil, err
	}
	tmpClosed := false
	success := false
	defer func() {
		if !tmpClosed {
			_ = out.Close()
		}
		if !success {
			_ = sftpClient.Remove(tmp)
		}
	}()

	zw := zip.NewWriter(out)
	tctx.Set(taskProgressUpdate{Detail: taskStrPtr("正在压缩 " + finalName)})
	usedNames := make(map[string]bool, len(sources))
	for _, source := range sources {
		if err := tctx.ThrowIfAborted(); err != nil {
			_ = zw.Close()
			return nil, err
		}
		baseName, err := sshSFTPArchiveEntryName(source)
		if err != nil {
			_ = zw.Close()
			return nil, err
		}
		info := sourceInfos[source]
		isDir := info != nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
		entryName := baseName
		// 从不同目录选中的同名项需要重命名顶层条目，否则压缩包内会出现重复路径而无法解压。
		for index := 2; usedNames[strings.ToLower(entryName)]; index++ {
			if isDir {
				entryName = fmt.Sprintf("%s (%d)", baseName, index)
			} else {
				entryName = sshSFTPIndexedName(baseName, index)
			}
		}
		usedNames[strings.ToLower(entryName)] = true
		if err := sshSFTPZipAddTree(tctx, sftpClient, zw, source, entryName, tmp); err != nil {
			_ = zw.Close()
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	if err := out.Close(); err != nil {
		tmpClosed = true
		return nil, err
	}
	tmpClosed = true
	if err := tctx.ThrowIfAborted(); err != nil {
		return nil, err
	}

	renamed := false
	for attempt := 0; attempt < 100; attempt++ {
		if err := sftpClient.Rename(tmp, target); err != nil {
			if _, exists, statErr := sshSFTPLstat(sftpClient, target); statErr == nil && exists {
				target, finalName, err = sshSFTPUniqueTarget(sftpClient, dir, cleanName)
				if err != nil {
					return nil, err
				}
				continue
			}
			return nil, err
		}
		renamed = true
		break
	}
	if !renamed {
		return nil, apperr.Conflict("同名文件过多，无法生成唯一名称")
	}
	success = true
	tctx.Set(taskProgressUpdate{
		FilesDone: taskI64Ptr(1), FilesTotal: taskI64Ptr(1),
		Detail: taskStrPtr("压缩完成"),
	})
	return map[string]any{"path": target}, nil
}

func sshSFTPArchiveSafeSegments(entryPath string) ([]string, error) {
	segments, err := archiveEntrySegments(entryPath)
	if err != nil {
		return nil, err
	}
	for _, seg := range segments {
		clean, err := sshSFTPSanitizeName(seg)
		if err != nil || clean != seg {
			return nil, apperr.BadRequest("压缩包内包含非法文件名")
		}
	}
	return segments, nil
}

func (s *serverState) sshSFTPUnzipTask(userID, sessionID, archivePath string, dest *string, tctx *taskRunContext) (result map[string]any, retErr error) {
	sess, mgr, err := s.sshSFTPTaskSession(userID, sessionID)
	if err != nil {
		return nil, err
	}
	defer mgr.endActivity(sess)
	sftpClient := sess.sftp

	source := sshSFTPNormalizePath(archivePath)
	if source == "/" {
		return nil, apperr.BadRequest("只能解压文件")
	}
	if !strings.HasSuffix(strings.ToLower(source), ".zip") {
		return nil, apperr.BadRequest("只支持 zip 压缩包")
	}
	info, err := sftpClient.Stat(source)
	if err != nil {
		return nil, err
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return nil, apperr.BadRequest("只能解压文件")
	}

	var parentDir, folder string
	if dest != nil && strings.TrimSpace(*dest) != "" {
		normalized := sshSFTPNormalizePath(strings.TrimSpace(*dest))
		if normalized == "/" {
			return nil, apperr.BadRequest("目标路径无效")
		}
		parentDir = sshSFTPNormalizePath(path.Dir(normalized))
		folder = path.Base(strings.TrimSuffix(normalized, "/"))
		if folder == "" || folder == "." || folder == "/" || folder == ".." {
			return nil, apperr.BadRequest("目标路径无效")
		}
	} else {
		parentDir = sshSFTPNormalizePath(path.Dir(source))
		folder = path.Base(source)
		if len(folder) >= 4 && strings.EqualFold(folder[len(folder)-4:], ".zip") {
			folder = folder[:len(folder)-4]
		}
		if folder == "" {
			folder = "解压文件"
		}
	}
	if clean, err := sshSFTPSanitizeName(folder); err != nil || clean != folder {
		return nil, apperr.BadRequest("目标路径无效")
	}
	parentInfo, err := sftpClient.Stat(parentDir)
	if err != nil {
		return nil, err
	}
	if !parentInfo.IsDir() {
		return nil, apperr.BadRequest("目标路径不是目录")
	}

	target := ""
	createdTarget := false
	for attempt := 0; attempt < 100; attempt++ {
		candidate, _, err := sshSFTPUniqueDirTarget(sftpClient, parentDir, folder)
		if err != nil {
			return nil, err
		}
		if err := sftpClient.Mkdir(candidate); err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			if _, exists, statErr := sshSFTPLstat(sftpClient, candidate); statErr == nil && exists {
				continue
			}
			return nil, err
		}
		target = candidate
		createdTarget = true
		break
	}
	if !createdTarget {
		return nil, apperr.Conflict("同名文件夹过多，无法生成唯一名称")
	}
	success := false
	defer func() {
		if !success {
			if cleanupErr := sshSFTPRemovePath(sftpClient, target); cleanupErr != nil {
				retErr = errors.Join(retErr, fmt.Errorf("解压失败且清理临时目录失败: %w", cleanupErr))
			}
		}
	}()

	remoteFile, err := sftpClient.Open(source)
	if err != nil {
		return nil, err
	}
	defer remoteFile.Close()
	reader, err := zip.NewReader(remoteFile, info.Size())
	if err != nil {
		return nil, apperr.BadRequest("压缩包格式不正确")
	}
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
	archiveSize := info.Size()
	if archiveSize < 0 {
		archiveSize = 0
	}
	ratioLimit := fileUnzipRatioLimit(archiveSize, maxUnzipBytes, maxUnzipRatio)
	if declaredBytes > uint64(ratioLimit) {
		return nil, apperr.BadRequest("压缩包压缩比异常，已拒绝解压")
	}

	var processed, totalBytes int64
	seenEntries := make(map[string]bool, len(files))
	for _, fh := range files {
		if err := tctx.ThrowIfAborted(); err != nil {
			return nil, err
		}
		segments, err := sshSFTPArchiveSafeSegments(fh.Name)
		if err != nil {
			return nil, err
		}
		if len(segments) == 0 {
			continue
		}
		entryKey := strings.Join(segments, "/")
		if seenEntries[entryKey] {
			return nil, apperr.Conflict("压缩包内存在重复条目")
		}
		seenEntries[entryKey] = true
		if fileZipEntryIsSpecial(&fh.FileHeader) {
			return nil, apperr.BadRequest("压缩包包含不支持的文件类型（如设备、管道等特殊文件）")
		}
		destination := target
		for _, seg := range segments {
			destination = sshSFTPJoinPath(destination, seg)
		}
		if fileZipEntryIsDir(&fh.FileHeader) {
			if err := sftpClient.MkdirAll(destination); err != nil {
				return nil, sshSFTPTaskError(tctx, err)
			}
		} else {
			destParent := sshSFTPNormalizePath(path.Dir(destination))
			if err := sftpClient.MkdirAll(destParent); err != nil {
				return nil, sshSFTPTaskError(tctx, err)
			}
			if _, exists, statErr := sshSFTPLstat(sftpClient, destination); statErr != nil {
				return nil, statErr
			} else if exists {
				return nil, apperr.Conflict("压缩包内存在重复条目")
			}
			in, err := fh.Open()
			if err != nil {
				return nil, apperr.BadRequest("压缩包文件损坏")
			}
			out, err := sftpClient.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
			if err != nil {
				_ = in.Close()
				if errors.Is(err, os.ErrExist) {
					return nil, apperr.Conflict("压缩包内存在重复条目")
				}
				if _, exists, statErr := sshSFTPLstat(sftpClient, destination); statErr == nil && exists {
					return nil, apperr.Conflict("压缩包内存在重复条目")
				}
				return nil, sshSFTPTaskError(tctx, err)
			}
			buf := make([]byte, sshSFTPArchiveChunkSize)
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
						copyErr = sshSFTPTaskError(tctx, werr)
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
				return nil, sshSFTPTaskError(tctx, closeErr)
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
	success = true
	return map[string]any{"path": target}, nil
}
