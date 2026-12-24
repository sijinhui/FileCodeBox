# 版本发布

从 [GitHub Releases](https://github.com/sijinhui/FileCodeBox/releases/latest) 下载 Linux AMD64、Linux ARM64、macOS ARM64 或 Windows AMD64 发行包。校验文件为 `SHA256SUMS`。在解压目录运行 `filecodebox` 或 `filecodebox.exe`，程序使用当前工作目录下的 `data/` 保存数据。

Docker 用户可使用 `ghcr.io/sijinhui/filecodebox:latest`。生产部署建议固定完整版本号或镜像摘要。升级前先停止旧实例并备份数据卷，详见[迁移与回滚指南](https://github.com/sijinhui/FileCodeBox/blob/master/GO-MIGRATION.md)。

## 仓库设置

- 在 Settings → Actions → General → Workflow permissions 允许 GitHub Actions 创建和批准 Pull Request。默认工作流权限可以保持只读，各任务单独声明所需权限。
- 在 Settings → General 允许 Squash merging。
- 在 Settings → Pages 选择 GitHub Actions 作为发布来源。文档构建从 Pages 读取站点地址。
- 镜像通过仓库的 `GITHUB_TOKEN` 发布至 GHCR。首次发布后确认软件包对目标用户可见。

## 自动流程

1. 使用 Conventional Commits 将变更合入 `master`。主分支 CI 通过后，Create release 工作流运行 Release Please。
2. `fix:` 和 `perf:` 对应补丁版本，`feat:` 对应次版本，破坏性变更对应主版本。`docs:` 和 `chore:` 通常不会单独发版。
3. Release Please 创建或更新发布 PR。工作流核对来源、变更文件和提交后执行合并，更新 `VERSION`、版本清单和更新日志。
4. 工作流再次运行，创建 Git 标签和 GitHub Release，并显式触发正式镜像、二进制包和文档的构建。镜像和程序包都从发布标签检出。前端版本固定在 Dockerfile 中。
5. 验证 GHCR 的完整版本、次版本和 `latest` 标签，核对 Release 附件及校验文件。部署后检查 `/health` 的版本号。

## 失败重试

先检查 Actions 中的失败步骤。如果标签和 Release 已创建，可在 Build and push Docker image 中手动输入已有的 `vX.Y.Z` 标签，重建发行文件。只需更新文档时，单独运行 Deploy VitePress site to Pages。
