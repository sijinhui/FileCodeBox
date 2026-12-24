// Score nearby hues together, including reds on either side of 0°.
// Chroma weights keep shadows and grey backgrounds from dominating the result.
export function wallpaperHue(image: HTMLImageElement): number | null {
  const canvas = document.createElement('canvas')
  canvas.width = 32
  canvas.height = 24
  const ctx = canvas.getContext('2d')
  if (!ctx) return null
  let pixels: Uint8ClampedArray
  try {
    ctx.drawImage(image, 0, 0, canvas.width, canvas.height)
    pixels = ctx.getImageData(0, 0, canvas.width, canvas.height).data
  } catch {
    return null
  }

  const weights = new Float32Array(24)
  let samples = 0
  for (let i = 0; i < pixels.length; i += 4) {
    const r = pixels[i],
      g = pixels[i + 1],
      b = pixels[i + 2]
    const high = Math.max(r, g, b)
    const chroma = high - Math.min(r, g, b)
    if (pixels[i + 3] < 128 || chroma < 18 || high < 36) continue
    let sector = (r - g) / chroma + 4
    if (high === r) sector = (g - b) / chroma
    else if (high === g) sector = (b - r) / chroma + 2
    const bucket = Math.round((sector + 6) * 4) % weights.length
    weights[bucket] += chroma
    samples++
  }
  if (samples < canvas.width * canvas.height * 0.03) return null

  let hue = 0
  let best = 0
  for (let i = 0; i < weights.length; i++) {
    const left = weights[(i + weights.length - 1) % weights.length]
    const right = weights[(i + 1) % weights.length]
    const score = left + 2 * weights[i] + right
    if (score > best) {
      best = score
      hue = (i + (right - left) / score) * 15
    }
  }
  return Math.round(hue + 360) % 360
}
