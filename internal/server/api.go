package server

// api.go —— 图库前端使用的 JSON API。
//
//	GET /api/tree     分类树（含计数、隐藏过滤、多图库命名空间、虚拟分组）
//	GET /api/images   分页图片（支持方向过滤、容器/库根/分组聚合）
//	GET /api/stats    概览（分类数、图片数、图库列表、是否正在扫描）

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"ecyapi/internal/store"
)

// apiNode 分类树节点。Path 是后端认识的分类路径（原样回传即可）。
type apiNode struct {
	Path     string     `json:"path"`
	Name     string     `json:"name"`
	Lib      string     `json:"lib,omitempty"`
	Count    int        `json:"count"`
	Kind     string     `json:"kind"` // category | container
	Active   bool       `json:"-"`    // 仅图库侧栏用
	Children []*apiNode `json:"children,omitempty"`
}

type apiGroupInfo struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Desc  string `json:"desc,omitempty"`
	Count int    `json:"count"`
}

type apiTreeResp struct {
	Main       *apiNode       `json:"main"`
	Libs       []*apiNode     `json:"libs,omitempty"`
	Groups     []apiGroupInfo `json:"groups,omitempty"`
	AllCount   int            `json:"all_count"`
	Categories int            `json:"categories"`
}

type apiImageItem struct {
	Name        string `json:"name"`
	Link        string `json:"link"`
	Thumb       string `json:"thumb"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
	Orientation string `json:"orientation,omitempty"`
}

type apiImagesResp struct {
	Category string         `json:"category"`
	Label    string         `json:"label"`
	Total    int            `json:"total"`
	Page     int            `json:"page"`
	PageSize int            `json:"page_size"`
	Pages    int            `json:"pages"`
	Items    []apiImageItem `json:"items"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// displayLabel 把分类路径转成人类可读的显示名（附加库带「库名 / 」前缀）。
func displayLabel(category string) string {
	lib, rel := store.StripNamespace(category)
	if lib == "" {
		if rel == "" {
			return "全部"
		}
		return rel
	}
	if rel == "" {
		return lib
	}
	return lib + " / " + rel
}

// buildTree 由分类列表构造嵌套树。
func (s *Server) buildTree(ctx context.Context, cats []string, counts map[string]int) (*apiNode, []*apiNode) {
	mainRoot := &apiNode{Path: "", Name: "主库", Kind: "container"}
	libs := map[string]*apiNode{}
	var libOrder []string

	getLib := func(lib string) *apiNode {
		if lib == "" {
			return mainRoot
		}
		n, ok := libs[lib]
		if !ok {
			n = &apiNode{Path: store.JoinNamespace(lib, ""), Name: lib, Lib: lib, Kind: "container"}
			libs[lib] = n
			libOrder = append(libOrder, lib)
		}
		return n
	}

	for _, c := range cats {
		lib, rel := store.StripNamespace(c)
		if rel == "" {
			continue
		}
		cnt := s.st.OwnCount(ctx, c)
		root := getLib(lib)
		root.Count += cnt
		node := root
		segs := strings.Split(rel, "/")
		for i, seg := range segs {
			var child *apiNode
			for _, ch := range node.Children {
				if ch.Name == seg {
					child = ch
					break
				}
			}
			if child == nil {
				child = &apiNode{
					Path: store.JoinNamespace(lib, strings.Join(segs[:i+1], "/")),
					Name: seg,
					Lib:  lib,
					Kind: "container",
				}
				node.Children = append(node.Children, child)
			}
			child.Count += cnt
			if i == len(segs)-1 {
				child.Kind = "category"
			}
			node = child
		}
	}

	var sortNode func(n *apiNode)
	sortNode = func(n *apiNode) {
		sort.Slice(n.Children, func(i, j int) bool { return n.Children[i].Name < n.Children[j].Name })
		for _, c := range n.Children {
			sortNode(c)
		}
	}
	sortNode(mainRoot)
	sort.Strings(libOrder)
	libList := make([]*apiNode, 0, len(libOrder))
	for _, name := range libOrder {
		n := libs[name]
		sortNode(n)
		libList = append(libList, n)
	}
	return mainRoot, libList
}

// handleAPITree 输出分类树。
func (s *Server) handleAPITree(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	hidden := s.galleryHiddenSet()
	all := s.sortedCategories(ctx)
	counts := s.categoryCountMap(ctx)
	cats := make([]string, 0, len(all))
	total := 0
	for _, c := range all {
		if hidden[c] {
			continue
		}
		cats = append(cats, c)
		total += s.st.OwnCount(ctx, c)
	}
	mainRoot, libs := s.buildTree(ctx, cats, counts)
	resp := apiTreeResp{Main: mainRoot, Libs: libs, AllCount: total, Categories: len(cats)}
	for _, g := range s.groupsSnapshot().list {
		members := filterVisible(g.Categories, hidden)
		if len(members) == 0 {
			continue
		}
		cnt := 0
		for _, m := range members {
			cnt += counts[m]
		}
		resp.Groups = append(resp.Groups, apiGroupInfo{Name: g.Name, Label: g.Label, Desc: g.Desc, Count: cnt})
	}
	writeJSON(w, http.StatusOK, resp)
}

// topmost 去掉「已被其它成员覆盖的子分类」：父目录/聚合本身就包含子目录，
// 同时列出会造成重复计数（@all 时 a 与 a/b 都在，就会把 a/b 算两遍）。
func topmost(in []string) []string {
	sorted := append([]string(nil), in...)
	sort.Strings(sorted)
	out := make([]string, 0, len(sorted))
	for _, c := range sorted {
		covered := false
		for _, kept := range out {
			if strings.HasPrefix(c, kept+"/") {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, c)
		}
	}
	return out
}

func filterVisible(in []string, hidden map[string]bool) []string {
	out := make([]string, 0, len(in))
	for _, c := range in {
		if c == "" || hidden[c] {
			continue
		}
		out = append(out, c)
	}
	return out
}

// apiMembers 解析 category/group 为成员分类列表。
func (s *Server) apiMembers(ctx context.Context, category, group string, hidden map[string]bool, counts map[string]int) ([]string, string, bool) {
	all := s.sortedCategories(ctx)
	visible := filterVisible(all, hidden)
	if group != "" {
		g, ok := s.groupByName(group)
		if !ok {
			return nil, "", false
		}
		members := filterVisible(g.Categories, hidden)
		if len(members) == 0 {
			return nil, "", false
		}
		label := g.Label
		if label == "" {
			label = group
		}
		return members, label, true
	}
	if category == "@all" || category == "*" {
		return topmost(visible), "全部图片", true
	}
	if category == "" {
		members := make([]string, 0, len(visible))
		for _, c := range visible {
			if lib, _ := store.StripNamespace(c); lib == "" {
				members = append(members, c)
			}
		}
		return topmost(members), "主库", true
	}
	// 真实分类或父目录聚合：可直接查
	if _, ok := counts[category]; ok {
		return []string{category}, displayLabel(category), true
	}
	for _, agg := range s.st.Aggregates(ctx) {
		if agg == category {
			return []string{category}, displayLabel(category), true
		}
	}
	// 容器：按前缀展开（库根 或 中间目录）
	prefix := category + "/"
	members := make([]string, 0, 16)
	for _, c := range visible {
		if strings.HasPrefix(c, prefix) {
			members = append(members, c)
		}
	}
	if len(members) == 0 {
		return nil, "", false
	}
	return topmost(members), displayLabel(category), true
}

// handleAPIImages 分页输出图片。
func (s *Server) handleAPIImages(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	category := q.Get("category")
	group := q.Get("group")
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	size, _ := strconv.Atoi(q.Get("size"))
	if size <= 0 {
		size = 60
	}
	if size > 200 {
		size = 200
	}
	want := store.OrientationAny
	switch strings.ToLower(q.Get("orientation")) {
	case "landscape", "横":
		want = store.OrientationLandscape
	case "portrait", "竖":
		want = store.OrientationPortrait
	}

	hidden := s.galleryHiddenSet()
	counts := s.categoryCountMap(ctx)
	members, label, ok := s.apiMembers(ctx, category, group, hidden, counts)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "category not found"})
		return
	}
	offset := (page - 1) * size
	rows, total, err := s.st.PageMembers(ctx, members, offset, size, want)
	if err != nil && err != store.ErrNotFound {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	items := make([]apiImageItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, apiImageItem{
			Name:        row.ID,
			Link:        row.Link,
			Thumb:       row.Link + "?w=480",
			Width:       row.Width,
			Height:      row.Height,
			Orientation: row.Orientation,
		})
	}
	pages := 0
	if size > 0 {
		pages = (total + size - 1) / size
	}
	writeJSON(w, http.StatusOK, apiImagesResp{
		Category: category, Label: label, Total: total,
		Page: page, PageSize: size, Pages: pages, Items: items,
	})
}

// handleAPIStats 概览。
func (s *Server) handleAPIStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	hidden := s.galleryHiddenSet()
	all := s.sortedCategories(ctx)
	total := 0
	visibleCats := 0
	for _, c := range all {
		if hidden[c] {
			continue
		}
		visibleCats++
		total += s.st.OwnCount(ctx, c)
	}
	libs := map[string]int{}
	for _, c := range all {
		if hidden[c] {
			continue
		}
		lib, _ := store.StripNamespace(c)
		libs[lib] += s.st.OwnCount(ctx, c)
	}
	var libList []map[string]any
	for name, n := range libs {
		libList = append(libList, map[string]any{"name": name, "count": n})
	}
	sort.Slice(libList, func(i, j int) bool { return libList[i]["name"].(string) < libList[j]["name"].(string) })
	writeJSON(w, http.StatusOK, map[string]any{
		"categories": visibleCats,
		"images":     total,
		"libs":       libList,
		"scanning":   s.st.Scanning(),
	})
}
