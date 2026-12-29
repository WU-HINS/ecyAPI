package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ecyapi/internal/config"
)

// newFilesAdminServer 建一个同时有主图库与附加图库的文件管理测试服务。
// 主图库：
//
//	root.png
//	人物/p1.png, 人物/sub/p2.png, 人物/sub/deeper/p3.png, 人物/notes.txt
//	.Trash/t1.png, bad?name/q1.png, 空目录/
//
// 附加图库「外库」：ext.png, 子/x.png
func newFilesAdminServer(t *testing.T) (*Server, *http.Cookie, string, string) {
	t.Helper()
	dir := t.TempDir()
	oldWd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	dataDir := filepath.Join(dir, "categories")
	extDir := filepath.Join(dir, "ext")
	png := subdirPNG(t, 16, 9)
	write := func(base, rel string, data []byte) {
		t.Helper()
		p := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{
		"root.png", "人物/p1.png", "人物/sub/p2.png", "人物/sub/deeper/p3.png",
		".Trash/t1.png", "bad?name/q1.png",
	} {
		write(dataDir, rel, png)
	}
	write(dataDir, "人物/notes.txt", []byte("not an image"))
	if err := os.MkdirAll(filepath.Join(dataDir, "空目录"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(extDir, "ext.png", png)
	write(extDir, "子/x.png", png)

	cfg := config.Config{
		DataDir: dataDir, AdminPassword: "pw", MaxDepth: 2,
		ExtraRoots: []config.ExtraRoot{{Name: "外库", Path: extDir}},
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cookie := login(t, s, "pw")
	if cookie == nil {
		t.Fatal("登录失败，未拿到会话 cookie")
	}
	return s, cookie, dataDir, extDir
}

func filesReq(t *testing.T, s *Server, cookie *http.Cookie, method, target string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func filesTree(t *testing.T, s *Server, cookie *http.Cookie) *adminFileTreeResp {
	t.Helper()
	rec := filesReq(t, s, cookie, "GET", "/admin/files/tree", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("tree 状态码 %d: %s", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("tree 响应不应缓存: %q", cc)
	}
	var resp adminFileTreeResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("tree JSON: %v", err)
	}
	return &resp
}

func findFileRoot(t *testing.T, resp *adminFileTreeResp, key string) *adminFileRoot {
	t.Helper()
	for _, r := range resp.Roots {
		if r.Key == key {
			return r
		}
	}
	t.Fatalf("没有根 %q", key)
	return nil
}

func findFileNode(t *testing.T, nodes []*adminFileNode, path string) *adminFileNode {
	t.Helper()
	var walk func([]*adminFileNode) *adminFileNode
	walk = func(list []*adminFileNode) *adminFileNode {
		for _, n := range list {
			if n.Path == path {
				return n
			}
			if got := walk(n.Children); got != nil {
				return got
			}
		}
		return nil
	}
	n := walk(nodes)
	if n == nil {
		t.Fatalf("目录树里没有 %q", path)
	}
	return n
}

func filesList(t *testing.T, s *Server, cookie *http.Cookie, q url.Values) *adminFileListResp {
	t.Helper()
	rec := filesReq(t, s, cookie, "GET", "/admin/files/list?"+q.Encode(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list 状态码 %d: %s", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("list 响应不应缓存: %q", cc)
	}
	var resp adminFileListResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("list JSON: %v", err)
	}
	return &resp
}

func filesNames(resp *adminFileListResp) []string {
	out := make([]string, 0, len(resp.Items))
	for _, it := range resp.Items {
		out = append(out, it.Name)
	}
	return out
}

// TestAdminFilesTreeAllFolders 文件管理列出所有真实目录（含不合规名、超深、空目录与附加图库）。
func TestAdminFilesTreeAllFolders(t *testing.T) {
	s, cookie, _, _ := newFilesAdminServer(t)
	resp := filesTree(t, s, cookie)
	if len(resp.Roots) != 2 {
		t.Fatalf("根数量 = %d，期望 2（主图库+外库）", len(resp.Roots))
	}
	main := findFileRoot(t, resp, "")
	if main.Name != "主图库" {
		t.Fatalf("主根名称 = %q", main.Name)
	}
	if main.Count != 1 || main.Total != 6 {
		t.Fatalf("主库本层/递归 = %d/%d，期望 1/6", main.Count, main.Total)
	}
	rootList := []string{}
	for _, c := range main.Children {
		rootList = append(rootList, c.Name)
	}
	joined := strings.Join(rootList, ",")
	for _, want := range []string{".Trash", "bad?name", "人物", "空目录"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("主库缺失目录 %q: %v", want, rootList)
		}
	}
	people := findFileNode(t, main.Children, "人物")
	if people.Count != 1 || people.Total != 3 {
		t.Fatalf("人物 本层/递归 = %d/%d，期望 1/3（notes.txt 不计）", people.Count, people.Total)
	}
	sub := findFileNode(t, main.Children, "人物/sub")
	if sub.Count != 1 || sub.Total != 2 {
		t.Fatalf("人物/sub = %d/%d，期望 1/2", sub.Count, sub.Total)
	}
	deeper := findFileNode(t, main.Children, "人物/sub/deeper")
	if !deeper.Invalid {
		t.Fatalf("超深目录应标记 invalid: %+v", deeper)
	}
	if trash := findFileNode(t, main.Children, ".Trash"); trash.Count != 1 || !trash.Invalid {
		t.Fatalf(".Trash 节点不对: %+v", trash)
	}
	if bad := findFileNode(t, main.Children, "bad?name"); bad.Count != 1 || !bad.Invalid {
		t.Fatalf("bad?name 节点不对: %+v", bad)
	}
	if empty := findFileNode(t, main.Children, "空目录"); empty.Count != 0 || empty.Total != 0 {
		t.Fatalf("空目录节点不对: %+v", empty)
	}
	ext := findFileRoot(t, resp, "外库")
	if ext.Name != "外库" || ext.Count != 1 || ext.Total != 2 {
		t.Fatalf("外库 = %+v", ext)
	}
	if got := findFileNode(t, ext.Children, "子"); got.Total != 1 {
		t.Fatalf("外库/子 = %+v", got)
	}
}

// TestAdminFilesDefaultNoAggregate 父目录默认只列本层，aggregate=1 才递归；并分页。
func TestAdminFilesDefaultNoAggregate(t *testing.T) {
	s, cookie, _, _ := newFilesAdminServer(t)

	direct := filesList(t, s, cookie, url.Values{"root": {""}, "dir": {"人物"}})
	if direct.Total != 1 || len(direct.Items) != 1 || direct.Items[0].Name != "p1.png" {
		t.Fatalf("默认应只列本层: total=%d items=%v", direct.Total, filesNames(direct))
	}
	if direct.Items[0].Path != "人物/p1.png" {
		t.Fatalf("路径 = %q", direct.Items[0].Path)
	}
	if direct.Items[0].Width <= 0 || direct.Items[0].Height <= 0 {
		t.Fatalf("列表应返回图片宽高用于预先占位: %+v", direct.Items[0])
	}

	agg := filesList(t, s, cookie, url.Values{"root": {""}, "dir": {"人物"}, "aggregate": {"1"}})
	if agg.Total != 3 || len(agg.Items) != 3 {
		t.Fatalf("聚合应含子目录: total=%d items=%v", agg.Total, filesNames(agg))
	}
	paths := map[string]bool{}
	for _, it := range agg.Items {
		paths[it.Path] = true
	}
	for _, want := range []string{"人物/p1.png", "人物/sub/p2.png", "人物/sub/deeper/p3.png"} {
		if !paths[want] {
			t.Fatalf("聚合缺少 %s: %v", want, paths)
		}
	}

	// 根目录默认不聚合：只有 root.png，不含人物等子目录
	rootDirect := filesList(t, s, cookie, url.Values{"root": {""}, "dir": {""}})
	if rootDirect.Total != 1 || rootDirect.Items[0].Name != "root.png" {
		t.Fatalf("根目录默认应只列本层: %v", filesNames(rootDirect))
	}
	rootAgg := filesList(t, s, cookie, url.Values{"root": {""}, "dir": {""}, "aggregate": {"1"}})
	if rootAgg.Total != 6 {
		t.Fatalf("根目录聚合 total = %d，期望 6（notes.txt 不计）", rootAgg.Total)
	}

	// 非法目录名（.Trash、bad?name）也能列出
	trash := filesList(t, s, cookie, url.Values{"root": {""}, "dir": {".Trash"}})
	if trash.Total != 1 || trash.Items[0].Name != "t1.png" {
		t.Fatalf(".Trash 列表 = %v", filesNames(trash))
	}
	bad := filesList(t, s, cookie, url.Values{"root": {""}, "dir": {"bad?name"}})
	if bad.Total != 1 || bad.Items[0].Name != "q1.png" {
		t.Fatalf("bad?name 列表 = %v", filesNames(bad))
	}
	if bad.Label != "主图库 / bad?name" {
		t.Fatalf("label = %q", bad.Label)
	}

	// 分页（聚合）
	p1 := filesList(t, s, cookie, url.Values{"root": {""}, "dir": {"人物"}, "aggregate": {"1"}, "size": {"2"}, "page": {"1"}})
	if p1.Total != 3 || p1.Pages != 2 || len(p1.Items) != 2 {
		t.Fatalf("分页 1 = total %d pages %d items %d", p1.Total, p1.Pages, len(p1.Items))
	}
	p2 := filesList(t, s, cookie, url.Values{"root": {""}, "dir": {"人物"}, "aggregate": {"1"}, "size": {"2"}, "page": {"2"}})
	if len(p2.Items) != 1 || p2.Total != 3 {
		t.Fatalf("分页 2 = %v", filesNames(p2))
	}

	// 附加图库
	ext := filesList(t, s, cookie, url.Values{"root": {"外库"}, "dir": {""}, "aggregate": {"1"}})
	if ext.Total != 2 {
		t.Fatalf("外库聚合 total = %d，期望 2", ext.Total)
	}
	foundSub := false
	for _, it := range ext.Items {
		if it.Path == "子/x.png" {
			foundSub = true
		}
	}
	if !foundSub {
		t.Fatalf("外库聚合缺少 子/x.png: %+v", ext.Items)
	}
}

// TestAdminFilesRawNoStore 原图接口需登录、禁止缓存，且按白名单限制扩展名。
func TestAdminFilesRawNoStore(t *testing.T) {
	s, cookie, dataDir, _ := newFilesAdminServer(t)
	src := filepath.Join(dataDir, "bad?name", "q1.png")
	want, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	link := "/admin/files/raw?" + url.Values{"root": {""}, "path": {"bad?name/q1.png"}}.Encode()

	rec := filesReq(t, s, cookie, "GET", link, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("raw 状态码 %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Body.Bytes(); string(got) != string(want) {
		t.Fatalf("raw 内容不一致: %d bytes vs %d", len(got), len(want))
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %q", ct)
	}
	cc := rec.Header().Get("Cache-Control")
	if !strings.Contains(cc, "no-store") || !strings.Contains(cc, "no-cache") {
		t.Fatalf("raw 必须禁止缓存，实际 Cache-Control=%q", cc)
	}
	if rec.Header().Get("ETag") != "" {
		t.Fatalf("后台专用图片不应输出 ETag（否则可能命中 304）: %q", rec.Header().Get("ETag"))
	}
	if !strings.Contains(rec.Header().Get("Expires"), "0") && rec.Header().Get("Expires") != "" {
		t.Fatalf("Expires 应被禁用或为空: %q", rec.Header().Get("Expires"))
	}

	// 未登录
	if rec := filesReq(t, s, nil, "GET", link, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("未登录 raw 状态码 = %d", rec.Code)
	}

	// 非媒体文件不通过
	notMedia := "/admin/files/raw?" + url.Values{"root": {""}, "path": {"人物/notes.txt"}}.Encode()
	if rec := filesReq(t, s, cookie, "GET", notMedia, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("notes.txt 应 404，得到 %d", rec.Code)
	}

	// 路径穿越
	outside := filepath.Join(filepath.Dir(dataDir), "secret.png")
	if err := os.WriteFile(outside, want, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"../secret.png", "/etc/passwd", "人物/../../secret.png"} {
		u := "/admin/files/raw?" + url.Values{"root": {""}, "path": {p}}.Encode()
		rec := filesReq(t, s, cookie, "GET", u, nil)
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusBadRequest {
			t.Fatalf("穿越路径 %q 应被拒绝，得到 %d", p, rec.Code)
		}
	}
}

// TestAdminFilesDelete 批量删除跨目录文件、拒绝非法路径与非媒体文件，并刷新目录计数。
func TestAdminFilesDelete(t *testing.T) {
	s, cookie, dataDir, _ := newFilesAdminServer(t)

	rec := filesReq(t, s, cookie, "POST", "/admin/files/delete", url.Values{
		"root":  {""},
		"paths": {"人物/p1.png", ".Trash/t1.png"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("delete 状态码 %d: %s", rec.Code, rec.Body.String())
	}
	var res struct {
		OK      bool `json:"ok"`
		Deleted int  `json:"deleted"`
		Failed  int  `json:"failed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.Deleted != 2 || res.Failed != 0 {
		t.Fatalf("删除结果 = %+v", res)
	}
	for _, gone := range []string{"人物/p1.png", ".Trash/t1.png"} {
		if _, err := os.Stat(filepath.Join(dataDir, filepath.FromSlash(gone))); !os.IsNotExist(err) {
			t.Fatalf("%s 应被删除: %v", gone, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, "人物", "sub", "p2.png")); err != nil {
		t.Fatalf("未选中的文件不应被删: %v", err)
	}

	// 目录树计数立刻反映删除
	resp := filesTree(t, s, cookie)
	main := findFileRoot(t, resp, "")
	if main.Total != 4 {
		t.Fatalf("删除后主库 total = %d，期望 4", main.Total)
	}
	people := findFileNode(t, main.Children, "人物")
	if people.Count != 0 || people.Total != 2 {
		t.Fatalf("删除后 人物 = %d/%d，期望 0/2", people.Count, people.Total)
	}

	// 非法请求：非媒体、穿越、目录，一律不删
	rec = filesReq(t, s, cookie, "POST", "/admin/files/delete", url.Values{
		"root":  {""},
		"paths": {"人物/notes.txt", "../secret.png", "人物/sub"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("非法删除请求状态码 = %d", rec.Code)
	}
	res = struct {
		OK      bool `json:"ok"`
		Deleted int  `json:"deleted"`
		Failed  int  `json:"failed"`
	}{}
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.OK || res.Deleted != 0 || res.Failed != 3 {
		t.Fatalf("非法删除结果 = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "人物", "notes.txt")); err != nil {
		t.Fatalf("notes.txt 不应被删: %v", err)
	}

	// 未登录
	if rec := filesReq(t, s, nil, "POST", "/admin/files/delete", url.Values{"root": {""}, "paths": {"x.png"}}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("未登录删除状态码 = %d", rec.Code)
	}
}

// TestAdminFilesAuth 未登录不能访问文件管理接口。
func TestAdminFilesAuth(t *testing.T) {
	s, _, _, _ := newFilesAdminServer(t)
	for _, target := range []string{
		"/admin/files/tree",
		"/admin/files/list?" + url.Values{"root": {""}, "dir": {""}}.Encode(),
	} {
		if rec := filesReq(t, s, nil, "GET", target, nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s 未登录状态码 = %d", target, rec.Code)
		}
	}
}

// TestAdminFilesInvalidDirsStayOutOfGallery 不合规目录只在文件管理可见，
// 不会进入图库分类树，也不能通过图库分类接口访问（不污染 /api/tree 与分类索引）。
func TestAdminFilesInvalidDirsStayOutOfGallery(t *testing.T) {
	s, cookie, _, _ := newFilesAdminServer(t)

	// 文件管理树必须能看到不合规目录
	resp := filesTree(t, s, cookie)
	main := findFileRoot(t, resp, "")
	have := map[string]bool{}
	for _, n := range main.Children {
		have[n.Name] = true
	}
	for _, name := range []string{".Trash", "bad?name"} {
		if !have[name] {
			t.Fatalf("文件管理树缺少 %q: %v", name, have)
		}
	}

	// 图库分类树（store 索引）不应出现它们
	rec, body := getJSON(t, s, "/api/tree")
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/tree 状态码 = %d", rec.Code)
	}
	for _, bad := range []string{".Trash", "bad?name"} {
		if strings.Contains(string(body), bad) {
			t.Fatalf("图库分类树被不合规目录污染（出现 %q）: %s", bad, body)
		}
	}
	// 也不能作为分类被图库 API 查到
	for _, cat := range []string{".Trash", "bad?name"} {
		q := url.Values{"category": {cat}}.Encode()
		rec, _ := getJSON(t, s, "/api/images?"+q)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("不合规目录 %q 不应被图库 API 识别，状态码 %d", cat, rec.Code)
		}
	}
	// 正常分类不受影响
	q := url.Values{"category": {"人物"}}.Encode()
	if rec, _ := getJSON(t, s, "/api/images?"+q); rec.Code != http.StatusOK {
		t.Fatalf("正常分类应可访问，状态码 %d", rec.Code)
	}
}
