package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"ecyapi/internal/config"
)

func postAsync(t *testing.T, s *Server, cookie *http.Cookie, path string, form url.Values) (int, map[string]any, string) {
	t.Helper()
	var body string
	if form != nil {
		body = form.Encode()
	}
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Async", "1")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return rec.Code, m, rec.Body.String()
}

// TestAdminAsyncJSON 异步请求返回 JSON {ok,msg}，不再返回结果页。
func TestAdminAsyncJSON(t *testing.T) {
	s := newGalleryServer(t, 5, nil)
	cookie := login(t, s, "pw")

	// 成功：保存设置
	code, m, raw := postAsync(t, s, cookie, "/admin/settings", url.Values{"base_url": {"https://async.example.com"}})
	if code != 200 || m == nil || m["ok"] != true {
		t.Fatalf("保存设置应返回 ok=true: code=%d raw=%s", code, raw)
	}
	if strings.Contains(raw, "<!doctype") {
		t.Fatalf("异步响应不应是 HTML: %s", raw)
	}

	// 失败：删除分类未勾选确认 → ok=false
	_, m2, raw2 := postAsync(t, s, cookie, "/admin/category/delete", url.Values{"category": {"big"}})
	if m2 == nil || m2["ok"] != false {
		t.Fatalf("缺确认应返回 ok=false: %s", raw2)
	}
	if _, err := s.st.Count(t.Context(), "big"); err != nil {
		t.Fatalf("分类不应被删除: %v", err)
	}

	// 成功：切换图库可见性
	_, m3, raw3 := postAsync(t, s, cookie, "/admin/gallery/visibility", url.Values{"category": {"big"}})
	if m3 == nil || m3["ok"] != true {
		t.Fatalf("切换可见性应成功: %s", raw3)
	}

	// 失败：创建非法分类名
	_, m4, raw4 := postAsync(t, s, cookie, "/admin/create", url.Values{"new_table_name": {"bad/name/too/deep"}})
	if m4 == nil || m4["ok"] != false {
		t.Fatalf("非法分类名应返回 ok=false: %s", raw4)
	}
}

// TestAdminAsyncRoots 附加图库保存异步返回 JSON（不走 303 跳转）。
func TestAdminAsyncRoots(t *testing.T) {
	s := newGalleryServer(t, 3, nil)
	cookie := login(t, s, "pw")
	code, m, raw := postAsync(t, s, cookie, "/admin/roots", url.Values{"name": {"x"}, "path": {"/tmp/nonexistent-root-for-test"}})
	if code != 200 || m == nil || m["ok"] != true {
		t.Fatalf("附加图库保存应返回 JSON ok=true: code=%d raw=%s", code, raw)
	}
}

// TestAdminNonAsyncStillHTML 普通表单提交（无 JS 兜底）仍返回可读的结果页。
func TestAdminNonAsyncStillHTML(t *testing.T) {
	s := newGalleryServer(t, 3, nil)
	cookie := login(t, s, "pw")
	body := postAdmin(t, s, cookie, "/admin/settings", url.Values{"base_url": {"https://html.example.com"}})
	if !strings.Contains(body, "域名已保存") {
		t.Fatalf("非异步应返回结果页消息: %s", body)
	}
	if ct := "text/html"; !strings.Contains(body, "<html") {
		t.Fatalf("非异步应是 HTML (%s)", ct)
	}
}

// TestAdminAsyncUpload 上传接口异步返回 JSON，并给出成功数。
func TestAdminAsyncUpload(t *testing.T) {
	s := newGalleryServer(t, 1, func(c *config.Config) { c.MaxUploadBytes = 1 << 20 })
	cookie := login(t, s, "pw")
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("category", "big")
	fw, _ := mw.CreateFormFile("files", "newfile.png")
	_, _ = fw.Write(subdirPNG(t, 8, 8))
	_ = mw.Close()
	req := httptest.NewRequest("POST", "/admin/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Async", "1")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("上传应返回 JSON: %v (%s)", err, rec.Body.String())
	}
	if m["ok"] != true || !strings.Contains(m["msg"].(string), "成功上传 1 / 1") {
		t.Fatalf("上传结果不对: %s", rec.Body.String())
	}
	_ = http.MethodPost
}
