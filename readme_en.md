<div align="center">

<img src="./docs/public/logo_small.png" alt="FileCodeBox" width="96" />

# FileCodeBox

### Share files like picking up a package

A lightweight, modern, self-hosted file sharing service. No account required—upload, share the passcode, and retrieve.

[Live Demo](https://share.lanol.cn)　·　[Documentation](./docs/en/guide/getting-started.md)　·　[简体中文](./readme.md)

[![Release](https://img.shields.io/github/v/release/sijinhui/FileCodeBox?style=flat-square&color=111111)](https://github.com/sijinhui/FileCodeBox/releases/latest)
[![GHCR](https://img.shields.io/badge/GHCR-FileCodeBox-blue?style=flat-square&logo=docker)](https://github.com/sijinhui/FileCodeBox/pkgs/container/filecodebox)
[![Stars](https://img.shields.io/github/stars/sijinhui/FileCodeBox?style=flat-square&logo=github&color=111111)](https://github.com/sijinhui/FileCodeBox/stargazers)
[![License](https://img.shields.io/github/license/sijinhui/FileCodeBox?style=flat-square&color=111111)](./LICENSE)

<br />

<img src="./.github/images/readme/banner_en.webp" alt="FileCodeBox" width="100%" />

</div>

## Run the Go backend

Download a [release archive](https://github.com/sijinhui/FileCodeBox/releases/latest) or run the official Go image.

```sh
docker run -d --name filecodebox --restart unless-stopped -p 12345:12345 -v fcb-data:/app/data ghcr.io/sijinhui/filecodebox:latest
```

To build from source, run this command from the repository root.

```sh
docker compose up -d --build
```

Open `http://localhost:12345`. For an upgrade, stop the old server and back up the complete data volume first. The first Go startup creates a SQLite backup and migrates the database in place. Sign in again with your existing password. For a local build, run `make frontend`, `make build`, then `bin/filecodebox`. See the [migration guide](GO-MIGRATION.md) for storage paths and rollback.

The Go backend adapts [OldDreamMoon/FileCodeBoxR](https://github.com/OldDreamMoon/FileCodeBoxR/tree/8db47346505f6d664e959eec7596a29e7d91d4e0) under LGPL-3.0.

[64 MiB deployment and benchmark results (Chinese)](MEMORY.md)

For passwordless administration, back up the database and set `FCB_PASSKEY_ORIGIN` to the exact HTTPS origin. This disables password login and revokes existing administrator tokens. Run `docker exec filecodebox filecodebox admin recover` on the host, enter the ten-minute code at `/#/admin/recovery`, and save the ten offline recovery codes. Enroll a backup passkey at `/#/admin/security`. [Recovery guide in Chinese](docs/guide/passkeys.md)

## MCP for AI clients

FileCodeBox supports **MCP over Streamable HTTP**, allowing compatible AI clients to create text and file shares. Use `http://<your-server>:12345/mcp` (or `http://localhost:12345/mcp` for a local instance). No token is required by default. The available tools are `share_text` and `share_file`. If guest uploads are disabled or MCP token validation is enabled, configure `Authorization: Bearer <admin token>` in the client.

See the [MCP integration guide](./docs/en/guide/mcp.md).

## Simple, yet capable

<table>
<tr>
<td width="33%" valign="top"><b>Share instantly</b><br /><sub>Files and text in one flow, with drag, paste, batch, and chunked uploads.</sub></td>
<td width="33%" valign="top"><b>Expire on your terms</b><br /><sub>Expire by time or retrieval count, keep forever, and clean up automatically.</sub></td>
<td width="33%" valign="top"><b>Own your data</b><br /><sub>Local, S3, OneDrive, WebDAV, and OpenDAL storage on infrastructure you control.</sub></td>
</tr>
</table>

## From sharing to administration

<table>
<tr>
<td width="50%"><img src="./.github/images/readme/send.webp" alt="File sharing screen" /></td>
<td width="50%"><img src="./.github/images/readme/dashboard.webp" alt="Admin dashboard" /></td>
</tr>
</table>

<table>
<tr>
<td width="33%"><img src="./.github/images/readme/login.webp" alt="Admin login" /></td>
<td width="33%"><img src="./.github/images/readme/files.webp" alt="File management" /></td>
<td width="33%"><img src="./.github/images/readme/settings.webp" alt="System settings" /></td>
</tr>
</table>

<div align="center">

`Go`　`Vue 3`　`SQLite`　`Docker`　`S3`　`WebDAV`　`Dark Mode`

</div>

## Learn more

- [Getting started](./docs/en/guide/getting-started.md) · deployment, setup, and upgrades
- [Storage](./docs/en/guide/storage.md) · local and object storage
- [Security](./docs/en/guide/security.md) · rate limits, sessions, and access protection
- [API reference](./docs/en/api/index.md) · upload, retrieval, and administration
- [Frontend source](https://github.com/vastsa/FileCodeBoxFronted) · the active 2024 theme

## Contributing

[Issues](https://github.com/sijinhui/FileCodeBox/issues/new/choose) and pull requests are welcome. FileCodeBox is released under [LGPL-3.0](./LICENSE).

## Disclaimer

Use FileCodeBox only for lawful file and text sharing. Do not upload, store, or distribute illegal, infringing, or unauthorized content. Operators are responsible for deployment security, data compliance, and content moderation.

<div align="center">

**If FileCodeBox helps you, consider leaving a Star.**

</div>
