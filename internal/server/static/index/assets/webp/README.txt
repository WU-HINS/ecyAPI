看板娘的动画体积过大（上游 2026-11 起为 assets/webp/*.webp，114 个约 83 MB），不随仓库分发。
运行 make assets（或 go run ./tools/fetchassets）会把脚本、配置与动画下载到运行目录的 data/static/；
下载器按 dsh-pet.standalone.js 里实际请求的素材目录选择 webp / webm，老版本脚本仍兼容 webm。
另外，`-fetch-assets` / Docker 构建会刷新脚本（配置已存在时保留），再按新脚本的格式补齐动画。
服务器优先从磁盘目录读取，缺失时回退到仓库内置的静态文件。
