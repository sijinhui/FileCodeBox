# Changelog

## [2.20.1](https://github.com/sijinhui/FileCodeBox/compare/v2.20.0...v2.20.1) (2026-12-30)


### Bug Fixes

* **glass:** default light mode wallpaper mask transparency to 75 percent ([323e827](https://github.com/sijinhui/FileCodeBox/commit/323e8275cdc459659cce68cf6b222e91859df5e1))

## [2.20.0](https://github.com/sijinhui/FileCodeBox/compare/v2.19.0...v2.20.0) (2026-12-28)


### Features

* **glass:** default portrait wallpaper framing to 30 percent ([8c87f7b](https://github.com/sijinhui/FileCodeBox/commit/8c87f7b9b9a8dfbad6c27b52618d8481eb82d8e6))

## [2.19.0](https://github.com/sijinhui/FileCodeBox/compare/v2.18.0...v2.19.0) (2026-12-27)


### Features

* **wallpaper:** support random video backgrounds in Glass and 2024 ([4172f78](https://github.com/sijinhui/FileCodeBox/commit/4172f78186ccea29989a45458d1c54bf94ce0a75))

## [2.18.0](https://github.com/sijinhui/FileCodeBox/compare/v2.17.0...v2.18.0) (2026-12-24)


### Features

* **glass:** match accent colours to local wallpapers ([24f9caf](https://github.com/sijinhui/FileCodeBox/commit/24f9caf81902c6b7b0f6a8ca05ed8ecadf7bdcf1))

## [2.17.0](https://github.com/sijinhui/FileCodeBox/compare/v2.16.0...v2.17.0) (2026-12-24)


### Features

* **glass:** autofocus the desktop pickup field with only a caret until interaction ([ebdc759](https://github.com/sijinhui/FileCodeBox/commit/ebdc7598c7cd93e8448ca51319909b071256b902))

## [2.16.0](https://github.com/sijinhui/FileCodeBox/compare/v2.15.1...v2.16.0) (2026-12-24)


### Features

* **glass:** persist local wallpapers and manage history in a shared toolbar card ([44e7526](https://github.com/sijinhui/FileCodeBox/commit/44e7526b5f77d610c81a016fce5537ba082c50a9))

## [2.15.1](https://github.com/sijinhui/FileCodeBox/compare/v2.15.0...v2.15.1) (2026-12-24)


### Bug Fixes

* **http:** disable caching for API and admin responses ([e15cfce](https://github.com/sijinhui/FileCodeBox/commit/e15cfcefed27415b3ea589d2f1602103be0133be))

## [2.15.0](https://github.com/sijinhui/FileCodeBox/compare/v2.14.1...v2.15.0) (2026-12-24)


### Features

* **glass:** animate pickup code entry and add interactive expiry controls ([ce99aa3](https://github.com/sijinhui/FileCodeBox/commit/ce99aa3a4246331db8479c1262f2bcf91376963c))


### Bug Fixes

* **frontend:** reduce password autofill prompts on pickup code inputs ([e2b0faf](https://github.com/sijinhui/FileCodeBox/commit/e2b0faff78550a22d9a52fb3aae797632a3a5c25))


### Performance Improvements

* **frontend:** inline favicons and optimize install icons for ESA WebP ([14a2920](https://github.com/sijinhui/FileCodeBox/commit/14a292015ea99dc2968237a20978fa37b294fc5e))

## [2.14.1](https://github.com/sijinhui/FileCodeBox/compare/v2.14.0...v2.14.1) (2026-12-24)


### Bug Fixes

* **glass:** preserve WebGL refraction for large and transparent wallpapers and recover lost contexts ([b3be6fb](https://github.com/sijinhui/FileCodeBox/commit/b3be6fbae7a08f4e6b87ea10bfa56c3778ef6b3d))

## [2.14.0](https://github.com/sijinhui/FileCodeBox/compare/v2.13.0...v2.14.0) (2026-12-24)


### Features

* **glass:** derive focus accents and button gradients from wallpaper previews ([16ccb4a](https://github.com/sijinhui/FileCodeBox/commit/16ccb4ad764b1a009d6084a87bb4b4b215b0cfa1))

## [2.13.0](https://github.com/sijinhui/FileCodeBox/compare/v2.12.0...v2.13.0) (2026-12-24)


### Features

* **theme:** progressively reveal OSS wallpapers and soften Glass title shadows ([a036905](https://github.com/sijinhui/FileCodeBox/commit/a036905a7015cc62988c043f63ca7cd27c85d3c5))


### Bug Fixes

* **theme:** match wallpaper previews to the configured OSS crop ([70f70dd](https://github.com/sijinhui/FileCodeBox/commit/70f70dd4cda3e925fbde809addb604c7246f6a35))

## [2.12.0](https://github.com/sijinhui/FileCodeBox/compare/v2.11.0...v2.12.0) (2026-12-24)


### Features

* **auth:** support passwordless admin sign-in with passkeys, revocable JWTs and offline or SSH recovery ([6910680](https://github.com/sijinhui/FileCodeBox/commit/6910680331b16ffc99cea454cdf4538f8ea1a205))

## [2.11.0](https://github.com/sijinhui/FileCodeBox/compare/v2.10.1...v2.11.0) (2026-12-24)


### Features

* **release:** publish the Go backend with embedded themes, multi-platform archives and Pages ([70a4d1b](https://github.com/sijinhui/FileCodeBox/commit/70a4d1b8f9882bc9347fff878a7f9dc3f1eb54c9))


### Performance Improvements

* **backend:** bound upload memory and support 64 MiB containers ([e30368b](https://github.com/sijinhui/FileCodeBox/commit/e30368b9a931f6fd0f2984fe6ba5a51b78dd6ad0))
* **memory:** default to a 64 MiB Go soft budget without a Docker limit ([155d327](https://github.com/sijinhui/FileCodeBox/commit/155d32766b3e34b882e1c518c837f2e2c975b013))


### Refactoring

* **backend:** migrate FileCodeBox 2.10.1 to Go ([b29bf8b](https://github.com/sijinhui/FileCodeBox/commit/b29bf8bc20d4af3da68d3051df4b1fe6318e8633))

## [2.10.1](https://github.com/sijinhui/FileCodeBox/compare/v2.10.0...v2.10.1) (2026-12-24)


### Bug Fixes

* **theme:** prevent the Glass gradient flashing while wallpapers load ([327a732](https://github.com/sijinhui/FileCodeBox/commit/327a732b2a600617d3ff6af3a23f756d6c468d7a))

## [2.10.0](https://github.com/sijinhui/FileCodeBox/releases/tag/v2.10.0) (2026-12-24)

- 新增可选的「浮光 V2」主题，支持屏幕键盘、手机底部抽屉、玻璃折射、亮暗蒙版和浏览器外观偏好。保留 2023、2024 主题及管理后台。
- 已有站点可在系统设置中切换到浮光，原有主题选择保持不变。
- 在 GitHub Container Registry 发布 AMD64 和 ARM64 镜像。

## [2.9.4](https://github.com/vastsa/FileCodeBox/compare/v2.9.3...v2.9.4) (2026-12-11)


### Bug Fixes

* honor the exact file size limit for chunked uploads ([#577](https://github.com/vastsa/FileCodeBox/issues/577)) ([95f99fa](https://github.com/vastsa/FileCodeBox/commit/95f99fa6b9aca66ee928388424ab62d9d1ce3aeb))

## [2.9.3](https://github.com/vastsa/FileCodeBox/compare/v2.9.2...v2.9.3) (2026-12-10)


### Bug Fixes

* **docker:** fail image builds when dependency setup fails ([#572](https://github.com/vastsa/FileCodeBox/issues/572)) ([eb6f31b](https://github.com/vastsa/FileCodeBox/commit/eb6f31b72deee20a11b56294839530cbea518a65))

## [2.9.2](https://github.com/vastsa/FileCodeBox/compare/v2.9.1...v2.9.2) (2026-12-10)


### Bug Fixes

* **docker:** build frontend themes with Node 24 LTS ([#570](https://github.com/vastsa/FileCodeBox/issues/570)) ([9eef5d4](https://github.com/vastsa/FileCodeBox/commit/9eef5d4307fab03467ccc8513eb0a0cdcbc17d48))

## [2.9.1](https://github.com/vastsa/FileCodeBox/compare/v2.9.0...v2.9.1) (2026-12-10)


### Bug Fixes

* show complete share expiration limit in errors ([#573](https://github.com/vastsa/FileCodeBox/issues/573)) ([cc0971f](https://github.com/vastsa/FileCodeBox/commit/cc0971f9dd5d693cc8c8e13f0d89aacf4dfbe69a))

## [2.9.0](https://github.com/vastsa/FileCodeBox/compare/v2.8.5...v2.9.0) (2026-11-16)


### Features

* expose background in public config for 2024 theme ([#546](https://github.com/vastsa/FileCodeBox/issues/546)) ([f9cc16c](https://github.com/vastsa/FileCodeBox/commit/f9cc16c805757dc4dcf198456f4a5e84922b9b8f))

## [2.8.5](https://github.com/vastsa/FileCodeBox/compare/v2.8.4...v2.8.5) (2026-10-27)


### Bug Fixes

* resolve OSS chunk cleanup and legacy download issues ([381a539](https://github.com/vastsa/FileCodeBox/commit/381a539c92ba85681a1e820a4150fff17984147a))

## [2.8.4](https://github.com/vastsa/FileCodeBox/compare/v2.8.3...v2.8.4) (2026-10-25)


### Performance Improvements

* **db:** tune SQLite connection pragmas for small VPS ([2073f9b](https://github.com/vastsa/FileCodeBox/commit/2073f9ba4b6d17e2a9c81832c7d77468e9a15814))
* **db:** tune SQLite connection pragmas for small VPS ([ec714dc](https://github.com/vastsa/FileCodeBox/commit/ec714dcd6fec2dc2097d05a250ea3962d01d66aa))
* **rate-limit:** bound tracked IPs and use monotonic clock ([496a713](https://github.com/vastsa/FileCodeBox/commit/496a7139bdb2cdac7f516986b613715a693fff13))
* **startup:** drop duplicate Tortoise init, keep ORM exception handlers ([4f141ee](https://github.com/vastsa/FileCodeBox/commit/4f141eeb4940311ad6dcfe2bc11650fa505f825b))
* **web:** cache rendered index.html and add theme asset cache headers ([5b5d70c](https://github.com/vastsa/FileCodeBox/commit/5b5d70c3b7eb3b8efb3d77d731c860e88d1e7a92))

## [2.8.3](https://github.com/vastsa/FileCodeBox/compare/v2.8.2...v2.8.3) (2026-10-10)


### Bug Fixes

* remove HTML preview endpoint ([65f4929](https://github.com/vastsa/FileCodeBox/commit/65f4929d405408e1c9e58127e0097f8b78b1819f))

## [2.8.2](https://github.com/vastsa/FileCodeBox/compare/v2.8.1...v2.8.2) (2026-10-10)


### Bug Fixes

* type MCP protocol results ([da374b4](https://github.com/vastsa/FileCodeBox/commit/da374b459537ee079e1d03da121a935c8fb18f0e))

## [2.8.1](https://github.com/vastsa/FileCodeBox/compare/v2.8.0...v2.8.1) (2026-10-10)


### Bug Fixes

* restore lint and Docker theme build ([2f5eab1](https://github.com/vastsa/FileCodeBox/commit/2f5eab18b1ab28fcb4f416248076ce574998d718))

## [2.8.0](https://github.com/vastsa/FileCodeBox/compare/v2.7.1...v2.8.0) (2026-10-10)


### Features

* add MCP quick share and safe HTML preview ([63e72c1](https://github.com/vastsa/FileCodeBox/commit/63e72c145576d169265e4fa8cf373e33531a06a0))

## [2.7.1](https://github.com/vastsa/FileCodeBox/compare/v2.7.0...v2.7.1) (2026-09-19)


### Bug Fixes

* keep Docker as root, close s3_hostname SSRF, unbreak 404 tests ([031d300](https://github.com/vastsa/FileCodeBox/commit/031d300caea99117e82b3bddc3e5d0532cf3efa6))

## [2.7.0](https://github.com/vastsa/FileCodeBox/compare/v2.6.1...v2.7.0) (2026-09-16)


### Features

* mint extract codes from data/local without re-upload ([93a30a2](https://github.com/vastsa/FileCodeBox/commit/93a30a257cc5b0ee23a374521e1e12602c3959da))

## [2.6.1](https://github.com/vastsa/FileCodeBox/compare/v2.6.0...v2.6.1) (2026-09-14)


### Bug Fixes

* don't let a legacy background value block settings saves ([eb2db8f](https://github.com/vastsa/FileCodeBox/commit/eb2db8f507e3198e0ae45b976bdd90eab2f7d1ed))
* 存量 background 值不再阻塞后台设置保存（[#514](https://github.com/vastsa/FileCodeBox/issues/514) 升级回归） ([0d82fbe](https://github.com/vastsa/FileCodeBox/commit/0d82fbe26ad06ca77af7b2b5aa05f514e8362295))

## [2.6.0](https://github.com/vastsa/FileCodeBox/compare/v2.5.6...v2.6.0) (2026-09-14)


### Features

* declare missing config keys (opendal_scheme, chunk_expire_hours) and add config schema guard ([c5d525d](https://github.com/vastsa/FileCodeBox/commit/c5d525df08bb9534d1efb3ab5ff9357b52240fe9))
* rename all config keys to snake_case with DB migration 007 ([5121db6](https://github.com/vastsa/FileCodeBox/commit/5121db6edcdac57318d058e28d7249efb9ea4d03))
* upgrade password hashing to memory-hard scrypt with transparent rehash ([443cfe7](https://github.com/vastsa/FileCodeBox/commit/443cfe7472693bb954845f4cc4ac77e3abfcbd23))


### Bug Fixes

* FileCodes.expired_count defaults to -1 (time-based) instead of instantly-expired 0 (D4) ([3c93718](https://github.com/vastsa/FileCodeBox/commit/3c93718d4b2f3a8e93978c7eb7a4a3b2553b0855))
* save_file accepts plain binary streams; repair admin local file share (D2) ([bb95017](https://github.com/vastsa/FileCodeBox/commit/bb95017aa398e80e5eca512aa9a330aaeeceb364))
* serialize KeyValue JSON read-modify-write sections behind a process lock (D5) ([0038636](https://github.com/vastsa/FileCodeBox/commit/0038636a2a5fc8e73f944c38789dce8de0354c3a))
* snake_case the public config contract (D7 follow-up) ([800bac0](https://github.com/vastsa/FileCodeBox/commit/800bac01285dd6eb827e28460996997dbb80e2c3))
* validate background config as http(s) URL to close CSS quote-breakout in 2023 theme ([4cab625](https://github.com/vastsa/FileCodeBox/commit/4cab625d5ab2fe5921f8f621ebe015623afb6fb8))


### Performance Improvements

* cache settings refresh behind a 2s TTL, force refresh on write paths (D6) ([61d72ab](https://github.com/vastsa/FileCodeBox/commit/61d72ab6ccba5df121945ef825de2967c45888b4))
* dashboard counters and storage quota use SQL aggregation (D3) ([baecebd](https://github.com/vastsa/FileCodeBox/commit/baecebd81efc9677acac29d5335e281d6bb5a252))
* make is_config_initialized cheap — no scrypt on the per-request probe (D1) ([ec424dd](https://github.com/vastsa/FileCodeBox/commit/ec424dd9093d94b69ec3a118f321cd1f85c7dd54))

## [2.5.6](https://github.com/vastsa/FileCodeBox/compare/v2.5.5...v2.5.6) (2026-09-01)


### Bug Fixes

* **logging:** reduce production log noise ([5537f56](https://github.com/vastsa/FileCodeBox/commit/5537f56b884a15eda015665c67c3f8469e4e9d89))

## [2.5.5](https://github.com/vastsa/FileCodeBox/compare/v2.5.4...v2.5.5) (2026-08-29)


### Bug Fixes

* **chunk-upload:** persist sanitized filenames ([da1dd06](https://github.com/vastsa/FileCodeBox/commit/da1dd066551cc7cc9a631a0c982b5675bd4b1967))
* harden chunk upload filename metadata ([5a7195c](https://github.com/vastsa/FileCodeBox/commit/5a7195c5c7d1028500b0e363c6b47130d260e11c))
* sanitize chunk upload file_name to prevent path traversal ([cebac32](https://github.com/vastsa/FileCodeBox/commit/cebac32145f948bfca7c44c663a0bcdcd9c56830))

## [2.5.4](https://github.com/vastsa/FileCodeBox/compare/v2.5.3...v2.5.4) (2026-07-23)


### Bug Fixes

* run Docker as root for volume compatibility ([fbcd4a5](https://github.com/vastsa/FileCodeBox/commit/fbcd4a5b2b788cdfc8e86d920f9c5a7299dc839a))
* run Docker image as root for data volume compatibility ([fc0cbeb](https://github.com/vastsa/FileCodeBox/commit/fc0cbeb4f0c7485d2e7abc0501a5fd9b1456cc22))

## [2.5.3](https://github.com/vastsa/FileCodeBox/compare/v2.5.2...v2.5.3) (2026-07-23)


### Bug Fixes

* add magic-byte checks, login rate limits, and non-root Docker ([eda0a31](https://github.com/vastsa/FileCodeBox/commit/eda0a3127ab562b6a2cf828c0df4a93933c44526))
* magic-byte file checks, admin login rate limit, non-root Docker ([0ee2f04](https://github.com/vastsa/FileCodeBox/commit/0ee2f046dd057fecceaee1059d72d67de3038f19))

## [2.5.2](https://github.com/vastsa/FileCodeBox/compare/v2.5.1...v2.5.2) (2026-07-23)


### Bug Fixes

* harden share expiry, download token, quota SQL, and CORS ([ae77026](https://github.com/vastsa/FileCodeBox/commit/ae7702603a99dc77b9b48e78746058b2a74b0bf5))
* harden share expiry, download token, quota SQL, and CORS ([a41693f](https://github.com/vastsa/FileCodeBox/commit/a41693f90ded0234e0883c399254319bef04924a))

## [2.5.1](https://github.com/vastsa/FileCodeBox/compare/v2.5.0...v2.5.1) (2026-07-21)


### Bug Fixes

* patch CVE dependencies and path traversal risks ([00f3abd](https://github.com/vastsa/FileCodeBox/commit/00f3abd3b20fe2344e4dbf8d53714773e23a1050))

## [2.5.0](https://github.com/vastsa/FileCodeBox/compare/v2.4.0...v2.5.0) (2026-07-11)


### Features

* add global storage capacity limit ([818dd47](https://github.com/vastsa/FileCodeBox/commit/818dd47b2a4136d4b0d68b2484ac2d01a7ae6a3c))
* automate version releases ([ee8f908](https://github.com/vastsa/FileCodeBox/commit/ee8f9082ab59418a4a7721a05fc358215230981f))
* configure admin session lifetime ([#484](https://github.com/vastsa/FileCodeBox/issues/484)) ([93ff291](https://github.com/vastsa/FileCodeBox/commit/93ff291366aaac9d04c5259d3ecf01b20aed3fd0))


### Bug Fixes

* build frontend on native Docker platform ([2c51384](https://github.com/vastsa/FileCodeBox/commit/2c51384c80a9ff3f4eb98eb876759b8949dfae89))
* harden automated release workflow ([46883c9](https://github.com/vastsa/FileCodeBox/commit/46883c90ff52894631fe53bbd9b9c4100a7b27f1))
* harden share retrieval and admin visibility ([#482](https://github.com/vastsa/FileCodeBox/issues/482), [#480](https://github.com/vastsa/FileCodeBox/issues/480)) ([8d7d856](https://github.com/vastsa/FileCodeBox/commit/8d7d856c62d73badd0797eb4daec8d2ff10a403a))
* resolve docs dependency audit warnings ([36300ef](https://github.com/vastsa/FileCodeBox/commit/36300ef54ee09081a6cf6a5fe4e69cee7aad0162))

## [Unreleased]

### Added

- 增加全局存储容量上限配置，并对普通上传、分片上传、预签名直传和后台文件分享统一执行并发安全的容量预留。
- 增加存储预留迁移及过期上传清理，失败、取消或过期的上传会释放预留容量。
