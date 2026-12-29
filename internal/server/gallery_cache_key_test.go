package server

import "testing"

// TestGalleryCacheKeyIncludesTemplateHash 图库 HTML 缓存的目录名必须包含当前模板摘要：
// 模板（含前端脚本）更新后旧缓存目录不再被命中，避免升级后仍返回旧版页面。
func TestGalleryCacheKeyIncludesTemplateHash(t *testing.T) {
	if h := galleryTemplateHash(); h == "" || h == "0" {
		t.Fatalf("内嵌 gallery.html 摘要异常: %q", h)
	}
	s := &Server{}
	s.templateHash = "aaaa1111"
	d1, f1 := s.galleryCacheKey("big", 7)
	s.templateHash = "bbbb2222"
	d2, _ := s.galleryCacheKey("big", 7)
	if d1 == d2 {
		t.Fatalf("模板摘要变化后缓存目录应变化，仍是 %s", d1)
	}
	if f1 != "big.html" {
		t.Fatalf("缓存文件名 = %q", f1)
	}
	// Umami 配置变化后缓存目录也要变化。
	s.templateHash = "cccc3333"
	s.umamiScript = "https://cloud.umami.is/script.js"
	s.umamiWebsiteID = "site-a"
	d3, _ := s.galleryCacheKey("big", 7)
	s.umamiWebsiteID = "site-b"
	d4, _ := s.galleryCacheKey("big", 7)
	if d3 == d4 {
		t.Fatalf("Umami 配置变化后缓存目录应变化，仍是 %s", d3)
	}
}
