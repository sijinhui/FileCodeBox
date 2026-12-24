import { mountLens } from './lens.js'
export function mountGlass(body, initialBackground, onTheme) {
  const controller = new AbortController()
  const { signal } = controller
  const $ = (id) => body.querySelector('#' + id),
    dialog = body.querySelector('dialog')
  const say = (msg) => {
    $('toast').textContent = msg
    $('toast').classList.add('on')
    clearTimeout(say.timer)
    say.timer = setTimeout(() => $('toast').classList.remove('on'), 2400)
  }
  function settings(open) {
    $('prefs').hidden = !open
    $('adjust').setAttribute('aria-expanded', open)
  }
  $('adjust').onclick = () => settings($('prefs').hidden)
  $('closePrefs').onclick = () => {
    settings(false)
    $('adjust').focus({ preventScroll: true })
  }
  document.addEventListener(
    'pointerdown',
    (e) => {
      if (!e.target.closest('#prefs,#adjust,#light')) settings(false)
    },
    { signal }
  )
  const storageKey = 'xiaosi.glass.appearance.v1'
  const ranges = ['alpha', 'blur', 'darkMask', 'lightMask']
  const crops = { portrait: null, landscape: null }
  const valid = (n, lo, hi) => Number.isInteger(n) && n >= lo && n <= hi
  function loadPreferences() {
    let saved
    try {
      saved = JSON.parse(localStorage.getItem(storageKey))
    } catch (e) {
      if (e.name !== 'SyntaxError') $('saveNotice').hidden = false
    }
    for (const name of ranges) {
      const slider = $(name),
        value = saved?.[name]
      slider.value = valid(value, +slider.min, +slider.max) ? value : slider.defaultValue
    }
    for (const axis of Object.keys(crops)) {
      const v = saved?.crops?.[axis]
      if (valid(v, 0, 100)) crops[axis] = v
    }
    return saved?.light === true ? 1 : 0
  }
  function savePreferences() {
    const prefs = { light: !!themeTarget, crops }
    for (const name of ranges) prefs[name] = Number($(name).value)
    try {
      localStorage.setItem(storageKey, JSON.stringify(prefs))
      $('saveNotice').hidden = true
    } catch {
      $('saveNotice').hidden = false
    }
  }
  function paint() {
    const a = +$('alpha').value,
      b = +$('blur').value
    body.style.setProperty('--alpha', (1 - a / 100).toFixed(2))
    body.style.setProperty('--blur', b + 'px')
    $('alphaValue').textContent = a + '%'
    $('blurValue').textContent = b + ' px'
    body
      .querySelectorAll('[data-preset]')
      .forEach((el) => el.classList.toggle('active', el.dataset.preset === [a, b].join(',')))
  }
  function preset(a, b) {
    $('alpha').value = a
    $('blur').value = b
    paint()
    savePreferences()
  }
  $('alpha').oninput = $('blur').oninput = paint
  $('prefs').addEventListener('input', savePreferences)
  body
    .querySelectorAll('[data-preset]')
    .forEach((el) => (el.onclick = () => preset(...el.dataset.preset.split(','))))
  let themeTarget = loadPreferences(),
    themeMix = themeTarget,
    themeFrame = 0
  const shade = body.querySelector('.shade')
  const mask = { dark: 0, light: 0 }
  function applyMask() {
    const dark = mask.dark * (1 - themeMix),
      light = mask.light * themeMix,
      total = dark + light
    const k = total ? (9 * dark + 255 * light) / total : 0
    shade.style.backgroundColor = total
      ? 'rgba(' + k + ',' + k + ',' + (k + (2 * dark) / total) + ',' + total + ')'
      : 'transparent'
  }
  function readMasks() {
    for (const mode of ['light', 'dark']) {
      const name = mode + 'Mask',
        v = Number($(name).value)
      mask[mode] = (100 - v) / 100
      $(name + 'Value').textContent = v + '%'
      $(name).setAttribute('aria-valuetext', v + '%')
    }
    applyMask()
  }
  function themeIcon() {
    const label = themeTarget ? '切换深色外观' : '切换浅色外观'
    $('light').title = label
    $('light').setAttribute('aria-label', label)
    $('light')
      .querySelector('use')
      .setAttribute('href', themeTarget ? '#moon' : '#sun')
  }
  $('darkMask').oninput = $('lightMask').oninput = readMasks
  body.classList.toggle('is-light', !!themeTarget)
  onTheme(!themeTarget)
  themeIcon()
  paint()
  readMasks()
  $('light').onclick = () => {
    themeTarget = 1 - themeTarget
    themeIcon()
    savePreferences()
    cancelAnimationFrame(themeFrame)
    const start = performance.now(),
      from = themeMix
    const duration = reduced.matches ? 0 : 260 * Math.abs(themeTarget - from)
    body.classList.add('switching')
    function step(now) {
      const t = duration ? Math.min(1, Math.max(0, (now - start) / duration)) : 1
      themeMix = from + (themeTarget - from) * t * t * (3 - 2 * t)
      body.classList.toggle('is-light', themeMix >= 0.5)
      onTheme(themeMix < 0.5)
      applyMask()
      queue()
      if (t < 1) themeFrame = requestAnimationFrame(step)
      else {
        body.classList.remove('switching')
      }
    }
    step(start)
  }
  function clean(on) {
    settings(false)
    body.classList.toggle('clean', on)
    $('restore').hidden = !on
    $('toast').classList.remove('on')
  }
  $('hide').onclick = () => clean(true)
  $('restore').onclick = () => clean(false)
  document.addEventListener(
    'keydown',
    (e) => {
      if (e.key === 'Escape') {
        clean(false)
        settings(false)
      }
    },
    { signal }
  )
  function fold(on) {
    body.classList.toggle('folded', on)
    $('handle').setAttribute('aria-label', on ? '展开面板' : '收起面板')
  }

  let dragStart = null,
    swipe = false,
    springFrame = 0
  function travel(d) {
    panel.style.transform = d ? 'translateY(' + d + 'px)' : ''
    queue()
  }
  function settle(pos) {
    cancelAnimationFrame(springFrame)
    if (reduced.matches) {
      travel(0)
      return
    }
    let previous = performance.now(),
      velocity = 0
    function step(t) {
      const dt = Math.min(0.024, Math.max(0.001, t - previous) / 1000)
      previous = t
      velocity += (-410 * pos - 32 * velocity) * dt
      pos += velocity * dt
      if (Math.abs(pos) < 0.18 && Math.abs(velocity) < 3) {
        travel(0)
        return
      }
      travel(pos)
      springFrame = requestAnimationFrame(step)
    }
    springFrame = requestAnimationFrame(step)
  }
  $('handle').onpointerdown = (e) => {
    if (!e.isPrimary) return
    cancelAnimationFrame(springFrame)
    dragStart = e.clientY
    swipe = false
    $('handle').setPointerCapture(e.pointerId)
  }
  $('handle').onpointermove = (e) => {
    if (dragStart === null || !e.isPrimary) return
    const delta = e.clientY - dragStart
    if (Math.abs(delta) > 8) swipe = true
    if (!reduced.matches)
      travel(Math.max(-24, Math.min(panel.offsetHeight - 48, delta * (delta < 0 ? 0.24 : 0.85))))
  }
  function finish(e, cancel = false) {
    if (dragStart === null) return
    const dy = e.clientY - dragStart
    dragStart = null
    const before = panel.getBoundingClientRect().top
    if (!cancel && Math.abs(dy) > 14) fold(dy > 0)
    travel(0)
    settle(Math.max(-45, Math.min(90, before - panel.getBoundingClientRect().top)))
  }
  $('handle').onpointerup = (e) => finish(e)
  $('handle').onpointercancel = $('handle').onlostpointercapture = (e) => finish(e, true)
  $('handle').onclick = (e) => {
    if (!swipe || !e.detail) fold(!body.classList.contains('folded'))
    swipe = false
  }
  function openSheet(title, lines) {
    dialog.querySelector('h2').textContent = title
    const box = $('detail')
    box.replaceChildren()
    for (const line of lines) {
      const el = document.createElement('p')
      el.textContent = line
      box.append(el)
    }
    dialog.showModal()
  }
  $('dismiss').onclick = () => dialog.close()
  dialog.onclick = (e) => {
    if (e.target === dialog) {
      const r = dialog.getBoundingClientRect()
      if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom)
        dialog.close()
    }
  }
  const wall = $('wall'),
    panel = $('panel'),
    mobile = matchMedia('(max-width:680px) and (orientation:portrait)'),
    reduced = matchMedia('(prefers-reduced-motion:reduce)')
  let original = initialBackground,
    custom = false
  const renderer = mountLens(body, wall, panel, mask, () => themeMix, signal)
  const queue = renderer.queue
  let backgroundRequest = 0
  async function loadWall(url) {
    const request = ++backgroundRequest
    panel.classList.remove('ready')
    renderer.clear()
    wall.hidden = true
    body.classList.toggle('default-background', !url)
    if (!url) {
      wall.removeAttribute('src')
      return
    }
    // A cross-origin redirect loses the page's Origin header at the OSS hop.
    // Resolve this site's random-image endpoint before loading the WebGL texture.
    const source = new URL(url, location.href)
    if (source.origin === 'https://img.xiaosi.cc' && source.pathname === '/random') {
      source.searchParams.set('format', 'json')
      try {
        const response = await fetch(source, { credentials: 'omit', signal })
        if (response.ok) {
          const target = new URL((await response.json()).url)
          if (target.origin === 'https://oss.xiaosi.cc' && target.pathname.startsWith('/images/')) {
            url = target.href
          }
        }
      } catch {
        // Fall back to the configured URL and CSS glass if CORS is unavailable.
      }
      if (request !== backgroundRequest || signal.aborted) return
    }
    wall.crossOrigin = 'anonymous'
    wall.src = url
  }
  wall.onerror = () => {
    if (wall.crossOrigin && wall.hasAttribute('src')) {
      const url = wall.src
      wall.removeAttribute('crossorigin')
      wall.src = url
    } else wall.hidden = true
  }
  wall.onload = () => {
    wall.hidden = false
    layout()
    if (wall.crossOrigin) renderer.upload()
  }
  function background(url) {
    original = url
    if (!custom) loadWall(original)
  }
  const cropAxis = () => (innerHeight > innerWidth ? 'portrait' : 'landscape')
  let customCrop = null
  function layout() {
    if (!wall.naturalWidth) return
    const manual = custom ? customCrop : crops[cropAxis()]
    if (manual === null) {
      $('crop').value = 50
    } else $('crop').value = manual
    const v = Number($('crop').value),
      wide = innerWidth / innerHeight > wall.naturalWidth / wall.naturalHeight
    const scale = Math.max(innerWidth / wall.naturalWidth, innerHeight / wall.naturalHeight)
    const width = wall.naturalWidth * scale,
      height = wall.naturalHeight * scale
    const x = (innerWidth - width) * (wide ? 0.5 : v / 100),
      y = (innerHeight - height) * (wide ? v / 100 : 0.5)
    Object.assign(wall.style, {
      width: width + 'px',
      height: height + 'px',
      left: x + 'px',
      top: y + 'px'
    })
    $('cropValue').textContent = (wide ? '上下 ' : '左右 ') + v + '%'
    queue()
  }
  function adapt() {
    if (mobile.matches) $('prefs').append($('helpBtn'))
    else body.append($('helpBtn'))
    fold(false)
    layout()
  }
  mobile.addEventListener('change', adapt, { signal })
  window.addEventListener('resize', layout, { signal })
  $('crop').oninput = () => {
    if (custom) customCrop = Number($('crop').value)
    else crops[cropAxis()] = Number($('crop').value)
    layout()
  }
  $('reset').onclick = () => {
    // Cancel any wallpaper still decoding and release the old object URL.
    wallpaperRequest++
    const oldURL = lastURL
    lastURL = null
    custom = false
    if (oldURL) {
      loadWall(original)
      URL.revokeObjectURL(oldURL)
    }
    crops.portrait = crops.landscape = customCrop = null
    for (const name of ranges) $(name).value = $(name).defaultValue
    paint()
    readMasks()
    layout()
    savePreferences()
    say('已恢复默认壁纸和显示参数')
  }
  $('pictureBtn').onclick = () => $('picturePick').click()
  let lastURL,
    wallpaperRequest = 0
  $('picturePick').onchange = async (e) => {
    const f = e.target.files[0]
    if (!f) return
    e.target.value = ''
    const request = ++wallpaperRequest
    const url = URL.createObjectURL(f),
      check = new Image()
    check.src = url
    try {
      await check.decode()
    } catch {
      URL.revokeObjectURL(url)
      if (request === wallpaperRequest) say('无法显示这张图片')
      return
    }
    if (request !== wallpaperRequest) {
      URL.revokeObjectURL(url)
      return
    }
    if (lastURL) URL.revokeObjectURL(lastURL)
    lastURL = url
    custom = true
    customCrop = null
    loadWall(url)
  }

  $('helpBtn').onclick = () => {
    settings(false)
    openSheet('使用帮助', [
      '在「发送」中选择文件或输入文本，设置有效期后生成取件码。请仅将取件码或链接发给收件人。',
      '在「取件」中输入或粘贴 5 位取件码，点击箭头提取。可展开屏幕键盘切换数字和字母。',
      '右上角可以临时换用本地壁纸、调整玻璃和蒙版。外观偏好仅保存在此浏览器。'
    ])
  }
  adapt()
  loadWall(original)
  return {
    say,
    background,
    expand: () => {
      fold(false)
      clean(false)
    },
    destroy() {
      wallpaperRequest++
      controller.abort()
      clearTimeout(say.timer)
      cancelAnimationFrame(themeFrame)
      cancelAnimationFrame(springFrame)
      wall.onload = wall.onerror = null
      if (lastURL) URL.revokeObjectURL(lastURL)
    }
  }
}
