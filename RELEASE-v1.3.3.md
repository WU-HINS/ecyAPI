# ecyAPI v1.3.3 — 站点设置支持 Umami 统计

本版本在后台「站点设置」新增 Umami 统计配置，并自动注入所有公开页面。

## 新增

- **后台配置**：站点设置页新增「统计（Umami）」面板，填写**脚本地址**与**网站 ID**，保存到 `data/settings.json`（`umami_script` / `umami_website_id`）。
- **公开页注入**：两项都非空时，自动在首页 `/`、图库 `/img`、文档 `/docs`、hello 页（非法参数）等所有公开 HTML 页面的 `<head>` 注入：

  ```html
  <script async src="https://cloud.umami.is/script.js" data-website-id="YOUR_WEBSITE_ID"></script>
  ```

- **后台不注入**：`/admin` 管理后台不加载统计脚本。
- **关闭方式**：清空两项并保存即可关闭。
- **输入校验**：脚本地址必须是 `http(s)` 完整 URL 或以 `/` 开头的站内路径；网站 ID 仅允许字母、数字、`._:-`，最长 128 字符。
- **缓存失效**：Umami 配置摘要参与图库 HTML 缓存键，修改配置后旧缓存不再命中。

## 验证

- 无头 Chromium：保存配置后 `/`、`/docs`、`/img` 均注入并执行脚本；`/admin` 注入数为 0；清空保存后公开页注入数为 0。
- `go test -count=1 ./...`：7 个包全部通过；新增 Umami 注入、持久化、关闭、非法配置校验与图库缓存键测试。
- 无配置迁移、无索引格式变更。

## 升级

- Docker：`docker pull ghcr.io/wu-hins/ecyapi:v1.3.3`（或 `latest`）后重启容器；
- 完整包：替换二进制与 `data/static`；裸二进制直接替换；
- 升级后进入后台「站点设置 → 统计（Umami）」填写并保存即可生效。
