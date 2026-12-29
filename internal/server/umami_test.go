package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func postUmami(t *testing.T, s *Server, cookie *http.Cookie, script, id string) (int, map[string]any) {
	t.Helper()
	form := url.Values{}
	form.Set("umami_script", script)
	form.Set("umami_website_id", id)
	req := httptest.NewRequest("POST", "/admin/umami", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Async", "1")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return rec.Code, m
}

func umamiPage(t *testing.T, s *Server, path string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec.Body.String()
}

func umamiSettingsFile(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("data/settings.json")
	if err != nil {
		t.Fatalf("读取 settings.json 失败: %v", err)
	}
	return string(b)
}

// TestUmamiInjectedOnPublicPages 所有公开 HTML 页面注入 Umami 脚本，后台不注入。
func TestUmamiInjectedOnPublicPages(t *testing.T) {
	s := newGalleryServer(t, 2, nil)
	cookie := login(t, s, "pw")
	if cookie == nil {
		t.Fatal("登录失败")
	}
	// 先预热一次图库 HTML 缓存：改配置后必须换键，不能继续返回旧页面。
	if body := umamiPage(t, s, "/img"); strings.Contains(body, "data-website-id") {
		t.Fatal("未配置时图库页不应注入 Umami")
	}
	script := "https://cloud.umami.is/script.js"
	id := "11111111-2222-3333-4444-555555555555"
	if code, m := postUmami(t, s, cookie, script, id); code != http.StatusOK || m["ok"] != true {
		t.Fatalf("保存 Umami 失败: code=%d %v", code, m)
	}
	want := "<script async src=\"" + script + "\" data-website-id=\"" + id + "\"></script>"
	for _, path := range []string{"/", "/docs", "/img", "/json?invalid=1"} {
		body := umamiPage(t, s, path)
		if !strings.Contains(body, want) {
			t.Fatalf("%s 未注入 Umami 脚本", path)
		}
	}
	// 后台页面不注入
	req := httptest.NewRequest("GET", "/admin", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "data-website-id") {
		t.Fatal("后台页面不应注入 Umami 脚本")
	}

	// 配置已落盘
	var saved settingsJSON
	if err := json.Unmarshal([]byte(umamiSettingsFile(t)), &saved); err != nil {
		t.Fatalf("解析 settings.json 失败: %v", err)
	}
	if saved.UmamiScript != script || saved.UmamiWebsiteID != id {
		t.Fatalf("settings.json 未保存 Umami: %+v", saved)
	}
	s2 := &Server{}
	if err := s2.loadSettings(); err != nil {
		t.Fatalf("loadSettings: %v", err)
	}
	if s2.umamiScript != script || s2.umamiWebsiteID != id {
		t.Fatalf("重启后 Umami 配置未恢复: %q %q", s2.umamiScript, s2.umamiWebsiteID)
	}
	if got := s2.umamiSnippetHTML(); got != want {
		t.Fatalf("重启后脚本片段 = %q", got)
	}

	// 清空两项即关闭
	if code, m := postUmami(t, s, cookie, "", ""); code != http.StatusOK || m["ok"] != true {
		t.Fatalf("关闭 Umami 失败: code=%d %v", code, m)
	}
	for _, path := range []string{"/", "/docs", "/img"} {
		if body := umamiPage(t, s, path); strings.Contains(body, "data-website-id") {
			t.Fatalf("%s 关闭后仍注入 Umami", path)
		}
	}
}

// TestUmamiValidation 非法脚本/网站 ID 不得生效，也不得覆盖已有配置。
func TestUmamiValidation(t *testing.T) {
	s := newGalleryServer(t, 1, nil)
	cookie := login(t, s, "pw")
	if cookie == nil {
		t.Fatal("登录失败")
	}
	cases := []struct{ script, id string }{
		{"javascript:alert(1)", "good-id"},
		{"//evil.example/script.js", "good-id"},
		{"https://cloud.umami.is/script.js", "bad id"},
		{"", "good-id"},
		{"https://cloud.umami.is/script.js", ""},
	}
	for _, c := range cases {
		code, m := postUmami(t, s, cookie, c.script, c.id)
		if code != http.StatusOK || m["ok"] == true {
			t.Fatalf("非法 Umami 配置应被拒绝: %+v -> code=%d %v", c, code, m)
		}
	}
	if s.umamiScript != "" || s.umamiWebsiteID != "" {
		t.Fatalf("非法配置不应写入: %q %q", s.umamiScript, s.umamiWebsiteID)
	}

	// 站内路径脚本地址允许
	if code, m := postUmami(t, s, cookie, "/umami/script.js", "site-1"); code != http.StatusOK || m["ok"] != true {
		t.Fatalf("站内脚本地址应允许: code=%d %v", code, m)
	}
	if !strings.Contains(umamiPage(t, s, "/"), "src=\"/umami/script.js\"") {
		t.Fatal("站内脚本地址未注入")
	}
}
