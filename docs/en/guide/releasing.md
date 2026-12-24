# Releasing

[GitHub Releases](https://github.com/sijinhui/FileCodeBox/releases/latest) provides Linux AMD64, Linux ARM64, macOS ARM64 and Windows AMD64 archives with `SHA256SUMS`. Extract an archive and run `filecodebox` or `filecodebox.exe` from the extracted directory. The working directory determines where the service stores `data/`.

The Docker image is `ghcr.io/sijinhui/filecodebox:latest`. Pin a full version or digest in production. Before upgrading, stop the previous instance and back up its volume. See the [migration guide](https://github.com/sijinhui/FileCodeBox/blob/master/GO-MIGRATION.md).

## Repository settings

- Under Settings → Actions → General → Workflow permissions, allow GitHub Actions to create and approve pull requests. Keep the default token read-only. Each job declares its required permissions.
- Enable squash merging under Settings → General.
- Choose GitHub Actions under Settings → Pages. The documentation build reads the site URL from Pages.
- The repository token publishes images to GHCR. Check the package visibility after the first release.

## Automation

1. Merge Conventional Commits into `master`. A successful push CI run triggers Release Please.
2. Fixes and performance changes produce patch releases, features produce minor releases, and breaking changes produce major releases. Documentation and maintenance commits usually do not trigger a release on their own.
3. The release workflow checks the release PR source, changed files and commit before merging the version, manifest and changelog updates.
4. A second run creates the Git tag and GitHub Release, then dispatches image, archive and Pages builds. Both the archives and the image use the tagged source and the frontend revisions pinned in the Dockerfile.
5. Verify the full version, minor version and `latest` image tags, download the archives and check the hashes. Verify the deployed server version at `/health`.

## Recovery

Inspect the failing Actions step. If the tag and release already exist, manually run Build and push Docker image with the existing `vX.Y.Z` tag to rebuild its packages. To refresh only the documentation, run Deploy VitePress site to Pages.
