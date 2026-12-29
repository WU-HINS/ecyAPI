package server

// umami.go —— 可选的 Umami 统计脚本配置。
//
// 管理后台「站点设置」里填写脚本地址与网站 ID 后，所有公开 HTML 页面都会注入
// <script async src="..." data-website-id="..."></script>；后台页面不注入。

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var umamiIDRe = regexp.MustCompile("^[A-Za-z0-9._:-]{1,128}$")

// validateUmamiScript 校验脚本地址：完整 http(s) URL，或以 / 开头的站内路径。
// 不接收 // 开头的协议相对地址，避免被当成外域脚本。
func validateUmamiScript(v string) error {
	if v == "" {
		return errors.New("请填写 Umami 脚本地址")
	}
	if strings.HasPrefix(v, "//") {
		return errors.New("脚本地址不能以 // 开头")
	}
	if strings.ContainsAny(v, " \t\r\n\"'<>") {
		return errors.New("脚本地址包含非法字符")
	}
	u, err := url.Parse(v)
	if err != nil {
		return errors.New("脚本地址格式不正确")
	}
	if u.IsAbs() {
		if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("脚本地址必须以 http:// 或 https:// 开头")
		}
		return nil
	}
	if strings.HasPrefix(v, "/") && u.Host == "" {
		return nil
	}
	return errors.New("脚本地址必须是 http(s) 完整地址，或以 / 开头的站内路径")
}

// setUmami 更新并持久化 Umami 配置；两项都为空表示关闭。
func (s *Server) setUmami(script, id string) error {
	script = strings.TrimSpace(script)
	id = strings.TrimSpace(id)
	if script == "" && id == "" {
		s.mu.Lock()
		s.umamiScript = ""
		s.umamiWebsiteID = ""
		s.mu.Unlock()
		return s.saveSettings()
	}
	if script == "" {
		return errors.New("请填写 Umami 脚本地址（或两项都留空关闭）")
	}
	if id == "" {
		return errors.New("请填写 Umami 网站 ID（或两项都留空关闭）")
	}
	if err := validateUmamiScript(script); err != nil {
		return err
	}
	if !umamiIDRe.MatchString(id) {
		return errors.New("网站 ID 格式不正确（只允许字母、数字、. _ : -，最长 128 字符）")
	}
	s.mu.Lock()
	s.umamiScript = script
	s.umamiWebsiteID = id
	s.mu.Unlock()
	return s.saveSettings()
}

// umamiSnippetHTML 返回可安全插入 <head> 的 Umami 脚本标签；未配置时为空。
func (s *Server) umamiSnippetHTML() string {
	s.mu.RLock()
	script, id := s.umamiScript, s.umamiWebsiteID
	s.mu.RUnlock()
	if script == "" || id == "" {
		return ""
	}
	return "<script async src=\"" + html.EscapeString(script) + "\" data-website-id=\"" + html.EscapeString(id) + "\"></script>"
}

// umamiCacheSignature 参与图库页 HTML 缓存键：修改 Umami 配置后旧缓存自动失效。
func (s *Server) umamiCacheSignature() string {
	s.mu.RLock()
	v := s.umamiScript + "\x00" + s.umamiWebsiteID
	s.mu.RUnlock()
	h := sha1.Sum([]byte(v))
	return hex.EncodeToString(h[:4])
}

// handleAdminUmami 保存站点设置里的 Umami 配置。
func (s *Server) handleAdminUmami(w http.ResponseWriter, r *http.Request) {
	if !s.sessionValid(r) {
		http.Error(w, "未授权", http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.adminResult(w, r, false, "表单解析失败")
		return
	}
	script := r.PostFormValue("umami_script")
	id := r.PostFormValue("umami_website_id")
	if err := s.setUmami(script, id); err != nil {
		s.adminResult(w, r, false, "保存失败: "+err.Error())
		return
	}
	if strings.TrimSpace(script) == "" {
		s.adminResult(w, r, true, "已关闭 Umami 统计。")
		return
	}
	s.adminResult(w, r, true, "Umami 统计已保存，公开页将自动加载。")
}
