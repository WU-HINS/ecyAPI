package server

// files_admin.go —— 后台「文件管理」：直接按真实磁盘目录浏览主图库与附加图库。
//
// 与 /img 图库页复用同样的「左侧目录树 + 右侧瀑布流」交互，但这里不经过 store
// 的分类索引：目录名不合法、层级超过 ECY_MAX_DEPTH、保留名目录也会列出来，
// 方便管理员清理这些不会被图库索引收录的文件。
//
// 接口（均需后台会话）：
//   GET  /admin/files/tree    目录树（主图库 + 各附加图库为根，含本层/递归计数）
//   GET  /admin/files/list    某目录的图片列表；aggregate=1 时递归聚合子目录文件
//   GET  /admin/files/raw     输出原图/视频；强制 no-store，后台专用接口不允许缓存
//   POST /admin/files/delete  按相对路径批量删除（仅限白名单内的媒体文件）

import (
	"log"
	"net/http"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"ecyapi/internal/store"
)

// adminFileRootInfo 一个文件管理根：主图库（Key=="") 或附加图库（Key==库名）。
type adminFileRootInfo struct {
	Key  string
	Name string
	Path string
	Main bool
}

type adminFileNode struct {
	Name     string           `json:"name"`
	Path     string           `json:"path"`
	Count    int              `json:"count"` // 本层媒体文件数
	Total    int              `json:"total"` // 含子目录的媒体文件数
	Invalid  bool             `json:"invalid,omitempty"`
	Children []*adminFileNode `json:"children"`
}

type adminFileRoot struct {
	Key      string           `json:"key"`
	Name     string           `json:"name"`
	Count    int              `json:"count"`
	Total    int              `json:"total"`
	Children []*adminFileNode `json:"children"`
}

type adminFileTreeResp struct {
	Roots []*adminFileRoot `json:"roots"`
}

type adminFileItem struct {
	Name   string `json:"name"`
	Path   string `json:"path"` // 相对根目录，含子目录；用于删除
	Link   string `json:"link"`
	Video  bool   `json:"video,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

type adminFileListResp struct {
	Root      string          `json:"root"`
	Dir       string          `json:"dir"`
	Label     string          `json:"label"`
	Aggregate bool            `json:"aggregate"`
	Total     int             `json:"total"`
	Page      int             `json:"page"`
	PageSize  int             `json:"page_size"`
	Pages     int             `json:"pages"`
	Items     []adminFileItem `json:"items"`
}

// adminFileRoots 当前全部图库根（主图库在首位）。优先读 store 的运行时根列表，
// 这样后台刚改过附加图库也能立即反映；拿不到时退回主数据目录。
func (s *Server) adminFileRoots() []adminFileRootInfo {
	var out []adminFileRootInfo
	if p, ok := s.st.(interface{ Roots() []store.Root }); ok {
		for _, r := range p.Roots() {
			key := r.Name
			name := r.Name
			if r.Main {
				key = ""
				name = "主图库"
			} else if name == "" {
				name = "附加图库"
			}
			out = append(out, adminFileRootInfo{Key: key, Name: name, Path: r.Path, Main: r.Main})
		}
	}
	if len(out) == 0 {
		out = append(out, adminFileRootInfo{Key: "", Name: "主图库", Path: s.dataDir, Main: true})
	}
	return out
}

func (s *Server) adminFileRoot(key string) (adminFileRootInfo, bool) {
	for _, r := range s.adminFileRoots() {
		if r.Key == key {
			return r, true
		}
	}
	return adminFileRootInfo{}, false
}

func (s *Server) adminFileMaxDepth() int {
	d := s.cfg.MaxDepth
	if d < 1 {
		d = store.DefaultMaxDepth
	}
	if d > store.MaxDepthLimit {
		d = store.MaxDepthLimit
	}
	return d
}

// adminFileCleanRel 校验相对路径：不允许绝对路径、空段、"."、".." 与控制字符。
// 目录/文件名本身可以包含 ? # % 空格等（这类目录也要能展示）。
func adminFileCleanRel(rel string) (string, bool) {
	if rel == "" {
		return "", true
	}
	if strings.HasPrefix(rel, "/") || strings.ContainsRune(rel, 0) {
		return "", false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", false
		}
	}
	return rel, true
}

func adminFileJoin(rootPath, rel string) (string, bool) {
	if rootPath == "" {
		return "", false
	}
	rootAbs, err := filepath.Abs(rootPath)
	if err != nil {
		return "", false
	}
	abs := filepath.Join(rootAbs, filepath.FromSlash(rel))
	check, err := filepath.Rel(rootAbs, abs)
	if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		return "", false
	}
	return abs, true
}

func adminFileResolve(rootPath, rel string) (string, string, bool) {
	clean, ok := adminFileCleanRel(rel)
	if !ok {
		return "", "", false
	}
	abs, ok := adminFileJoin(rootPath, clean)
	if !ok {
		return "", "", false
	}
	return clean, abs, true
}

func adminFileLabel(root adminFileRootInfo, rel string) string {
	if rel == "" {
		return root.Name
	}
	return root.Name + " / " + strings.ReplaceAll(rel, "/", " / ")
}

func (s *Server) adminFileIsMedia(name string) bool {
	_, ok := contentTypeFor(name)
	return ok
}

func adminFileEntryIsDir(dirAbs, name string, e os.DirEntry) (isDir, exists bool) {
	if e.IsDir() {
		return true, true
	}
	if e.Type()&os.ModeSymlink == 0 {
		return false, true
	}
	fi, err := os.Stat(filepath.Join(dirAbs, name))
	if err != nil {
		return false, false // 坏链接：不进入树，也不计数
	}
	return fi.IsDir(), true
}

// adminFileTree 扫描一个根，返回完整目录树与本层/递归媒体计数。
func (s *Server) adminFileTree(root adminFileRootInfo) *adminFileRoot {
	node := &adminFileRoot{Key: root.Key, Name: root.Name, Children: []*adminFileNode{}}
	if root.Path == "" {
		return node
	}
	seen := map[string]bool{}
	if rp, err := filepath.EvalSymlinks(root.Path); err == nil {
		seen[rp] = true
	}
	direct, kids := s.adminFileWalkDir(root, "", 1, false, seen, s.adminFileMaxDepth())
	node.Count = direct
	node.Children = kids
	total := direct
	for _, k := range kids {
		total += k.Total
	}
	node.Total = total
	return node
}

func (s *Server) adminFileWalkDir(root adminFileRootInfo, rel string, depth int, inheritedInvalid bool, seen map[string]bool, maxDepth int) (int, []*adminFileNode) {
	dirAbs := filepath.Join(root.Path, filepath.FromSlash(rel))
	entries, err := os.ReadDir(dirAbs)
	if err != nil {
		return 0, []*adminFileNode{}
	}
	direct := 0
	kids := make([]*adminFileNode, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		childRel := name
		if rel != "" {
			childRel = rel + "/" + name
		}
		isDir, exists := adminFileEntryIsDir(dirAbs, name, e)
		if !exists {
			continue
		}
		if !isDir {
			if s.adminFileIsMedia(name) {
				direct++
			}
			continue
		}
		full := filepath.Join(dirAbs, name)
		rp, rerr := filepath.EvalSymlinks(full)
		if rerr != nil || seen[rp] {
			continue // 回环或重复指向同一真实目录
		}
		seen[rp] = true
		invalid := inheritedInvalid
		if !store.IsValidSegment(name) {
			invalid = true
		}
		if depth > maxDepth {
			invalid = true
		}
		if root.Main && depth == 1 && store.IsReservedTop(childRel) {
			invalid = true
		}
		if len(childRel) > 512 {
			invalid = true
		}
		subDirect, grand := s.adminFileWalkDir(root, childRel, depth+1, invalid, seen, maxDepth)
		child := &adminFileNode{Name: name, Path: childRel, Count: subDirect, Invalid: invalid, Children: grand}
		total := subDirect
		for _, g := range grand {
			total += g.Total
		}
		child.Total = total
		kids = append(kids, child)
	}
	sort.Slice(kids, func(i, j int) bool {
		a, b := strings.ToLower(kids[i].Name), strings.ToLower(kids[j].Name)
		if a != b {
			return a < b
		}
		return kids[i].Name < kids[j].Name
	})
	return direct, kids
}

type adminFileEntry struct {
	name  string
	rel   string
	abs   string
	video bool
}

func (s *Server) adminFileReadDir(dirAbs, rel string) []adminFileEntry {
	entries, err := os.ReadDir(dirAbs)
	if err != nil {
		return nil
	}
	out := make([]adminFileEntry, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		isDir, exists := adminFileEntryIsDir(dirAbs, name, e)
		if !exists || isDir || !s.adminFileIsMedia(name) {
			continue
		}
		childRel := name
		if rel != "" {
			childRel = rel + "/" + name
		}
		out = append(out, adminFileEntry{name: name, rel: childRel, abs: filepath.Join(dirAbs, name), video: store.IsVideoFile(name)})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].name), strings.ToLower(out[j].name)
		if a != b {
			return a < b
		}
		return out[i].name < out[j].name
	})
	return out
}

// adminFileCollect 列出目录媒体文件。aggregate=false 只看本层；true 递归所有子目录。
func (s *Server) adminFileCollect(dirAbs, rel string, aggregate bool) []adminFileEntry {
	if !aggregate {
		return s.adminFileReadDir(dirAbs, rel)
	}
	seen := map[string]bool{}
	if rp, err := filepath.EvalSymlinks(dirAbs); err == nil {
		seen[rp] = true
	}
	var out []adminFileEntry
	var walk func(string, string)
	walk = func(absDir, relDir string) {
		entries, err := os.ReadDir(absDir)
		if err != nil {
			return
		}
		for _, e := range entries {
			name := e.Name()
			childRel := name
			if relDir != "" {
				childRel = relDir + "/" + name
			}
			isDir, exists := adminFileEntryIsDir(absDir, name, e)
			if !exists {
				continue
			}
			full := filepath.Join(absDir, name)
			if isDir {
				rp, rerr := filepath.EvalSymlinks(full)
				if rerr != nil || seen[rp] {
					continue
				}
				seen[rp] = true
				walk(full, childRel)
				continue
			}
			if s.adminFileIsMedia(name) {
				out = append(out, adminFileEntry{name: name, rel: childRel, abs: full, video: store.IsVideoFile(name)})
			}
		}
	}
	walk(dirAbs, rel)
	sort.Slice(out, func(i, j int) bool { return out[i].rel < out[j].rel })
	return out
}

// handleAdminFilesTree 输出文件管理目录树。
func (s *Server) handleAdminFilesTree(w http.ResponseWriter, r *http.Request) {
	if !s.sessionValid(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "未授权"})
		return
	}
	roots := s.adminFileRoots()
	out := make([]*adminFileRoot, 0, len(roots))
	for _, root := range roots {
		out = append(out, s.adminFileTree(root))
	}
	writeJSON(w, http.StatusOK, adminFileTreeResp{Roots: out})
}

// handleAdminFilesList 文件管理图片列表，支持实时聚合子目录。
func (s *Server) handleAdminFilesList(w http.ResponseWriter, r *http.Request) {
	if !s.sessionValid(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "未授权"})
		return
	}
	q := r.URL.Query()
	root, ok := s.adminFileRoot(q.Get("root"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "图库不存在"})
		return
	}
	rel, abs, ok := adminFileResolve(root.Path, q.Get("dir"))
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "目录路径不合法"})
		return
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "目录不存在"})
		return
	}
	aggregate := q.Get("aggregate") == "1"
	entries := s.adminFileCollect(abs, rel, aggregate)
	total := len(entries)
	size := positiveParam(r, "size", 48, 200)
	page := positiveParam(r, "page", 1, 1<<20)
	pages := 0
	if size > 0 {
		pages = (total + size - 1) / size
	}
	if pages > 0 && page > pages {
		page = pages
	}
	start := (page - 1) * size
	if start > total {
		start = total
	}
	end := start + size
	if end > total {
		end = total
	}
	token := strconv.FormatInt(time.Now().UnixNano(), 36)
	items := make([]adminFileItem, 0, end-start)
	for _, f := range entries[start:end] {
		link := "/admin/files/raw?root=" + url.QueryEscape(root.Key) + "&path=" + url.QueryEscape(f.rel) + "&v=" + token
		it := adminFileItem{Name: f.name, Path: f.rel, Link: link, Video: f.video}
		if !f.video {
			if cfg, err := imageConfig(f.abs); err == nil && cfg.Width > 0 && cfg.Height > 0 {
				it.Width, it.Height = cfg.Width, cfg.Height
			}
		}
		items = append(items, it)
	}
	writeJSON(w, http.StatusOK, adminFileListResp{
		Root: root.Key, Dir: rel, Label: adminFileLabel(root, rel), Aggregate: aggregate,
		Total: total, Page: page, PageSize: size, Pages: pages, Items: items,
	})
}

// handleAdminFilesRaw 输出后台文件管理里的原始图片/视频。
// 这是管理专用接口：必须关闭一切缓存，删除/替换后要立即看到磁盘最新内容。
func (s *Server) handleAdminFilesRaw(w http.ResponseWriter, r *http.Request) {
	if !s.sessionValid(r) {
		http.Error(w, "未授权", http.StatusUnauthorized)
		return
	}
	q := r.URL.Query()
	root, ok := s.adminFileRoot(q.Get("root"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	rel, abs, ok := adminFileResolve(root.Path, q.Get("path"))
	if !ok || rel == "" {
		http.NotFound(w, r)
		return
	}
	ct, ok := contentTypeFor(pathpkg.Base(rel))
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(abs)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	h.Set("Pragma", "no-cache")
	h.Set("Expires", "0")
	h.Set("X-Content-Type-Options", "nosniff")
	if ct == "image/svg+xml" {
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
	}
	http.ServeContent(w, r, pathpkg.Base(rel), time.Time{}, f)
}

// handleAdminFilesDelete 批量删除文件管理里选中的媒体文件（接受相对根目录的路径）。
func (s *Server) handleAdminFilesDelete(w http.ResponseWriter, r *http.Request) {
	if !s.sessionValid(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "msg": "未授权"})
		return
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "msg": "参数错误"})
		return
	}
	root, ok := s.adminFileRoot(r.PostFormValue("root"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "msg": "图库不存在"})
		return
	}
	paths := r.PostForm["paths"]
	if len(paths) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "msg": "未选择要删除的图片"})
		return
	}
	deleted, failed := 0, 0
	for _, p := range paths {
		rel, abs, ok := adminFileResolve(root.Path, p)
		if !ok || rel == "" {
			failed++
			continue
		}
		if _, ok := contentTypeFor(pathpkg.Base(rel)); !ok {
			failed++
			continue
		}
		fi, err := os.Lstat(abs)
		if err != nil || fi.IsDir() {
			failed++
			continue
		}
		if err := os.Remove(abs); err != nil {
			failed++
			continue
		}
		deleted++
	}
	if deleted > 0 {
		log.Printf("管理操作：文件管理删除 %d 张图片（%s）", deleted, root.Name)
		if rr, ok := s.st.(interface{ ReloadNow() }); ok {
			rr.ReloadNow()
		}
	}
	msg := "已删除 " + strconv.Itoa(deleted) + " 张图片"
	switch {
	case deleted == 0:
		msg = "没有可删除的图片"
	case failed > 0:
		msg = "已删除 " + strconv.Itoa(deleted) + " 张，另有 " + strconv.Itoa(failed) + " 个未删除"
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": deleted > 0, "msg": msg, "deleted": deleted, "failed": failed})
}
