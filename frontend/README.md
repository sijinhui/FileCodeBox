# 浮光 V2

Docker 构建先为固定版本的 FileCodeBoxFronted 安装通行密钥和壁纸组件，编译 2024 主题，再装入浮光组件，输出独立的 `themes/glass`。管理后台的主题下拉框可随时切回 2024 或 2023。旧数据库中保存的主题列表不会覆盖镜像提供的选项。

在空目录准备上游前端，使用 Node 24、pnpm 9.15.9 和 ImageMagick 7（`magick`）。从 FileCodeBox 根目录运行以下命令。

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
node "$root/frontend/icons.mjs" "$root/themes/glass"
```

三个主题在构建时将 32×32 PNG 内嵌为标签页图标。浮光和 2024 的安装清单另用 512×512 PNG，文件名含内容哈希，可缓存一年。安装图标请求携带 `?image_process=format,webp`，阿里云 ESA 开启图像转换后可返回 WebP，直连源站时返回 PNG。自定义 ESA 缓存键时请保留 `image_process` 参数。

取件、发送、预览、记录和后台共用原版服务。访客页面使用中文。默认壁纸来自站点的公开配置。跨域图片需要允许站点读取像素才能使用 WebGL 折射，否则回退到 CSS 磨砂。浏览器按站点保存玻璃、蒙版、横竖屏取景及亮暗偏好。“恢复默认设置”只重置玻璃、蒙版和取景，保留亮暗模式、当前壁纸和历史记录。

浮光按壁纸本身的宽高设置默认取景。竖版图片和视频默认取景 30%，横版和正方形默认 50%。手动取景优先，恢复默认设置后按当前壁纸的比例重新取景。

浮光右上角的图片按钮可更换壁纸，点击历史缩略图可再次使用。原图、缩略图和当前选择保存在此站点的 IndexedDB 中，不会上传。刷新后优先加载已选壁纸。选择“还原官方壁纸”会保留历史和显示参数。在“管理”中可删除单张或清空历史，删除正在使用的壁纸会自动切回官方壁纸。浏览器无法保存时，仍可在当前页面临时使用图片。

## 表单交互

桌面端首次打开取件页时，输入框自动聚焦，只显示光标。点击输入框、输入、粘贴或用 Tab 键重新聚焦后显示完整焦点框。触屏设备默认不自动聚焦。取件码的焦点框随输入和退格移动，粘贴多位时依次回弹。

有效时间和取件次数支持直接输入或点按加减按钮，切换为永久时隐藏数值。回弹使用 Anime.js 的 `outBack(2.4)` 曲线采样，通过浏览器原生动画播放。系统启用减少动态效果时保留静态焦点和校验提示。

构建浮光主题后，在已安装 Playwright 和 Chrome 的环境中运行 `node scripts/test-glass-fields.cjs`。测试拦截所有请求，并检查焦点定位、屏幕键盘、粘贴、减少动态效果和有效期提交参数。

## 壁纸加载

浮光和 2024 的取件、发送页在加载壁纸时先显示随明暗模式调整的中性灰，随后淡入壁纸。随机壁纸地址仍为 `https://img.xiaosi.cc/random`。页面请求一次 JSON，根据返回的 `type` 显示 `url` 指向的图片或视频。旧接口未返回 `type` 时沿用图片逻辑。

当 `type` 为 `video` 时，视频在首帧就绪后淡入，静音、内联、循环播放。标签页隐藏时暂停，系统启用减少动态效果时保留静止画面。浮光使用 CSS 实时磨砂，沿用横竖屏取景和明暗蒙版。切换到本地图片时释放视频资源。

当 `type` 为 `image` 时，对 `https://oss.xiaosi.cc/images/` 下的原图或使用 `resize,m_fill,w_…,h_…` 居中裁剪的图片，浏览器同时请求原图和 OSS 等比缩略、模糊后的 WebP 预览。预览沿用原图的裁剪比例。带签名或其他处理参数的链接直接加载原图。CDN 缓存键需保留 `x-oss-process` 参数，以区分两个版本。

浮光主题以玻璃面板为中心淡入壁纸，边缘延迟 110 毫秒显现，扩散动画持续 450 毫秒。中心和边缘使用 Anime.js 的 `inOutSine` 缓动曲线，以浏览器原生动画播放。预览和原图中先解码完成的图片触发动画。预览先到时，原图随后淡入，不重复展开。2024 主题保留整体淡入。缩略图失败不影响原图，原图失败则保留预览。其他图片地址直接加载原图。系统启用减少动态效果时跳过动画。

构建两个主题后，在已安装 Playwright 和 Chrome 的环境中从仓库根目录运行 `node scripts/test-wallpaper.cjs`。测试在浏览器中生成视频片段，拦截媒体和接口请求，无需连接 OSS。

浮光从本地壁纸的原图或网络壁纸的 OSS 预览图取色。浏览器将图片采样为 32 × 24 像素，忽略过暗、透明和近灰的像素，用占比和色彩强度选择主色相。取件和发送页的选中横条、聚焦轮廓与主按钮渐变共用这个色相。切换明暗模式时，强调色的明度随之调整。网络壁纸没有可读的预览图或图片颜色过少时保留默认配色。换图会清除上张壁纸的取色结果。
