// Run after building both themes. All requests, including OSS, are intercepted.
const assert = require('node:assert/strict')
const { readFileSync } = require('node:fs')
const { join } = require('node:path')
const { chromium } = require('playwright')

const root = process.argv[2] || 'themes'
const site = 'http://localhost:12345'
const random = 'https://img.xiaosi.cc/random'
const original = 'https://oss.xiaosi.cc/images/test.png'
// Deliberately omit the extension. The API's type determines how to display this URL.
const movie = 'https://oss.xiaosi.cc/videos-1080p/images/test/stream'
const crop = 'image/resize,m_fill,w_2560,h_1632/quality,q_82/format,jpg/interlace,1'
const cropped = original + '?x-oss-process=' + crop
const thumbnail =
  original + '?x-oss-process=image/resize,l_160/blur,r_3,s_2/format,webp/quality,Q_65'
const croppedThumb = thumbnail.replace('l_160', 'm_fill,w_160,h_102')
const image = {
  contentType: 'image/svg+xml',
  headers: { 'Access-Control-Allow-Origin': '*' },
  body: '<svg xmlns="http://www.w3.org/2000/svg" width="960" height="540"><rect width="960" height="540" fill="#358391"/></svg>'
}

// Record a short clip in Chrome so the test can exercise real decoding without OSS or ffmpeg.
async function makeVideo(browser, portrait = false) {
  const page = await browser.newPage()
  const bytes = await page.evaluate(async (portrait) => {
    const canvas = document.createElement('canvas')
    canvas.width = portrait ? 90 : 160
    canvas.height = portrait ? 160 : 90
    const ctx = canvas.getContext('2d')
    const recorder = new MediaRecorder(canvas.captureStream(30), { mimeType: 'video/webm' })
    const data = new Promise((resolve) => (recorder.ondataavailable = (e) => resolve(e.data)))
    recorder.start()
    for (let i = 0; i < 20; i++) {
      ctx.fillRect(i * 8, 0, 8, canvas.height)
      await new Promise(requestAnimationFrame)
    }
    recorder.stop()
    return [...new Uint8Array(await (await data).arrayBuffer())]
  }, portrait)
  await page.close()
  return { contentType: 'video/webm', body: Buffer.from(bytes) }
}

async function check(browser, theme, mobile, clip) {
  const page = await browser.newPage({
    viewport: mobile ? { width: 390, height: 844 } : { width: 1280, height: 800 },
    reducedMotion: mobile ? 'reduce' : 'no-preference'
  })
  page.setDefaultTimeout(5000)
  const errors = []
  const requests = []
  page.on('pageerror', (error) => errors.push(error.message))
  let background = random
  let wallpaper = { type: 'image', url: original }
  const pending = []
  async function take(url) {
    for (let attempt = 0; attempt < 250; attempt++) {
      const i = pending.findIndex((route) => route.request().url() === url)
      if (i >= 0) return pending.splice(i, 1)[0]
      await page.waitForTimeout(20)
    }
    assert.fail('Missing request ' + url + ' in ' + requests)
  }
  await page.route('**/*', (route) => {
    const url = new URL(route.request().url())
    if (url.origin === site) {
      if (url.pathname === '/') {
        const html = readFileSync(join(root, theme, 'index.html'), 'utf8')
        return route.fulfill({
          contentType: 'text/html',
          body: html.replace('{{background}}', background.replaceAll('&', '&amp;'))
        })
      }
      if (url.pathname === '/api/v1/config') {
        const config = { name: 'Test', background, expire_style: ['day'], open_upload: 1 }
        return route.fulfill({ json: { code: 200, detail: { config, meta: {} } } })
      }
      if (url.pathname.startsWith('/assets/'))
        return route.fulfill({ path: join(root, theme, url.pathname) })
      return route.fulfill({ status: 404 })
    }
    requests.push(url.href)
    if (url.origin + url.pathname === random && url.searchParams.get('format') === 'json') {
      const json = url.searchParams.get('x-oss-process') === crop ? { url: cropped } : wallpaper
      return route.fulfill({ json, headers: image.headers })
    }
    if (url.href === movie) return route.fulfill(clip)
    if ([thumbnail, original, cropped, croppedThumb].includes(url.href)) return pending.push(route)
    return route.fulfill(image)
  })
  const small = page.locator('.wallpaper .preview')
  const large = page.locator('.wallpaper img:last-child')
  const layers = page.locator('.wallpaper-images')
  const veil = page.locator('.wallpaper .veil')
  const lens = page.locator('#panel.ready #lens')
  async function checkLocalLens() {
    // A wide, transparent PNG needs both texture resizing and the neutral CSS base.
    const png = await page.evaluate(() => {
      const canvas = document.createElement('canvas')
      canvas.width = 8300
      canvas.height = 128
      return canvas.toDataURL().split(',')[1]
    })
    await page.locator('#picturePick').setInputFiles({
      name: 'panorama.png',
      mimeType: 'image/png',
      buffer: Buffer.from(png, 'base64')
    })
    await page.waitForFunction(() => document.querySelector('#wall').naturalWidth === 8300)
    await lens.waitFor()
    assert.equal((await palette()).hue, '')
    const pixel = await lens.evaluate(async (canvas) => {
      const gl = canvas.getContext('webgl2')
      // Read in the draw frame, before the browser clears the drawing buffer.
      document.querySelector('#alpha').dispatchEvent(new Event('input', { bubbles: true }))
      await new Promise(requestAnimationFrame)
      const rgba = new Uint8Array(4)
      gl.readPixels(canvas.width >> 1, canvas.height >> 1, 1, 1, gl.RGBA, gl.UNSIGNED_BYTE, rgba)
      return [...rgba]
    })
    assert.equal(pixel[3], 255)
    assert.ok(
      pixel.slice(0, 3).every((v) => v > 175 && v < 225),
      'Light glass over grey: ' + pixel
    )
    const ext = await lens.evaluateHandle((canvas) =>
      canvas.getContext('webgl2').getExtension('WEBGL_lose_context')
    )
    await ext.evaluate((extension) => extension.loseContext())
    await lens.waitFor({ state: 'hidden' })
    await ext.evaluate((extension) => extension.restoreContext())
    await ext.dispose()
    await lens.waitFor()
  }
  async function pictures() {
    await page.locator('#pictureBtn').click()
    await page.locator('#pictures').waitFor()
  }
  async function checkCards() {
    const style = (selector) =>
      page.locator(selector).evaluate((el) => {
        const css = getComputedStyle(el)
        const close = el.querySelector('button').getBoundingClientRect()
        return [
          css.width,
          css.top,
          css.right,
          css.padding,
          css.background,
          css.backdropFilter,
          css.border,
          css.borderRadius,
          css.boxShadow,
          close.x,
          close.y,
          close.width,
          close.height
        ]
      })
    await page.click('#adjust')
    const settings = await style('#prefs')
    await pictures()
    assert.ok(await page.locator('#prefs').isHidden())
    assert.deepEqual(await style('#pictures'), settings)
    await page.getByRole('button', { name: '关闭壁纸菜单' }).click()
    assert.ok(await page.locator('#pictureBtn:focus').isVisible())
    await pictures()
    await page.click('#adjust')
    assert.ok(await page.locator('#pictures').isHidden())
    await page.keyboard.press('Escape')
    assert.ok(await page.locator('#adjust:focus').isVisible())
  }
  async function useOfficial() {
    await pictures()
    await page.getByRole('button', { name: '还原官方壁纸' }).click()
    await page.locator('#pictureBtn[aria-disabled="false"]').waitFor()
  }
  async function palette() {
    return page.evaluate(() => {
      const root = document.querySelector('.glass-root')
      const button = getComputedStyle(document.querySelector('#fetch'))
      document.querySelector('#code input').focus()
      return {
        hue: root.style.getPropertyValue('--wall-hue'),
        line: getComputedStyle(document.querySelector('#take'), '::after').backgroundColor,
        outline: getComputedStyle(document.querySelector('#code'), '::before').outlineColor,
        gradient: button.backgroundImage
      }
    })
  }
  async function checkSpread() {
    const { origin, mask, center } = await veil.evaluate((el) => {
      const panel = document.querySelector('#panel')?.getBoundingClientRect()
      const area = el.getBoundingClientRect()
      return {
        origin: el.style.getPropertyValue('--origin').split(' ').map(parseFloat),
        mask: getComputedStyle(el).maskImage,
        center: panel && [
          ((panel.left + panel.width / 2 - area.left) / area.width) * 100,
          ((panel.top + panel.height / 2 - area.top) / area.height) * 100
        ]
      }
    })
    assert.match(mask, /radial-gradient/)
    assert.ok(center.every((v, i) => Math.abs(origin[i] - v) < 0.01))
    const timing = await veil.evaluate((el) => el.getAnimations()[0].effect.getTiming())
    assert.equal(timing.delay, 110)
    assert.equal(timing.delay + timing.duration, 450)
    assert.equal(timing.fill, 'backwards')
    assert.equal(await layers.evaluate((el) => el.getAnimations().length), 1)
  }
  let visit = 0
  async function open(src) {
    requests.length = 0
    background = src
    await page.goto(site + '/?visit=' + ++visit + (mobile ? '#/send' : '#/'), {
      waitUntil: 'domcontentloaded'
    })
    await page.locator('.wallpaper').waitFor()
  }

  if (theme === 'glass') {
    const portrait = { ...image, body: image.body.replace('width="960"', 'width="300"') }
    await open(original)
    await (await take(thumbnail)).fulfill(portrait)
    await small.waitFor()
    assert.equal(await small.evaluate((el) => getComputedStyle(el).objectPosition), '30% 30%')
    await (await take(original)).fulfill(portrait)
    await large.waitFor()
    assert.equal(await page.locator('#crop').inputValue(), '30')
    assert.ok(
      await large.evaluate((el) => Math.abs(el.offsetTop - (innerHeight - el.height) * 0.3) < 1)
    )
  }
  await open(random)
  const base = await page
    .locator('.wallpaper')
    .evaluate((el) => getComputedStyle(el).backgroundImage)
  const colours = [...base.matchAll(/rgb\((\d+), (\d+), (\d+)\)/g)]
  assert.ok(colours.length && colours.every(([, r, g, b]) => r === g && g === b), base)
  await (await take(thumbnail)).fulfill(image)
  await small.waitFor()
  assert.equal(await large.isHidden(), true)
  assert.equal(await small.getAttribute('src'), thumbnail)
  if (theme === 'glass' && !mobile) await checkSpread()
  else assert.ok(await veil.isHidden())
  if (theme === 'glass') {
    assert.equal(await page.locator('#crop').inputValue(), '50')
    await checkCards()
    const dark = await palette()
    assert.equal(dark.hue, '195')
    if (!mobile) assert.equal(dark.line, dark.outline)
    assert.equal(await page.locator('#lightMask').inputValue(), '75')
    assert.equal(await page.locator('#darkMask').inputValue(), '55')
    await page.locator('#light').click()
    await page.locator('.glass-root.is-light').waitFor()
    await checkCards()
    const light = await palette()
    if (!mobile) assert.equal(light.line, light.outline)
    assert.notEqual(light.line, dark.line)
    assert.equal(light.hue, dark.hue)
    await page.locator('#crop').evaluate((el) => {
      el.value = 25
      el.dispatchEvent(new Event('input'))
    })
    assert.equal(await small.evaluate((el) => getComputedStyle(el).objectPosition), '25% 25%')
  }
  await (await take(original)).fulfill(image)
  await large.waitFor()
  await small.waitFor({ state: 'hidden' })
  await veil.waitFor({ state: 'hidden' })
  assert.deepEqual(requests.sort(), [random + '?format=json', thumbnail, original].sort())
  assert.equal(await large.evaluate((el) => el.naturalWidth), 960)
  if (theme === 'glass') {
    await lens.waitFor()
    assert.ok(
      await large.evaluate((el) => Math.abs(el.offsetLeft - (innerWidth - el.width) * 0.25) < 1)
    )
  }

  if (mobile) await page.emulateMedia({ reducedMotion: 'no-preference' })
  await open(original)
  if (theme === 'glass') {
    const mask = await page.evaluate(() =>
      getComputedStyle(document.documentElement).getPropertyValue('--wallpaper-mask')
    )
    assert.match(mask, /255 255 255 \/ 25%/, 'Light mode should start with a 25% white overlay')
  }
  const late = await take(thumbnail)
  await (await take(original)).fulfill(image)
  await large.waitFor()
  if (theme === 'glass') await checkSpread()
  await late.fulfill(image)
  if (theme === 'glass') await page.locator('.glass-root[data-tinted]').waitFor()
  assert.equal(await small.isHidden(), true)

  await open(original)
  await (await take(thumbnail)).abort()
  if (theme === 'glass') await (await take(thumbnail)).abort()
  await (await take(original)).fulfill(image)
  await large.waitFor()
  assert.equal(await small.isHidden(), true)

  if (theme === 'glass') {
    // Network originals still rely on their preview for colour.
    assert.equal((await palette()).hue, '')
    await open(original)
    await (await take(thumbnail)).fulfill(image)
    await small.waitFor()
    const stale = await take(original)
    await page.locator('#picturePick').setInputFiles({
      name: 'local.svg',
      mimeType: image.contentType,
      buffer: Buffer.from(image.body.replace('#358391', '#4080c0'))
    })
    await page.waitForSelector('#wall[src^="blob:"]:visible')
    assert.equal((await palette()).hue, '210')
    await stale.fulfill(image)
    await page.locator('#adjust').click()
    assert.match(await large.getAttribute('src'), /^blob:/)
    await page.locator('#lightMask').press('ArrowLeft')
    assert.equal(await page.locator('#lightMask').inputValue(), '74')
    await page.locator('#reset').click()
    assert.equal(await page.locator('#lightMaskValue').textContent(), '75%')
    assert.match(await large.getAttribute('src'), /^blob:/)
    await open(original)
    await page.waitForSelector('#wall[src^="blob:"]:visible')
    assert.equal((await palette()).hue, '210')
    assert.deepEqual(requests, [])
    await pictures()
    await page.getByRole('button', { name: '使用 local.svg' }).waitFor()
    const chooser = page.waitForEvent('filechooser')
    await page.getByRole('button', { name: '更换壁纸' }).click()
    await (
      await chooser
    ).setFiles({ name: 'bad.png', mimeType: 'image/png', buffer: Buffer.from('invalid') })
    await page.locator('#toast.on').waitFor()
    assert.equal(await page.locator('#toast').innerText(), '无法显示这张图片')
    assert.match(await large.getAttribute('src'), /^blob:/)
    await pictures()
    await page.getByRole('button', { name: '使用 local.svg' }).waitFor()
    assert.equal(await page.locator('.pictureGrid [aria-current="true"]').count(), 1)
    await page.keyboard.press('Escape')
    await page.locator('#pictures').waitFor({ state: 'hidden' })
    await useOfficial()
    await (await take(thumbnail)).fulfill(image)
    await small.waitFor()
    assert.equal((await palette()).hue, '195')
    await (await take(original)).abort()
    await (await take(original)).abort()
    assert.ok(await small.isVisible())
    assert.ok(await large.isHidden())
    assert.ok(await lens.isHidden())

    await open(original)
    await (await take(thumbnail)).fulfill(image)
    // Simulate the browser rejecting the anonymous request, then allowing display only.
    await (await take(original)).abort()
    await (await take(original)).fulfill({ ...image, headers: {} })
    await large.waitFor()
    await small.waitFor({ state: 'hidden' })
    assert.equal(await large.getAttribute('crossorigin'), null)
    assert.ok(await lens.isHidden())
    await checkLocalLens()
    await pictures()
    const gallery = page.locator('.pictureGrid button')
    await page.getByRole('button', { name: '使用 local.svg' }).click()
    await page.waitForFunction(() => document.querySelector('#wall').naturalWidth === 960)
    assert.equal((await palette()).hue, '210')
    await open(original)
    await page.waitForSelector('#wall[src^="blob:"]:visible')
    assert.equal(await large.evaluate((el) => el.naturalWidth), 960)
    await pictures()
    await page.getByRole('button', { name: '管理', exact: true }).click()
    assert.equal(await gallery.count(), 2)
    const remove = page.getByRole('button', { name: '删除 local.svg' })
    page.once('dialog', (dialog) => dialog.dismiss())
    await remove.click()
    assert.equal(await gallery.count(), 2)
    page.once('dialog', (dialog) => dialog.accept())
    await remove.click()
    await (await take(thumbnail)).fulfill(image)
    await (await take(original)).fulfill(image)
    await large.waitFor()
    assert.equal(await gallery.count(), 1)
    await open(original)
    await (await take(thumbnail)).fulfill(image)
    await (await take(original)).fulfill(image)
    await large.waitFor()
    await pictures()
    await page.getByRole('button', { name: '管理', exact: true }).click()
    page.once('dialog', (dialog) => dialog.accept())
    await page.getByRole('button', { name: '清空历史壁纸' }).click()
    await page.getByText('还没有历史壁纸', { exact: false }).waitFor()
    assert.equal(await gallery.count(), 0)
  }

  await open(random + '?x-oss-process=' + crop)
  await (
    await take(croppedThumb)
  ).fulfill({ ...image, body: image.body.replace('#358391', '#c82929') })
  await small.waitFor()
  if (theme === 'glass') {
    const red = await palette()
    assert.equal(red.hue, '0')
    assert.match(red.gradient, /rgb\(25\d, 2\d\d, 2\d\d\)/)
  }
  await (await take(cropped)).fulfill(image)
  await large.waitFor()
  assert.equal(await large.getAttribute('src'), cropped)
  assert.equal(requests.length, 3)

  if (theme === 'glass') {
    await open(original)
    await (
      await take(thumbnail)
    ).fulfill({ ...image, body: image.body.replace('#358391', '#999999') })
    await small.waitFor()
    assert.equal((await palette()).hue, '')
    await (await take(original)).fulfill(image)
    await large.waitFor()
  }

  const signed = cropped + '&Signature=example'
  await open(signed)
  await large.waitFor()
  assert.deepEqual(requests, [signed])

  wallpaper = { type: 'video', url: movie }
  if (mobile) await page.emulateMedia({ reducedMotion: 'reduce' })
  await open(random)
  const video = page.locator('.wallpaper video')
  await video.waitFor()
  assert.deepEqual(requests, [random + '?format=json', movie])
  assert.ok(await small.isHidden())
  assert.ok(await large.isHidden())
  assert.ok(await lens.isHidden())
  assert.ok(await video.evaluate((v) => v.muted && v.loop && v.playsInline && !v.controls))
  assert.equal(await video.evaluate((v) => getComputedStyle(v).objectFit), 'cover')
  if (mobile) {
    assert.ok(await video.evaluate((v) => v.paused && v.videoWidth === 160))
    await page.emulateMedia({ reducedMotion: 'no-preference' })
  }
  await page.waitForFunction(() => document.querySelector('.wallpaper video').currentTime > 0)
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.waitForFunction(() => document.querySelector('.wallpaper video').paused)
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  await page.waitForFunction(() => !document.querySelector('.wallpaper video').paused)
  if (theme === 'glass') {
    assert.equal(await page.locator('#crop').inputValue(), '50')
    clip = await makeVideo(browser, true)
    await open(random)
    await video.waitFor()
    assert.equal(await video.evaluate((v) => getComputedStyle(v).objectPosition), '30% 30%')
    await page.locator('#crop').evaluate((el) => {
      el.value = 37
      el.dispatchEvent(new Event('input', { bubbles: true }))
    })
    assert.equal(await video.evaluate((v) => getComputedStyle(v).objectPosition), '37% 37%')
    assert.equal(await page.locator('#cropValue').textContent(), mobile ? '左右 37%' : '上下 37%')
    await open(random)
    await video.waitFor()
    assert.equal(await page.locator('#crop').inputValue(), '37')
    await page.click('#adjust')
    await page.click('#reset')
    assert.equal(await page.locator('#crop').inputValue(), '30')
    await page.keyboard.press('Escape')
    await page.locator('#picturePick').setInputFiles({
      name: 'still.svg',
      mimeType: image.contentType,
      buffer: Buffer.from(image.body)
    })
    await lens.waitFor()
    assert.ok(await video.evaluate((v) => v.hidden && v.paused && !v.hasAttribute('src')))
    await useOfficial()
    await video.waitFor()
    assert.ok(await lens.isHidden())
    assert.equal((await palette()).hue, '')
  }

  if (theme === 'glass') {
    await page.addInitScript(() => Object.defineProperty(window, 'indexedDB', { value: undefined }))
    await open(signed)
    await large.waitFor()
    await pictures()
    await page.getByText('无法读取壁纸历史', { exact: false }).waitFor()
    await page.locator('#picturePick').setInputFiles({
      name: 'temporary.svg',
      mimeType: image.contentType,
      buffer: Buffer.from(image.body)
    })
    await page.waitForSelector('#wall[src^="blob:"]:visible')
    assert.equal((await palette()).hue, '195')
    assert.match(await page.locator('#toast').innerText(), /仅在当前页面生效/)
    await open(signed)
    await large.waitFor()
    assert.equal(await large.getAttribute('src'), signed)
    assert.equal((await palette()).hue, '')
  }
  assert.deepEqual(errors, [])
  await page.close()
  console.log(theme, mobile ? 'mobile send' : 'desktop retrieve', 'OK')
}

async function main() {
  const browser = await chromium.launch({ channel: 'chrome' })
  try {
    const clip = await makeVideo(browser)
    for (const theme of ['glass', '2024']) {
      for (const mobile of [false, true]) await check(browser, theme, mobile, clip)
    }
  } finally {
    await browser.close()
  }
}
main().catch((error) => {
  console.error(error)
  process.exitCode = 1
})
