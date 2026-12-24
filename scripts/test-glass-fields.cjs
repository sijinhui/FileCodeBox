// Exercise the built Glass theme without sending data to a server.
const assert = require('node:assert/strict')
const { readFileSync } = require('node:fs')
const { join } = require('node:path')
const { chromium } = require('playwright')

const root = join(process.argv[2] || 'themes', 'glass')
const site = 'https://glass.example'

async function focusState(input) {
  return input.evaluate(async (el) => {
    const field = el.parentElement
    await Promise.allSettled(field.getAnimations({ subtree: true }).map((a) => a.finished))
    const [first, second] = field.querySelectorAll('span')
    const marker = getComputedStyle(first, '::after')
    return {
      focused: document.activeElement === el,
      caret: marker.transform !== 'none' && Math.abs(new DOMMatrix(marker.transform).b) > 0,
      outline: getComputedStyle(field, '::before').opacity,
      highlighted:
        getComputedStyle(first).backgroundColor !== getComputedStyle(second).backgroundColor
    }
  })
}

async function pasteCode(input) {
  return input.evaluate(async (el) => {
    const clipboardData = new DataTransfer()
    clipboardData.setData('text/plain', 'B4C56')
    el.dispatchEvent(
      new ClipboardEvent('paste', { bubbles: true, cancelable: true, clipboardData })
    )
    await Promise.resolve()
    return [...el.parentElement.querySelectorAll('span')].flatMap((slot) =>
      slot
        .getAnimations()
        .filter((a) => a.id === 'field-feedback')
        .map((a) => a.effect.getTiming().delay)
    )
  })
}

async function check(browser, width, reduced) {
  const page = await browser.newPage({
    viewport: { width, height: 780 },
    isMobile: width < 600,
    hasTouch: width < 600,
    reducedMotion: reduced ? 'reduce' : 'no-preference'
  })
  page.setDefaultTimeout(5000)
  const errors = []
  page.on('pageerror', (error) => errors.push(error.message))
  const config = {
    name: 'Test',
    background: '',
    open_upload: 1,
    upload_size: 1048576,
    expire_style: ['day', 'hour', 'minute', 'count', 'forever']
  }
  await page.route('**/*', (route) => {
    const { origin, pathname } = new URL(route.request().url())
    if (origin !== site) return route.abort()
    if (pathname === '/')
      return route.fulfill({
        contentType: 'text/html',
        body: readFileSync(join(root, 'index.html'), 'utf8').replace('{{background}}', '')
      })
    if (pathname.startsWith('/assets/')) return route.fulfill({ path: join(root, pathname) })
    if (pathname === '/api/v1/config')
      return route.fulfill({ json: { code: 200, detail: { config, meta: {} } } })
    return route.fulfill({ status: 404 })
  })
  await page.goto(site + '/#/')
  const input = page.locator('#code input')
  const idle = { focused: false, caret: false, outline: '0', highlighted: false }
  const active = { focused: true, caret: true, outline: '1', highlighted: true }
  if (width >= 600) {
    const quiet = { ...idle, focused: true, caret: true }
    assert.deepEqual(await focusState(input), quiet)
    await input.hover()
    assert.deepEqual(await focusState(input), quiet)
    await input.click()
    assert.deepEqual(await focusState(input), active)
    await page.mouse.click(10, 10)
    assert.deepEqual(await focusState(input), idle)
    await page.reload()
    await input.waitFor()
    await page.keyboard.press('Tab')
    await page.keyboard.press('Shift+Tab')
    assert.deepEqual(await focusState(input), active)
    await page.reload()
    await input.waitFor()
    await pasteCode(input)
    assert.equal(await input.inputValue(), 'B4C56')
    assert.equal((await focusState(input)).outline, '1')
    await page.reload()
    await input.waitFor()
  } else {
    assert.deepEqual(await focusState(input), idle)
    await input.tap()
    assert.deepEqual(await focusState(input), active)
  }
  await page.keyboard.type('a23')
  await page.keyboard.press('Backspace')
  assert.equal(await input.inputValue(), 'A2')
  const ring = await page.locator('#code').evaluate(async (el) => {
    await Promise.allSettled(el.getAnimations({ subtree: true }).map((a) => a.finished))
    const outline = getComputedStyle(el, '::before')
    const slot = el.querySelector('.here')
    return {
      left: new DOMMatrix(outline.transform).m41,
      width: parseFloat(outline.width),
      slotLeft: slot.offsetLeft,
      slotWidth: slot.offsetWidth,
      opacity: outline.opacity,
      duration: outline.transitionDuration
    }
  })
  assert.ok(Math.abs(ring.left - ring.slotLeft) < 1 && Math.abs(ring.width - ring.slotWidth) < 1)
  assert.equal(ring.opacity, '1')
  assert.equal(ring.duration === '0s', reduced)
  await page.click('#padToggle')
  await page.click('[data-key="7"]')
  assert.equal(await input.inputValue(), 'A27')
  await page.click('#padDelete')
  const delays = await pasteCode(input)
  assert.equal(await input.inputValue(), 'B4C56')
  assert.equal(delays.length, reduced ? 0 : 5)
  assert.ok(delays.every((delay, i) => i === 0 || delay > delays[i - 1]))

  await page.click('#give')
  const value = page.locator('.stepper input')
  const minus = page.getByLabel('减少数值')
  const plus = page.getByLabel('增加数值')
  assert.ok(await minus.isDisabled())
  await plus.click()
  await minus.click()
  assert.equal(await value.inputValue(), '1')
  await value.fill('0')
  assert.equal(await value.evaluate((el) => el.checkValidity()), false)
  await value.fill('4')
  await plus.click()
  await page.selectOption('#term', 'forever')
  assert.equal(await value.count(), 0)
  await page.selectOption('#term', 'count')
  assert.equal(await value.inputValue(), '5')
  assert.match(await page.locator('.expiry').innerText(), /取件次数/)
  await page.selectOption('#term', 'hour')
  await page.click('#mode')
  await page.fill('#text-content', 'test')
  const posted = page.waitForRequest((r) => r.url().endsWith('/share/text/'))
  await page.click('#post')
  const body = (await posted).postData()
  assert.match(body, /name="expire_value"\s+5\s/)
  assert.match(body, /name="expire_style"\s+hour\s/)
  assert.deepEqual(errors, [])
  await page.close()
  console.log('Glass fields', width, reduced ? 'reduced' : 'motion', 'OK')
}

async function main() {
  const browser = await chromium.launch({ channel: 'chrome' })
  try {
    await check(browser, 1280, false)
    await check(browser, 1280, true)
    await check(browser, 390, false)
    await check(browser, 320, true)
  } finally {
    await browser.close()
  }
}
main().catch((error) => {
  console.error(error)
  process.exitCode = 1
})
