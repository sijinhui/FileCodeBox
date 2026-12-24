# Go 后端部署与升级

如需无密码模式，请先阅读[通行密钥启用与恢复指南](docs/guide/passkeys.md)。下文的密码初始化与原密码登录只适用于未启用该模式的实例。

## 启动

在仓库根目录运行 `docker compose up -d --build`。Compose 使用本分支构建的镜像和原来的 `fcb-data` 卷。访问 `http://localhost:12345`，首次安装时在 `/setup` 设置管理员密码。后台地址为 `/#/admin`。

也可以在本机用 Go 1.27.5 和 Docker BuildKit 构建。前端构建阶段使用 Node，最终程序内嵌 2023、2024 和浮光三个主题。

```sh
make frontend
make build
bin/filecodebox -v
bin/filecodebox
```

从已有主题目录构建只需运行 `make build`。修改前端后重新执行两步构建。运行时从当前工作目录读取配置和数据。默认情况下新建 `configs/config.yaml`，也可以传入 `-c /path/to/config.yaml`。静态配置示例见 [config.example.yaml](configs/config.example.yaml)。网站设置、存储凭据和管理员密码哈希保存在 SQLite 中。

常规部署默认采用 64 MiB 的 Go 软预算，Docker 不设内存硬限制。详见[内存配置与复测指南](MEMORY.md)。

## 从 2.10.1 升级

1. 等待上传结束，停止旧服务，备份完整的 `data/` 或 Docker 卷。对对象存储另行保留备份或快照。升级演练应使用隔离的存储副本，定时清理会删除过期对象。
2. 保持原有卷挂载点 `/app/data`，在相同 Compose 项目下启动 Go 版本。不要同时运行两个版本。程序检测到旧表后先通过 SQLite `VACUUM INTO` 生成 `filecodebox.db.before-go-*.sqlite`，再在事务中导入旧表，记录迁移版本。备份需要额外的磁盘空间，含管理员凭据和存储密钥，请限制访问。
3. 检查 `GET /health`、原提取码和管理后台。管理员使用原密码重新登录，MCP 客户端也需换用新登录取得的令牌。若原先使用历史默认密码，请先在可信网络内完成初始化。升级前未完成的上传需要重新发起。
4. 新上传默认保存在 `data/uploads/share/data/`，旧记录继续从原目录读取。NAS 共享目录仍为 `data/local/`。存储快照保留了历史根目录的绝对路径及当时的凭据，移动卷时保持容器内路径一致。
5. 回滚时停止 Go 服务，保留新卷副本，恢复升级前整个数据目录和对应远端对象，再用原版本启动。自动生成的 SQLite 备份仅覆盖数据库。Go 版启动后的写入需要单独导出保留。

## 运行参数

| 设置 | 说明 |
| --- | --- |
| `HOST`、`PORT` | 覆盖静态监听配置，默认 `0.0.0.0:12345` |
| `APP_VERSION` | 可覆盖构建时内嵌的 `VERSION` |
| `APP_ENV=production` | 开启存储端点变更检查，默认关闭访问日志 |
| `ACCESS_LOG=true` | 记录路由模板、响应码和耗时，省略查询参数和上传凭证 |
| `FORWARDED_ALLOW_IPS` | 逗号分隔的可信代理地址或 CIDR，与后台的 `trusted_proxies` 合并 |
| `TIMEOUT_KEEP_ALIVE` | HTTP 空闲连接超时秒数，默认 5 |
| `-clean-now` | 立即清理过期文件、上传会话和分片后退出 |

单实例使用 Go 协程并发处理请求。原 Uvicorn 的 `WORKERS` 参数不再生效。反向代理请转发 Host、X-Forwarded-For 和 X-Forwarded-Proto。设置 `site_url` 可以固定 MCP 返回链接的公开源站地址。

## 接口与存储

- 保留原分享、后台、分片、`/presign` 和 `/api/presign` 路由。旧客户端按不透明字符串原样保存 `upload_id`，其中含有访问该会话所需的凭证。反向代理应避免记录完整上传路径。新客户端可以使用请求头 `X-Upload-Protocol: 2` 和 `X-Upload-Token`。上传结果与发起会话绑定，相同文件指纹不会跨客户端接管上传。
- 文件下载应使用服务返回的完整 `download_url`。临时领取凭证支持 Range 请求，经验证的首次下载消耗取件次数。
- S3 浏览器直传先写入独立临时对象，确认时服务端读取并校验，再写入发布位置。需预留额外流量与临时空间。对象存储应为临时对象设置适当的生命周期策略。签名失败时使用代理上传。
- OpenDAL 使用 Apache Go 绑定，支持的服务取决于匹配平台的原生库。使用 `opendal_scheme` 和 `opendal_<scheme>_<setting>` 配置。自定义原生库通过进程环境变量 `OPENDAL_C_LIB_PATH` 指定。Linux 发行包使用 glibc。部署前用实际存储验证读写、分片和删除。

## 开发检查

`make test` 执行静态检查和竞态测试。没有已构建主题时，路由单元测试使用内存中的页面样例。构建完成后运行 `go test -count=1 ./internal/api/router`，验证嵌入的资源。可用 `go test -tags sqlite_native ./...` 验证可选的 CGO SQLite 驱动。

## 来源与许可

本分支的 `cmd/`、`internal/`、`pkg/`、Go 模块与配置样例基于 [OldDreamMoon/FileCodeBoxR 的 8db4734](https://github.com/OldDreamMoon/FileCodeBoxR/tree/8db47346505f6d664e959eec7596a29e7d91d4e0) 移植并修改，沿用 [LGPL-3.0](LICENSE)。本项目补充了多主题、MCP、旧客户端协议、OpenDAL、S3 临时对象确认、部署和回归测试。原项目及各依赖的版权归各自作者所有。
