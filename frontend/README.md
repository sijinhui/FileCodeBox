# 浮光 V2

Docker 构建先编译原版主题，再将本目录的 Vue 组件装入固定版本的 FileCodeBoxFronted，输出独立的 `themes/glass`。管理后台的主题下拉框可随时切回 2024 或 2023。旧数据库中保存的主题列表不会覆盖镜像提供的选项。

在空目录准备上游前端，使用 Node 24 和 pnpm 9.15.9。从 FileCodeBox 根目录运行以下命令。

```sh
root="$PWD"
checkout="$(mktemp -d)/frontend"
git clone https://github.com/vastsa/FileCodeBoxFronted.git "$checkout"
git -C "$checkout" checkout --detach "$(sed -n 's/^ARG FRONTEND_2024_REF=//p' Dockerfile | head -1)"
node frontend/passkey.mjs "$checkout"
node frontend/install.mjs "$checkout"
cd "$checkout"
pnpm install --frozen-lockfile --prod=false
pnpm run check:architecture
pnpm run type-check
pnpm exec vite build --outDir "$root/themes/glass" --emptyOutDir
```

取件、发送、预览、记录和后台共用原版服务。访客页面使用中文。背景来自站点的公开配置，支持本地临时换图。跨域图片需要允许站点读取像素才能使用 WebGL 折射，否则回退到 CSS 磨砂。浏览器按站点保存玻璃、蒙版、横竖屏取景及亮暗偏好。恢复默认设置会还原站点壁纸、玻璃和蒙版参数，并保留亮暗模式。
