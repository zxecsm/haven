package httpapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/zxecsm/haven/backend/internal/config"
)

type sshTestGroup struct {
	ID        string  `json:"id"`
	ParentID  *string `json:"parentId"`
	Name      string  `json:"name"`
	SortOrder int64   `json:"sortOrder"`
}

type sshTestHost struct {
	ID        string  `json:"id"`
	GroupID   *string `json:"groupId"`
	Title     string  `json:"title"`
	Host      string  `json:"host"`
	Port      int     `json:"port"`
	Username  string  `json:"username"`
	AuthType  string  `json:"authType"`
	HasSecret bool    `json:"hasSecret"`
	CreatedAt int64   `json:"createdAt"`
	UpdatedAt int64   `json:"updatedAt"`
}

type sshTestTree struct {
	Groups []sshTestGroup `json:"groups"`
	Hosts  []sshTestHost  `json:"hosts"`
}

type sshTestQuickCommand struct {
	ID        string `json:"id"`
	GroupID   string `json:"groupId"`
	Title     string `json:"title"`
	Command   string `json:"command"`
	Enter     bool   `json:"enter"`
	SortOrder int64  `json:"sortOrder"`
}

type sshTestQuickGroup struct {
	ID        string                `json:"id"`
	Title     string                `json:"title"`
	IsDefault bool                  `json:"isDefault"`
	SortOrder int64                 `json:"sortOrder"`
	Commands  []sshTestQuickCommand `json:"commands"`
}

type sshTestHostDetail struct {
	sshTestHost
	Password   string `json:"password"`
	PrivateKey string `json:"privateKey"`
	Passphrase string `json:"passphrase"`
}

func sshTestDecodeTree(t *testing.T, res *sshTestResponse) sshTestTree {
	t.Helper()
	if res.code != http.StatusOK {
		t.Fatalf("tree: %d %s", res.code, res.body)
	}
	var tree sshTestTree
	res.json(t, &tree)
	return tree
}

func sshTestDecodeQuick(t *testing.T, res *sshTestResponse) []sshTestQuickGroup {
	t.Helper()
	if res.code != http.StatusOK {
		t.Fatalf("quick: %d %s", res.code, res.body)
	}
	var out struct {
		Groups []sshTestQuickGroup `json:"groups"`
	}
	res.json(t, &out)
	return out.Groups
}

func sshTestFindGroup(t *testing.T, groups []sshTestQuickGroup, idValue string) sshTestQuickGroup {
	t.Helper()
	for _, group := range groups {
		if group.ID == idValue {
			return group
		}
	}
	t.Fatalf("quick group %s not found", idValue)
	return sshTestQuickGroup{}
}

func sshTestGenerateECKeyPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
}

func TestSSHQuickCommandsAndHistory(t *testing.T) {
	env := newSSHTestEnv(t, sshTestEnvOptions{})
	cookie, _ := env.login("admin", sshTestAdminPassword)

	list := sshTestDecodeQuick(t, env.do(http.MethodGet, "/api/ssh/quick", nil, cookie))
	if len(list) != 0 {
		t.Fatalf("expected empty quick list, got %d", len(list))
	}

	groupA := env.do(http.MethodPost, "/api/ssh/quick/groups", map[string]any{"title": "运维"}, cookie)
	if groupA.code != http.StatusCreated {
		t.Fatalf("create quick group A: %d %s", groupA.code, groupA.body)
	}
	var groupAObj sshTestQuickGroup
	groupA.json(t, &groupAObj)
	groupB := env.do(http.MethodPost, "/api/ssh/quick/groups", map[string]any{"title": "测试"}, cookie)
	if groupB.code != http.StatusCreated {
		t.Fatalf("create quick group B: %d %s", groupB.code, groupB.body)
	}
	var groupBObj sshTestQuickGroup
	groupB.json(t, &groupBObj)

	commandRes := env.do(http.MethodPost, "/api/ssh/quick/commands", map[string]any{
		"groupId": groupAObj.ID, "title": "看负载", "command": "uptime", "enter": true,
	}, cookie)
	if commandRes.code != http.StatusCreated {
		t.Fatalf("create quick command: %d %s", commandRes.code, commandRes.body)
	}
	var command sshTestQuickCommand
	commandRes.json(t, &command)
	if !command.Enter || command.Title != "看负载" {
		t.Fatalf("unexpected command: %+v", command)
	}
	list = sshTestDecodeQuick(t, env.do(http.MethodGet, "/api/ssh/quick", nil, cookie))
	target := sshTestFindGroup(t, list, groupAObj.ID)
	if len(target.Commands) != 1 || target.Commands[0].Title != "看负载" {
		t.Fatalf("unexpected commands: %+v", target.Commands)
	}

	patchRes := env.do(http.MethodPatch, "/api/ssh/quick/commands/"+command.ID, map[string]any{
		"title": "负载", "command": "uptime -p",
	}, cookie)
	if patchRes.code != http.StatusOK {
		t.Fatalf("patch command: %d %s", patchRes.code, patchRes.body)
	}
	moveRes := env.do(http.MethodPost, "/api/ssh/quick/commands/"+command.ID+"/move", map[string]any{
		"groupId": groupBObj.ID,
	}, cookie)
	if moveRes.code != http.StatusOK {
		t.Fatalf("move command: %d %s", moveRes.code, moveRes.body)
	}
	list = sshTestDecodeQuick(t, env.do(http.MethodGet, "/api/ssh/quick", nil, cookie))
	movedGroup := sshTestFindGroup(t, list, groupBObj.ID)
	if len(movedGroup.Commands) != 1 || movedGroup.Commands[0].Command != "uptime -p" {
		t.Fatalf("moved command mismatch: %+v", movedGroup.Commands)
	}
	if del := env.do(http.MethodDelete, "/api/ssh/quick/groups/"+groupAObj.ID, nil, cookie); del.code != http.StatusNoContent {
		t.Fatalf("delete quick group: %d %s", del.code, del.body)
	}
	list = sshTestDecodeQuick(t, env.do(http.MethodGet, "/api/ssh/quick", nil, cookie))
	for _, g := range list {
		if g.ID == groupAObj.ID {
			t.Fatalf("quick group A should be deleted")
		}
	}

	// 批量移动、排序和删除
	ga := env.do(http.MethodPost, "/api/ssh/quick/groups", map[string]any{"title": "批量甲"}, cookie)
	gb := env.do(http.MethodPost, "/api/ssh/quick/groups", map[string]any{"title": "批量乙"}, cookie)
	gc := env.do(http.MethodPost, "/api/ssh/quick/groups", map[string]any{"title": "批量丙"}, cookie)
	var gaObj, gbObj, gcObj sshTestQuickGroup
	ga.json(t, &gaObj)
	gb.json(t, &gbObj)
	gc.json(t, &gcObj)
	a, b, c := gaObj.ID, gbObj.ID, gcObj.ID
	if res := env.do(http.MethodPost, "/api/ssh/quick/groups/batch/position", map[string]any{
		"ids": []string{c}, "beforeId": a,
	}, cookie); res.code != http.StatusOK {
		t.Fatalf("position groups: %d %s", res.code, res.body)
	}
	orderOf := func() []string {
		groups := sshTestDecodeQuick(t, env.do(http.MethodGet, "/api/ssh/quick", nil, cookie))
		ids := make([]string, 0, len(groups))
		for _, g := range groups {
			ids = append(ids, g.ID)
		}
		return ids
	}
	indexOf := func(list []string, value string) int {
		for i, item := range list {
			if item == value {
				return i
			}
		}
		return -1
	}
	order := orderOf()
	if indexOf(order, c) >= indexOf(order, a) {
		t.Fatalf("expected %s before %s in %v", c, a, order)
	}
	if res := env.do(http.MethodPost, "/api/ssh/quick/groups/batch/position", map[string]any{
		"ids": []string{c}, "beforeId": c,
	}, cookie); res.code != http.StatusOK {
		t.Fatalf("self anchor position: %d %s", res.code, res.body)
	}
	order2 := orderOf()
	if strings.Join(order, ",") != strings.Join(order2, ",") {
		t.Fatalf("self anchor should not change order: %v vs %v", order, order2)
	}

	firstRes := env.do(http.MethodPost, "/api/ssh/quick/commands", map[string]any{
		"groupId": a, "title": "命令一", "command": "echo one",
	}, cookie)
	secondRes := env.do(http.MethodPost, "/api/ssh/quick/commands", map[string]any{
		"groupId": a, "title": "命令二", "command": "echo two",
	}, cookie)
	if firstRes.code != http.StatusCreated || secondRes.code != http.StatusCreated {
		t.Fatalf("create batch commands: %d/%d", firstRes.code, secondRes.code)
	}
	var firstCmd, secondCmd sshTestQuickCommand
	firstRes.json(t, &firstCmd)
	secondRes.json(t, &secondCmd)
	ids := []string{firstCmd.ID, secondCmd.ID}
	if res := env.do(http.MethodPost, "/api/ssh/quick/commands/batch/move", map[string]any{
		"ids": ids, "groupId": b,
	}, cookie); res.code != http.StatusOK {
		t.Fatalf("batch move commands: %d %s", res.code, res.body)
	}
	list = sshTestDecodeQuick(t, env.do(http.MethodGet, "/api/ssh/quick", nil, cookie))
	if len(sshTestFindGroup(t, list, b).Commands) != 2 {
		t.Fatalf("expected 2 commands in group b")
	}
	if res := env.do(http.MethodPost, "/api/ssh/quick/commands/batch/position", map[string]any{
		"groupId": b, "ids": []string{ids[1]}, "beforeId": ids[0],
	}, cookie); res.code != http.StatusOK {
		t.Fatalf("batch position commands: %d %s", res.code, res.body)
	}
	list = sshTestDecodeQuick(t, env.do(http.MethodGet, "/api/ssh/quick", nil, cookie))
	if sshTestFindGroup(t, list, b).Commands[0].ID != ids[1] {
		t.Fatalf("expected second command first")
	}
	if res := env.do(http.MethodPost, "/api/ssh/quick/commands/batch/position", map[string]any{
		"groupId": b, "ids": []string{ids[1]}, "beforeId": ids[1],
	}, cookie); res.code != http.StatusOK {
		t.Fatalf("self anchor command position: %d %s", res.code, res.body)
	}
	list = sshTestDecodeQuick(t, env.do(http.MethodGet, "/api/ssh/quick", nil, cookie))
	cmds := sshTestFindGroup(t, list, b).Commands
	if len(cmds) != 2 || cmds[0].ID != ids[1] || cmds[1].ID != ids[0] {
		t.Fatalf("unexpected command order after self anchor: %+v", cmds)
	}
	removedCmds := env.do(http.MethodPost, "/api/ssh/quick/commands/batch/delete", map[string]any{"ids": ids}, cookie)
	if removedCmds.code != http.StatusOK {
		t.Fatalf("batch delete commands: %d %s", removedCmds.code, removedCmds.body)
	}
	if body := removedCmds.mapBody(t); body["removed"].(float64) != 2 {
		t.Fatalf("removed commands=%v", body)
	}
	removedGroups := env.do(http.MethodPost, "/api/ssh/quick/groups/batch/delete", map[string]any{"ids": []string{a, b, c}}, cookie)
	if removedGroups.code != http.StatusOK {
		t.Fatalf("batch delete groups: %d %s", removedGroups.code, removedGroups.body)
	}
	if body := removedGroups.mapBody(t); body["removed"].(float64) != 3 {
		t.Fatalf("removed groups=%v", body)
	}
	// 单命令删除、重排与分组重排
	reorderGroupA := env.do(http.MethodPost, "/api/ssh/quick/groups", map[string]any{"title": "重排甲"}, cookie)
	reorderGroupB := env.do(http.MethodPost, "/api/ssh/quick/groups", map[string]any{"title": "重排乙"}, cookie)
	var ra, rb sshTestQuickGroup
	reorderGroupA.json(t, &ra)
	reorderGroupB.json(t, &rb)
	if res := env.do(http.MethodPost, "/api/ssh/quick/groups/"+rb.ID+"/reorder", map[string]any{"toId": ra.ID}, cookie); res.code != http.StatusOK {
		t.Fatalf("reorder groups: %d %s", res.code, res.body)
	}
	c1Res := env.do(http.MethodPost, "/api/ssh/quick/commands", map[string]any{"groupId": ra.ID, "title": "A", "command": "a"}, cookie)
	c2Res := env.do(http.MethodPost, "/api/ssh/quick/commands", map[string]any{"groupId": ra.ID, "title": "B", "command": "b"}, cookie)
	var c1, c2 sshTestQuickCommand
	c1Res.json(t, &c1)
	c2Res.json(t, &c2)
	if res := env.do(http.MethodPost, "/api/ssh/quick/commands/"+c2.ID+"/reorder", map[string]any{
		"groupId": ra.ID, "toId": c1.ID,
	}, cookie); res.code != http.StatusOK {
		t.Fatalf("reorder commands: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodDelete, "/api/ssh/quick/commands/"+c1.ID, nil, cookie); res.code != http.StatusNoContent {
		t.Fatalf("delete command: %d %s", res.code, res.body)
	}

	// 历史命令：去重并保留最新
	hist := env.do(http.MethodPost, "/api/ssh/history", map[string]any{"command": "ls -la"}, cookie)
	if hist.code != http.StatusOK {
		t.Fatalf("history post: %d %s", hist.code, hist.body)
	}
	var histBody struct {
		Items []string `json:"items"`
	}
	hist.json(t, &histBody)
	if len(histBody.Items) != 1 || histBody.Items[0] != "ls -la" {
		t.Fatalf("history=%v", histBody.Items)
	}
	env.do(http.MethodPost, "/api/ssh/history", map[string]any{"command": "pwd"}, cookie)
	hist = env.do(http.MethodPost, "/api/ssh/history", map[string]any{"command": "ls -la"}, cookie)
	hist.json(t, &histBody)
	if len(histBody.Items) != 2 || histBody.Items[0] != "ls -la" {
		t.Fatalf("history dedupe=%v", histBody.Items)
	}
	histGet := env.do(http.MethodGet, "/api/ssh/history", nil, cookie)
	histGet.json(t, &histBody)
	if len(histBody.Items) != 2 || histBody.Items[0] != "ls -la" {
		t.Fatalf("history get=%v", histBody.Items)
	}

	// 推送事件
	sshTestCreateHost(t, env, cookie, map[string]any{
		"title": "推送主机", "host": "127.0.0.1", "port": 22, "username": "root",
		"authType": "password", "password": "p",
	})
	foundQuick := false
	foundHosts := false
	for _, push := range env.hooks.snapshot() {
		if push.Topic != "ssh" {
			continue
		}
		if data, ok := push.Data.(map[string]any); ok {
			if data["type"] == "quick" {
				foundQuick = true
			}
			if data["type"] == "hosts" {
				foundHosts = true
			}
		}
	}
	if !foundQuick || !foundHosts {
		t.Fatalf("expected ssh push events hosts/quick, got %+v", env.hooks.snapshot())
	}
}

func TestSSHHostGroupsAndCredentials(t *testing.T) {
	env := newSSHTestEnv(t, sshTestEnvOptions{})
	cookie, _ := env.login("admin", sshTestAdminPassword)

	// 分组嵌套深度最多 4 层
	var parentID *string
	created := make([]string, 0, 4)
	for depth := 0; depth < 4; depth++ {
		body := map[string]any{"name": "层级"}
		if parentID != nil {
			body["parentId"] = *parentID
		}
		res := env.do(http.MethodPost, "/api/ssh/groups", body, cookie)
		if res.code != http.StatusCreated {
			t.Fatalf("create level %d: %d %s", depth+1, res.code, res.body)
		}
		var group sshTestGroup
		res.json(t, &group)
		created = append(created, group.ID)
		idCopy := group.ID
		parentID = &idCopy
	}
	if res := env.do(http.MethodPost, "/api/ssh/groups", map[string]any{
		"name": "层级 5", "parentId": created[3],
	}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("5th level should fail: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodDelete, "/api/ssh/groups/"+created[0], nil, cookie); res.code != http.StatusNoContent {
		t.Fatalf("delete group: %d %s", res.code, res.body)
	}

	// 主机/分组批量排序、移动、删除
	gA := env.do(http.MethodPost, "/api/ssh/groups", map[string]any{"name": "排序甲"}, cookie)
	gB := env.do(http.MethodPost, "/api/ssh/groups", map[string]any{"name": "排序乙"}, cookie)
	var gAObj, gBObj sshTestGroup
	gA.json(t, &gAObj)
	gB.json(t, &gBObj)
	a, b := gAObj.ID, gBObj.ID

	hostPayload := func(title, groupID string) map[string]any {
		return map[string]any{
			"title": title, "host": "127.0.0.1", "port": 22, "username": "root",
			"authType": "password", "password": "secret", "groupId": groupID,
		}
	}
	firstID := sshTestCreateHost(t, env, cookie, hostPayload("主机一", a))
	secondID := sshTestCreateHost(t, env, cookie, hostPayload("主机二", a))
	if res := env.do(http.MethodPost, "/api/ssh/hosts/batch/position", map[string]any{
		"ids": []string{secondID}, "groupId": a, "beforeId": firstID,
	}, cookie); res.code != http.StatusOK {
		t.Fatalf("position hosts: %d %s", res.code, res.body)
	}
	tree := sshTestDecodeTree(t, env.do(http.MethodGet, "/api/ssh/tree", nil, cookie))
	groupAHosts := make([]string, 0)
	for _, host := range tree.Hosts {
		if host.GroupID != nil && *host.GroupID == a {
			groupAHosts = append(groupAHosts, host.ID)
		}
	}
	if len(groupAHosts) < 1 || groupAHosts[0] != secondID {
		t.Fatalf("expected second host first in group A: %v", groupAHosts)
	}
	if res := env.do(http.MethodPost, "/api/ssh/hosts/batch/position", map[string]any{
		"ids": []string{firstID, secondID}, "groupId": b,
	}, cookie); res.code != http.StatusOK {
		t.Fatalf("move hosts to B: %d %s", res.code, res.body)
	}
	tree = sshTestDecodeTree(t, env.do(http.MethodGet, "/api/ssh/tree", nil, cookie))
	groupBOrder := make([]string, 0)
	for _, host := range tree.Hosts {
		if host.GroupID != nil && *host.GroupID == b {
			groupBOrder = append(groupBOrder, host.ID)
		}
	}
	if len(groupBOrder) != 2 {
		t.Fatalf("expected 2 hosts in B: %v", groupBOrder)
	}
	if res := env.do(http.MethodPost, "/api/ssh/hosts/batch/position", map[string]any{
		"ids": []string{firstID}, "groupId": b, "afterId": firstID,
	}, cookie); res.code != http.StatusOK {
		t.Fatalf("self anchor host position: %d %s", res.code, res.body)
	}
	tree = sshTestDecodeTree(t, env.do(http.MethodGet, "/api/ssh/tree", nil, cookie))
	groupBAfter := make([]string, 0)
	for _, host := range tree.Hosts {
		if host.GroupID != nil && *host.GroupID == b {
			groupBAfter = append(groupBAfter, host.ID)
		}
	}
	if strings.Join(groupBOrder, ",") != strings.Join(groupBAfter, ",") {
		t.Fatalf("self anchor changed host order: %v vs %v", groupBOrder, groupBAfter)
	}
	if res := env.do(http.MethodPost, "/api/ssh/groups/batch/position", map[string]any{
		"ids": []string{b}, "parentId": a,
	}, cookie); res.code != http.StatusOK {
		t.Fatalf("move group under A: %d %s", res.code, res.body)
	}
	tree = sshTestDecodeTree(t, env.do(http.MethodGet, "/api/ssh/tree", nil, cookie))
	for _, group := range tree.Groups {
		if group.ID == b && (group.ParentID == nil || *group.ParentID != a) {
			t.Fatalf("group B parent=%v expected %s", group.ParentID, a)
		}
	}
	if res := env.do(http.MethodPost, "/api/ssh/groups/batch/position", map[string]any{
		"ids": []string{b}, "parentId": a, "beforeId": b,
	}, cookie); res.code != http.StatusOK {
		t.Fatalf("group self anchor position: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/groups/batch/position", map[string]any{
		"ids": []string{b}, "parentId": b,
	}, cookie); res.code != http.StatusOK {
		t.Fatalf("group position into itself parent: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/groups/batch/position", map[string]any{
		"ids": []string{a}, "parentId": b,
	}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("cycle move should be rejected: %d %s", res.code, res.body)
	}
	removedHosts := env.do(http.MethodPost, "/api/ssh/hosts/batch/delete", map[string]any{"ids": []string{firstID, secondID}}, cookie)
	if removedHosts.code != http.StatusOK || removedHosts.mapBody(t)["removed"].(float64) != 2 {
		t.Fatalf("batch delete hosts: %d %s", removedHosts.code, removedHosts.body)
	}
	removedGroups := env.do(http.MethodPost, "/api/ssh/groups/batch/delete", map[string]any{"ids": []string{a}}, cookie)
	if removedGroups.code != http.StatusOK || removedGroups.mapBody(t)["removed"].(float64) != 1 {
		t.Fatalf("batch delete groups: %d %s", removedGroups.code, removedGroups.body)
	}

	// 主机详情返回解密凭据，仅本人可见
	createdHost := env.do(http.MethodPost, "/api/ssh/hosts", map[string]any{
		"title": "详情主机", "host": "127.0.0.1", "port": 22, "username": "root",
		"authType": "password", "password": "detail-secret",
	}, cookie)
	if createdHost.code != http.StatusCreated {
		t.Fatalf("create detail host: %d %s", createdHost.code, createdHost.body)
	}
	var createdHostObj sshTestHost
	createdHost.json(t, &createdHostObj)
	hostID := createdHostObj.ID
	detailRes := env.do(http.MethodGet, "/api/ssh/hosts/"+hostID, nil, cookie)
	if detailRes.code != http.StatusOK {
		t.Fatalf("get host detail: %d %s", detailRes.code, detailRes.body)
	}
	if detailRes.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("detail Cache-Control=%q", detailRes.header.Get("Cache-Control"))
	}
	var detail sshTestHostDetail
	detailRes.json(t, &detail)
	if detail.Password != "detail-secret" {
		t.Fatalf("detail password=%q", detail.Password)
	}
	tree = sshTestDecodeTree(t, env.do(http.MethodGet, "/api/ssh/tree", nil, cookie))
	for _, host := range tree.Hosts {
		if host.ID == hostID {
			raw := env.do(http.MethodGet, "/api/ssh/tree", nil, cookie).mapBody(t)
			for _, item := range raw["hosts"].([]any) {
				m := item.(map[string]any)
				if m["id"] == hostID {
					if _, ok := m["password"]; ok {
						t.Fatalf("tree host must not include password")
					}
					if _, ok := m["privateKey"]; ok {
						t.Fatalf("tree host must not include privateKey")
					}
				}
			}
		}
	}
	_, otherCookie := env.createUser("ssh_detail_other", "other-pass-123", false)
	if res := env.do(http.MethodGet, "/api/ssh/hosts/"+hostID, nil, otherCookie); res.code != http.StatusNotFound {
		t.Fatalf("other user detail status=%d body=%s", res.code, res.body)
	}
	if res := env.do(http.MethodDelete, "/api/ssh/hosts/"+hostID, nil, cookie); res.code != http.StatusNoContent {
		t.Fatalf("delete host: %d %s", res.code, res.body)
	}

	// 同一主机同时保存密码和私钥，并按当前认证方式连接
	bothRes := env.do(http.MethodPost, "/api/ssh/hosts", map[string]any{
		"title": "双凭据主机", "host": "127.0.0.1", "port": 22, "username": "root",
		"authType": "password", "password": "both-password",
		"privateKey": "both-private-key", "passphrase": "both-passphrase",
	}, cookie)
	if bothRes.code != http.StatusCreated {
		t.Fatalf("create both-credential host: %d %s", bothRes.code, bothRes.body)
	}
	var bothHost sshTestHost
	bothRes.json(t, &bothHost)
	bothID := bothHost.ID
	detail = sshTestHostDetail{}
	res := env.do(http.MethodGet, "/api/ssh/hosts/"+bothID, nil, cookie)
	res.json(t, &detail)
	if detail.AuthType != "password" || detail.Password != "both-password" ||
		detail.PrivateKey != "both-private-key" || detail.Passphrase != "both-passphrase" {
		t.Fatalf("both detail=%+v", detail)
	}
	userRow, err := env.db.Users.FindByUsername(context.Background(), "admin")
	if err != nil || userRow == nil {
		t.Fatal("admin not found")
	}
	cfg, err := env.state.sshConnectionForUser(context.Background(), userRow.ID, bothID)
	if err != nil {
		t.Fatalf("connectionForUser password: %v", err)
	}
	if cfg.Password != "both-password" || cfg.PrivateKey != "" || cfg.AuthType != "password" {
		t.Fatalf("password config=%+v", cfg)
	}
	if res := env.do(http.MethodPatch, "/api/ssh/hosts/"+bothID, map[string]any{"authType": "key"}, cookie); res.code != http.StatusOK {
		t.Fatalf("switch to key: %d %s", res.code, res.body)
	}
	detail = sshTestHostDetail{}
	env.do(http.MethodGet, "/api/ssh/hosts/"+bothID, nil, cookie).json(t, &detail)
	if detail.AuthType != "key" || detail.Password != "both-password" ||
		detail.PrivateKey != "both-private-key" || detail.Passphrase != "both-passphrase" {
		t.Fatalf("key detail=%+v", detail)
	}
	cfg, err = env.state.sshConnectionForUser(context.Background(), userRow.ID, bothID)
	if err != nil {
		t.Fatalf("connectionForUser key: %v", err)
	}
	if cfg.Password != "" || cfg.PrivateKey != "both-private-key" || cfg.Passphrase != "both-passphrase" || cfg.AuthType != "key" {
		t.Fatalf("key config=%+v", cfg)
	}
	if res := env.do(http.MethodPatch, "/api/ssh/hosts/"+bothID, map[string]any{"authType": "password"}, cookie); res.code != http.StatusOK {
		t.Fatalf("switch back password: %d %s", res.code, res.body)
	}
	cfg, err = env.state.sshConnectionForUser(context.Background(), userRow.ID, bothID)
	if err != nil || cfg.Password != "both-password" || cfg.PrivateKey != "" {
		t.Fatalf("switched back config=%+v err=%v", cfg, err)
	}
	if res := env.do(http.MethodPatch, "/api/ssh/hosts/"+bothID, map[string]any{"privateKey": "", "passphrase": ""}, cookie); res.code != http.StatusOK {
		t.Fatalf("clear private key: %d %s", res.code, res.body)
	}
	detail = sshTestHostDetail{}
	env.do(http.MethodGet, "/api/ssh/hosts/"+bothID, nil, cookie).json(t, &detail)
	if detail.PrivateKey != "" || detail.Password != "both-password" {
		t.Fatalf("cleared detail=%+v", detail)
	}
	if res := env.do(http.MethodPatch, "/api/ssh/hosts/"+bothID, map[string]any{"authType": "key"}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("switch to key without key should fail: %d %s", res.code, res.body)
	}
	exported := env.doRaw(http.MethodGet, "/api/ssh/export?scope=hosts&includeSecrets=true", "", nil, cookie, nil)
	if exported.code != http.StatusOK {
		t.Fatalf("export: %d %s", exported.code, exported.body)
	}
	var exportedBody struct {
		Hosts struct {
			Items []map[string]any `json:"items"`
		} `json:"hosts"`
	}
	exported.json(t, &exportedBody)
	foundExported := false
	for _, item := range exportedBody.Hosts.Items {
		if item["title"] == "双凭据主机" {
			foundExported = true
			if item["password"] != "both-password" {
				t.Fatalf("exported password=%v", item["password"])
			}
		}
	}
	if !foundExported {
		t.Fatalf("both-credential host not found in export")
	}
	if res := env.do(http.MethodDelete, "/api/ssh/hosts/"+bothID, nil, cookie); res.code != http.StatusNoContent {
		t.Fatalf("delete both host: %d %s", res.code, res.body)
	}
}

func TestSSHImportExport(t *testing.T) {
	env := newSSHTestEnv(t, sshTestEnvOptions{})
	_, sourceCookie := env.createUser("ssh_export_source", "source-pass-123", false)

	groupRes := env.do(http.MethodPost, "/api/ssh/groups", map[string]any{"name": "导出分组"}, sourceCookie)
	if groupRes.code != http.StatusCreated {
		t.Fatalf("create export group: %d %s", groupRes.code, groupRes.body)
	}
	var group sshTestGroup
	groupRes.json(t, &group)
	sshTestCreateHost(t, env, sourceCookie, map[string]any{
		"title": "导出主机", "host": "127.0.0.1", "port": 2222, "username": "demo",
		"authType": "password", "password": "secret-password", "groupId": group.ID,
	})
	quickGroupRes := env.do(http.MethodPost, "/api/ssh/quick/groups", map[string]any{"title": "导出命令"}, sourceCookie)
	var quickGroup sshTestQuickGroup
	quickGroupRes.json(t, &quickGroup)
	if res := env.do(http.MethodPost, "/api/ssh/quick/commands", map[string]any{
		"groupId": quickGroup.ID, "title": "查看负载", "command": "uptime", "enter": true,
	}, sourceCookie); res.code != http.StatusCreated {
		t.Fatalf("create quick command: %d %s", res.code, res.body)
	}

	exportedRes := env.do(http.MethodGet, "/api/ssh/export", nil, sourceCookie)
	if exportedRes.code != http.StatusOK {
		t.Fatalf("export: %d %s", exportedRes.code, exportedRes.body)
	}
	if !strings.Contains(exportedRes.header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("Content-Disposition=%q", exportedRes.header.Get("Content-Disposition"))
	}
	var exported map[string]any
	exportedRes.json(t, &exported)
	if exported["format"] != "haven-ssh" || exported["version"].(float64) != 1 {
		t.Fatalf("export format/version=%v/%v", exported["format"], exported["version"])
	}
	hostsSection := exported["hosts"].(map[string]any)
	items := hostsSection["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("export hosts len=%d", len(items))
	}
	exportedHost := items[0].(map[string]any)
	if _, ok := exportedHost["password"]; ok {
		t.Fatalf("default export must not include password")
	}
	groupPath := exportedHost["groupPath"].([]any)
	if len(groupPath) != 1 || groupPath[0] != "导出分组" {
		t.Fatalf("groupPath=%v", groupPath)
	}
	quickSection := exported["quickCommands"].(map[string]any)
	exportedQuickGroups := quickSection["groups"].([]any)
	exportedCommand := exportedQuickGroups[0].(map[string]any)["commands"].([]any)[0].(map[string]any)
	if exportedCommand["command"] != "uptime" {
		t.Fatalf("exported command=%v", exportedCommand["command"])
	}

	withSecretsRes := env.doRaw(http.MethodGet, "/api/ssh/export?includeSecrets=true", "", nil, sourceCookie, nil)
	var withSecrets map[string]any
	withSecretsRes.json(t, &withSecrets)
	if got := withSecrets["hosts"].(map[string]any)["items"].([]any)[0].(map[string]any)["password"]; got != "secret-password" {
		t.Fatalf("export includeSecrets password=%v", got)
	}
	hostsOnly := env.doRaw(http.MethodGet, "/api/ssh/export?scope=hosts", "", nil, sourceCookie, nil)
	var hostsOnlyMap map[string]any
	hostsOnly.json(t, &hostsOnlyMap)
	if len(hostsOnlyMap["hosts"].(map[string]any)["items"].([]any)) != 1 {
		t.Fatalf("hostsOnly items missing")
	}
	if _, ok := hostsOnlyMap["quickCommands"]; ok {
		t.Fatalf("hostsOnly should omit quickCommands")
	}
	quickOnly := env.doRaw(http.MethodGet, "/api/ssh/export?scope=quick", "", nil, sourceCookie, nil)
	var quickOnlyMap map[string]any
	quickOnly.json(t, &quickOnlyMap)
	if len(quickOnlyMap["quickCommands"].(map[string]any)["groups"].([]any)) != 1 {
		t.Fatalf("quickOnly groups missing")
	}
	if _, ok := quickOnlyMap["hosts"]; ok {
		t.Fatalf("quickOnly should omit hosts")
	}

	_, targetCookie := env.createUser("ssh_import_target", "target-pass-123", false)
	importedRes := env.do(http.MethodPost, "/api/ssh/import", withSecrets, targetCookie)
	if importedRes.code != http.StatusOK {
		t.Fatalf("import: %d %s", importedRes.code, importedRes.body)
	}
	var imported map[string]any
	importedRes.json(t, &imported)
	if imported["hostsImported"].(float64) != 1 || imported["groupsCreated"].(float64) != 1 || imported["commandsImported"].(float64) != 1 {
		t.Fatalf("import result=%v", imported)
	}
	tree := sshTestDecodeTree(t, env.do(http.MethodGet, "/api/ssh/tree", nil, targetCookie))
	foundGroup := false
	for _, g := range tree.Groups {
		if g.Name == "导出分组" {
			foundGroup = true
		}
	}
	if !foundGroup || len(tree.Hosts) != 1 || tree.Hosts[0].Title != "导出主机" {
		t.Fatalf("imported tree groups=%v hosts=%v", tree.Groups, tree.Hosts)
	}
	quick := sshTestDecodeQuick(t, env.do(http.MethodGet, "/api/ssh/quick", nil, targetCookie))
	if len(quick) != 1 || len(quick[0].Commands) != 1 || quick[0].Commands[0].Command != "uptime" {
		t.Fatalf("imported quick=%+v", quick)
	}

	// 没有凭据的主机跳过
	_, skipCookie := env.createUser("ssh_import_skip", "skip-pass-123", false)
	noSecret := map[string]any{}
	for k, v := range exported {
		noSecret[k] = v
	}
	delete(noSecret["hosts"].(map[string]any)["items"].([]any)[0].(map[string]any), "password")
	skipRes := env.do(http.MethodPost, "/api/ssh/import", noSecret, skipCookie)
	if skipRes.code != http.StatusOK {
		t.Fatalf("import skip: %d %s", skipRes.code, skipRes.body)
	}
	var skipResult map[string]any
	skipRes.json(t, &skipResult)
	if skipResult["hostsImported"].(float64) != 0 || skipResult["hostsSkipped"].(float64) != 1 {
		t.Fatalf("skip result=%v", skipResult)
	}
	if res := env.do(http.MethodPost, "/api/ssh/import", map[string]any{
		"format": "bad", "version": 1,
	}, skipCookie); res.code != http.StatusBadRequest {
		t.Fatalf("bad import format should fail: %d %s", res.code, res.body)
	}
}

func TestSSHValidationLimitsAndRateLimit(t *testing.T) {
	env := newSSHTestEnv(t, sshTestEnvOptions{
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.Limits.Bulk = 2
			cfg.Limits.SSH.Hosts = 2
			cfg.Limits.SSH.Groups = 2
			cfg.Limits.SSH.GroupDepth = 2
			cfg.Limits.SSH.QuickGroups = 1
			cfg.Limits.SSH.QuickCommandsPerGroup = 1
			cfg.Limits.SSH.QuickCommandsTotal = 2
			cfg.RateLimits.SSHTestPerMinute = 1
			return nil
		},
	})
	cookie, _ := env.login("admin", sshTestAdminPassword)

	// 分组深度与数量限制
	g1 := env.do(http.MethodPost, "/api/ssh/groups", map[string]any{"name": "组1"}, cookie)
	if g1.code != http.StatusCreated {
		t.Fatalf("create group1: %d %s", g1.code, g1.body)
	}
	var g1Obj sshTestGroup
	g1.json(t, &g1Obj)
	g2 := env.do(http.MethodPost, "/api/ssh/groups", map[string]any{"name": "组2", "parentId": g1Obj.ID}, cookie)
	if g2.code != http.StatusCreated {
		t.Fatalf("create group2 child: %d %s", g2.code, g2.body)
	}
	var g2Obj sshTestGroup
	g2.json(t, &g2Obj)
	if res := env.do(http.MethodPost, "/api/ssh/groups", map[string]any{"name": "组3", "parentId": g2Obj.ID}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("depth limit should fail: %d %s", res.code, res.body)
	}
	// 此时已有 2 个分组（限制 2）
	if res := env.do(http.MethodPost, "/api/ssh/groups", map[string]any{"name": "组3"}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("group count limit should fail: %d %s", res.code, res.body)
	}

	// 主机校验与数量限制
	baseHost := map[string]any{
		"title": "H1", "host": "127.0.0.1", "port": 22, "username": "root",
		"authType": "password", "password": "p",
	}
	sshTestCreateHost(t, env, cookie, baseHost)
	sshTestCreateHost(t, env, cookie, map[string]any{
		"title": "H2", "host": "127.0.0.1", "port": 22, "username": "root",
		"authType": "password", "password": "p",
	})
	if res := env.do(http.MethodPost, "/api/ssh/hosts", baseHost, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("host limit should fail: %d %s", res.code, res.body)
	}
	badCases := []map[string]any{
		{"title": "bad", "host": "127.0.0.1", "port": 0, "username": "root", "authType": "password", "password": "p"},
		{"title": "bad", "host": "127.0.0.1", "port": 70000, "username": "root", "authType": "password", "password": "p"},
		{"title": "bad", "host": "bad host", "port": 22, "username": "root", "authType": "password", "password": "p"},
		{"title": "bad", "host": "127.0.0.1", "port": 22, "username": "root", "authType": "bogus", "password": "p"},
		{"title": "bad", "host": "127.0.0.1", "port": 22, "username": "root", "authType": "password"},
		{"title": "bad", "host": "127.0.0.1", "port": 22, "username": "root", "authType": "key"},
		{"title": "", "host": "127.0.0.1", "port": 22, "username": "root", "authType": "password", "password": "p"},
	}
	for i, body := range badCases {
		if res := env.do(http.MethodPost, "/api/ssh/hosts", body, cookie); res.code != http.StatusBadRequest {
			t.Fatalf("bad host case %d status=%d body=%s", i, res.code, res.body)
		}
	}
	// 更新校验
	tree := sshTestDecodeTree(t, env.do(http.MethodGet, "/api/ssh/tree", nil, cookie))
	hostID := tree.Hosts[0].ID
	if res := env.do(http.MethodPatch, "/api/ssh/hosts/"+hostID, map[string]any{}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("empty patch should fail: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPatch, "/api/ssh/hosts/"+hostID, map[string]any{"unknown": 1}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("unknown field patch should fail: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPatch, "/api/ssh/hosts/"+hostID, map[string]any{"port": 70000}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("invalid port patch should fail: %d %s", res.code, res.body)
	}
	// 锚点校验
	if res := env.do(http.MethodPost, "/api/ssh/hosts/batch/position", map[string]any{
		"ids": []string{hostID}, "beforeId": hostID, "afterId": hostID,
	}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("both anchors should fail: %d %s", res.code, res.body)
	}
	// 批量 ids 超限
	if res := env.do(http.MethodPost, "/api/ssh/hosts/batch/delete", map[string]any{
		"ids": []string{hostID, hostID, hostID},
	}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("bulk limit should fail: %d %s", res.code, res.body)
	}

	// 快捷命令限制
	qg := env.do(http.MethodPost, "/api/ssh/quick/groups", map[string]any{"title": "快捷组"}, cookie)
	if qg.code != http.StatusCreated {
		t.Fatalf("create quick group: %d %s", qg.code, qg.body)
	}
	var qgObj sshTestQuickGroup
	qg.json(t, &qgObj)
	if res := env.do(http.MethodPost, "/api/ssh/quick/groups", map[string]any{"title": "快捷组2"}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("quick group limit should fail: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/quick/commands", map[string]any{
		"groupId": qgObj.ID, "title": "C1", "command": "echo 1",
	}, cookie); res.code != http.StatusCreated {
		t.Fatalf("create command: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/quick/commands", map[string]any{
		"groupId": qgObj.ID, "title": "C2", "command": "echo 2",
	}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("per-group command limit should fail: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/history", map[string]any{"command": "   "}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("blank history should fail: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/history", map[string]any{"command": strings.Repeat("x", 2001)}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("long history should fail: %d %s", res.code, res.body)
	}

	// 导入分组路径深度必须跟随动态 GroupDepth（此处为 2）。
	if res := env.do(http.MethodPost, "/api/ssh/import", map[string]any{
		"format": "haven-ssh", "version": 1,
		"hosts": map[string]any{"groups": []any{
			map[string]any{"name": "超深", "path": []string{"a", "b", "c"}},
		}},
	}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("import group path depth should use dynamic GroupDepth: %d %s", res.code, res.body)
	}
	// 导入快捷命令拒绝纯空白命令。
	if res := env.do(http.MethodPost, "/api/ssh/import", map[string]any{
		"format": "haven-ssh", "version": 1,
		"quickCommands": map[string]any{"groups": []any{
			map[string]any{"title": "导入组", "commands": []any{
				map[string]any{"title": "空白命令", "command": "   "},
			}},
		}},
	}, cookie); res.code != http.StatusBadRequest {
		t.Fatalf("import blank quick command should fail: %d %s", res.code, res.body)
	}

	// SSH 测试限流（普通用户 + 内网地址，直接 400 且计入限流）
	_, memberCookie := env.createUser("ssh_rate_member", "member-pass-123", false)
	testBody := map[string]any{
		"title": "内网", "host": "10.0.0.1", "port": 22, "username": "root",
		"authType": "password", "password": "secret",
	}
	first := env.do(http.MethodPost, "/api/ssh/test", testBody, memberCookie)
	if first.code != http.StatusBadRequest {
		t.Fatalf("first ssh test status=%d body=%s", first.code, first.body)
	}
	second := env.do(http.MethodPost, "/api/ssh/test", testBody, memberCookie)
	if second.code != http.StatusTooManyRequests {
		t.Fatalf("second ssh test should be rate limited: %d %s", second.code, second.body)
	}
	if second.header.Get("RateLimit") == "" || second.header.Get("RateLimit-Policy") == "" {
		t.Fatalf("missing draft-8 rate limit headers: %v", second.header)
	}
	var problem ProblemDetails
	second.json(t, &problem)
	if problem.Code != "RATE_LIMITED" || !strings.Contains(problem.Detail, "SSH 测试每分钟最多 1 次") {
		t.Fatalf("rate limit problem=%+v", problem)
	}
}

func TestSSHSSRFAndHostTest(t *testing.T) {
	env := newSSHTestEnv(t, sshTestEnvOptions{})
	adminCookie, adminID := env.login("admin", sshTestAdminPassword)
	memberID, memberCookie := env.createUser("ssh_ssrf_member", "member-pass-123", false)

	hostInput := map[string]any{
		"title": "内网主机", "host": "10.0.0.1", "port": 22, "username": "root",
		"authType": "password", "password": "secret",
	}
	adminHostID := sshTestCreateHost(t, env, adminCookie, hostInput)
	memberHostID := sshTestCreateHost(t, env, memberCookie, hostInput)

	adminCfg, err := env.state.sshResolveConnectConfig(context.Background(), adminID, adminHostID)
	if err != nil {
		t.Fatalf("admin resolve config: %v", err)
	}
	if adminCfg.Host != "10.0.0.1" {
		t.Fatalf("admin resolved host=%q", adminCfg.Host)
	}
	if _, err := env.state.sshResolveConnectConfig(context.Background(), memberID, memberHostID); err == nil || !strings.Contains(err.Error(), "目标地址不允许访问") {
		t.Fatalf("member resolve config err=%v", err)
	}
	// member 测试未保存的内网地址
	memTest := env.do(http.MethodPost, "/api/ssh/test", hostInput, memberCookie)
	if memTest.code != http.StatusBadRequest {
		t.Fatalf("member test status=%d body=%s", memTest.code, memTest.body)
	}
	var problem ProblemDetails
	memTest.json(t, &problem)
	if !strings.Contains(problem.Detail, "目标地址不允许访问") {
		t.Fatalf("member test problem=%+v", problem)
	}

	// 使用本地 mock SSH 测试连接与 TOFU 指纹
	mock := newSSHTestMockServer(t)
	host, port := mock.hostPort()
	mockHostID := sshTestCreateHost(t, env, adminCookie, map[string]any{
		"title": "本地SSH", "host": host, "port": port, "username": "tester",
		"authType": "password", "password": "pass",
	})
	testRes := env.do(http.MethodPost, "/api/ssh/hosts/"+mockHostID+"/test", nil, adminCookie)
	if testRes.code != http.StatusOK {
		t.Fatalf("host test: %d %s", testRes.code, testRes.body)
	}
	if testRes.mapBody(t)["message"] != "连接成功" {
		t.Fatalf("host test message=%v", testRes.mapBody(t)["message"])
	}
	// 未保存配置测试
	inputTest := env.do(http.MethodPost, "/api/ssh/test", map[string]any{
		"title": "临时", "host": host, "port": port, "username": "tester",
		"authType": "password", "password": "pass",
	}, adminCookie)
	if inputTest.code != http.StatusOK || inputTest.mapBody(t)["message"] != "连接成功" {
		t.Fatalf("input test: %d %s", inputTest.code, inputTest.body)
	}
	// 密钥登录
	keyPEM := sshTestGenerateECKeyPEM(t)
	keyHostID := sshTestCreateHost(t, env, adminCookie, map[string]any{
		"title": "密钥主机", "host": host, "port": port, "username": "tester",
		"authType": "key", "privateKey": keyPEM,
	})
	keyTest := env.do(http.MethodPost, "/api/ssh/hosts/"+keyHostID+"/test", nil, adminCookie)
	if keyTest.code != http.StatusOK {
		t.Fatalf("key host test: %d %s", keyTest.code, keyTest.body)
	}
	// 错误密码连接失败
	badRes := env.do(http.MethodPost, "/api/ssh/test", map[string]any{
		"title": "临时", "host": host, "port": port, "username": "tester",
		"authType": "password", "password": "wrong",
	}, adminCookie)
	if badRes.code != http.StatusBadRequest {
		t.Fatalf("bad password status=%d body=%s", badRes.code, badRes.body)
	}
	badRes.json(t, &problem)
	if !strings.Contains(problem.Detail, "连接失败") {
		t.Fatalf("bad password problem=%+v", problem)
	}
	// TOFU 指纹变化应拒绝连接
	if _, err := env.db.SQL.Exec("UPDATE ssh_known_host SET fingerprint = ?", strings.Repeat("0", 64)); err != nil {
		t.Fatal(err)
	}
	tampered := env.do(http.MethodPost, "/api/ssh/hosts/"+mockHostID+"/test", nil, adminCookie)
	if tampered.code != http.StatusBadRequest {
		t.Fatalf("tampered host key should fail: %d %s", tampered.code, tampered.body)
	}
}

func TestSSHSFTPPathHelpers(t *testing.T) {
	if got := sshSFTPNormalizePath(""); got != "/" {
		t.Fatalf("normalize empty=%q", got)
	}
	if got := sshSFTPNormalizePath("/tmp/../etc"); got != "/etc" {
		t.Fatalf("normalize dotdot=%q", got)
	}
	if got := sshSFTPNormalizePath("home/user"); got != "/home/user" {
		t.Fatalf("normalize relative=%q", got)
	}
	if got := sshSFTPNormalizePath("/home//user/"); got != "/home/user" {
		t.Fatalf("normalize trailing=%q", got)
	}
	if got := sshSFTPNormalizePath("/"); got != "/" {
		t.Fatalf("normalize root=%q", got)
	}
	if got := sshSFTPJoinPath("/home", "user"); got != "/home/user" {
		t.Fatalf("join=%q", got)
	}
	if got := sshSFTPJoinPath("/", "root"); got != "/root" {
		t.Fatalf("join root=%q", got)
	}
	if got, err := sshSFTPSanitizeName(" a.txt "); err != nil || got != "a.txt" {
		t.Fatalf("sanitize=%q err=%v", got, err)
	}
	for _, bad := range []string{"../x", "a/b", "a\\b", "", "..", strings.Repeat("a", 256)} {
		if _, err := sshSFTPSanitizeName(bad); err == nil {
			t.Fatalf("sanitize %q should fail", bad)
		}
	}
	if !sshSFTPIsProbablyText([]byte("haven\nworld")) {
		t.Fatal("text should be detected as text")
	}
	if sshSFTPIsProbablyText([]byte{0, 1, 2, 3}) {
		t.Fatal("binary should not be text")
	}
	// UTF-8 分片拼接
	dec := &sshUTF8Decoder{}
	raw := []byte("你好，终端")
	part1 := dec.Write(raw[:2])
	part2 := dec.Write(raw[2:5])
	part3 := dec.Write(raw[5:])
	if part1 != "" {
		t.Fatalf("expected no output for incomplete rune, got %q", part1)
	}
	if part1+part2+part3 != "你好，终端" {
		t.Fatalf("decoded=%q", part1+part2+part3)
	}
	if dec.End() != "" {
		t.Fatalf("unexpected leftover")
	}
}

func TestSSHSFTPIntegration(t *testing.T) {
	env := newSSHTestEnv(t, sshTestEnvOptions{})
	mock := newSSHTestMockServer(t)
	adminCookie, adminID := env.login("admin", sshTestAdminPassword)
	host, port := mock.hostPort()
	hostID := sshTestCreateHost(t, env, adminCookie, map[string]any{
		"title": "SFTP主机", "host": host, "port": port, "username": "tester",
		"authType": "password", "password": "pass",
	})
	createSession := func(cookie string) (string, *sshTestResponse) {
		res := env.do(http.MethodPost, "/api/ssh/sftp/sessions", map[string]any{"hostId": hostID}, cookie)
		if res.code != http.StatusCreated {
			return "", res
		}
		var out struct {
			ID   string `json:"id"`
			Home string `json:"home"`
		}
		res.json(t, &out)
		if out.Home != "/" {
			t.Fatalf("sftp home=%q", out.Home)
		}
		return out.ID, res
	}
	sessionID, res := createSession(adminCookie)
	if res.code != http.StatusCreated {
		t.Fatalf("create sftp session: %d %s", res.code, res.body)
	}
	sessionID2, _ := createSession(adminCookie)
	// 其它用户不能访问该会话
	_, otherCookie := env.createUser("ssh_sftp_other", "other-pass-123", false)
	if res := env.do(http.MethodGet, "/api/ssh/sftp/list?sessionId="+sessionID+"&path=/", nil, otherCookie); res.code != http.StatusNotFound {
		t.Fatalf("other user list status=%d body=%s", res.code, res.body)
	}
	if res := env.do(http.MethodDelete, "/api/ssh/sftp/sessions/"+sessionID, nil, otherCookie); res.code != http.StatusNotFound {
		t.Fatalf("other user close status=%d body=%s", res.code, res.body)
	}
	// 关闭多余会话，保留一个
	if res := env.do(http.MethodDelete, "/api/ssh/sftp/sessions/"+sessionID2, nil, adminCookie); res.code != http.StatusNoContent {
		t.Fatalf("close extra sftp session: %d %s", res.code, res.body)
	}
	// 清理会话 2 后的容量检查：再开 3 个到达上限 4
	extraIDs := make([]string, 0, 4)
	extraIDs = append(extraIDs, sessionID)
	for i := 0; i < 3; i++ {
		idValue, res := createSession(adminCookie)
		if res.code != http.StatusCreated {
			t.Fatalf("create extra sftp session %d: %d %s", i, res.code, res.body)
		}
		extraIDs = append(extraIDs, idValue)
	}
	if _, res := createSession(adminCookie); res.code != http.StatusBadRequest {
		t.Fatalf("5th sftp session should be rejected: %d %s", res.code, res.body)
	}
	for _, idValue := range extraIDs[1:] {
		if res := env.do(http.MethodDelete, "/api/ssh/sftp/sessions/"+idValue, nil, adminCookie); res.code != http.StatusNoContent {
			t.Fatalf("close extra session %s: %d", idValue, res.code)
		}
	}

	query := func(values map[string]string) string {
		q := url.Values{}
		for k, v := range values {
			q.Set(k, v)
		}
		return q.Encode()
	}
	listPath := func(path string) *sshTestResponse {
		return env.doRaw(http.MethodGet, "/api/ssh/sftp/list?"+query(map[string]string{
			"sessionId": sessionID, "path": path,
		}), "", nil, adminCookie, nil)
	}
	body := func(extra map[string]any) map[string]any {
		out := map[string]any{"sessionId": sessionID}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	// 列根目录 + mkdir
	listRes := listPath("/")
	if listRes.code != http.StatusOK {
		t.Fatalf("list root: %d %s", listRes.code, listRes.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/mkdir", body(map[string]any{"path": "/", "name": "docs"}), adminCookie); res.code != http.StatusOK {
		t.Fatalf("mkdir: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/create", body(map[string]any{"path": "/docs", "name": "a.txt"}), adminCookie); res.code != http.StatusCreated {
		t.Fatalf("create file: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/create", body(map[string]any{"path": "/docs", "name": "a.txt"}), adminCookie); res.code != http.StatusConflict {
		t.Fatalf("create duplicate should conflict: %d %s", res.code, res.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/mkdir", body(map[string]any{"path": "/docs", "name": "../evil"}), adminCookie); res.code != http.StatusBadRequest {
		t.Fatalf("bad name should fail: %d %s", res.code, res.body)
	}
	// 写入与读取文本
	if res := env.do(http.MethodPost, "/api/ssh/sftp/write", body(map[string]any{
		"path": "/docs/a.txt", "content": "hello 世界\n",
	}), adminCookie); res.code != http.StatusOK {
		t.Fatalf("write: %d %s", res.code, res.body)
	}
	readRes := env.doRaw(http.MethodGet, "/api/ssh/sftp/read?"+query(map[string]string{
		"sessionId": sessionID, "path": "/docs/a.txt",
	}), "", nil, adminCookie, nil)
	if readRes.code != http.StatusOK {
		t.Fatalf("read: %d %s", readRes.code, readRes.body)
	}
	var readBody struct {
		Type string `json:"type"`
		Data string `json:"data"`
	}
	readRes.json(t, &readBody)
	if readBody.Type != "text" || readBody.Data != "hello 世界\n" {
		t.Fatalf("read body=%+v", readBody)
	}
	// 上传二进制 + 读取判定 other + 下载
	uploadRes := env.upload("/api/ssh/sftp/upload?"+query(map[string]string{
		"sessionId": sessionID, "path": "/docs", "name": "up.bin",
	}), adminCookie, "file", "up.bin", []byte{0, 1, 2, 3, 4})
	if uploadRes.code != http.StatusOK {
		t.Fatalf("upload: %d %s", uploadRes.code, uploadRes.body)
	}
	binRead := env.doRaw(http.MethodGet, "/api/ssh/sftp/read?"+query(map[string]string{
		"sessionId": sessionID, "path": "/docs/up.bin",
	}), "", nil, adminCookie, nil)
	if binRead.code != http.StatusOK || binRead.mapBody(t)["type"] != "other" {
		t.Fatalf("binary read: %d %s", binRead.code, binRead.body)
	}
	downloadRes := env.doRaw(http.MethodGet, "/api/ssh/sftp/download?"+query(map[string]string{
		"sessionId": sessionID, "path": "/docs/up.bin",
	}), "", nil, adminCookie, nil)
	if downloadRes.code != http.StatusOK {
		t.Fatalf("download: %d %s", downloadRes.code, downloadRes.body)
	}
	if string(downloadRes.body) != string([]byte{0, 1, 2, 3, 4}) {
		t.Fatalf("download bytes mismatch: %v", downloadRes.body)
	}
	if downloadRes.header.Get("Content-Type") != "application/octet-stream" ||
		!strings.Contains(downloadRes.header.Get("Content-Disposition"), "attachment; filename*=UTF-8''up.bin") {
		t.Fatalf("download headers=%v", downloadRes.header)
	}
	// list
	listRes = listPath("/docs")
	if listRes.code != http.StatusOK {
		t.Fatalf("list docs: %d %s", listRes.code, listRes.body)
	}
	var listBody struct {
		Path  string          `json:"path"`
		Items []sshRemoteItem `json:"items"`
	}
	listRes.json(t, &listBody)
	if listBody.Path != "/docs" || len(listBody.Items) != 2 {
		t.Fatalf("list docs body=%+v", listBody)
	}
	foundA := false
	for _, item := range listBody.Items {
		if item.Name == "a.txt" {
			foundA = true
			if item.Type != "file" || item.FileType != "file" || item.Size != int64(len("hello 世界\n")) {
				t.Fatalf("a.txt item=%+v", item)
			}
			if item.Mode == "" || item.ModeText == "" {
				t.Fatalf("a.txt mode fields missing: %+v", item)
			}
		}
	}
	if !foundA {
		t.Fatalf("a.txt not in list: %+v", listBody.Items)
	}
	// rename
	if res := env.do(http.MethodPost, "/api/ssh/sftp/rename", body(map[string]any{
		"path": "/docs/a.txt", "name": "b.txt",
	}), adminCookie); res.code != http.StatusOK {
		t.Fatalf("rename: %d %s", res.code, res.body)
	}
	readNew := env.doRaw(http.MethodGet, "/api/ssh/sftp/read?"+query(map[string]string{
		"sessionId": sessionID, "path": "/docs/b.txt",
	}), "", nil, adminCookie, nil)
	if readNew.code != http.StatusOK || readNew.mapBody(t)["data"] != "hello 世界\n" {
		t.Fatalf("read renamed: %d %s", readNew.code, readNew.body)
	}
	if res := env.do(http.MethodPost, "/api/ssh/sftp/rename", body(map[string]any{
		"path": "/", "name": "x",
	}), adminCookie); res.code != http.StatusBadRequest {
		t.Fatalf("rename root should fail: %d %s", res.code, res.body)
	}
	// delete（后台任务）
	sshTestSubmitTask(t, env, adminCookie, adminID, "/api/ssh/sftp/delete", body(map[string]any{
		"paths": []string{"/docs/b.txt", "/docs/up.bin"},
	}), "done")
	if res := env.do(http.MethodPost, "/api/ssh/sftp/delete", body(map[string]any{
		"paths": []string{"/"},
	}), adminCookie); res.code != http.StatusBadRequest {
		t.Fatalf("delete root should fail: %d %s", res.code, res.body)
	}
	sshTestSubmitTask(t, env, adminCookie, adminID, "/api/ssh/sftp/delete", body(map[string]any{
		"paths": []string{"/docs"},
	}), "done")

	// 关闭会话后不可再用
	if res := env.do(http.MethodDelete, "/api/ssh/sftp/sessions/"+sessionID, nil, adminCookie); res.code != http.StatusNoContent {
		t.Fatalf("close session: %d %s", res.code, res.body)
	}
	if res := listPath("/"); res.code != http.StatusNotFound {
		t.Fatalf("list closed session should 404: %d %s", res.code, res.body)
	}

	// 登录会话关闭钩子与用户关闭钩子
	sessionID3, res := createSession(adminCookie)
	if res.code != http.StatusCreated {
		t.Fatalf("create sftp session 3: %d %s", res.code, res.body)
	}
	sessions, err := env.db.Sessions.ListByUser(context.Background(), adminID, time.Now().UnixMilli())
	if err != nil || len(sessions) == 0 {
		t.Fatalf("list login sessions: %v", err)
	}
	loginSessionID := sessions[0].ID
	env.state.closeSSHSessionConnections(loginSessionID, "session revoked")
	if res := env.doRaw(http.MethodGet, "/api/ssh/sftp/list?sessionId="+sessionID3+"&path=/", "", nil, adminCookie, nil); res.code != http.StatusNotFound {
		t.Fatalf("session hook should close sftp: %d %s", res.code, res.body)
	}
	sessionID4, res := createSession(adminCookie)
	if res.code != http.StatusCreated {
		t.Fatalf("create sftp session 4: %d %s", res.code, res.body)
	}
	env.state.closeSSHUserConnections(adminID, "password changed")
	if res := env.doRaw(http.MethodGet, "/api/ssh/sftp/list?sessionId="+sessionID4+"&path=/", "", nil, adminCookie, nil); res.code != http.StatusNotFound {
		t.Fatalf("user hook should close sftp: %d %s", res.code, res.body)
	}
	// 管理器会话应为空，mock 连接最终关闭
	sshTestWaitFor(t, 2*time.Second, func() bool {
		mgr := env.state.sshRuntime().sftp
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		return len(mgr.sessions) == 0
	}, "sftp sessions cleaned")
}

func TestSSHSFTPConnectFailureAndSSRF(t *testing.T) {
	env := newSSHTestEnv(t, sshTestEnvOptions{})
	memberID, memberCookie := env.createUser("ssh_sftp_member", "member-pass-123", false)
	hostID := sshTestCreateHost(t, env, memberCookie, map[string]any{
		"title": "内网SFTP", "host": "10.0.0.1", "port": 22, "username": "root",
		"authType": "password", "password": "secret",
	})
	res := env.do(http.MethodPost, "/api/ssh/sftp/sessions", map[string]any{"hostId": hostID}, memberCookie)
	if res.code != http.StatusBadRequest {
		t.Fatalf("member sftp to private should fail: %d %s", res.code, res.body)
	}
	var problem ProblemDetails
	res.json(t, &problem)
	if !strings.Contains(problem.Detail, "目标地址不允许访问") {
		t.Fatalf("member sftp problem=%+v", problem)
	}
	_ = memberID

	// 关闭 mock 后连接失败
	mock := newSSHTestMockServer(t)
	host, port := mock.hostPort()
	adminCookie, _ := env.login("admin", sshTestAdminPassword)
	adminHostID := sshTestCreateHost(t, env, adminCookie, map[string]any{
		"title": "目标", "host": host, "port": port, "username": "tester",
		"authType": "password", "password": "wrong",
	})
	res = env.do(http.MethodPost, "/api/ssh/sftp/sessions", map[string]any{"hostId": adminHostID}, adminCookie)
	if res.code != http.StatusBadRequest {
		t.Fatalf("wrong sftp password should fail: %d %s", res.code, res.body)
	}
}
