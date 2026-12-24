// Run after Vite so all themes, including the legacy build, use the same icon policy.
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

function resize(source, size) {
  return execFileSync('magick', [
    source, '-resize', `${size}x${size}`, '-strip', '+dither', '-colors', '256', 'png:-'
  ])
}

for (const root of process.argv.slice(2)) {
  const indexPath = join(root, 'index.html')
  const index = readFileSync(indexPath, 'utf8')
  const source = join(root, 'assets/logo_small.png')
  const href = 'href="/assets/logo_small.png"'
  if (!index.includes(href)) throw new Error('Unexpected favicon in ' + indexPath)

  // Browsers can fetch favicons independently of page and manifest requests.
  const favicon = resize(source, 32).toString('base64')
  writeFileSync(indexPath, index.replace(href, `href="data:image/png;base64,${favicon}"`))

  if (!index.includes('rel="manifest"')) continue
  const manifestPath = join(root, 'assets/manifest.json')
  const manifest = JSON.parse(readFileSync(manifestPath, 'utf8'))
  const icon = resize(source, 512)
  const hash = createHash('sha256').update(icon).digest('hex').slice(0, 12)
  const filename = `logo_small-${hash}.png`
  writeFileSync(join(root, 'assets', filename), icon)

  // Resolve both paths relative to assets/manifest.json under any deployment prefix.
  // Omit the MIME hint: ESA can return WebP while the origin serves PNG.
  manifest.start_url = '../'
  manifest.icons = [{ src: `./${filename}?image_process=format,webp`, sizes: '512x512' }]
  writeFileSync(manifestPath, JSON.stringify(manifest, null, 2) + '\n')
}
