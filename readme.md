<div align="center">

<img src="./docs/public/logo_small.png" alt="FileCodeBox" width="96" />

# FileCodeBox

### 像取快递一样取文件

一个轻量、现代的自托管文件分享工具。无需注册，上传后获得口令，对方输入即可取件。

[在线演示](https://share.lanol.cn)　·　[使用文档](https://sijinhui.github.io/FileCodeBox/)　·　[English](./readme_en.md)

[![Release](https://img.shields.io/github/v/release/sijinhui/FileCodeBox?style=flat-square&color=111111)](https://github.com/sijinhui/FileCodeBox/releases/latest)
[![GHCR](https://img.shields.io/badge/GHCR-FileCodeBox-blue?style=flat-square&logo=docker)](https://github.com/sijinhui/FileCodeBox/pkgs/container/filecodebox)
[![Stars](https://img.shields.io/github/stars/sijinhui/FileCodeBox?style=flat-square&logo=github&color=111111)](https://github.com/sijinhui/FileCodeBox/stargazers)
[![License](https://img.shields.io/github/license/sijinhui/FileCodeBox?style=flat-square&color=111111)](./LICENSE)

<br />

<img src="./.github/images/readme/banner_zh.webp" alt="FileCodeBox" width="100%" />

</div>

## 运行 Go 后端

下载[正式版程序包](https://github.com/sijinhui/FileCodeBox/releases/latest)，或使用下方命令运行正式版镜像。

```sh
docker run -d --name filecodebox --restart unless-stopped -p 12345:12345 -v fcb-data:/app/data ghcr.io/sijinhui/filecodebox:latest
```

在仓库根目录用 Docker Compose 从源码构建并运行。

```sh
docker compose up -d --build
```

访问 `http://localhost:12345` 完成初始化。升级已有实例时，先停旧服务并备份完整数据卷。首次启动会自动备份和迁移 SQLite，升级后用原密码重新登录。也可依次执行 `make frontend`、`make build`、`bin/filecodebox` 在本机运行。

Go 后端基于 [OldDreamMoon/FileCodeBoxR](https://github.com/OldDreamMoon/FileCodeBoxR/tree/8db47346505f6d664e959eec7596a29e7d91d4e0) 移植，沿用 LGPL-3.0。详见[构建、迁移与回滚指南](GO-MIGRATION.md)。

[64 MiB 低内存部署与实测对比](MEMORY.md)

## AI 客户端与 MCP

FileCodeBox 支持 **MCP Streamable HTTP**，可从兼容的 AI 客户端创建文本和文件分享。服务端点为 `http://<你的服务器地址>:12345/mcp`（本机部署可用 `http://localhost:12345/mcp`），默认无需 Token。工具包括 `share_text` 和 `share_file`。若关闭游客上传或启用 MCP Token 校验，客户端需配置 `Authorization: Bearer <管理员 Token>`。

详见 [MCP 接入指南](https://sijinhui.github.io/FileCodeBox/guide/mcp)。

## 简单，但足够强大

<table>
<tr>
<td width="33%" valign="top"><b>即传即取</b><br /><sub>文件与文本统一分享，支持拖拽、粘贴、批量与分片上传。</sub></td>
<td width="33%" valign="top"><b>按需失效</b><br /><sub>按时间、取件次数或永久保存，自动清理过期内容。</sub></td>
<td width="33%" valign="top"><b>数据自主</b><br /><sub>本地、S3、OneDrive、WebDAV 与 OpenDAL，数据留在自己的基础设施。</sub></td>
</tr>
</table>

## 从分享，到管理

<table>
<tr>
<td width="50%"><img src="./.github/images/readme/send.webp" alt="文件发送页面" /></td>
<td width="50%"><img src="./.github/images/readme/dashboard.webp" alt="管理仪表盘" /></td>
</tr>
</table>

<table>
<tr>
<td width="33%"><img src="./.github/images/readme/login.webp" alt="管理登录" /></td>
<td width="33%"><img src="./.github/images/readme/files.webp" alt="文件管理" /></td>
<td width="33%"><img src="./.github/images/readme/settings.webp" alt="系统设置" /></td>
</tr>
</table>

<div align="center">

`Go`　`Vue 3`　`SQLite`　`Docker`　`S3`　`WebDAV`　`Dark Mode`

</div>

## 继续了解

- [快速开始](https://sijinhui.github.io/FileCodeBox/guide/getting-started) · 部署、初始化与升级
- [存储配置](https://sijinhui.github.io/FileCodeBox/guide/storage) · 本地与对象存储
- [安全设置](https://sijinhui.github.io/FileCodeBox/guide/security) · 限流、会话与访问保护
- [API 文档](https://sijinhui.github.io/FileCodeBox/api/) · 上传、取件与管理接口
- [前端源码](https://github.com/vastsa/FileCodeBoxFronted) · 当前 2024 主题

## 参与项目

欢迎 [提交 Issue](https://github.com/sijinhui/FileCodeBox/issues/new/choose) 或 Pull Request。项目基于 [LGPL-3.0](./LICENSE) 发布。

## 免责声明

本项目仅供合法的文件与文本分享场景使用。请勿上传、存储或传播违法、侵权或未经授权的内容；使用者应自行承担部署、数据合规与内容管理责任。

<div align="center">

**如果 FileCodeBox 对你有帮助，欢迎点亮一个 Star。**

</div>
