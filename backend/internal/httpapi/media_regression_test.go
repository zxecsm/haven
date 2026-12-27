package httpapi

import (
	"context"
	"net/http"
	"testing"

	"github.com/zxecsm/haven/backend/internal/utils/id"
)

func TestWallpaperSlotClearCAS(t *testing.T) {
	e := mediaTestNewEnv(t)
	up := e.uploadWallpaper(e.adminCookie, []mediaTestField{
		{name: "type", value: "desktop"},
		{name: "title", value: "CAS 壁纸"},
	}, mediaTestPNG(t, 4, 3, 10, 20, 30), "cas.png", "image/png")
	mediaTestMustStatus(t, up, http.StatusCreated, "upload wallpaper")
	wallID := up.mapData(t)["id"].(string)
	set := e.do(http.MethodPut, "/api/wallpapers/slots/desktop", e.adminCookie, map[string]any{"wallpaperId": wallID})
	mediaTestMustStatus(t, set, http.StatusOK, "set slot")

	ctx := context.Background()
	if err := mediaWallpaperClearSlot(ctx, e.state.db.SQL, e.admin.ID, "desktop", id.New()); err != nil {
		t.Fatal(err)
	}
	slots := e.do(http.MethodGet, "/api/wallpapers/slots", e.adminCookie, nil).mapData(t)
	if slots["desktop"] == nil || slots["desktop"].(map[string]any)["id"] != wallID {
		t.Fatalf("stale clear should not wipe current slot: %s", slots)
	}
	if err := mediaWallpaperClearSlot(ctx, e.state.db.SQL, e.admin.ID, "desktop", wallID); err != nil {
		t.Fatal(err)
	}
	slots = e.do(http.MethodGet, "/api/wallpapers/slots", e.adminCookie, nil).mapData(t)
	if slots["desktop"] != nil {
		t.Fatalf("matching clear should empty slot: %s", slots)
	}
}

func TestImageBatchDeleteSkipsStaleIDs(t *testing.T) {
	e := mediaTestNewEnv(t)
	upload := func(title string, r uint8) string {
		res := e.uploadImage(e.adminCookie, title, mediaTestPNG(t, 2, 2, r, 40, 60), title+".png", "image/png")
		mediaTestMustStatus(t, res, http.StatusCreated, "upload image")
		return res.mapData(t)["id"].(string)
	}
	first := upload("batch-stale-1", 10)
	second := upload("batch-stale-2", 20)
	mediaTestMustStatus(t, e.do(http.MethodDelete, "/api/images/"+first, e.adminCookie, nil), http.StatusNoContent, "delete first")

	mixed := e.do(http.MethodPost, "/api/images/batch/delete", e.adminCookie, map[string]any{
		"ids": []string{first, id.New(), second},
	})
	mediaTestMustStatus(t, mixed, http.StatusOK, "batch delete with stale ids")
	if mixed.mapData(t)["removed"].(float64) != 1 {
		t.Fatalf("batch removed=%s", mixed.body)
	}
	if len(e.do(http.MethodGet, "/api/images", e.adminCookie, nil).mapData(t)["items"].([]any)) != 0 {
		t.Fatal("expected all active images removed")
	}
}

func TestWallpaperBatchDeleteSkipsStaleAndForeignIDs(t *testing.T) {
	e := mediaTestNewEnv(t)
	upload := func(cookie, title string, r uint8) string {
		res := e.uploadWallpaper(cookie, []mediaTestField{{name: "type", value: "desktop"}, {name: "title", value: title}},
			mediaTestPNG(t, 4, 3, r, 50, 70), title+".png", "image/png")
		mediaTestMustStatus(t, res, http.StatusCreated, "upload wallpaper")
		return res.mapData(t)["id"].(string)
	}
	first := upload(e.adminCookie, "batch-wall-1", 30)
	second := upload(e.adminCookie, "batch-wall-2", 60)
	foreign := upload(e.memberCookie, "batch-wall-foreign", 90)
	mediaTestMustStatus(t, e.do(http.MethodDelete, "/api/wallpapers/"+first, e.adminCookie, nil), http.StatusNoContent, "delete first")

	mixed := e.do(http.MethodPost, "/api/wallpapers/batch/delete", e.adminCookie, map[string]any{
		"ids": []string{first, id.New(), foreign, second},
	})
	mediaTestMustStatus(t, mixed, http.StatusOK, "batch delete with stale ids")
	if mixed.mapData(t)["removed"].(float64) != 1 {
		t.Fatalf("batch removed=%s", mixed.body)
	}
	if len(e.do(http.MethodGet, "/api/wallpapers?scope=mine", e.adminCookie, nil).mapData(t)["items"].([]any)) != 0 {
		t.Fatal("expected own active wallpaper removed")
	}
	peerItems := e.do(http.MethodGet, "/api/wallpapers?scope=mine", e.memberCookie, nil).mapData(t)["items"].([]any)
	if len(peerItems) != 1 || peerItems[0].(map[string]any)["id"] != foreign {
		t.Fatalf("foreign wallpaper must remain: %+v", peerItems)
	}
}

func TestWallpaperUnfavoriteHiddenAndBatchFavoriteAtomic(t *testing.T) {
	e := mediaTestNewEnv(t)
	up := e.uploadWallpaper(e.adminCookie, []mediaTestField{
		{name: "type", value: "desktop"},
		{name: "title", value: "公开后隐藏"},
		{name: "visibility", value: "public"},
	}, mediaTestPNG(t, 4, 3, 12, 34, 56), "hidden-fav.png", "image/png")
	mediaTestMustStatus(t, up, http.StatusCreated, "upload public wallpaper")
	wallID := up.mapData(t)["id"].(string)

	// 批量收藏中只要有一个 ID 无效，整体回滚：不产生副本、不写收藏
	failedBatch := e.do(http.MethodPost, "/api/wallpapers/batch/favorite", e.memberCookie, map[string]any{
		"ids": []string{wallID, id.New()}, "favorite": true,
	})
	if failedBatch.code == http.StatusOK {
		t.Fatalf("batch favorite with missing id should fail: %s", failedBatch.body)
	}
	if len(e.do(http.MethodGet, "/api/wallpapers?scope=mine", e.memberCookie, nil).mapData(t)["items"].([]any)) != 0 {
		t.Fatal("failed batch favorite must roll back copied wallpaper")
	}

	fav := e.do(http.MethodPost, "/api/wallpapers/"+wallID+"/favorite", e.memberCookie, map[string]any{"favorite": true})
	mediaTestMustStatus(t, fav, http.StatusOK, "favorite public wallpaper")
	mediaTestMustStatus(t, e.do(http.MethodPatch, "/api/wallpapers/"+wallID, e.adminCookie, map[string]any{"visibility": "private"}), http.StatusOK, "hide wallpaper")

	unfav := e.do(http.MethodPost, "/api/wallpapers/"+wallID+"/favorite", e.memberCookie, map[string]any{"favorite": false})
	mediaTestMustStatus(t, unfav, http.StatusOK, "unfavorite hidden wallpaper")
	if unfav.mapData(t)["wallpaper"].(map[string]any)["favorite"] != false {
		t.Fatalf("unfavorite response=%s", unfav.body)
	}
	if len(e.do(http.MethodGet, "/api/wallpapers?scope=favorites", e.memberCookie, nil).mapData(t)["items"].([]any)) != 0 {
		t.Fatal("favorite should be removed")
	}
}

func TestWallpaperCopyAlignsExistingType(t *testing.T) {
	e := mediaTestNewEnv(t)
	data := mediaTestPNG(t, 4, 3, 99, 88, 77)
	peerOwn := e.uploadWallpaper(e.memberCookie, []mediaTestField{
		{name: "type", value: "mobile"},
		{name: "title", value: "成员手机壁纸"},
	}, data, "same-mobile.png", "image/png")
	mediaTestMustStatus(t, peerOwn, http.StatusCreated, "member upload mobile")
	adminPublic := e.uploadWallpaper(e.adminCookie, []mediaTestField{
		{name: "type", value: "desktop"},
		{name: "title", value: "管理员桌面壁纸"},
		{name: "visibility", value: "public"},
	}, data, "same-desktop.png", "image/png")
	mediaTestMustStatus(t, adminPublic, http.StatusCreated, "admin upload desktop")
	adminID := adminPublic.mapData(t)["id"].(string)

	copied := e.do(http.MethodPost, "/api/wallpapers/"+adminID+"/copy", e.memberCookie, map[string]any{})
	mediaTestMustStatus(t, copied, http.StatusOK, "copy public wallpaper")
	body := copied.mapData(t)
	if body["duplicate"] != true {
		t.Fatalf("copy should reuse existing row: %s", copied.body)
	}
	if body["wallpaper"].(map[string]any)["type"] != "desktop" {
		t.Fatalf("existing copy type should align to source: %s", copied.body)
	}
	desktopList := e.do(http.MethodGet, "/api/wallpapers?scope=mine&type=desktop", e.memberCookie, nil).mapData(t)
	if len(desktopList["items"].([]any)) != 1 {
		t.Fatalf("member desktop list=%+v", desktopList)
	}
}
