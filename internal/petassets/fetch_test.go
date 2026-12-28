package petassets

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeUpstream 模拟 pet.alcy.cc：脚本内容决定素材目录（webp / webm）。
type fakeUpstream struct {
	*httptest.Server
	mu   sync.Mutex
	hits map[string]int
}

func newFakeUpstream(t *testing.T, kind string) *fakeUpstream {
	t.Helper()
	f := &fakeUpstream{hits: map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/dsh-pet.standalone.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		io.WriteString(w, "/* animation dir: assets/"+kind+"/ */ var ANIM_EXT = '."+kind+"';")
	})
	mux.HandleFunc("/assets/config.jsonc", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"animations":{"idle":["待机呼吸休闲"],"turn":["东张西望"]}}`)
	})
	mux.HandleFunc("/assets/pic/", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "png") })
	mux.HandleFunc("/assets/fonts/", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ttf") })
	for _, k := range []string{"webp", "webm"} {
		k := k
		mux.HandleFunc("/assets/"+k+"/", func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			f.hits[k]++
			f.mu.Unlock()
			if k != kind {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", map[string]string{"webp": "image/webp", "webm": "video/webm"}[k])
			io.WriteString(w, strings.ToUpper(k))
		})
	}
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

func (f *fakeUpstream) count(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[kind]
}

func TestAssetFormat(t *testing.T) {
	cases := []struct{ script, dir, ext string }{
		{"var s = root + '/assets/webp/' + name + '.webp';", "webp", ".webp"},
		{"el.src = root + '/assets/webm/' + name + '.webm';", "webm", ".webm"},
		{"no animation path here", "webp", ".webp"},
	}
	for _, c := range cases {
		dir, ext := AssetFormat([]byte(c.script))
		if dir != c.dir || ext != c.ext {
			t.Fatalf("AssetFormat(%q) = %s/%s，期望 %s/%s", c.script, dir, ext, c.dir, c.ext)
		}
	}
}

// TestFetchFollowsScriptFormatWebp 上游脚本用 assets/webp 时必须下载 .webp，而不是继续下 .webm。
func TestFetchFollowsScriptFormatWebp(t *testing.T) {
	up := newFakeUpstream(t, "webp")
	dir := t.TempDir()
	res, err := Fetch(dir, up.URL, nil)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if res.Added != 2 || res.Failed != 0 {
		t.Fatalf("新增/失败 = %d/%d，期望 2/0", res.Added, res.Failed)
	}
	for _, name := range []string{"待机呼吸休闲", "东张西望"} {
		p := filepath.Join(dir, "assets", "webp", name+".webp")
		data, err := os.ReadFile(p)
		if err != nil || string(data) != "WEBP" {
			t.Fatalf("%s 内容不对: %q err=%v", p, data, err)
		}
	}
	if n := up.count("webm"); n != 0 {
		t.Fatalf("不应再请求 webm，实际 %d 次", n)
	}
	if n := up.count("webp"); n < 2 {
		t.Fatalf("应请求 webp 动画，实际 %d 次", n)
	}

	// 第二次运行：脚本/配置刷新，动画已存在应跳过。
	res, err = Fetch(dir, up.URL, nil)
	if err != nil {
		t.Fatalf("第二次 Fetch: %v", err)
	}
	if res.Added != 0 || res.Skipped != 2 {
		t.Fatalf("第二次新增/跳过 = %d/%d，期望 0/2", res.Added, res.Skipped)
	}
}

// TestFetchLegacyWebmScript 老脚本仍用 assets/webm 时保持兼容。
func TestFetchLegacyWebmScript(t *testing.T) {
	up := newFakeUpstream(t, "webm")
	dir := t.TempDir()
	res, err := Fetch(dir, up.URL, nil)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if res.Added != 2 {
		t.Fatalf("新增 = %d，期望 2", res.Added)
	}
	if _, err := os.Stat(filepath.Join(dir, "assets", "webm", "待机呼吸休闲.webm")); err != nil {
		t.Fatalf("legacy webm 素材缺失: %v", err)
	}
	if n := up.count("webp"); n != 0 {
		t.Fatalf("legacy 脚本不应请求 webp，实际 %d 次", n)
	}
}

// TestFetchFailsWithoutAnimations 一个动画都没下载到时应报错，发版流水线才能拦住空白看板娘。
func TestFetchFailsWithoutAnimations(t *testing.T) {
	up := newFakeUpstream(t, "none") // 目录名不匹配 → 两个素材目录都 404
	if _, err := Fetch(t.TempDir(), up.URL, nil); err == nil {
		t.Fatal("应报错，实际成功")
	}
}

// TestFetchRefreshesScriptButKeepsCustomConfig 老安装升级场景：
// 脚本要刷新成新版（才能识别 webp），用户改过的配置保留不被覆盖。
func TestFetchRefreshesScriptButKeepsCustomConfig(t *testing.T) {
	up := newFakeUpstream(t, "webp")
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	custom := []byte("{\"animations\":{\"idle\":[\"待机呼吸休闲\"]},\"custom\":true}")
	if err := os.WriteFile(filepath.Join(dir, "assets", "config.jsonc"), custom, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dsh-pet.standalone.js"), []byte("old assets/webm/"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Fetch(dir, up.URL, nil)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if res.Added != 1 {
		t.Fatalf("新增 = %d，期望 1（按旧配置只下一项）", res.Added)
	}
	gotCfg, err := os.ReadFile(filepath.Join(dir, "assets", "config.jsonc"))
	if err != nil || string(gotCfg) != string(custom) {
		t.Fatalf("自定义配置被覆盖: %q err=%v", gotCfg, err)
	}
	script, err := os.ReadFile(filepath.Join(dir, "dsh-pet.standalone.js"))
	if err != nil || !strings.Contains(string(script), "assets/webp/") {
		t.Fatalf("脚本未刷新为 webp 版: %q err=%v", script, err)
	}
	if n := up.count("webm"); n != 0 {
		t.Fatalf("升级后不应再请求 webm，实际 %d 次", n)
	}
}
