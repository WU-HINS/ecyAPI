package server

import (
	"strings"
	"testing"
)

// TestGalleryLightboxFitAndZoom 灯箱必须具备「视口内等比适配」的样式与缩放控件/交互，
// 防止再次退化成原图铺满被裁切、且无法放大细节。
func TestGalleryLightboxFitAndZoom(t *testing.T) {
	s := newGalleryServer(t, 3, nil)
	body := get(t, s, "/img").Body.String()
	for _, want := range []string{
		`id="lbView"`,
		`class="lb-zoomctl"`,
		`id="lbIn"`,
		`id="lbOut"`,
		`id="lbZoom"`,
		// 舞台/视口必须能收缩（min-height:0），否则图片的 max-height:100% 失效、被裁切
		"min-height:0;position:relative;overflow:hidden",
		"max-width:100%;max-height:100%",
		"lbView.addEventListener('wheel'",
		"lbView.addEventListener('pointerdown'",
		"lbZoomAt(2.5",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("灯箱缺少 %q", want)
		}
	}

	// 键盘 +/-/0 缩放与重置
	for _, want := range []string{"e.key === '+'", "e.key === '-'", "e.key === '0'"} {
		if !strings.Contains(body, want) {
			t.Errorf("灯箱键盘缩放缺少 %q", want)
		}
	}
	// 旧实现：图片直接在 stage 内、缺少适配容器时应视为回归
	if strings.Contains(body, ".lb-stage img{") {
		t.Error("灯箱图片应放在 .lb-view 内，而不是旧的 .lb-stage img")
	}
}
