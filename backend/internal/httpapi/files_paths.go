package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/pathsafe"
	"github.com/zxecsm/haven/backend/internal/utils/sortkey"
)

/*
文件模块路径安全约定（对齐旧 server/src/modules/files/paths.ts，适配新 .haven 布局）：

- 超级管理员根目录 = <dataDir>；管理员和普通成员 = <dataDir>/.haven/users/<userId>
- .haven 是唯一的内部保留目录，任何用户（含超级管理员）都不能通过文件 API 访问，
  包括逻辑路径和符号链接真实路径
- API 路径永远是 POSIX 风格、以 / 开头；只接受相对根目录的路径，拒绝绝对路径、反斜杠（Windows）、..、NUL
- 逐段 lstat，最终用 realpath 校验是否仍在用户根目录内
- 新建文件名按跨平台安全集合校验（Windows 保留名、非法字符、结尾点/空格）
*/

const fileHiddenDirName = ".haven"

var (
	fileUserIDPattern      = regexp.MustCompile(`^[0-9A-Za-z_-]{16,64}$`)
	fileInvalidNameChars   = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]`)
	fileWindowsReservedRe  = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\..*)?$`)
	fileDangerousMIMERegex = regexp.MustCompile(`(?i)(?:text/html|application/xhtml|(?:application|text)/(?:xml|javascript|ecmascript))`)
)

func fileIsReservedName(name string) bool {
	return pathsafe.IsReservedName(name)
}

// fileIsReservedNameFor 按配置目录访问权限判断根目录下的保留名称是否不可见/不可访问。
func fileIsReservedNameFor(name string, allowConfigDir bool) bool {
	if strings.EqualFold(name, fileHiddenDirName) {
		return !allowConfigDir
	}
	return false
}

func fileAssertValidName(name string) error {
	if name == "" || name == "." || name == ".." {
		return apperr.BadRequest("文件名不合法")
	}
	if jsLength(name) > 255 {
		return apperr.BadRequest("文件名过长")
	}
	if fileInvalidNameChars.MatchString(name) {
		return apperr.BadRequest("文件名包含非法字符")
	}
	if fileWindowsReservedRe.MatchString(name) {
		return apperr.BadRequest("文件名是系统保留名")
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return apperr.BadRequest("文件名不能以点或空格结尾")
	}
	return nil
}

// fileAssertReadableName 是读取已有文件时的宽松校验：POSIX 允许其它应用创建的合法文件名。
func fileAssertReadableName(name string) error {
	if name == "" || name == "." || name == ".." {
		return apperr.BadRequest("文件名不合法")
	}
	if jsLength(name) > 255 {
		return apperr.BadRequest("文件名过长")
	}
	if runtime.GOOS == "windows" {
		if fileInvalidNameChars.MatchString(name) {
			return apperr.BadRequest("文件名包含非法字符")
		}
		if fileWindowsReservedRe.MatchString(name) {
			return apperr.BadRequest("文件名是系统保留名")
		}
		if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
			return apperr.BadRequest("文件名不能以点或空格结尾")
		}
		return nil
	}
	if strings.Contains(name, "/") || strings.ContainsRune(name, '\x00') {
		return apperr.BadRequest("文件名包含非法字符")
	}
	return nil
}

func fileConfigDirDisabledError() error {
	return apperr.New(
		"CONFIG_DIR_DISABLED",
		"配置目录访问已关闭",
		403,
		"请到「设置 → 系统 → 系统设置」中开启“允许访问配置目录”",
	)
}

// fileAllowConfigDir 判断当前用户是否可以通过文件 API 访问 .haven。
// 只有超级管理员且系统配置开启 files.allowConfigDir 时才允许。
func (s *serverState) fileAllowConfigDir(ctx context.Context, userID string) bool {
	if s == nil || s.config == nil || !s.config.Get().Files.AllowConfigDir {
		return false
	}
	if s.db == nil || s.db.Users == nil {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil || row == nil {
		return false
	}
	return userRowIsSuperadmin(row)
}

func fileNormalizeRelRead(input string) (string, error) {
	return fileNormalizeRelReadWith(input, false)
}

func fileNormalizeRelReadWith(input string, allowConfigDir bool) (string, error) {
	if jsLength(input) > 1024 {
		return "", apperr.BadRequest("路径过长")
	}
	if strings.ContainsRune(input, '\x00') {
		return "", apperr.BadRequest("路径不合法")
	}
	if runtime.GOOS == "windows" && strings.Contains(input, "\\") {
		return "", apperr.BadRequest("路径不能包含反斜杠")
	}
	segments := make([]string, 0)
	for _, seg := range strings.Split(input, "/") {
		if seg == "" {
			continue
		}
		if seg == "." || seg == ".." {
			return "", apperr.BadRequest("路径不合法")
		}
		if err := fileAssertReadableName(seg); err != nil {
			return "", err
		}
		segments = append(segments, seg)
	}
	if len(segments) > 0 {
		first := strings.ToLower(segments[0])
		if first == fileHiddenDirName {
			if !allowConfigDir {
				return "", fileConfigDirDisabledError()
			}
		}
	}
	return "/" + strings.Join(segments, "/"), nil
}

func fileJoinRel(parentRel, name string) (string, error) {
	return fileJoinRelWith(parentRel, name, false)
}

func fileJoinRelWith(parentRel, name string, allowConfigDir bool) (string, error) {
	if err := fileAssertValidName(name); err != nil {
		return "", err
	}
	parent, err := fileNormalizeRelReadWith(parentRel, allowConfigDir)
	if err != nil {
		return "", err
	}
	if parent == "/" {
		return fileNormalizeRelReadWith("/"+name, allowConfigDir)
	}
	return fileNormalizeRelReadWith(parent+"/"+name, allowConfigDir)
}

func fileJoinRelRead(parentRel, name string) (string, error) {
	return fileJoinRelReadWith(parentRel, name, false)
}

// fileChildRel 在已知父目录已通过路径校验时直接拼接并校验子项名称，
// 避免对每个目录项重复拆分、规范化整条父路径。
func fileChildRel(parentRel, name string, allowConfigDir bool) (string, error) {
	if err := fileAssertReadableName(name); err != nil {
		return "", err
	}
	if parentRel == "/" {
		if strings.EqualFold(name, fileHiddenDirName) && !allowConfigDir {
			return "", fileConfigDirDisabledError()
		}
		if jsLength(name)+1 > 1024 {
			return "", apperr.BadRequest("路径过长")
		}
		return "/" + name, nil
	}
	if jsLength(parentRel)+1+jsLength(name) > 1024 {
		return "", apperr.BadRequest("路径过长")
	}
	return parentRel + "/" + name, nil
}

func fileJoinRelReadWith(parentRel, name string, allowConfigDir bool) (string, error) {
	if err := fileAssertReadableName(name); err != nil {
		return "", err
	}
	parent, err := fileNormalizeRelReadWith(parentRel, allowConfigDir)
	if err != nil {
		return "", err
	}
	if parent == "/" {
		return fileNormalizeRelReadWith("/"+name, allowConfigDir)
	}
	return fileNormalizeRelReadWith(parent+"/"+name, allowConfigDir)
}

func fileAssertCanCreateAt(parentRel, name string) error {
	return fileAssertCanCreateAtWith(parentRel, name, false)
}

func fileAssertCanCreateAtWith(parentRel, name string, allowConfigDir bool) error {
	parent, err := fileNormalizeRelReadWith(parentRel, allowConfigDir)
	if err != nil {
		return err
	}
	if parent == "/" && fileIsReservedName(name) {
		return apperr.BadRequest("根目录下不能创建系统保留名称")
	}
	return nil
}

func fileParentRel(rel string) (string, error) {
	return fileParentRelWith(rel, false)
}

func fileParentRelWith(rel string, allowConfigDir bool) (string, error) {
	normalized, err := fileNormalizeRelReadWith(rel, allowConfigDir)
	if err != nil {
		return "", err
	}
	if normalized == "/" {
		return "/", nil
	}
	idx := strings.LastIndexByte(normalized, '/')
	if idx <= 0 {
		return "/", nil
	}
	return normalized[:idx], nil
}

func fileBaseName(rel string) string {
	return fileBaseNameWith(rel, false)
}

func fileBaseNameWith(rel string, allowConfigDir bool) string {
	normalized, err := fileNormalizeRelReadWith(rel, allowConfigDir)
	if err != nil || normalized == "/" {
		return ""
	}
	idx := strings.LastIndexByte(normalized, '/')
	return normalized[idx+1:]
}

func fileExtensionOf(name string) string {
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 || dot == len(name)-1 {
		return ""
	}
	return strings.ToLower(name[dot+1:])
}

var fileMimeMap = map[string]string{
	"png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg", "gif": "image/gif",
	"webp": "image/webp", "avif": "image/avif", "bmp": "image/bmp", "ico": "image/x-icon",
	"svg": "image/svg+xml",
	"mp3": "audio/mpeg", "wav": "audio/wav", "ogg": "audio/ogg", "flac": "audio/flac",
	"m4a": "audio/mp4", "aac": "audio/aac", "mp4": "video/mp4", "webm": "video/webm",
	"mkv": "video/x-matroska", "mov": "video/quicktime", "pdf": "application/pdf",
	"zip": "application/zip", "rar": "application/vnd.rar", "7z": "application/x-7z-compressed",
	"tar": "application/x-tar", "gz": "application/gzip", "json": "application/json",
	"xml": "application/xml", "txt": "text/plain", "md": "text/markdown", "css": "text/css",
	"html": "text/html", "js": "text/javascript", "mjs": "text/javascript", "cjs": "text/javascript",
	"map": "application/json", "wasm": "application/wasm", "webmanifest": "application/manifest+json",
	"ts": "text/typescript", "vue": "text/plain", "yml": "text/yaml", "yaml": "text/yaml",
	"csv": "text/csv", "log": "text/plain", "sh": "text/x-shellscript", "py": "text/x-python",
	"go": "text/x-go", "rs": "text/x-rust", "java": "text/x-java", "c": "text/x-c",
	"cpp": "text/x-c++", "h": "text/x-c", "sql": "text/x-sql",
}

func fileMimeOf(name string) string {
	if mime, ok := fileMimeMap[fileExtensionOf(name)]; ok {
		return mime
	}
	return "application/octet-stream"
}

type fileLocaleSortKey struct {
	pinyin string
	lower  string
	raw    string
}

func fileMakeLocaleSortKey(name string) fileLocaleSortKey {
	return fileLocaleSortKey{
		pinyin: sortkey.Pinyin(name),
		lower:  strings.ToLower(name),
		raw:    name,
	}
}

func fileCompareLocaleSortKeys(a, b fileLocaleSortKey) int {
	if a.pinyin < b.pinyin {
		return -1
	}
	if a.pinyin > b.pinyin {
		return 1
	}
	if a.lower < b.lower {
		return -1
	}
	if a.lower > b.lower {
		return 1
	}
	if a.raw < b.raw {
		return -1
	}
	if a.raw > b.raw {
		return 1
	}
	return 0
}

func fileCompareLocale(a, b string) int {
	return fileCompareLocaleSortKeys(fileMakeLocaleSortKey(a), fileMakeLocaleSortKey(b))
}

// fileKnownBinaryExts 中的后缀无需打开文件内容即可判定为二进制文件，
// 列表页对这类文件直接跳过 4KB 内容探测，避免大目录逐文件 open/read。
var fileKnownBinaryExts = map[string]bool{
	"png": true, "jpg": true, "jpeg": true, "gif": true, "webp": true, "avif": true,
	"bmp": true, "ico": true, "tif": true, "tiff": true, "psd": true, "heic": true,
	"mp3": true, "wav": true, "ogg": true, "flac": true, "m4a": true, "aac": true, "ape": true, "wma": true,
	"mp4": true, "webm": true, "mkv": true, "mov": true, "avi": true, "flv": true, "wmv": true, "m4v": true,
	"pdf": true, "doc": true, "docx": true, "xls": true, "xlsx": true, "ppt": true, "pptx": true,
	"zip": true, "rar": true, "7z": true, "tar": true, "gz": true, "bz2": true, "xz": true, "tgz": true,
	"exe": true, "dll": true, "so": true, "dylib": true, "bin": true, "o": true, "a": true, "lib": true,
	"class": true, "jar": true, "wasm": true, "ttf": true, "otf": true, "woff": true, "woff2": true,
	"iso": true, "dmg": true, "img": true, "db": true, "sqlite": true, "sqlite3": true,
}

func fileIsKnownBinaryName(name string) bool {
	return fileKnownBinaryExts[fileExtensionOf(name)]
}

/* --------------------------------- 文本判定 --------------------------------- */

var (
	fileTextCacheMu sync.Mutex
	fileTextCache   = map[string]bool{}
)

const fileTextCacheMax = 5000

func fileIsProbablyTextFile(abs string, size int64, textMaxBytes int64) bool {
	if size == 0 {
		return true
	}
	if size > textMaxBytes {
		return false
	}
	f, err := os.Open(abs)
	if err != nil {
		return false
	}
	defer f.Close()
	limit := int64(4096)
	if size < limit {
		limit = size
	}
	buf := make([]byte, limit)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return false
	}
	sample := buf[:n]
	for _, b := range sample {
		if b == 0 {
			return false
		}
	}
	var text string
	for trim := 0; trim <= 3; trim++ {
		end := len(sample) - trim
		if end < 0 {
			end = 0
		}
		// 采样可能截断末尾多字节字符，去掉尾部 1-3 字节重试
		if utf8.Valid(sample[:end]) {
			text = string(sample[:end])
			break
		}
	}
	if text == "" {
		return false
	}
	control := 0
	runeCount := 0
	for _, r := range text {
		runeCount++
		if r == '\t' || r == '\n' || r == '\r' {
			continue
		}
		if r < 32 || r == 0x7f {
			control++
		}
	}
	if runeCount == 0 {
		return false
	}
	return float64(control)/float64(runeCount) < 0.02
}

func (s *serverState) fileTextMaxBytes() int64 {
	mb := s.config.Get().Limits.Files.TextFileMb
	if mb <= 0 {
		mb = 10
	}
	return int64(mb) * 1024 * 1024
}

func (s *serverState) fileCachedTextKind(abs string, size, mtime int64, textMaxBytes int64) bool {
	key := abs + "\x00" + strconvI64(size) + "\x00" + strconvI64(mtime)
	fileTextCacheMu.Lock()
	if v, ok := fileTextCache[key]; ok {
		fileTextCacheMu.Unlock()
		return v
	}
	fileTextCacheMu.Unlock()
	value := fileIsProbablyTextFile(abs, size, textMaxBytes)
	fileTextCacheMu.Lock()
	if len(fileTextCache) >= fileTextCacheMax {
		// 分批淘汰，避免达到上限时整表清空导致缓存雪崩。
		evict := fileTextCacheMax / 4
		for k := range fileTextCache {
			delete(fileTextCache, k)
			evict--
			if evict <= 0 {
				break
			}
		}
	}
	fileTextCache[key] = value
	fileTextCacheMu.Unlock()
	return value
}

func strconvI64(v int64) string {
	// 避免为简单拼接引入额外格式依赖
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [32]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

/* --------------------------------- 路径解析 --------------------------------- */

type fileWalkBase struct {
	root           string
	rootReal       string
	allowConfigDir bool
}

type fileWalkOptions struct {
	finalMustExist     bool
	finalMustBeDir     bool
	allowExternalFinal bool
	base               *fileWalkBase
}

type fileResolved struct {
	Root           string
	RootReal       string
	Abs            string
	Real           string
	Rel            string
	AllowConfigDir bool
	Stat           os.FileInfo
	TargetStat     os.FileInfo
	LinkTarget     string
	External       bool
}

func fileInfoIsRealDir(info os.FileInfo) bool {
	return info != nil && info.IsDir() && !fileInfoIsSymlink(info)
}

// fileResolveRealPath 解析真实路径；Windows junction/mount point 在 Go 1.26 中
// 不会由 EvalSymlinks 自动跟随，这里通过 Readlink 递归补齐。
func fileResolveRealPath(path string, depth int) (string, error) {
	if depth > 40 {
		return "", errors.New("too many links")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if resolved != "" {
		path = resolved
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if fileInfoIsSymlink(info) {
		target, rlErr := os.Readlink(path)
		if rlErr != nil || target == "" {
			return "", errors.New("broken link")
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		return fileResolveRealPath(filepath.Clean(target), depth+1)
	}
	return path, nil
}

func fileCheckRealAccess(rootReal, realPath string, allowConfigDir bool) error {
	rel, err := filepath.Rel(rootReal, realPath)
	if err != nil {
		return nil
	}
	first := strings.Split(filepath.ToSlash(rel), "/")[0]
	if strings.EqualFold(first, fileHiddenDirName) {
		if allowConfigDir {
			return nil
		}
		return fileConfigDirDisabledError()
	}
	return nil
}

func (s *serverState) fileUserRoot(ctx context.Context, userID string) (string, error) {
	if !fileUserIDPattern.MatchString(userID) {
		return "", apperr.Forbidden("用户标识不合法")
	}
	root := s.paths.UserFilesRoot(userID)
	if s.db != nil && s.db.Users != nil {
		row, err := s.db.Users.FindByID(ctx, userID)
		if err != nil {
			return "", err
		}
		if userRowIsSuperadmin(row) {
			root = s.paths.DataDir
		}
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return "", err
	}
	return root, nil
}

func (s *serverState) fileTrashRoot(userID string) (string, error) {
	if !fileUserIDPattern.MatchString(userID) {
		return "", apperr.Forbidden("用户标识不合法")
	}
	return filepath.Join(s.paths.TrashFilesDir, userID), nil
}

func (s *serverState) fileEnsureTrashRoot(userID string) (string, error) {
	root, err := s.fileTrashRoot(userID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	return root, nil
}

// fileWalkBaseFor 解析一次用户根目录上下文，供批量操作中的多个路径解析复用。
func (s *serverState) fileWalkBaseFor(ctx context.Context, userID string) (*fileWalkBase, error) {
	root, err := s.fileUserRoot(ctx, userID)
	if err != nil {
		return nil, err
	}
	allowConfigDir := s.fileAllowConfigDir(ctx, userID)
	rootReal := root
	if r, err := fileResolveRealPath(root, 0); err == nil {
		rootReal = r
	}
	return &fileWalkBase{root: root, rootReal: rootReal, allowConfigDir: allowConfigDir}, nil
}

func (s *serverState) fileWalk(ctx context.Context, userID, rel string, opts fileWalkOptions) (*fileResolved, error) {
	var root, rootReal string
	var allowConfigDir bool
	if opts.base != nil {
		root = opts.base.root
		rootReal = opts.base.rootReal
		allowConfigDir = opts.base.allowConfigDir
	} else {
		var err error
		base, err := s.fileWalkBaseFor(ctx, userID)
		if err != nil {
			return nil, err
		}
		root = base.root
		rootReal = base.rootReal
		allowConfigDir = base.allowConfigDir
	}
	normalized, err := fileNormalizeRelReadWith(rel, allowConfigDir)
	if err != nil {
		return nil, err
	}
	segments := make([]string, 0)
	for _, seg := range strings.Split(normalized, "/") {
		if seg != "" {
			segments = append(segments, seg)
		}
	}

	current := root
	var finalStat os.FileInfo
	var linkTarget string
	real := rootReal
	external := false

	for index, segment := range segments {
		current = filepath.Join(current, segment)
		isFinal := index == len(segments)-1
		info, lerr := os.Lstat(current)
		if lerr != nil {
			if isFinal && !opts.finalMustExist {
				parentReal, perr := fileResolveRealPath(filepath.Dir(current), 0)
				if perr != nil || !fileIsWithinRoot(rootReal, parentReal) {
					return nil, apperr.Forbidden("路径超出可访问目录")
				}
				if err := fileCheckRealAccess(rootReal, parentReal, allowConfigDir); err != nil {
					return nil, err
				}
				real = filepath.Join(parentReal, segment)
				finalStat = nil
				break
			}
			if errors.Is(lerr, os.ErrNotExist) {
				return nil, apperr.NotFound("文件或目录不存在")
			}
			return nil, apperr.New("FILE_ACCESS_FAILED", "无法访问文件", 500, "读取文件信息失败，请稍后重试")
		}

		resolvedReal, rerr := fileResolveRealPath(current, 0)
		if rerr != nil {
			resolvedReal = ""
		}

		if isFinal {
			finalStat = info
			if fileInfoIsSymlink(info) {
				if target, rlErr := os.Readlink(current); rlErr == nil {
					linkTarget = target
				}
			}
			if resolvedReal != "" {
				accessErr := fileCheckRealAccess(rootReal, resolvedReal, allowConfigDir)
				blocked := accessErr != nil || !fileIsWithinRoot(rootReal, resolvedReal)
				if blocked {
					if !opts.allowExternalFinal {
						if accessErr != nil {
							return nil, accessErr
						}
						return nil, apperr.Forbidden("符号链接指向可访问目录之外")
					}
					external = true
					real = current
				} else {
					real = resolvedReal
				}
			} else {
				external = fileInfoIsSymlink(info)
				real = current
			}
		} else {
			if resolvedReal == "" || !fileIsWithinRoot(rootReal, resolvedReal) {
				return nil, apperr.Forbidden("符号链接指向可访问目录之外")
			}
			if err := fileCheckRealAccess(rootReal, resolvedReal, allowConfigDir); err != nil {
				return nil, err
			}
			target, serr := os.Stat(current)
			if serr != nil || target == nil || !target.IsDir() {
				return nil, apperr.BadRequest("路径中包含非目录")
			}
		}
	}

	if len(segments) == 0 {
		info, lerr := os.Lstat(root)
		if lerr != nil {
			return nil, lerr
		}
		finalStat = info
		real = rootReal
	}

	var targetStat os.FileInfo
	if finalStat != nil && !external {
		if st, serr := os.Stat(current); serr == nil {
			targetStat = st
		}
	}
	if finalStat != nil && fileInfoIsSymlink(finalStat) && targetStat == nil {
		external = true
		if !opts.allowExternalFinal {
			return nil, apperr.Forbidden("符号链接已失效或指向可访问目录之外")
		}
	}
	if opts.finalMustBeDir && finalStat != nil {
		if targetStat == nil || !targetStat.IsDir() {
			return nil, apperr.BadRequest("目标不是目录")
		}
	}
	return &fileResolved{
		Root:           root,
		RootReal:       rootReal,
		Abs:            current,
		Real:           real,
		Rel:            normalized,
		AllowConfigDir: allowConfigDir,
		Stat:           finalStat,
		TargetStat:     targetStat,
		LinkTarget:     linkTarget,
		External:       external,
	}, nil
}

func fileIsWithinRoot(base, target string) bool {
	return pathsafe.IsWithinRoot(base, target)
}

func (s *serverState) fileResolveExisting(ctx context.Context, userID, rel string) (*fileResolved, error) {
	return s.fileWalk(ctx, userID, rel, fileWalkOptions{finalMustExist: true})
}

func (s *serverState) fileResolveExistingDir(ctx context.Context, userID, rel string) (*fileResolved, error) {
	return s.fileWalk(ctx, userID, rel, fileWalkOptions{finalMustExist: true, finalMustBeDir: true})
}

func (s *serverState) fileResolveNewTarget(ctx context.Context, userID, rel string) (*fileResolved, error) {
	allowConfigDir := s.fileAllowConfigDir(ctx, userID)
	normalized, err := fileNormalizeRelReadWith(rel, allowConfigDir)
	if err != nil {
		return nil, err
	}
	if normalized != "/" {
		name := normalized[strings.LastIndexByte(normalized, '/')+1:]
		if err := fileAssertValidName(name); err != nil {
			return nil, err
		}
	}
	return s.fileWalk(ctx, userID, normalized, fileWalkOptions{finalMustExist: false, allowExternalFinal: true})
}

func (s *serverState) fileResolveNewTargetRead(ctx context.Context, userID, rel string) (*fileResolved, error) {
	return s.fileWalk(ctx, userID, rel, fileWalkOptions{finalMustExist: false, allowExternalFinal: true})
}

func (s *serverState) fileResolveExistingWithBase(ctx context.Context, userID, rel string, base *fileWalkBase) (*fileResolved, error) {
	return s.fileWalk(ctx, userID, rel, fileWalkOptions{finalMustExist: true, base: base})
}

func (s *serverState) fileResolveNewTargetReadWithBase(ctx context.Context, userID, rel string, base *fileWalkBase) (*fileResolved, error) {
	return s.fileWalk(ctx, userID, rel, fileWalkOptions{finalMustExist: false, allowExternalFinal: true, base: base})
}

func (s *serverState) fileDescribeEntry(ctx context.Context, userID, rel string) (*fileResolved, error) {
	return s.fileWalk(ctx, userID, rel, fileWalkOptions{finalMustExist: true, allowExternalFinal: true})
}

// fileDescribeEntryWithBase 使用已解析好的根路径上下文描述条目，避免每条结果重复查库与解析根路径。
func (s *serverState) fileDescribeEntryWithBase(ctx context.Context, userID, rel string, base *fileWalkBase) (*fileResolved, error) {
	return s.fileWalk(ctx, userID, rel, fileWalkOptions{
		finalMustExist:     true,
		allowExternalFinal: true,
		base:               base,
	})
}

func (s *serverState) fileDescribeChild(ctx context.Context, userID string, parent *fileResolved, name string) (*fileResolved, error) {
	abs := filepath.Join(parent.Abs, name)
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, nil
	}
	rel, err := fileChildRel(parent.Rel, name, parent.AllowConfigDir)
	if err != nil {
		return nil, err
	}
	if !fileInfoIsSymlink(info) {
		return &fileResolved{
			Root:           parent.Root,
			RootReal:       parent.RootReal,
			Abs:            abs,
			Real:           filepath.Join(parent.Real, name),
			Rel:            rel,
			AllowConfigDir: parent.AllowConfigDir,
			Stat:           info,
			TargetStat:     info,
			External:       false,
		}, nil
	}
	return s.fileWalk(ctx, userID, rel, fileWalkOptions{
		finalMustExist:     true,
		allowExternalFinal: true,
		base: &fileWalkBase{
			root:           parent.Root,
			rootReal:       parent.RootReal,
			allowConfigDir: parent.AllowConfigDir,
		},
	})
}

/* --------------------------------- 条目序列化 --------------------------------- */

type fileListCounts struct {
	Dirs  int `json:"dirs"`
	Files int `json:"files"`
}

type fileTreeEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"`
	key  fileLocaleSortKey
}

type fileTreePage struct {
	Items      []fileTreeEntry `json:"items"`
	NextCursor *string         `json:"nextCursor"`
}

type fileEntry struct {
	Name           string `json:"name"`
	Path           string `json:"path"`
	Kind           string `json:"kind"`
	Size           int64  `json:"size"`
	Mtime          int64  `json:"mtime"`
	Birthtime      int64  `json:"birthtime"`
	Ctime          int64  `json:"ctime"`
	Mime           string `json:"mime"`
	Ext            string `json:"ext"`
	IsText         bool   `json:"isText"`
	Mode           string `json:"mode"`
	ModeText       string `json:"modeText"`
	UID            int    `json:"uid"`
	GID            int    `json:"gid"`
	Nlink          uint32 `json:"nlink"`
	IsSymlink      bool   `json:"isSymlink"`
	HardLink       bool   `json:"hardLink"`
	LinkTarget     string `json:"linkTarget,omitempty"`
	LinkTargetType string `json:"linkTargetType"`
	LinkExternal   bool   `json:"linkExternal"`
	WasSkipped     bool   `json:"wasSkipped,omitempty"`
}

func filePermissionText(mode os.FileMode) string {
	bits := []struct {
		bit  os.FileMode
		char byte
	}{
		{0o400, 'r'}, {0o200, 'w'}, {0o100, 'x'},
		{0o040, 'r'}, {0o020, 'w'}, {0o010, 'x'},
		{0o004, 'r'}, {0o002, 'w'}, {0o001, 'x'},
	}
	out := make([]byte, 0, 9)
	for _, b := range bits {
		if mode&b.bit != 0 {
			out = append(out, b.char)
		} else {
			out = append(out, '-')
		}
	}
	return string(out)
}

func fileModeString(mode os.FileMode) string {
	perm := mode.Perm() & 0o777
	return string([]byte{
		byte('0' + (perm>>6)&7),
		byte('0' + (perm>>3)&7),
		byte('0' + perm&7),
	})
}

func (s *serverState) fileToEntry(resolved *fileResolved, name string, follow bool) *fileEntry {
	if resolved == nil || resolved.Stat == nil {
		return nil
	}
	info := resolved.Stat
	isSymlink := fileInfoIsSymlink(info)
	target := resolved.TargetStat
	external := resolved.External
	kind := "file"
	if follow && !external && target != nil && target.IsDir() {
		kind = "dir"
	}
	displayName := name
	if displayName == "" {
		displayName = fileBaseNameWith(resolved.Rel, resolved.AllowConfigDir)
	}
	var size int64
	if kind == "file" {
		if !follow && isSymlink {
			size = info.Size()
		} else if target != nil {
			size = target.Size()
		} else {
			size = 0
		}
	}
	effective := target
	if external || !follow || effective == nil {
		effective = info
	}
	mtime := effective.ModTime().UnixMilli()
	mime := fileMimeOf(displayName)
	ext := fileExtensionOf(displayName)
	isText := false
	if kind == "dir" {
		mime = "inode/directory"
		ext = ""
	} else if kind == "file" && follow && !external && target != nil {
		if size == 0 {
			isText = true
		} else if !fileIsKnownBinaryName(displayName) {
			isText = s.fileCachedTextKind(resolved.Real, size, mtime, s.fileTextMaxBytes())
		}
	}
	mode := info.Mode().Perm() & 0o777
	nlink := uint32(1)
	if !isSymlink && info.Mode().IsRegular() {
		nlink = fileStatNlink(resolved.Abs, info)
	}
	hardLink := !isSymlink && info.Mode().IsRegular() && nlink > 1
	linkTargetType := "unknown"
	if !external && target != nil {
		if target.IsDir() {
			linkTargetType = "dir"
		} else {
			linkTargetType = "file"
		}
	}
	entry := &fileEntry{
		Name:           displayName,
		Path:           resolved.Rel,
		Kind:           kind,
		Size:           size,
		Mtime:          mtime,
		Birthtime:      fileStatBirthtime(info),
		Ctime:          fileStatCtime(info),
		Mime:           mime,
		Ext:            ext,
		IsText:         isText,
		Mode:           fileModeString(mode),
		ModeText:       filePermissionText(mode),
		UID:            0,
		GID:            0,
		Nlink:          nlink,
		IsSymlink:      isSymlink,
		HardLink:       hardLink,
		LinkTargetType: linkTargetType,
		LinkExternal:   external,
	}
	if resolved.LinkTarget != "" && !external {
		entry.LinkTarget = resolved.LinkTarget
	}
	return entry
}

func fileUniqueNameIn(dirAbs, name string) string {
	index := 1
	candidate := name
	for {
		if _, err := os.Lstat(filepath.Join(dirAbs, candidate)); err != nil {
			break
		}
		index++
		dot := strings.LastIndexByte(name, '.')
		if dot > 0 {
			candidate = name[:dot] + " (" + strconvI64(int64(index)) + ")" + name[dot:]
		} else {
			candidate = name + " (" + strconvI64(int64(index)) + ")"
		}
	}
	return candidate
}

func fileSHA256Hex(input string) string {
	sum := sha256.Sum256([]byte(input))
	return hex.EncodeToString(sum[:])
}
