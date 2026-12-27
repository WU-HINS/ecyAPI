package store

// page.go —— 带方向过滤的分页，以及「多个分类合并分页」。
// 供 /api/images 使用：减少前端首屏渲染压力，并支持横竖筛选。

import (
	"context"
	"sort"
)

// LinksPageWith 与 LinksPage 相同，但可按方向过滤（Any 等价于全部）。
func (f *fileStore) LinksPageWith(ctx context.Context, category string, offset, limit int, want Orientation) ([]Row, int, error) {
	if want == OrientationAny {
		return f.LinksPage(ctx, category, offset, limit)
	}
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 60
	}
	if agg := f.aggFor(category); agg != nil {
		b := agg.bucket(want)
		total := b.total
		if offset > total {
			offset = total
		}
		end := offset + limit
		if end > total {
			end = total
		}
		rows := make([]Row, 0, end-offset)
		for i := offset; i < end; i++ {
			if row, ok := b.rowAt(i); ok {
				rows = append(rows, row)
			}
		}
		return rows, total, nil
	}
	if cs := f.compactReady(); cs != nil {
		cc, ok := cs.cats.get(category)
		if !ok {
			return nil, 0, ErrNotFound
		}
		return cc.page(cs.ix, want, offset, limit), cc.count(want), nil
	}
	set, ok := f.categorySet(category)
	if !ok {
		return nil, 0, ErrNotFound
	}
	total := set.countFor(want)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	rows := make([]Row, 0, end-offset)
	for i := offset; i < end; i++ {
		e, ok := set.at(want, i)
		if !ok {
			continue
		}
		rows = append(rows, e.row())
	}
	return rows, total, nil
}

// OwnCount 返回「该目录自身直接包含的图片数」（不含子目录聚合）。
// 供分类树求和用：聚合分页会把子目录算进去，直接用会重复计数。
func (f *fileStore) OwnCount(ctx context.Context, category string) int {
	_ = ctx
	if cs := f.compactReady(); cs != nil {
		if cc, ok := cs.cats.get(category); ok {
			return cc.count(OrientationAny)
		}
		return 0
	}
	if set, ok := f.categorySet(category); ok {
		return len(set.all)
	}
	return 0
}

// PageMembers 把若干分类当成一个整体分页（顺序：按成员顺序、成员内按文件名）。
// want 可按方向过滤；成员不存在时跳过。
func (f *fileStore) PageMembers(ctx context.Context, members []string, offset, limit int, want Orientation) ([]Row, int, error) {
	if len(members) == 0 {
		return nil, 0, ErrNotFound
	}
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 60
	}
	counts := make([]int, len(members))
	total := 0
	for i, m := range members {
		n, err := f.CountWith(ctx, m, want)
		if err != nil {
			continue
		}
		counts[i] = n
		total += n
	}
	if total == 0 {
		return nil, 0, nil
	}
	rows := make([]Row, 0, limit)
	skip := offset
	for i, m := range members {
		if counts[i] == 0 {
			continue
		}
		if skip >= counts[i] {
			skip -= counts[i]
			continue
		}
		need := limit - len(rows)
		if need <= 0 {
			break
		}
		part, _, err := f.LinksPageWith(ctx, m, skip, need, want)
		if err != nil {
			continue
		}
		rows = append(rows, part...)
		skip = 0
	}
	return rows, total, nil
}

// SortedCopy 返回排好序的副本（供成员列表稳定排序）。
func SortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}
