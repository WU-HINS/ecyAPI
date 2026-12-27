package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"ecyapi/internal/config"
)

// newAPIServer 建一个含 a/1..3 与 a/b/1..5 的数据集（含一张竖图）。
func newAPIServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "categories")
	for _, d := range []string{"a", filepath.Join("a", "b")} {
		if err := os.MkdirAll(filepath.Join(dataDir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	wide := subdirPNG(t, 20, 10)
	tall := subdirPNG(t, 10, 20)
	for i := 0; i < 3; i++ {
		os.WriteFile(filepath.Join(dataDir, "a", "w"+strconv.Itoa(i)+".png"), wide, 0o644)
	}
	for i := 0; i < 5; i++ {
		os.WriteFile(filepath.Join(dataDir, "a", "b", "p"+strconv.Itoa(i)+".png"), tall, 0o644)
	}
	s, err := New(config.Config{DataDir: dataDir, AdminPassword: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func getJSON(t *testing.T, s *Server, url string) (*httptest.ResponseRecorder, []byte) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
	return rec, rec.Body.Bytes()
}

// TestAPITree 分类树包含嵌套结构与计数。
func TestAPITree(t *testing.T) {
	s := newAPIServer(t)
	rec, body := getJSON(t, s, "/api/tree")
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, body)
	}
	var resp apiTreeResp
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("json: %v (%s)", err, body)
	}
	if resp.Categories != 2 {
		t.Fatalf("分类数 %d，期望 2", resp.Categories)
	}
	if resp.AllCount != 8 {
		t.Fatalf("图片总数 %d，期望 8", resp.AllCount)
	}
	if len(resp.Main.Children) != 1 || resp.Main.Children[0].Name != "a" {
		t.Fatalf("主库顶层节点不对: %+v", resp.Main.Children)
	}
	a := resp.Main.Children[0]
	if a.Count != 8 {
		t.Fatalf("a 计数 %d，期望 8", a.Count)
	}
	if len(a.Children) != 1 || a.Children[0].Name != "b" || a.Children[0].Count != 5 {
		t.Fatalf("a 的子节点不对: %+v", a.Children)
	}
}

// TestAPIImagesPaging 分页与方向过滤。
func TestAPIImagesPaging(t *testing.T) {
	s := newAPIServer(t)
	_, body := getJSON(t, s, "/api/images?category=a&page=1&size=3")
	var resp apiImagesResp
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("json: %v (%s)", err, body)
	}
	// a 自身有图且带子目录：按聚合口径 total 应为 8（3 张自己 + 5 张子目录）
	if resp.Total != 8 || len(resp.Items) != 3 {
		t.Fatalf("a 页面: total=%d items=%d", resp.Total, len(resp.Items))
	}
	if resp.Items[0].Thumb != resp.Items[0].Link+"?w=480" {
		t.Fatalf("缩略图地址不对: %+v", resp.Items[0])
	}

	// 方向过滤：a/b 全是竖图
	_, body2 := getJSON(t, s, "/api/images?category=a/b&orientation=landscape")
	var resp2 apiImagesResp
	json.Unmarshal(body2, &resp2)
	if resp2.Total != 0 || len(resp2.Items) != 0 {
		t.Fatalf("a/b 横图应为 0，得到 %+v", resp2)
	}
	_, body3 := getJSON(t, s, "/api/images?category=a/b&orientation=portrait")
	var resp3 apiImagesResp
	json.Unmarshal(body3, &resp3)
	if resp3.Total != 5 {
		t.Fatalf("a/b 竖图应为 5，得到 %d", resp3.Total)
	}

	// 容器节点：a 展开后包含子目录图片
	_, body4 := getJSON(t, s, "/api/images?category=@all&page=1&size=10")
	var resp4 apiImagesResp
	json.Unmarshal(body4, &resp4)
	if resp4.Total != 8 || len(resp4.Items) != 8 {
		t.Fatalf("@all 应 8 张，得到 total=%d items=%d", resp4.Total, len(resp4.Items))
	}

	// 第二页
	_, body5 := getJSON(t, s, "/api/images?category=@all&page=2&size=5")
	var resp5 apiImagesResp
	json.Unmarshal(body5, &resp5)
	if len(resp5.Items) != 3 {
		t.Fatalf("第二页应剩 3 张，得到 %d", len(resp5.Items))
	}
}

// TestAPIImagesUnknown 未知分类返回 404。
func TestAPIImagesUnknown(t *testing.T) {
	s := newAPIServer(t)
	rec, _ := getJSON(t, s, "/api/images?category=not-exist")
	if rec.Code != 404 {
		t.Fatalf("期望 404，得到 %d", rec.Code)
	}
}

// TestAPIStats 概览数字正确。
func TestAPIStats(t *testing.T) {
	s := newAPIServer(t)
	_, body := getJSON(t, s, "/api/stats")
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("json: %v", err)
	}
	if int(m["categories"].(float64)) != 2 || int(m["images"].(float64)) != 8 {
		t.Fatalf("stats 不对: %s", body)
	}
}
