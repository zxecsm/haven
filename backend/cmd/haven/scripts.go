package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/password"
	secretutil "github.com/zxecsm/haven/backend/internal/utils/secret"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const (
	demoPassword      = "demo-pass-1234"
	demoSharePassword = "share-pass-1234"
	demoFileDir       = "test-data"
	demoTag           = "测试数据"
	demoTagPrefix     = "测试数据%"
)

func runSetSuperadmin(args []string) int {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		fmt.Println("用法：haven set-superadmin <username>")
		fmt.Println("将指定启用用户设为超级管理员；仅在当前不存在超级管理员时允许。")
		return 0
	}
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		fmt.Fprintln(os.Stderr, "用法：haven set-superadmin <username>")
		return 1
	}
	username := strings.TrimSpace(args[0])
	env := config.LoadEnv()
	paths := config.NewPaths(env.DataDir)
	if err := paths.Ensure(); err != nil {
		fmt.Fprintf(os.Stderr, "初始化数据目录失败: %v\n", err)
		return 1
	}
	ctx := context.Background()
	database, err := db.Open(paths.DBFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "打开数据库失败: %v\n", err)
		return 1
	}
	defer func() { _ = database.Close() }()
	if _, err := database.Migrate(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "数据库迁移失败: %v\n", err)
		return 1
	}
	target, err := database.Users.FindByUsername(ctx, username)
	if err != nil {
		fmt.Fprintf(os.Stderr, "查询用户失败: %v\n", err)
		return 1
	}
	if target == nil {
		fmt.Fprintf(os.Stderr, "用户不存在：%s\n", username)
		return 1
	}
	if target.Status != "active" {
		fmt.Fprintf(os.Stderr, "用户已被停用，无法设为超级管理员：%s\n", username)
		return 1
	}
	if target.IsSuperadmin == 1 {
		fmt.Printf("%s 已经是超级管理员\n", target.Username)
		return 0
	}
	current, err := database.Users.FindSuperadmin(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "查询超级管理员失败: %v\n", err)
		return 1
	}
	if current != nil {
		fmt.Fprintf(os.Stderr, "已存在超级管理员 %s，超级管理员不允许转移\n", current.Username)
		return 1
	}
	if _, err := database.Users.SetSuperadmin(ctx, target.ID); err != nil {
		fmt.Fprintf(os.Stderr, "设置超级管理员失败: %v\n", err)
		return 1
	}
	fmt.Printf("已将 %s 设为超级管理员\n", target.Username)
	return 0
}

func runResetTwoFactor(args []string) int {
	assumeYes := false
	var username string
	for _, arg := range args {
		switch arg {
		case "--help", "-h", "help":
			fmt.Println("用法：haven reset-2fa <username> [--yes]")
			fmt.Println("清空指定用户的两步验证密钥与恢复码，并删除其全部会话；用于丢失验证器的兜底。")
			return 0
		case "--yes", "-y":
			assumeYes = true
		default:
			if username == "" && !strings.HasPrefix(arg, "-") {
				username = strings.TrimSpace(arg)
				continue
			}
			fmt.Fprintf(os.Stderr, "未知参数：%s\n", arg)
			return 1
		}
	}
	if username == "" {
		fmt.Fprintln(os.Stderr, "用法：haven reset-2fa <username> [--yes]")
		return 1
	}
	if !assumeYes {
		fmt.Printf("将清空用户 %s 的两步验证密钥与恢复码，并删除其全部会话，确认继续？[y/N] ", username)
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		answer := strings.ToLower(strings.TrimSpace(line))
		if answer != "y" && answer != "yes" {
			fmt.Println("已取消")
			return 1
		}
	}
	env := config.LoadEnv()
	paths := config.NewPaths(env.DataDir)
	if err := paths.Ensure(); err != nil {
		fmt.Fprintf(os.Stderr, "初始化数据目录失败: %v\n", err)
		return 1
	}
	ctx := context.Background()
	database, err := db.Open(paths.DBFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "打开数据库失败: %v\n", err)
		return 1
	}
	defer func() { _ = database.Close() }()
	if _, err := database.Migrate(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "数据库迁移失败: %v\n", err)
		return 1
	}
	target, err := database.Users.FindByUsername(ctx, username)
	if err != nil {
		fmt.Fprintf(os.Stderr, "查询用户失败: %v\n", err)
		return 1
	}
	if target == nil {
		fmt.Fprintf(os.Stderr, "用户不存在：%s\n", username)
		return 1
	}
	if target.TwoFAEnabled != 1 && target.TwoFASecret == "" {
		fmt.Printf("%s 未开启两步验证\n", target.Username)
		return 0
	}
	if _, err := database.Users.SetTwoFactor(ctx, target.ID, "", false); err != nil {
		fmt.Fprintf(os.Stderr, "重置两步验证失败: %v\n", err)
		return 1
	}
	if _, err := database.Sessions.DeleteByUser(ctx, target.ID); err != nil {
		fmt.Fprintf(os.Stderr, "删除会话失败: %v\n", err)
		return 1
	}
	fmt.Printf("已重置 %s 的两步验证（含恢复码）并删除其全部会话，请重新登录\n", target.Username)
	return 0
}

func runSeedDemo(args []string) int {
	force := false
	for _, arg := range args {
		switch arg {
		case "--force", "-f":
			force = true
		case "--help", "-h", "help":
			fmt.Println("用法：haven seed-demo [--force]")
			fmt.Println("生成一套覆盖主要功能的演示数据；默认只执行一次，--force 会先清理上一次生成的演示数据。")
			fmt.Println("演示账号密码：demo-pass-1234（demo_friend_001、demo_stranger_001 等）")
			return 0
		}
	}
	env := config.LoadEnv()
	paths := config.NewPaths(env.DataDir)
	if err := paths.Ensure(); err != nil {
		fmt.Fprintf(os.Stderr, "初始化数据目录失败: %v\n", err)
		return 1
	}
	store, err := config.NewStore(paths, env)
	if err != nil {
		fmt.Fprintf(os.Stderr, "加载配置失败: %v\n", err)
		return 1
	}
	ctx := context.Background()
	database, err := db.Open(paths.DBFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "打开数据库失败: %v\n", err)
		return 1
	}
	defer func() { _ = database.Close() }()
	if _, err := database.Migrate(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "数据库迁移失败: %v\n", err)
		return 1
	}
	marker := filepath.Join(paths.HiddenDir, "demo-seed.json")
	markerExists := false
	if _, err := os.Stat(marker); err == nil {
		markerExists = true
	}
	if markerExists && !force {
		fmt.Printf("测试数据已存在：%s\n", marker)
		fmt.Println("如需重新生成，请执行：npm run seed:demo -- --force（直接运行二进制时为：haven seed-demo --force）")
		return 0
	}
	admin, err := pickSeedAdmin(ctx, database)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	needsCleanup := markerExists && force
	if !markerExists {
		residue, err := hasDemoResidue(ctx, database)
		if err != nil {
			fmt.Fprintf(os.Stderr, "检查旧测试数据失败: %v\n", err)
			return 1
		}
		needsCleanup = residue
	}
	if needsCleanup {
		fmt.Print("开始清理旧的测试数据…\n\n")
		if err := cleanupDemoData(ctx, database, paths, store, admin.ID); err != nil {
			fmt.Fprintf(os.Stderr, "清理旧测试数据失败: %v\n", err)
			return 1
		}
		fmt.Println("已清理上一次生成的测试数据")
	}
	if err := seedDemoData(ctx, database, paths, store, admin, marker, env.DataDir); err != nil {
		fmt.Fprintf(os.Stderr, "生成测试数据失败: %v\n", err)
		return 1
	}
	return 0
}

func pickSeedAdmin(ctx context.Context, database *db.DB) (*db.UserRow, error) {
	if row, err := database.Users.FindByUsername(ctx, "admin"); err != nil {
		return nil, err
	} else if row != nil {
		return row, nil
	}
	if super, err := database.Users.FindSuperadmin(ctx); err != nil {
		return nil, err
	} else if super != nil && super.Status == "active" {
		return super, nil
	}
	active, err := database.Users.ListActive(ctx)
	if err != nil {
		return nil, err
	}
	if len(active) > 0 {
		return active[0], nil
	}
	return nil, fmt.Errorf("没有可用的管理员账号，请先启动一次服务创建初始管理员")
}

func hasDemoResidue(ctx context.Context, database *db.DB) (bool, error) {
	var exists int
	err := database.SQL.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM user
		WHERE username LIKE 'demo_admin_%' OR username LIKE 'demo_friend_%' OR username LIKE 'demo_stranger_%'
	)`).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists == 1, nil
}

func demoUserExists(ctx context.Context, database *db.DB, username string) (*db.UserRow, error) {
	return database.Users.FindByUsername(ctx, username)
}

func ensureDemoUser(ctx context.Context, database *db.DB, username, displayName, role, passwordHash string) (*db.UserRow, error) {
	existing, err := demoUserExists(ctx, database, username)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}
	return database.Users.Create(ctx, db.CreateUserInput{
		ID:           id.New(),
		Username:     username,
		DisplayName:  displayName,
		PasswordHash: passwordHash,
		Role:         role,
	})
}

func cleanupDemoData(ctx context.Context, database *db.DB, paths config.Paths, store *config.Store, adminID string) error {
	// 先清理演示媒体记录关联的 library_ref，避免删除行后遗留引用
	refDeletes := []string{
		`DELETE FROM library_ref WHERE owner_type = 'image' AND owner_id IN (SELECT id FROM image_host WHERE user_id = ? AND title LIKE ?)`,
		`DELETE FROM library_ref WHERE owner_type = 'wallpaper' AND owner_id IN (SELECT id FROM wallpaper WHERE user_id = ? AND title LIKE ?)`,
		`DELETE FROM library_ref WHERE owner_type IN ('music','music_cover','music_video') AND owner_id IN (SELECT id FROM music_track WHERE user_id = ? AND title LIKE ?)`,
		`DELETE FROM library_ref WHERE owner_type = 'search_engine_icon' AND owner_id IN (SELECT id FROM search_engine WHERE user_id = ? AND name LIKE ?)`,
	}
	for _, q := range refDeletes {
		if _, err := database.SQL.ExecContext(ctx, q, adminID, demoTagPrefix); err != nil {
			return err
		}
	}

	// 聊天会话：演示用户参与的单聊 + 演示群聊
	rows, err := database.SQL.QueryContext(ctx, `SELECT id, type, name, direct_key FROM chat_conversation`)
	if err != nil {
		return err
	}
	type convRow struct {
		id        string
		typ       string
		name      string
		directKey string
	}
	var conversations []convRow
	for rows.Next() {
		var c convRow
		if err := rows.Scan(&c.id, &c.typ, &c.name, &c.directKey); err != nil {
			_ = rows.Close()
			return err
		}
		conversations = append(conversations, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	demoUserIDs := map[string]bool{}
	userRows, err := database.SQL.QueryContext(ctx, `SELECT id FROM user WHERE username LIKE 'demo_friend_%' OR username LIKE 'demo_stranger_%' OR username LIKE 'demo_admin_%'`)
	if err != nil {
		return err
	}
	for userRows.Next() {
		var uid string
		if err := userRows.Scan(&uid); err != nil {
			_ = userRows.Close()
			return err
		}
		demoUserIDs[uid] = true
	}
	if err := userRows.Err(); err != nil {
		_ = userRows.Close()
		return err
	}
	_ = userRows.Close()
	for _, c := range conversations {
		remove := false
		if c.typ == "group" && (strings.HasPrefix(c.name, demoTag) || strings.HasPrefix(c.name, "虚拟列表演示")) {
			remove = true
		}
		if c.directKey != "" {
			if c.directKey == adminID+":"+adminID {
				remove = true
			} else {
				for _, part := range strings.Split(c.directKey, ":") {
					if demoUserIDs[part] {
						remove = true
						break
					}
				}
			}
		}
		if remove {
			if _, err := database.SQL.ExecContext(ctx, "DELETE FROM chat_conversation WHERE id = ?", c.id); err != nil {
				return err
			}
		}
	}
	if _, err := database.SQL.ExecContext(ctx, `DELETE FROM user WHERE username LIKE 'demo_friend_%' OR username LIKE 'demo_stranger_%' OR username LIKE 'demo_admin_%'`); err != nil {
		return err
	}

	statements := []string{
		`DELETE FROM chat_conversation WHERE type = 'group' AND name LIKE '测试数据%'`,
		`DELETE FROM note WHERE user_id = ? AND title LIKE ?`,
		`DELETE FROM notebook WHERE user_id = ? AND name LIKE ?`,
		`DELETE FROM tag WHERE user_id = ? AND id NOT IN (SELECT tag_id FROM note_tag)`,
		`DELETE FROM bookmark WHERE user_id = ? AND title LIKE ?`,
		`DELETE FROM bmk_group WHERE user_id = ? AND name LIKE ?`,
		`DELETE FROM reminder WHERE user_id = ? AND title LIKE ?`,
		`DELETE FROM notification WHERE user_id = ? AND title LIKE ?`,
		`DELETE FROM share WHERE user_id = ? AND title LIKE ?`,
		`DELETE FROM ssh_host WHERE user_id = ? AND title LIKE ?`,
		`DELETE FROM ssh_group WHERE user_id = ? AND name LIKE ?`,
		`DELETE FROM ssh_quick_group WHERE user_id = ? AND title LIKE ?`,
		`DELETE FROM ssh_quick_command WHERE user_id = ? AND title LIKE ?`,
		`DELETE FROM task WHERE user_id = ? AND title LIKE ?`,
		`DELETE FROM search_engine WHERE user_id = ? AND name LIKE ?`,
		`DELETE FROM search_preference WHERE user_id = ?`,
		`DELETE FROM session WHERE user_id = ? AND user_agent LIKE 'DemoBrowser/%'`,
		`DELETE FROM image_host WHERE user_id = ? AND title LIKE ?`,
		`DELETE FROM wallpaper WHERE user_id = ? AND title LIKE ?`,
		`DELETE FROM music_track WHERE user_id = ? AND title LIKE ?`,
		`DELETE FROM music_playlist WHERE user_id = ? AND name LIKE ?`,
		`DELETE FROM file_favorite WHERE user_id = ? AND (path = '/test-data' OR path LIKE '/test-data/%')`,
		`DELETE FROM file_history WHERE user_id = ? AND (path = '/test-data' OR path LIKE '/test-data/%')`,
		`DELETE FROM file_draft WHERE user_id = ? AND (path = '/test-data' OR path LIKE '/test-data/%')`,
		`DELETE FROM file_revision WHERE user_id = ? AND (path = '/test-data' OR path LIKE '/test-data/%')`,
	}
	noPrefix := map[int]bool{0: true, 3: true, 15: true}
	for index, q := range statements {
		var args []any
		switch {
		case noPrefix[index]:
			args = []any{adminID}
		default:
			args = []any{adminID, demoTagPrefix}
		}
		if _, err := database.SQL.ExecContext(ctx, q, args...); err != nil {
			return err
		}
	}
	if _, err := database.SQL.ExecContext(ctx, `DELETE FROM search_history WHERE user_id = ? AND (query LIKE ? OR query LIKE 'https://example.com/demo/%')`, adminID, demoTagPrefix); err != nil {
		return err
	}
	if _, err := database.SQL.ExecContext(ctx, `DELETE FROM music_playback WHERE user_id = ? AND track_id IN (SELECT id FROM music_track WHERE user_id = ? AND title LIKE ?)`, adminID, adminID, demoTagPrefix); err != nil {
		return err
	}
	if _, err := database.SQL.ExecContext(ctx, `DELETE FROM clipboard WHERE user_id = ? AND source = 'demo'`, adminID); err != nil {
		return err
	}

	// 文件管理器测试目录与回收站
	trashDir := filepath.Join(paths.TrashFilesDir, adminID)
	trashRows, err := database.SQL.QueryContext(ctx, `SELECT id, trash_path FROM file_trash WHERE user_id = ? AND (original_path = '/test-data' OR original_path LIKE '/test-data/%')`, adminID)
	if err == nil {
		type trRow struct{ id, path string }
		var trs []trRow
		for trashRows.Next() {
			var r trRow
			if scanErr := trashRows.Scan(&r.id, &r.path); scanErr == nil {
				trs = append(trs, r)
			}
		}
		_ = trashRows.Close()
		for _, r := range trs {
			_ = os.RemoveAll(filepath.Join(trashDir, r.path))
			_, _ = database.SQL.ExecContext(ctx, "DELETE FROM file_trash WHERE id = ?", r.id)
		}
	}
	_ = os.RemoveAll(filepath.Join(paths.UserFilesRoot(adminID), demoFileDir))
	_ = os.Remove(filepath.Join(paths.LogsDir, "demo-seed.log"))
	_ = os.Remove(markerPath(paths))
	return nil
}

func markerPath(paths config.Paths) string {
	return filepath.Join(paths.HiddenDir, "demo-seed.json")
}

func demoMakePNG(width, height int, r, g, b uint8) []byte {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	fill := color.RGBA{R: r, G: g, B: b, A: 0xff}
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, fill)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func demoMakeWav(frequency float64, seconds float64) []byte {
	sampleRate := 8000
	samples := int(math.Floor(float64(sampleRate) * seconds))
	dataSize := samples * 2
	buf := bytes.NewBuffer(make([]byte, 0, 44+dataSize))
	buf.WriteString("RIFF")
	_ = binary.Write(buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(buf, binary.LittleEndian, uint32(dataSize))
	for index := 0; index < samples; index++ {
		envelope := math.Min(1, math.Min(float64(index)/200.0, float64(samples-index)/400.0))
		sample := math.Sin(2*math.Pi*frequency*float64(index)/float64(sampleRate)) * 7000 * envelope
		_ = binary.Write(buf, binary.LittleEndian, int16(math.Round(sample)))
	}
	return buf.Bytes()
}

func formatSeedCount(label string, count any) {
	fmt.Printf("  %-14v %v\n", label, count)
}

func seedDemoData(ctx context.Context, database *db.DB, paths config.Paths, store *config.Store, admin *db.UserRow, marker, dataDir string) error {
	adminID := admin.ID
	now := timeutil.NowMs()
	day := int64(24 * 60 * 60 * 1000)

	passwordHash, err := password.Hash(demoPassword)
	if err != nil {
		return err
	}
	sharePasswordHash, err := password.Hash(demoSharePassword)
	if err != nil {
		return err
	}

	// 管理员资料与通知设置
	forwardHeaders := `{"X-Demo":"haven"}`
	forwardBody := `{"title":"{{title}}","text":"{{text}}","event":"{{event}}"}`
	forwardMethod := "POST"
	forwardContentType := "application/json"
	forwardKinds := "chat,presence,reminder"
	forwardURL := "http://127.0.0.1:9/demo-webhook"
	stealth := false
	allowRemote := true
	forwardEnabled := false
	receiveEnabled := true
	receiveToken := "demo-receive-" + strings.ToLower(adminID[len(adminID)-8:])
	if _, err := database.Users.UpdateProfile(ctx, adminID, db.UserPatch{
		Stealth: &stealth, AllowRemoteLogin: &allowRemote, ForwardEnabled: &forwardEnabled,
		ForwardURL: &forwardURL, ForwardMethod: &forwardMethod, ForwardHeaders: &forwardHeaders,
		ForwardBody: &forwardBody, ForwardContentType: &forwardContentType, ForwardKinds: &forwardKinds,
		ReceiveEnabled: &receiveEnabled, ReceiveToken: &receiveToken,
	}); err != nil {
		return err
	}

	fmt.Printf("数据目录：%s\n", dataDir)
	fmt.Printf("管理账号：%s (%s)\n", admin.Username, admin.DisplayName)
	fmt.Print("开始生成测试数据…\n\n")
	formatSeedCount("管理员资料", 1)

	const (
		demoAdminCount = 4
		friendCount    = 32
		strangerCount  = 32
	)
	demoAdmins := make([]*db.UserRow, 0, demoAdminCount)
	friends := make([]*db.UserRow, 0, friendCount)
	strangers := make([]*db.UserRow, 0, strangerCount)
	for i := 1; i <= demoAdminCount; i++ {
		username := fmt.Sprintf("demo_admin_%03d", i)
		row, err := ensureDemoUser(ctx, database, username, fmt.Sprintf("%s管理员 %03d", demoTag, i), "admin", passwordHash)
		if err != nil {
			return err
		}
		demoAdmins = append(demoAdmins, row)
	}
	for i := 1; i <= friendCount; i++ {
		username := fmt.Sprintf("demo_friend_%03d", i)
		row, err := ensureDemoUser(ctx, database, username, fmt.Sprintf("%s好友 %03d", demoTag, i), "member", passwordHash)
		if err != nil {
			return err
		}
		friends = append(friends, row)
	}
	for i := 1; i <= strangerCount; i++ {
		username := fmt.Sprintf("demo_stranger_%03d", i)
		row, err := ensureDemoUser(ctx, database, username, fmt.Sprintf("%s搜索用户 %03d", demoTag, i), "member", passwordHash)
		if err != nil {
			return err
		}
		strangers = append(strangers, row)
	}
	if len(demoAdmins) > 0 {
		_, _ = database.Users.SetStatus(ctx, demoAdmins[len(demoAdmins)-1].ID, "disabled")
	}
	for i := 1; i <= 24 && len(strangers) >= i; i++ {
		_, _ = database.Users.SetStatus(ctx, strangers[strangerCount-i].ID, "disabled")
	}
	if err := database.WithTx(ctx, func(tx *sql.Tx) error {
		for i, friend := range friends {
			idx := i + 1
			created := now - int64(idx)*60_000
			remark := ""
			if idx%5 == 0 {
				remark = fmt.Sprintf("备注 %03d", idx)
			}
			muted := 0
			if idx%7 == 0 {
				muted = 1
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO friendship (user_id, friend_id, remark, muted, created_at) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(user_id, friend_id) DO NOTHING`, adminID, friend.ID, remark, muted, created); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO friendship (user_id, friend_id, remark, muted, created_at) VALUES (?, ?, '', 0, ?)
				ON CONFLICT(user_id, friend_id) DO NOTHING`, friend.ID, adminID, created); err != nil {
				return err
			}
			if idx%13 == 0 {
				if _, err := tx.ExecContext(ctx, "UPDATE user SET stealth = 1 WHERE id = ?", friend.ID); err != nil {
					return err
				}
			}
		}
		// 好友申请：待处理 + 历史
		for i := 0; i < 12; i++ {
			from := strangers[i%len(strangers)]
			at := now - int64(i+1)*3_600_000
			if _, err := tx.ExecContext(ctx, `INSERT INTO friend_request (id, from_id, to_id, status, created_at, updated_at)
				VALUES (?, ?, ?, 'pending', ?, ?)`, id.New(), from.ID, adminID, at, at); err != nil {
				return err
			}
		}
		for i := 12; i < 20; i++ {
			to := strangers[i%len(strangers)]
			at := now - int64(i+1)*3_600_000
			if _, err := tx.ExecContext(ctx, `INSERT INTO friend_request (id, from_id, to_id, status, created_at, updated_at)
				VALUES (?, ?, ?, 'pending', ?, ?)`, id.New(), adminID, to.ID, at, at); err != nil {
				return err
			}
		}
		for i := 20; i < 28; i++ {
			to := strangers[i%len(strangers)]
			at := now - int64(i+1)*day
			status := "rejected"
			if i%2 == 0 {
				status = "cancelled"
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO friend_request (id, from_id, to_id, status, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?)`, id.New(), adminID, to.ID, status, at, at+3_600_000); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	formatSeedCount("用户", demoAdminCount+friendCount+strangerCount)
	formatSeedCount("好友/陌生人", fmt.Sprintf("%d/%d", friendCount, strangerCount))
	formatSeedCount("好友申请", 28)

	// 聊天：文件传输助手 + 单聊 + 群聊
	chatMessages := 0
	insertMessage := func(tx *sql.Tx, convID, fromID, content string, at int64) (string, error) {
		msgID := id.New()
		if _, err := tx.ExecContext(ctx, `INSERT INTO chat_message (id, conversation_id, from_id, type, content, meta, duration, created_at)
			VALUES (?, ?, ?, 'text', ?, '', 0, ?)`, msgID, convID, fromID, content, at); err != nil {
			return "", err
		}
		chatMessages++
		return msgID, nil
	}
	insertThread := func(tx *sql.Tx, userID, convID, peerID, lastMsgID, fromID, content string, at int64, unread int) error {
		preview := truncateSeedText(content, 80)
		var peerArg any
		if peerID != "" {
			peerArg = peerID
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO chat_thread
			(user_id, conversation_id, peer_id, last_message_id, last_message_at, last_message_kind, last_message_preview, last_message_from, unread, last_read_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 'text', ?, ?, ?, ?, ?)
			ON CONFLICT(user_id, conversation_id) DO UPDATE SET last_message_id = excluded.last_message_id,
			  last_message_at = excluded.last_message_at, last_message_preview = excluded.last_message_preview,
			  last_message_from = excluded.last_message_from, unread = excluded.unread, updated_at = excluded.updated_at`,
			userID, convID, peerArg, lastMsgID, at, preview, fromID, unread, now, at)
		return err
	}
	selfKey := adminID + ":" + adminID
	selfConvID := id.New()
	if err := database.WithTx(ctx, func(tx *sql.Tx) error {
		var existingID string
		err := tx.QueryRowContext(ctx, `SELECT id FROM chat_conversation WHERE direct_key = ? AND type = 'direct'`, selfKey).Scan(&existingID)
		if err == nil {
			selfConvID = existingID
		} else if err == sql.ErrNoRows {
			if _, err := tx.ExecContext(ctx, `INSERT INTO chat_conversation (id, type, name, avatar, announcement, owner_id, direct_key, member_count, created_at, updated_at)
				VALUES (?, 'direct', '', '', '', NULL, ?, 1, ?, ?)`, selfConvID, selfKey, now-30*day, now); err != nil {
				return err
			}
		} else {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO chat_member (conversation_id, user_id, role, muted, nickname, joined_at, joined_rowid)
			VALUES (?, ?, 'member', 0, '', ?, 0)`, selfConvID, adminID, now-30*day); err != nil {
			return err
		}
		var lastID, lastContent string
		var lastAt int64 = now
		for i := 1; i <= 8; i++ {
			at := now - int64(8-i)*90_000
			content := fmt.Sprintf("%s文件传输助手消息 #%d", demoTag, i)
			msgID, err := insertMessage(tx, selfConvID, adminID, content, at)
			if err != nil {
				return err
			}
			lastID, lastContent, lastAt = msgID, content, at
		}
		return insertThread(tx, adminID, selfConvID, adminID, lastID, adminID, lastContent, lastAt, 0)
	}); err != nil {
		return err
	}
	directConversations := 1
	for i, friend := range friends {
		idx := i + 1
		var directKey string
		if adminID < friend.ID {
			directKey = adminID + ":" + friend.ID
		} else {
			directKey = friend.ID + ":" + adminID
		}
		convID := id.New()
		startAt := now - int64(idx)*day - 4*3_600_000
		if err := database.WithTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `INSERT INTO chat_conversation (id, type, name, avatar, announcement, owner_id, direct_key, member_count, created_at, updated_at)
				VALUES (?, 'direct', '', '', '', NULL, ?, 2, ?, ?)`, convID, directKey, startAt, startAt+3*61_000); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO chat_member (conversation_id, user_id, role, muted, nickname, joined_at, joined_rowid)
				VALUES (?, ?, 'member', 0, '', ?, 0), (?, ?, 'member', 0, '', ?, 0)`,
				convID, adminID, startAt, convID, friend.ID, startAt); err != nil {
				return err
			}
			var lastID, lastContent, lastFrom string
			var lastAt int64
			for m := 1; m <= 3; m++ {
				at := startAt + int64(m)*61_000
				fromID := friend.ID
				if m%3 == 0 {
					fromID = adminID
				}
				content := fmt.Sprintf("%s消息 #%d-%d", demoTag, idx, m)
				msgID, err := insertMessage(tx, convID, fromID, content, at)
				if err != nil {
					return err
				}
				lastID, lastContent, lastFrom, lastAt = msgID, content, fromID, at
			}
			if err := insertThread(tx, adminID, convID, friend.ID, lastID, lastFrom, lastContent, lastAt, idx%3); err != nil {
				return err
			}
			return insertThread(tx, friend.ID, convID, adminID, lastID, lastFrom, lastContent, lastAt, 0)
		}); err != nil {
			return err
		}
		directConversations++
	}

	groupCount := 3
	for g := 1; g <= groupCount; g++ {
		groupID := id.New()
		name := fmt.Sprintf("%s群聊 %03d", demoTag, g)
		var lastID, lastContent string
		var lastAt int64 = now - int64(g)*day
		if err := database.WithTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `INSERT INTO chat_conversation (id, type, name, avatar, announcement, owner_id, direct_key, member_count, created_at, updated_at)
				VALUES (?, 'group', ?, '', ?, ?, '', ?, ?, ?)`,
				groupID, name, demoTag+"群公告：欢迎测试群聊。", adminID, 6, now-int64(g)*day, now); err != nil {
				return err
			}
			for m := 0; m < 5; m++ {
				role := "member"
				if m == 0 {
					role = "owner"
				}
				memberID := friends[(g*3+m)%len(friends)].ID
				if m == 0 {
					memberID = adminID
				}
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO chat_member (conversation_id, user_id, role, muted, nickname, joined_at, joined_rowid)
					VALUES (?, ?, ?, 0, '', ?, 0)`, groupID, memberID, role, now-int64(g)*day); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE chat_conversation SET member_count = (SELECT COUNT(*) FROM chat_member WHERE conversation_id = ? AND left_at IS NULL) WHERE id = ?`, groupID, groupID); err != nil {
				return err
			}
			for m := 1; m <= 6; m++ {
				at := now - int64(g)*day - int64(6-m)*120_000
				fromID := friends[(g*5+m)%len(friends)].ID
				content := fmt.Sprintf("%s群消息 #%d-%d", demoTag, g, m)
				msgID, err := insertMessage(tx, groupID, fromID, content, at)
				if err != nil {
					return err
				}
				lastID, lastContent, lastAt = msgID, content, at
			}
			rows, err := tx.QueryContext(ctx, "SELECT user_id FROM chat_member WHERE conversation_id = ? AND left_at IS NULL", groupID)
			if err != nil {
				return err
			}
			var members []string
			for rows.Next() {
				var uid string
				if err := rows.Scan(&uid); err != nil {
					_ = rows.Close()
					return err
				}
				members = append(members, uid)
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			_ = rows.Close()
			for _, uid := range members {
				unread := 0
				if uid == adminID && g%2 == 0 {
					unread = g + 1
				}
				if err := insertThread(tx, uid, groupID, "", lastID, adminID, lastContent, lastAt, unread); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	formatSeedCount("聊天消息", chatMessages)
	formatSeedCount("群聊", groupCount)

	// 通知
	notificationCount := 20
	if err := database.WithTx(ctx, func(tx *sql.Tx) error {
		kinds := []string{"chat", "friend", "reminder", "share", "system"}
		apps := map[string]string{"chat": "chat", "friend": "chat", "reminder": "reminders", "share": "shares", "system": "system"}
		for i := 1; i <= notificationCount; i++ {
			at := now - int64(i)*5*60_000
			kind := kinds[i%len(kinds)]
			title := fmt.Sprintf("%s通知 %03d %s", demoTag, i, kind)
			body := fmt.Sprintf("%s第 %d 条通知，类型 %s，用于测试筛选和列表展示。", demoTag, i, kind)
			payload, _ := json.Marshal(map[string]any{"demo": true, "index": i, "kind": kind})
			var readAt any
			if i%2 == 0 {
				readAt = at + 30_000
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO notification
				(id, user_id, kind, title, body, app, payload, dedupe_key, ref_type, ref_id, read_at, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, '', '', '', ?, ?, ?)`,
				id.New(), adminID, kind, title, body, apps[kind], string(payload), readAt, at, at); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	formatSeedCount("通知", notificationCount)

	// 笔记 / 分类 / 标签
	notebookIDs := make([]string, 0, 9)
	noteCount := 30
	activeNoteIDs := make([]string, 0, noteCount)
	if err := database.WithTx(ctx, func(tx *sql.Tx) error {
		for i := 1; i <= 6; i++ {
			nbID := id.New()
			if _, err := tx.ExecContext(ctx, `INSERT INTO notebook (id, user_id, parent_id, name, sort_order, created_at, updated_at)
				VALUES (?, ?, NULL, ?, ?, ?, ?)`, nbID, adminID, fmt.Sprintf("%s分类 %03d", demoTag, i), i*1024, now, now); err != nil {
				return err
			}
			notebookIDs = append(notebookIDs, nbID)
		}
		for i := 0; i < 3; i++ {
			childID := id.New()
			if _, err := tx.ExecContext(ctx, `INSERT INTO notebook (id, user_id, parent_id, name, sort_order, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)`, childID, adminID, notebookIDs[i], fmt.Sprintf("%s子分类 %03d", demoTag, i+1), 1024, now, now); err != nil {
				return err
			}
			notebookIDs = append(notebookIDs, childID)
		}
		deletedRoot := id.New()
		deletedChild := id.New()
		deletedAt := now - 2*day
		if _, err := tx.ExecContext(ctx, `INSERT INTO notebook (id, user_id, parent_id, name, sort_order, created_at, updated_at, deleted_at)
			VALUES (?, ?, NULL, ?, ?, ?, ?, ?)`, deletedRoot, adminID, demoTag+"已删除分类", 99*1024, now, now, deletedAt); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO notebook (id, user_id, parent_id, name, sort_order, created_at, updated_at, deleted_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, deletedChild, adminID, deletedRoot, demoTag+"已删除子分类", 1024, now, now, deletedAt); err != nil {
			return err
		}
		tagIDs := map[string]string{}
		getTag := func(name string) (string, error) {
			if tid, ok := tagIDs[name]; ok {
				return tid, nil
			}
			tid := id.New()
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO tag (id, user_id, name, created_at) VALUES (?, ?, ?, ?)`, tid, adminID, name, now); err != nil {
				return "", err
			}
			var existing string
			if err := tx.QueryRowContext(ctx, "SELECT id FROM tag WHERE user_id = ? AND name = ?", adminID, name).Scan(&existing); err != nil {
				return "", err
			}
			tagIDs[name] = existing
			return existing, nil
		}
		noteTags := []string{"技术", "生活", "读书", "工作", "灵感"}
		createNote := func(title, content, status string, notebookID *string, parentID *string, tags []string, at int64, deletedAt *int64) (string, error) {
			noteID := id.New()
			excerpt := truncateSeedText(strings.ReplaceAll(content, "\n", " "), 120)
			tagsText := strings.Join(tags, " ")
			pinned := 0
			if strings.Contains(title, "001") {
				pinned = 1
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO note
				(id, user_id, notebook_id, parent_note_id, title, content, excerpt, tags_text, pinned, status, sort_order, created_at, updated_at, deleted_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
				noteID, adminID, notebookID, parentID, title, content, excerpt, tagsText, pinned, status, at, at, deletedAt); err != nil {
				return "", err
			}
			for _, tagName := range tags {
				tid, err := getTag(tagName)
				if err != nil {
					return "", err
				}
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO note_tag (note_id, tag_id) VALUES (?, ?)`, noteID, tid); err != nil {
					return "", err
				}
			}
			return noteID, nil
		}
		for i := 1; i <= 3; i++ {
			nbArg := deletedRoot
			if i%2 == 0 {
				nbArg = deletedChild
			}
			if _, err := createNote(fmt.Sprintf("%s已删除分类下的笔记 %03d", demoTag, i),
				fmt.Sprintf("# 已删除分类中的笔记 %d\n\n用于测试分类回收站。", i),
				"active", &nbArg, nil, []string{demoTag, "回收站分类"}, now-int64(i)*3_600_000, nil); err != nil {
				return err
			}
		}
		for i := 1; i <= noteCount; i++ {
			var notebookID *string
			if i%17 != 0 {
				nb := notebookIDs[(i*3)%len(notebookIDs)]
				notebookID = &nb
			}
			tags := []string{demoTag, fmt.Sprintf("分组%d", (i%10)+1), noteTags[i%len(noteTags)]}
			contentVariants := []string{
				fmt.Sprintf("# %s笔记 %03d\n\n这是一段用于测试搜索和正文展示的内容。", demoTag, i),
				fmt.Sprintf("# %s笔记 %03d\n\n## 小节\n\n- 第一项\n- 第二项\n\n```ts\nconst demo = %d;\n```", demoTag, i, i),
				fmt.Sprintf("# %s笔记 %03d\n\n> 引用内容\n\n支持 **粗体**、*斜体* 和链接。", demoTag, i),
			}
			content := contentVariants[i%len(contentVariants)]
			status := "active"
			var deletedAt *int64
			if i > noteCount-5 {
				status = "trashed"
				dt := now - int64(i)*3_600_000
				deletedAt = &dt
			} else if i%11 == 0 {
				status = "archived"
			}
			at := now - int64(i)*3_600_000
			noteID, err := createNote(fmt.Sprintf("%s笔记 %03d", demoTag, i), content, status, notebookID, nil, tags, at, deletedAt)
			if err != nil {
				return err
			}
			if status == "active" {
				activeNoteIDs = append(activeNoteIDs, noteID)
				if i%4 == 0 {
					revContent := fmt.Sprintf("%s\n\n历史版本 v1", content)
					if _, err := tx.ExecContext(ctx, `INSERT INTO note_revision (id, user_id, note_id, title, content, size, created_at)
						VALUES (?, ?, ?, ?, ?, ?, ?)`, id.New(), adminID, noteID, fmt.Sprintf("%s笔记 %03d v1", demoTag, i), revContent, len(revContent), at-3_600_000); err != nil {
						return err
					}
				}
			}
		}
		// 子笔记
		for i := 0; i < 4 && len(activeNoteIDs) > 0; i++ {
			parent := activeNoteIDs[i%len(activeNoteIDs)]
			for c := 1; c <= 2; c++ {
				if _, err := createNote(fmt.Sprintf("%s子笔记 %03d-%d", demoTag, i+1, c),
					fmt.Sprintf("# 子笔记 %d-%d", i+1, c), "active", nil, &parent, []string{demoTag, "子笔记"}, now, nil); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	formatSeedCount("笔记", noteCount+11)
	formatSeedCount("笔记分类", 11)

	// 书签 / 分组
	bookmarkCount := 30
	if err := database.WithTx(ctx, func(tx *sql.Tx) error {
		groupIDs := make([]string, 0, 8)
		for i := 1; i <= 6; i++ {
			gid := id.New()
			if _, err := tx.ExecContext(ctx, `INSERT INTO bmk_group (id, user_id, parent_id, name, icon, sort_order, created_at, updated_at)
				VALUES (?, ?, NULL, ?, '', ?, ?, ?)`, gid, adminID, fmt.Sprintf("%s分组 %03d", demoTag, i), i*1024, now, now); err != nil {
				return err
			}
			groupIDs = append(groupIDs, gid)
		}
		for i := 0; i < 3; i++ {
			gid := id.New()
			if _, err := tx.ExecContext(ctx, `INSERT INTO bmk_group (id, user_id, parent_id, name, icon, sort_order, created_at, updated_at)
				VALUES (?, ?, ?, ?, '', 1024, ?, ?)`, gid, adminID, groupIDs[i], fmt.Sprintf("%s子分组 %03d", demoTag, i+1), now, now); err != nil {
				return err
			}
			groupIDs = append(groupIDs, gid)
		}
		for i := 1; i <= bookmarkCount; i++ {
			var groupID any
			if i%23 != 0 {
				groupID = groupIDs[(i*3)%len(groupIDs)]
			}
			deletedAt := any(nil)
			if i > bookmarkCount-5 {
				deletedAt = now - int64(i)*3_600_000
			}
			bmID := id.New()
			tags := fmt.Sprintf("%s 标签%d", demoTag, i%9)
			if _, err := tx.ExecContext(ctx, `INSERT INTO bookmark
				(id, user_id, group_id, title, url, icon, description, tags_text, pinned, sort_order, created_at, updated_at, deleted_at)
				VALUES (?, ?, ?, ?, ?, '', ?, ?, 0, 0, ?, ?, ?)`,
				bmID, adminID, groupID, fmt.Sprintf("%s书签 %03d", demoTag, i),
				fmt.Sprintf("https://example.com/demo/%d", i), fmt.Sprintf("%s书签描述 %d", demoTag, i), tags,
				now-int64(i)*60_000, now-int64(i)*60_000, deletedAt); err != nil {
				return err
			}
			if deletedAt == nil && i <= 10 {
				if _, err := tx.ExecContext(ctx, `INSERT INTO bookmark_history (user_id, bookmark_id, opened_at) VALUES (?, ?, ?)`,
					adminID, bmID, now-int64(i)*7*60_000); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	formatSeedCount("书签", bookmarkCount)
	formatSeedCount("书签分组", 9)

	// 文件管理器测试目录与元数据
	fileRoot := paths.UserFilesRoot(adminID)
	demoDir := filepath.Join(fileRoot, demoFileDir)
	_ = os.RemoveAll(demoDir)
	if err := os.MkdirAll(demoDir, 0o755); err != nil {
		return err
	}
	fileNames := []string{"README.md", "测试文件-001.txt", "测试文件-002.md", "config.json", "中文 文件名.txt", "空文件.txt"}
	contents := map[string]string{
		"README.md":    fmt.Sprintf("# %s文件目录\n\n- 支持在线编辑与历史版本\n- 支持收藏、最近打开和回收站\n", demoTag),
		"测试文件-001.txt": fmt.Sprintf("%s文件 1\n", demoTag),
		"测试文件-002.md":  fmt.Sprintf("# %s Markdown\n\n- 列表项 A\n- 列表项 B\n", demoTag),
		"config.json":  fmt.Sprintf("{\n  \"demo\": true,\n  \"name\": \"%s\"\n}\n", demoTag),
		"中文 文件名.txt":   fmt.Sprintf("%s中文和空格文件名\n", demoTag),
		"空文件.txt":      "",
	}
	for _, name := range fileNames {
		if err := os.WriteFile(filepath.Join(demoDir, name), []byte(contents[name]), 0o644); err != nil {
			return err
		}
	}
	for i := 1; i <= 3; i++ {
		sub := filepath.Join(demoDir, fmt.Sprintf("子目录-%03d", i))
		if err := os.MkdirAll(sub, 0o755); err != nil {
			return err
		}
		for inner := 1; inner <= 3; inner++ {
			name := fmt.Sprintf("文件-%03d.txt", inner)
			if err := os.WriteFile(filepath.Join(sub, name), []byte(fmt.Sprintf("%s子目录 %d / 文件 %d\n", demoTag, i, inner)), 0o644); err != nil {
				return err
			}
			fileNames = append(fileNames, fmt.Sprintf("子目录-%03d/%s", i, name))
		}
	}
	if err := database.WithTx(ctx, func(tx *sql.Tx) error {
		for i := 0; i < 8 && i < len(fileNames); i++ {
			name := fileNames[i]
			path := "/" + demoFileDir + "/" + name
			kind := "file"
			if _, err := tx.ExecContext(ctx, `INSERT INTO file_favorite (id, user_id, path, name, kind, created_at) VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT(user_id, path) DO NOTHING`, id.New(), adminID, path, filepath.Base(name), kind, now-int64(i)*3_600_000); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO file_history (id, user_id, path, name, kind, opened_at) VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT(user_id, path) DO NOTHING`, id.New(), adminID, path, filepath.Base(name), kind, now-int64(i)*4*60_000); err != nil {
				return err
			}
			if i < 3 {
				content := contents[name]
				if content == "" {
					content = "测试内容"
				}
				draft := content + "\n\n// " + demoTag + "未保存草稿\n"
				draftHash := library.FullHashBuffer([]byte(draft))
				draftKey := library.FullHashBuffer([]byte(adminID + "\x00" + path))
				draftTarget := filepath.Join(paths.FileDraftsDir, draftKey)
				if err := os.MkdirAll(filepath.Dir(draftTarget), 0o700); err != nil {
					return err
				}
				if err := os.WriteFile(draftTarget, []byte(draft), 0o600); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO file_draft (user_id, path, hash, size, updated_at) VALUES (?, ?, ?, ?, ?)
					ON CONFLICT(user_id, path) DO UPDATE SET hash = excluded.hash, size = excluded.size, updated_at = excluded.updated_at`,
					adminID, path, draftHash, len(draft), now-int64(i)*30*60_000); err != nil {
					return err
				}
				rev := content + "\n// " + demoTag + "历史版本 v1\n"
				revHash := library.FullHashBuffer([]byte(rev))
				revTarget := filepath.Join(paths.FileRevisionsDir, revHash[:2], revHash)
				if err := os.MkdirAll(filepath.Dir(revTarget), 0o700); err != nil {
					return err
				}
				if err := os.WriteFile(revTarget, []byte(rev), 0o600); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO file_revision (id, user_id, path, name, hash, size, created_at)
					VALUES (?, ?, ?, ?, ?, ?, ?)`, id.New(), adminID, path, filepath.Base(name), revHash, len(rev), now-int64(i+1)*3_600_000); err != nil {
					return err
				}
			}
		}
		// 回收站示例
		trashID := id.New()
		trashRoot := filepath.Join(paths.TrashFilesDir, adminID)
		if err := os.MkdirAll(filepath.Join(trashRoot, trashID), 0o755); err == nil {
			_ = os.WriteFile(filepath.Join(trashRoot, trashID, "已删除.txt"), []byte("回收站测试文件\n"), 0o644)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO file_trash (id, user_id, original_path, trash_path, name, kind, size, deleted_at)
			VALUES (?, ?, ?, ?, '已删除.txt', 'file', 21, ?)`, id.New(), adminID, "/"+demoFileDir+"/已删除.txt", trashID, now-day); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return err
	}
	formatSeedCount("文件", len(fileNames)+2)
	formatSeedCount("文件回收站", 1)

	// 媒体：图片 / 壁纸 / 音乐
	lib := &library.Service{DB: database, Paths: paths, Config: store}
	imageCount := 4
	imageTrash := 1
	for i := 1; i <= imageCount; i++ {
		buf := demoMakePNG(96, 64, uint8(40*i%255), uint8(90+i*20), 180)
		stored, err := lib.StoreBuffer(ctx, buf, "image/png")
		if err != nil {
			return err
		}
		imageID := id.New()
		var deletedAt any
		if i > imageCount-imageTrash {
			deletedAt = now - day
		}
		if _, err := database.SQL.ExecContext(ctx, `INSERT INTO image_host (id, user_id, title, path, mime, width, height, size, created_at, deleted_at)
			VALUES (?, ?, ?, ?, 'image/png', 96, 64, ?, ?, ?)`,
			imageID, adminID, fmt.Sprintf("%s图片 %03d", demoTag, i), stored.Hash, len(buf), now-int64(i)*3_600_000, deletedAt); err != nil {
			return err
		}
		if err := lib.SetRef(ctx, "image", imageID, adminID, stored.Hash); err != nil {
			return err
		}
	}

	wallpaperCount := 4
	wallpaperTrash := 1
	var desktopWallpaperID, mobileWallpaperID *string
	activeWallpaperIDs := make([]string, 0, wallpaperCount)
	for i := 1; i <= wallpaperCount; i++ {
		buf := demoMakePNG(128, 96, 200, uint8(50*i%255), uint8(120+i*15))
		stored, err := lib.StoreBuffer(ctx, buf, "image/png")
		if err != nil {
			return err
		}
		wid := id.New()
		typ := "desktop"
		if i%2 == 0 {
			typ = "mobile"
		}
		var deletedAt any
		if i > wallpaperCount-wallpaperTrash {
			deletedAt = now - day
		}
		visibility := "private"
		if i%3 == 0 {
			visibility = "public"
		}
		if _, err := database.SQL.ExecContext(ctx, `INSERT INTO wallpaper (id, user_id, title, path, type, width, height, size, visibility, created_at, updated_at, deleted_at)
			VALUES (?, ?, ?, ?, ?, 128, 96, ?, ?, ?, ?, ?)`,
			wid, adminID, fmt.Sprintf("%s壁纸 %03d", demoTag, i), stored.Hash, typ, len(buf), visibility,
			now-int64(i)*3_600_000, now-int64(i)*3_600_000, deletedAt); err != nil {
			return err
		}
		if err := lib.SetRef(ctx, "wallpaper", wid, adminID, stored.Hash); err != nil {
			return err
		}
		if deletedAt == nil {
			activeWallpaperIDs = append(activeWallpaperIDs, wid)
			idCopy := wid
			if typ == "desktop" && desktopWallpaperID == nil {
				desktopWallpaperID = &idCopy
			}
			if typ == "mobile" && mobileWallpaperID == nil {
				mobileWallpaperID = &idCopy
			}
		}
	}
	if desktopWallpaperID != nil {
		_, _ = database.Users.SetWallpaperSlot(ctx, adminID, "desktop", desktopWallpaperID)
	}
	if mobileWallpaperID != nil {
		_, _ = database.Users.SetWallpaperSlot(ctx, adminID, "mobile", mobileWallpaperID)
	}
	if len(activeWallpaperIDs) > 0 {
		if _, err := database.SQL.ExecContext(ctx, `INSERT OR IGNORE INTO wallpaper_favorite (user_id, wallpaper_id, created_at) VALUES (?, ?, ?)`,
			adminID, activeWallpaperIDs[0], now); err != nil {
			return err
		}
	}
	if len(activeWallpaperIDs) > 1 {
		if _, err := database.SQL.ExecContext(ctx, `INSERT OR IGNORE INTO wallpaper_favorite (user_id, wallpaper_id, created_at) VALUES (?, ?, ?)`,
			adminID, activeWallpaperIDs[len(activeWallpaperIDs)-1], now-day); err != nil {
			return err
		}
	}

	trackCount := 4
	trackIDs := make([]string, 0, trackCount)
	for i := 1; i <= trackCount; i++ {
		wav := demoMakeWav(330+float64(i)*55, 0.6)
		stored, err := lib.StoreBuffer(ctx, wav, "audio/wav")
		if err != nil {
			return err
		}
		trackID := id.New()
		title := fmt.Sprintf("%s曲目 %03d", demoTag, i)
		artist := "Demo Artist"
		visibility := "private"
		if i%2 == 0 {
			visibility = "public"
		}
		if _, err := database.SQL.ExecContext(ctx, `INSERT INTO music_track
			(id, user_id, title, artist, album, duration, path, cover, video_path, video_size, lyrics, visibility, size, title_sort, artist_sort, album_sort, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, '', '', 0, '', ?, ?, ?, ?, '', ?, ?)`,
			trackID, adminID, title, artist, "Demo Album", 0.6, stored.Hash, visibility, len(wav),
			title, artist, now-int64(i)*3_600_000, now-int64(i)*3_600_000); err != nil {
			return err
		}
		if err := lib.SetRef(ctx, "music", trackID, adminID, stored.Hash); err != nil {
			return err
		}
		trackIDs = append(trackIDs, trackID)
	}
	playlistCount := 3
	playlistIDs := make([]string, 0, playlistCount)
	if len(trackIDs) > 0 {
		if err := database.WithTx(ctx, func(tx *sql.Tx) error {
			for i := 1; i <= playlistCount; i++ {
				playlistID := id.New()
				playlistIDs = append(playlistIDs, playlistID)
				visibility := "private"
				if i%2 == 0 {
					visibility = "public"
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO music_playlist
					(id, user_id, name, visibility, sort_order, created_at, updated_at)
					VALUES (?, ?, ?, ?, ?, ?, ?)`,
					playlistID, adminID, fmt.Sprintf("%s歌单 %03d", demoTag, i), visibility, i,
					now-int64(i)*3_600_000, now-int64(i)*3_600_000); err != nil {
					return err
				}
				for j := 0; j < len(trackIDs); j++ {
					if i == 1 || (j+i)%2 == 0 {
						if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO music_playlist_item (playlist_id, track_id, sort_order) VALUES (?, ?, ?)`,
							playlistID, trackIDs[j], j); err != nil {
							return err
						}
					}
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO music_favorite (user_id, track_id, created_at) VALUES (?, ?, ?)`,
				adminID, trackIDs[0], now); err != nil {
				return err
			}
			if len(trackIDs) > 1 {
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO music_favorite (user_id, track_id, created_at) VALUES (?, ?, ?)`,
					adminID, trackIDs[1], now-day); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO music_playlist_favorite (user_id, playlist_id, created_at) VALUES (?, ?, ?)`,
				adminID, playlistIDs[0], now); err != nil {
				return err
			}
			queue, err := json.Marshal(trackIDs)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO music_playback
				(user_id, track_id, queue, position, playing, repeat, shuffle, device_id, device_name, updated_at)
				VALUES (?, ?, ?, ?, 0, 'all', 0, 'demo-device', '演示设备', ?)
				ON CONFLICT(user_id) DO UPDATE SET
					track_id = excluded.track_id,
					queue = excluded.queue,
					position = excluded.position,
					playing = 0,
					repeat = excluded.repeat,
					shuffle = 0,
					device_id = excluded.device_id,
					device_name = excluded.device_name,
					updated_at = excluded.updated_at`,
				adminID, trackIDs[0], string(queue), 0.25, now); err != nil {
				return err
			}
			return nil
		}); err != nil {
			return err
		}
	}
	formatSeedCount("图床图片", imageCount)
	formatSeedCount("壁纸", wallpaperCount)
	formatSeedCount("音乐曲目", trackCount)
	formatSeedCount("音乐歌单", len(playlistIDs))
	formatSeedCount("音乐收藏", 2)

	// 待办
	reminderCount := 15
	if err := database.WithTx(ctx, func(tx *sql.Tx) error {
		for i := 1; i <= reminderCount; i++ {
			at := now - int64(i)*3_600_000
			due := now + int64(i)*24*60*60*1000
			var doneAt any
			if i%3 == 0 {
				doneAt = now - int64(i)*1800_000
			}
			pinned := 0
			if i <= 2 {
				pinned = 1
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO reminder
				(id, user_id, title, note, due_at, done_at, notified_at, pinned, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, NULL, ?, ?, ?)`,
				id.New(), adminID, fmt.Sprintf("%s待办 %03d", demoTag, i), fmt.Sprintf("%s待办说明 %d", demoTag, i),
				due, doneAt, pinned, at, at); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	formatSeedCount("待办", reminderCount)

	// 剪贴板与笔记草稿（不覆盖用户已有剪贴板）
	if _, err := database.SQL.ExecContext(ctx, `INSERT OR IGNORE INTO clipboard (user_id, text, source, updated_at) VALUES (?, ?, 'demo', ?)`,
		adminID, demoTag+"剪贴板内容：https://example.com/demo/clipboard", now); err != nil {
		return err
	}
	if len(activeNoteIDs) > 0 {
		if _, err := database.SQL.ExecContext(ctx, `INSERT INTO note_draft (user_id, note_id, title, content, tags_text, base_updated_at, updated_at)
			VALUES (?, ?, ?, ?, '', NULL, ?)
			ON CONFLICT(user_id, note_id) DO UPDATE SET
				title = excluded.title, content = excluded.content, updated_at = excluded.updated_at`,
			adminID, activeNoteIDs[0], demoTag+"笔记草稿", demoTag+"这是一条未保存的笔记草稿", now); err != nil {
			return err
		}
	}

	// 分享
	shareCount := 5
	if err := database.WithTx(ctx, func(tx *sql.Tx) error {
		for i := 1; i <= shareCount; i++ {
			kind := "note"
			target := ""
			if len(activeNoteIDs) > 0 {
				target = activeNoteIDs[i%len(activeNoteIDs)]
			}
			pwHash := ""
			if i%2 == 0 {
				pwHash = sharePasswordHash
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO share
				(id, user_id, kind, target_id, token, title, password_hash, allow_private_tracks, expires_at, created_at, views, downloads)
				VALUES (?, ?, ?, ?, ?, ?, ?, 0, NULL, ?, ?, 0)`,
				id.New(), adminID, kind, target, id.RandomToken(18), fmt.Sprintf("%s分享 %03d", demoTag, i), pwHash, now-int64(i)*3_600_000, i); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	formatSeedCount("分享", shareCount)

	// 搜索
	engineCount := 4
	searchHistoryCount := 10
	if err := database.WithTx(ctx, func(tx *sql.Tx) error {
		engineIDs := make([]string, 0, engineCount)
		for i := 1; i <= engineCount; i++ {
			eid := id.New()
			engineIDs = append(engineIDs, eid)
			if _, err := tx.ExecContext(ctx, `INSERT INTO search_engine
				(id, user_id, name, letter, color, url, icon, sort_order, created_at, updated_at)
				VALUES (?, ?, ?, ?, '#0aa1e0', ?, '', ?, ?, ?)`,
				eid, adminID, fmt.Sprintf("%s搜索 %d", demoTag, i), "D", fmt.Sprintf("https://example.com/demo/search?q={query}&engine=%d", i), i*1024, now, now); err != nil {
				return err
			}
		}
		if len(engineIDs) > 0 {
			if _, err := tx.ExecContext(ctx, `INSERT INTO search_preference (user_id, current_engine_id) VALUES (?, ?)
				ON CONFLICT(user_id) DO UPDATE SET current_engine_id = excluded.current_engine_id`, adminID, engineIDs[0]); err != nil {
				return err
			}
		}
		for i := 1; i <= searchHistoryCount; i++ {
			at := now - int64(i)*7*60_000
			var eid any
			ename := ""
			if len(engineIDs) > 0 {
				eid = engineIDs[i%len(engineIDs)]
				ename = fmt.Sprintf("%s搜索 %d", demoTag, (i%len(engineIDs))+1)
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO search_history (id, user_id, query, engine_id, engine_name, kind, searched_at)
				VALUES (?, ?, ?, ?, ?, 'search', ?)`, id.New(), adminID, fmt.Sprintf("%s搜索历史 %03d", demoTag, i), eid, ename, at); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	formatSeedCount("搜索引擎", engineCount)
	formatSeedCount("搜索历史", searchHistoryCount)

	// SSH 配置（演示主机不真实连接）
	secretKeys := store.Get().SecretKeys
	sshHostCount := 6
	if err := database.WithTx(ctx, func(tx *sql.Tx) error {
		groupIDs := make([]string, 0, 3)
		for i := 1; i <= 3; i++ {
			gid := id.New()
			groupIDs = append(groupIDs, gid)
			if _, err := tx.ExecContext(ctx, `INSERT INTO ssh_group (id, user_id, parent_id, name, sort_order, created_at, updated_at)
				VALUES (?, ?, NULL, ?, ?, ?, ?)`, gid, adminID, fmt.Sprintf("%s终端分组 %03d", demoTag, i), i*1024, now, now); err != nil {
				return err
			}
		}
		for i := 1; i <= sshHostCount; i++ {
			enc, err := secretutil.Encrypt(map[string]any{"password": demoPassword}, secretKeys.Current, secretKeys.Keys)
			if err != nil {
				return err
			}
			var groupID any
			if len(groupIDs) > 0 {
				groupID = groupIDs[i%len(groupIDs)]
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO ssh_host
				(id, user_id, group_id, title, host, port, username, auth_type, secret, sort_order, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, 22, 'demo', 'password', ?, ?, ?, ?)`,
				id.New(), adminID, groupID, fmt.Sprintf("%s主机 %03d", demoTag, i), fmt.Sprintf("192.0.2.%d", i), enc, i, now, now); err != nil {
				return err
			}
		}
		for i := 1; i <= 2; i++ {
			qgID := id.New()
			if _, err := tx.ExecContext(ctx, `INSERT INTO ssh_quick_group (id, user_id, title, sort_order, is_default, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)`, qgID, adminID, fmt.Sprintf("%s快捷分组 %03d", demoTag, i), i, 0, now, now); err != nil {
				return err
			}
			for j := 1; j <= 3; j++ {
				if _, err := tx.ExecContext(ctx, `INSERT INTO ssh_quick_command (id, user_id, group_id, title, command, enter, sort_order, created_at, updated_at)
					VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?)`, id.New(), adminID, qgID,
					fmt.Sprintf("%s命令 %d-%d", demoTag, i, j), fmt.Sprintf("echo '%s %d-%d'", demoTag, i, j), j, now, now); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	formatSeedCount("SSH 主机/分组", fmt.Sprintf("%d/%d", sshHostCount, 3))
	formatSeedCount("快捷命令", "2/6")

	// Subsonic 演示账号
	subsonicEnc, err := secretutil.Encrypt(map[string]any{"password": demoPassword}, secretKeys.Current, secretKeys.Keys)
	if err != nil {
		return err
	}
	if _, err := database.SQL.ExecContext(ctx, `INSERT INTO music_subsonic_account (user_id, password_enc, enabled, created_at, updated_at)
		VALUES (?, ?, 1, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET password_enc = excluded.password_enc, enabled = 1, updated_at = excluded.updated_at`,
		adminID, subsonicEnc, now, now); err != nil {
		return err
	}

	// 任务历史
	taskCount := 6
	if err := database.WithTx(ctx, func(tx *sql.Tx) error {
		statuses := []string{"done", "done", "error", "cancelled", "interrupted", "done"}
		for i := 1; i <= taskCount; i++ {
			status := statuses[(i-1)%len(statuses)]
			started := now - int64(i)*600_000
			finished := started + 12_000
			errText := ""
			if status == "error" {
				errText = "演示任务失败"
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO task
				(id, user_id, app, type, title, detail, status, files_done, files_total, bytes_done, bytes_total, items_done, items_total, error, result, created_at, started_at, finished_at)
				VALUES (?, ?, 'files', 'demo', ?, '', ?, 1, 1, 1024, 1024, 1, 1, ?, NULL, ?, ?, ?)`,
				id.New(), adminID, fmt.Sprintf("%s任务 %03d", demoTag, i), status, errText, started, started, finished); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	formatSeedCount("任务", taskCount)

	// 登录会话（演示设备，不包含有效 token）
	sessionCount := 5
	if err := database.WithTx(ctx, func(tx *sql.Tx) error {
		agents := []string{
			"DemoBrowser/1.0 (Windows NT 10.0; Win64; x64)",
			"DemoBrowser/1.0 (Macintosh; Intel Mac OS X 10_15_7)",
			"DemoBrowser/1.0 (X11; Linux x86_64)",
			"DemoBrowser/1.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)",
			"DemoBrowser/1.0 (Linux; Android 14)",
		}
		for i := 1; i <= sessionCount; i++ {
			raw := fmt.Sprintf("demo-session-%d-%d", i, now)
			sum := sha256.Sum256([]byte(raw))
			at := now - int64(i)*3_600_000
			if _, err := tx.ExecContext(ctx, `INSERT INTO session (id, user_id, token_hash, created_at, last_seen_at, expires_at, user_agent, ip)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				id.New(), adminID, hex.EncodeToString(sum[:]), at, at, now+7*day, agents[(i-1)%len(agents)], fmt.Sprintf("192.168.1.%d", 20+i)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	formatSeedCount("会话", sessionCount)

	// 演示日志文件（供管理后台日志页面展示）
	logCount := 40
	if err := writeDemoLogFile(paths.LogsDir, adminID, now, logCount); err != nil {
		return err
	}
	formatSeedCount("日志", logCount)

	// 写入种子标记与摘要
	summary := map[string]any{
		"seededAt":         time.UnixMilli(now).UTC().Format(time.RFC3339Nano),
		"dataDir":          dataDir,
		"admin":            admin.Username,
		"password":         demoPassword,
		"sharePassword":    demoSharePassword,
		"subsonicUsername": admin.Username,
		"subsonicPassword": demoPassword,
		"filesDir":         "/" + demoFileDir,
		"counts": map[string]any{
			"admins":              demoAdminCount,
			"friends":             friendCount,
			"strangers":           strangerCount,
			"friendRequests":      28,
			"directConversations": directConversations,
			"groups":              groupCount,
			"chatMessages":        chatMessages,
			"notifications":       notificationCount,
			"notebooks":           11,
			"notes":               noteCount + 11,
			"bookmarks":           bookmarkCount,
			"bookmarkGroups":      9,
			"files":               len(fileNames) + 2,
			"fileTrash":           1,
			"images":              imageCount,
			"wallpapers":          wallpaperCount,
			"tracks":              trackCount,
			"playlists":           0,
			"reminders":           reminderCount,
			"shares":              shareCount,
			"searchEngines":       engineCount,
			"searchHistory":       searchHistoryCount,
			"sshHosts":            sshHostCount,
			"sshGroups":           3,
			"sshQuickGroups":      2,
			"tasks":               taskCount,
			"sessions":            sessionCount,
			"logs":                logCount,
		},
		"friends":      friendCount,
		"strangers":    strangerCount,
		"chatMessages": chatMessages,
		"notes":        noteCount + 11,
		"bookmarks":    bookmarkCount,
		"files":        len(fileNames) + 1,
		"images":       imageCount,
		"wallpapers":   wallpaperCount,
		"tracks":       trackCount,
		"shares":       shareCount,
		"sessions":     sessionCount,
		"logs":         logCount,
	}
	rawSummary, _ := json.MarshalIndent(summary, "", "  ")
	if err := os.WriteFile(marker, append(rawSummary, '\n'), 0o600); err != nil {
		return err
	}

	fmt.Printf("\n完成。测试数据目录：%s\n", dataDir)
	fmt.Printf("测试账号密码：%s（demo_friend_001、demo_stranger_001 等）\n", demoPassword)
	fmt.Printf("分享密码：%s（部分带密码的分享）\n", demoSharePassword)
	fmt.Printf("Subsonic 账号：%s / %s\n", admin.Username, demoPassword)
	fmt.Printf("文件列表测试目录：/%s\n", demoFileDir)
	fmt.Printf("种子标记已写入：%s\n", marker)
	return nil
}

func truncateSeedText(value string, max int) string {
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
}

func writeDemoLogFile(logDir, adminID string, now int64, count int) error {
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return err
	}
	levels := []int{30, 30, 30, 40, 50, 20}
	paths := []string{"/api/notes", "/api/bookmarks", "/api/files/list", "/api/tasks", "/api/admin/users"}
	methods := []string{"GET", "POST", "DELETE", "PATCH"}
	devices := []string{"Chrome 120 / Windows", "Safari 17 / macOS", "Firefox 121 / Linux", "Mobile Safari / iOS"}
	agents := []string{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/120.0",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Safari/17.0",
		"Mozilla/5.0 (X11; Linux x86_64) Firefox/121.0",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) Mobile/15E148",
	}
	lines := make([]string, 0, count)
	for i := 1; i <= count; i++ {
		at := now - int64(i)*20_000
		level := levels[i%len(levels)]
		if i%23 == 0 {
			level = 40
		}
		entry := map[string]any{
			"level":     level,
			"time":      at,
			"pid":       os.Getpid(),
			"hostname":  "demo-seed",
			"app":       "haven",
			"userId":    adminID,
			"device":    devices[i%len(devices)],
			"userAgent": agents[i%len(agents)],
			"req": map[string]any{
				"id":     fmt.Sprintf("demo-%d", i),
				"method": methods[i%len(methods)],
				"url":    paths[i%len(paths)],
				"query":  map[string]any{"page": fmt.Sprintf("%d", (i%5)+1)},
				"ip":     fmt.Sprintf("192.168.1.%d", (i%200)+20),
			},
			"res":          map[string]any{"statusCode": map[bool]int{true: 500, false: 200}[level >= 50]},
			"responseTime": (i * 37) % 300,
		}
		if i%23 == 0 {
			entry["msg"] = "管理员操作：demo.seed"
			entry["adminId"] = adminID
			entry["fields"] = []string{"demo"}
		} else {
			entry["msg"] = "request completed"
		}
		if level >= 50 {
			entry["err"] = map[string]any{
				"type":    "Error",
				"message": fmt.Sprintf("演示错误 #%d", i),
				"stack":   fmt.Sprintf("Error: 演示错误 #%d\n    at demo-seed", i),
			}
		}
		raw, _ := json.Marshal(entry)
		lines = append(lines, string(raw))
	}
	return os.WriteFile(filepath.Join(logDir, "demo-seed.log"), []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}
