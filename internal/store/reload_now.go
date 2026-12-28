package store

import "log"

// ReloadNow 安排一次后台强制重扫（后台「文件管理」删除文件后调用）。
// 不阻塞调用方；多次调用由 reloadMu 串行。扫描发现变化会推进代次，使图库缓存失效。
func (f *fileStore) ReloadNow() {
	go func() {
		if err := f.reload(); err != nil {
			log.Printf("后台文件管理删除后重扫失败: %v", err)
		}
	}()
}
