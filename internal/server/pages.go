package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ecyapi/internal/store"
)

// homeCard 主页分类卡片。
type homeCard struct {
	Path, Label, Desc, Kind string
	PreviewURL              string
	URL                     string // 展示用的完整接口地址（含对外域名）
	Extra                   []string
}

// renderHome 渲染 API 发布主页。
func (s *Server) renderHome(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	endpoints := append([]endpoint(nil), s.endpoints...)
	s.mu.RUnlock()
	// 首页只展示「一级分类」：/P/ii 这类深层路径归一到 /P，
	// 同一级下的多个栏目合并成一张卡片（点进去 /P 会由父聚合随机出图）。
	// 图库页 /img 仍按完整路径列分类，不受影响。
	cards := make([]homeCard, 0, len(endpoints))
	seenTop := make(map[string]bool, len(endpoints))
	for _, ep := range endpoints {
		top := topSegment(ep.path)
		if top == "" || seenTop[top] {
			continue
		}
		seenTop[top] = true
		// 深层栏目：卡片路径/标题都用一级分类名，描述沿用第一个栏目
		path, label := ep.path, ep.label
		if top != ep.path {
			path, label = top, top
		}
		cards = append(cards, homeCard{
			Path:       path,
			Label:      label,
			Desc:       ep.desc,
			Kind:       ep.kind,
			PreviewURL: "/" + path,
			URL:        s.absoluteURL(r, "/"+path),
		})
	}
	type homeData struct {
		Title string
		Cards []homeCard
		// HeroImage 首页横幅背景（取第一个栏目/分类的预览图，没有就留空用纯色）
		HeroImage string
		// StaticBase 看板娘资源的根路径（带版本号，可长缓存）
		StaticBase string
		Year       int
		Slogan     string
		Share      string
		ICP        string
		ICPURL     string
		Logs       []string
	}
	s.mu.RLock()
	slogan, share, icp, icpURL := s.slogan, s.share, s.icp, s.icpURL
	logs := append([]string(nil), s.logs...)
	s.mu.RUnlock()
	s.render(w, http.StatusOK, "home.html", homeData{
		Title:      "栗次元API - 举个栗子",
		Cards:      s.orderCards(append(cards, s.homeGroups(r.Context(), r)...)),
		HeroImage:  heroImage(cards, s.sortedCategories(r.Context())),
		StaticBase: "/@index/v" + s.staticVersion,
		Year:       time.Now().Year(),
		Slogan:     slogan,
		Share:      share,
		ICP:        icp,
		ICPURL:     icpURL,
		Logs:       logs,
	})
}

// homeGroups 把虚拟分组做成「和普通分类一样的卡片」：
// 预览图直接指向 /@img/<name>?w=480（每次加载都会 302 到组内随机一张），
// 所以页面上的「点击图片刷新」天然就是重新随机，而不是刷新同一张图。
func (s *Server) homeGroups(ctx context.Context, r *http.Request) []homeCard {
	snap := s.groupsSnapshot()
	if len(snap.list) == 0 {
		return nil
	}
	out := make([]homeCard, 0, len(snap.list))
	for _, g := range snap.list {
		if n, err := s.st.GroupCount(ctx, g.Categories, store.OrientationAny); err != nil || n == 0 {
			continue // 组里一张可用图都没有就不展示
		}
		path := "/@img/" + g.Name
		out = append(out, homeCard{
			Path:       path,
			Label:      g.Label,
			Desc:       g.Desc,
			Kind:       "image",
			PreviewURL: path,
			URL:        s.absoluteURL(r, path),
		})
	}
	return out
}

// topSegment 取路径的第一段（一级分类）："/P/ii" → "P"，"P" → "P"。
func topSegment(path string) string {
	path = strings.Trim(path, "/")
	if path == "" {
		return ""
	}
	if i := strings.IndexByte(path, '/'); i >= 0 {
		return path[:i]
	}
	return path
}

// heroImage 取第一个可用栏目作为首页横幅背景；没有栏目时退回第一个分类。
// 之前这里写死了 /fj，部署到没有该分类的实例上会一直 404。
func heroImage(cards []homeCard, cats []string) string {
	for _, c := range cards {
		if c.PreviewURL != "" {
			return c.PreviewURL
		}
	}
	if len(cats) > 0 {
		return "/" + cats[0]
	}
	return ""
}

// handleDocs 渲染 JSON 参数文档页。
func (s *Server) handleDocs(w http.ResponseWriter, r *http.Request) {
	cats := s.sortedCategories(r.Context())
	s.mu.RLock()
	endpoints := append([]endpoint(nil), s.endpoints...)
	s.mu.RUnlock()
	s.render(w, http.StatusOK, "docs.html", map[string]any{"Categories": cats, "Endpoints": endpoints})
}

// galleryGroupView 侧栏里的虚拟分组。
type galleryGroupView struct {
	Name  string
	Label string
	Count int
}

// galleryCacheKeyName 缓存文件名：把可能含斜杠/控制字符的分类名压成安全名字。
func galleryCacheKeyName(cat, group string) string {
	if group != "" {
		return "g@" + group
	}
	if cat == "" {
		return "_root"
	}
	r := strings.NewReplacer("/", "_", "\\", "_", "\x01", "L-", " ", "_", ":", "_")
	return r.Replace(cat)
}

// handleGallery 渲染图库页壳：左侧分类树 + 右侧瀑布流。
//
// 图片不再服务端渲染进 HTML（百万级图片不可能塞进一个页面），
// 改由前端按需请求 /api/images 分页加载；壳本身很小，按（代次+隐藏集合）落盘缓存。
func (s *Server) handleGallery(w http.ResponseWriter, r *http.Request) {
	hidden := s.galleryHiddenSet()
	ctx := r.Context()
	all := s.sortedCategories(ctx)
	cats := make([]string, 0, len(all))
	for _, c := range all {
		if !hidden[c] {
			cats = append(cats, c)
		}
	}
	if len(cats) == 0 {
		s.render(w, http.StatusInternalServerError, "gallery.html", map[string]any{"LoadError": true})
		return
	}
	group := r.URL.Query().Get("group")
	curPath := r.URL.Query().Get("category")
	if group == "" {
		if curPath == "" || hidden[curPath] {
			curPath = cats[0]
		} else if curPath != "@all" {
			counts := s.categoryCountMap(ctx)
			if _, _, ok := s.apiMembers(ctx, curPath, "", hidden, counts); !ok {
				curPath = cats[0]
			}
		}
	}

	gen := s.st.Generation()
	dir, name := s.galleryCacheKey(galleryCacheKeyName(curPath, group), gen)
	cachePath := filepath.Join(s.galleryCacheRoot(), dir, name)
	if s.serveGalleryCache(w, r, cachePath) {
		return
	}

	if s.mem.Permits() == 0 {
		w.Header().Set("Retry-After", "5")
		http.Error(w, "服务繁忙（内存压力），请稍后重试", http.StatusServiceUnavailable)
		return
	}
	waitDur := time.Duration(s.cfg.GalleryWaitSeconds) * time.Second
	deadline := time.Now().Add(waitDur)
	acquired := s.galleryGate.tryAcquire()
	for !acquired && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		if s.serveGalleryCache(w, r, cachePath) {
			return
		}
		acquired = s.galleryGate.tryAcquire()
	}
	if !acquired {
		w.Header().Set("Retry-After", strconv.Itoa(s.cfg.GalleryWaitSeconds))
		http.Error(w, "图库正在渲染，请稍后重试", http.StatusServiceUnavailable)
		return
	}
	defer s.galleryGate.release()
	if s.serveGalleryCache(w, r, cachePath) {
		return
	}

	body, err := s.buildGalleryPageFor(ctx, curPath, group, cats)
	if err != nil {
		if errors.Is(err, errGalleryBusy) {
			w.Header().Set("Retry-After", "5")
			http.Error(w, "服务繁忙（内存压力），请稍后重试", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	s.writeGalleryCache(cachePath, body)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=60")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// buildGalleryPage 供后台预热调用：渲染单个分类的图库页壳。
func (s *Server) buildGalleryPage(ctx context.Context, cat string, cats []string) ([]byte, error) {
	return s.buildGalleryPageFor(ctx, cat, "", cats)
}

// buildGalleryPageFor 渲染图库页壳（不落盘，由调用方决定缓存）。
func (s *Server) buildGalleryPageFor(ctx context.Context, curPath, group string, cats []string) ([]byte, error) {
	done := s.beginRender(curPath)
	defer done()
	hidden := s.galleryHiddenSet()
	counts := s.categoryCountMap(ctx)
	members, label, ok := s.apiMembers(ctx, curPath, group, hidden, counts)
	if !ok {
		members = []string{cats[0]}
		label = displayLabel(cats[0])
		curPath = cats[0]
	}
	total := 0
	for _, m := range members {
		if n, err := s.st.CountWith(ctx, m, store.OrientationAny); err == nil {
			total += n
		}
	}
	mainRoot, libs := s.buildTree(ctx, cats, counts)
	allCount := 0
	for _, c := range cats {
		allCount += s.st.OwnCount(ctx, c)
	}
	markActive(mainRoot, curPath)
	for _, l := range libs {
		markActive(l, curPath)
		l.Active = l.Path == curPath
	}
	mainRoot.Active = curPath == ""
	var groups []galleryGroupView
	for _, g := range s.groupsSnapshot().list {
		ms := filterVisible(g.Categories, hidden)
		if len(ms) == 0 {
			continue
		}
		cnt := 0
		for _, m := range ms {
			if n, err := s.st.CountWith(ctx, m, store.OrientationAny); err == nil {
				cnt += n
			}
		}
		gl := g.Label
		if gl == "" {
			gl = g.Name
		}
		groups = append(groups, galleryGroupView{Name: g.Name, Label: gl, Count: cnt})
	}
	data := map[string]any{
		"Current":      label,
		"CurrentPath":  curPath,
		"CurrentGroup": group,
		"Total":        total,
		"Categories":   len(cats),
		"Main":         mainRoot,
		"Libs":         libs,
		"Groups":       groups,
		"AllCount":     allCount,
		"LoadError":    false,
	}
	return s.renderGalleryHTML(data)
}

// markActive 递归标记当前选中节点（用于侧栏高亮）。
func markActive(n *apiNode, path string) {
	if n == nil {
		return
	}
	n.Active = n.Path == path && path != ""
	for _, c := range n.Children {
		markActive(c, path)
	}
}

// galleryHiddenList 返回隐藏分类的稳定副本（用于缓存键）。
func (s *Server) galleryHiddenList() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, len(s.galleryHidden))
	copy(out, s.galleryHidden)
	return out
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

func (s *Server) render(w http.ResponseWriter, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.tpl.ExecuteTemplate(w, name, data); err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
	}
}

// writeRowsJSON 以 JSON 输出图片列表（后台预览用）。
func writeRowsJSON(w http.ResponseWriter, rows []store.Row) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(rows)
}

// newSessionToken 生成会话令牌。
func newSessionToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) sessionValid(r *http.Request) bool {
	c, err := r.Cookie("ecy_admin")
	if err != nil || c.Value == "" {
		return false
	}
	v, ok := s.sessions.Load(c.Value)
	if !ok {
		return false
	}
	exp := v.(time.Time)
	if time.Now().After(exp) {
		s.sessions.Delete(c.Value)
		return false
	}
	return true
}

func (s *Server) sessionStart(w http.ResponseWriter, r *http.Request) {
	token := newSessionToken()
	s.sessions.Store(token, time.Now().Add(24*time.Hour))
	http.SetCookie(w, &http.Cookie{
		Name:     "ecy_admin",
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   86400,
	})
}

// requestIsHTTPS 判断外层是否为 HTTPS（直连 TLS 或反代声明），
// 只有确定是 HTTPS 时才给会话 Cookie 加 Secure，避免纯 HTTP 部署下登录失效。
func requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// sweepSessionsLoop 定期清理过期会话，避免 sync.Map 只增不减。
func (s *Server) sweepSessionsLoop() {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for range t.C {
		s.sweepSessions()
	}
}

// sweepSessions 删除已过期的会话令牌。
func (s *Server) sweepSessions() {
	now := time.Now()
	s.sessions.Range(func(k, v any) bool {
		if exp, ok := v.(time.Time); ok && now.After(exp) {
			s.sessions.Delete(k)
		}
		return true
	})
}

func (s *Server) sessionEnd(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("ecy_admin"); err == nil {
		s.sessions.Delete(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: "ecy_admin", Value: "", Path: "/", MaxAge: -1})
}
