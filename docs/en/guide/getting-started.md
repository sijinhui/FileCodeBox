# Getting Started

## Introduction

FileCodeBox is a simple and efficient file sharing tool that supports temporary file transfer, sharing, and management. This guide will help you quickly deploy and use FileCodeBox.

## Features

- 🚀 Quick Deployment: Support Docker one-click deployment
- 🔒 Secure & Reliable: File access requires extraction code
- ⏱️ Time Control: Support setting file expiration time
- 📊 Download Limit: Can limit file download times
- 🖼️ File Preview: Support preview of images, videos, audio, and other formats
- 📱 Responsive Design: Perfect adaptation for mobile and desktop

## Deployment Methods

Download [Go binaries](https://github.com/sijinhui/FileCodeBox/releases/latest) or pull the image below. Stop the old service and back up the entire data volume before migrating from Python. Review the [upgrade and rollback procedure](https://github.com/sijinhui/FileCodeBox/blob/master/GO-MIGRATION.md).

### Docker Deployment (Recommended)

```bash
docker run -d --restart unless-stopped \
  -p 12345:12345 \
  -v fcb-data:/app/data \
  -e APP_ENV=production \
  -e LOG_LEVEL=warning \
  --log-opt max-size=10m \
  --log-opt max-file=3 \
  --name filecodebox \
  ghcr.io/sijinhui/filecodebox:latest
```

The named volume persists configuration and uploaded files across container upgrades.

| Variable | Default | Description |
|----------|---------|-------------|
| `GOMEMLIMIT` | 64 MiB | Go runtime soft budget, reduced automatically for small containers |
| `HOST` | `0.0.0.0` | Service listening address |
| `PORT` | `12345` | Service port |
| `APP_ENV` | `production` (Docker) | Runtime environment; production disables HTTP access logs by default |
| `LOG_LEVEL` | `warning` (Docker) | `debug`, `info`, `warning`, or `error` |
| `ACCESS_LOG` | `false` (production) | Enable HTTP access logs; set to `true` when debugging requests |
| `TIMEOUT_KEEP_ALIVE` | `5` | HTTP Keep-Alive idle timeout in seconds; raise it behind a reverse proxy to reduce reconnects |

Production deployments output only warning, error, and other key events by default. Docker retains at most three 10 MB log files.

### Manual Deployment

Run from the project root with Go 1.27.5 and Docker BuildKit.

```sh
make frontend
make build
bin/filecodebox
```

## Usage

1. Access the System
   Open browser and visit `http://localhost:12345`

2. Upload Files
   - Click upload button or drag files to upload area
   - Set file expiration time and download limit
   - Get share link and extraction code

3. Download Files
   - Visit share link
   - Enter extraction code
   - Download file

4. Admin Panel
   - Open `http://localhost:12345` on first run and complete setup
   - Visit `http://localhost:12345/#/admin`
   - Enter the admin password set during setup
   - Enter admin panel
   - View system information, files, activity records, and configuration

## Next Steps

- [Storage Configuration](/en/guide/storage) - Learn how to configure different storage methods
- [Security Settings](/en/guide/security) - Learn how to enhance system security
- [API Documentation](/en/api/) - Learn how to integrate through API
