// Package petassets 下载看板娘（dsh-pet）的静态资源。
//
// 仓库只内置脚本/配置/光标/字体；动画（上游 2026-11 起为 WebP，此前为 WebM）
// 有几十 MB，不随二进制分发。
// 两种用法：
//   - 命令行：go run ./tools/fetchassets -dir data/static
//   - 服务端内置：ecyapi -fetch-assets（Docker 里补素材最方便）
package petassets

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
)

// DefaultBase 上游素材地址。
const DefaultBase = "https://pet.alcy.cc"

// Result 下载结果统计。
type Result struct {
	Added   int
	Skipped int
	Failed  int
}

// Fetch 把素材下载到 dir（会创建子目录），已存在的文件跳过。
func Fetch(dir, base string, logf func(format string, args ...any)) (Result, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	f := &fetcher{
		client: &http.Client{Timeout: 60 * time.Second},
		base:   strings.TrimRight(base, "/"),
		dir:    dir,
	}
	var res Result

	// 1) 脚本、配置、光标、字体。
	// 脚本每次刷新：上游可能换了动画格式（webm → webp），必须拿到新脚本
	// 才能知道该下载哪种素材。配置已存在时保留（可能被用户自定义过），
	// 缺失才下载；新脚本对旧配置里的动画名向后兼容。
	must := []struct {
		urlPath, rel string
		force        bool
	}{
		{"/dsh-pet.standalone.js", "dsh-pet.standalone.js", true},
		{"/assets/config.jsonc", "assets/config.jsonc", false},
	}
	for _, m := range must {
		if err := f.get(m.urlPath, m.rel, m.force); err != nil {
			return res, fmt.Errorf("下载 %s 失败: %w", m.rel, err)
		}
	}
	script, err := os.ReadFile(filepath.Join(dir, "dsh-pet.standalone.js"))
	if err != nil {
		return res, fmt.Errorf("读取脚本失败: %w", err)
	}
	assetDir, assetExt := AssetFormat(script)
	logf("动画素材格式：assets/%s/*%s（按 dsh-pet.standalone.js 判定）", assetDir, assetExt)

	for _, p := range []string{"cursor-grab.png", "cursor-grabbing.png"} {
		if err := f.get("/assets/pic/"+p, "assets/pic/"+p, false); err != nil {
			logf("下载光标失败 %s: %v", p, err)
		}
	}
	font := "上首软糖体.ttf"
	if err := f.get("/assets/fonts/"+url.PathEscape(font), "assets/fonts/"+font, false); err != nil {
		logf("下载字体失败: %v", err)
	}

	// 2) 动画
	names, err := f.animationNames()
	if err != nil {
		return res, fmt.Errorf("解析配置失败: %w", err)
	}
	logf("配置里共 %d 个候选动画名", len(names))
	var mu sync.Mutex
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, name := range names {
		rel := "assets/" + assetDir + "/" + name + assetExt
		if fileExists(filepath.Join(dir, filepath.FromSlash(rel))) {
			mu.Lock()
			res.Skipped++
			mu.Unlock()
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(name, rel string) {
			defer wg.Done()
			defer func() { <-sem }()
			err := f.get("/assets/"+assetDir+"/"+url.PathEscape(name)+assetExt, rel, false)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				res.Failed++ // 配置里的分组标题也会被当成候选，缺文件属正常
				return
			}
			res.Added++
		}(name, rel)
	}
	wg.Wait()
	// 一个动画都没拿到时明确报错：发版流水线据此中止，避免带着空白看板娘发布。
	if res.Added == 0 && res.Skipped == 0 {
		return res, fmt.Errorf("没有下载到任何动画文件（assets/%s 下共检查 %d 个候选）", assetDir, len(names))
	}
	logf("完成：新增 %d，已存在 %d，缺失/跳过 %d，目录 %s", res.Added, res.Skipped, res.Failed, dir)
	return res, nil
}

type fetcher struct {
	client *http.Client
	base   string
	dir    string
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Size() > 0
}

// AssetFormat 按 dsh-pet.standalone.js 内容判定动画目录与扩展名。
// 上游 2026-11 起把动画从 assets/webm/*.webm 换成带透明通道的
// assets/webp/*.webp；以脚本实际请求的目录为准，未来再换格式也不必改下载器。
func AssetFormat(script []byte) (dir, ext string) {
	switch {
	case bytes.Contains(script, []byte("assets/webp/")):
		return "webp", ".webp"
	case bytes.Contains(script, []byte("assets/webm/")):
		return "webm", ".webm"
	default:
		return "webp", ".webp"
	}
}

func (f *fetcher) get(urlPath, rel string, force bool) error {
	dst := filepath.Join(f.dir, filepath.FromSlash(rel))
	if !force && fileExists(dst) {
		return nil
	}
	req, err := http.NewRequest(http.MethodGet, f.base+urlPath, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "ecyapi-assets/1.0")
	resp, err := f.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	// CDN 出错时会返回 HTML 错误页，别把垃圾写进目录
	if ct := resp.Header.Get("Content-Type"); strings.HasPrefix(ct, "text/html") && !strings.HasSuffix(rel, ".txt") {
		return fmt.Errorf("返回了 HTML（%d 字节）", resp.ContentLength)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	fh, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(fh, resp.Body); err != nil {
		_ = fh.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := fh.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

var quoteRe = regexp.MustCompile(`"([^"\n]{1,40})"`)

func (f *fetcher) animationNames() ([]string, error) {
	raw, err := os.ReadFile(filepath.Join(f.dir, "assets/config.jsonc"))
	if err != nil {
		return nil, err
	}
	text := stripJSONC(string(raw))
	if i := strings.Index(text, `"animations"`); i >= 0 {
		text = text[i:]
	}
	seen := map[string]bool{}
	var out []string
	for _, m := range quoteRe.FindAllStringSubmatch(text, -1) {
		name := m[1]
		if seen[name] || !hasCJK(name) || len([]rune(name)) > 24 || strings.HasSuffix(name, "。") {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out, nil
}

func stripJSONC(s string) string {
	var b strings.Builder
	inBlock := false
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		switch {
		case inBlock:
			if i := strings.Index(t, "*/"); i >= 0 {
				inBlock = false
				t = t[i+2:]
			} else {
				continue
			}
		case strings.HasPrefix(t, "//"):
			continue
		case strings.HasPrefix(t, "/*"):
			if i := strings.Index(t, "*/"); i >= 0 {
				t = t[i+2:]
			} else {
				inBlock = true
				continue
			}
		}
		b.WriteString(t)
		b.WriteString("\n")
	}
	return b.String()
}

func hasCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}
