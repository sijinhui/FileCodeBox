<template>
  <div class="wallpaper" aria-hidden="true">
    <div ref="layers" class="wallpaper-images">
      <video
        ref="videoLayer"
        hidden
        muted
        loop
        playsinline
        disablepictureinpicture
        preload="auto"
      ></video>
      <img ref="preview" class="preview" hidden alt="" fetchpriority="high" />
      <img ref="wall" :id="glass ? 'wall' : undefined" hidden alt="" />
    </div>
    <div v-if="glass" ref="veil" class="veil" hidden></div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'

defineOptions({ name: 'SiteWallpaper' })
const props = defineProps<{ src: string; glass?: boolean }>()
const emit = defineEmits<{
  reset: []
  ready: [media: HTMLImageElement | HTMLVideoElement]
  revealed: []
  preview: [image: HTMLImageElement]
}>()
const layers = ref<HTMLDivElement>()
const veil = ref<HTMLDivElement>()
const preview = ref<HTMLImageElement>()
const wall = ref<HTMLImageElement>()
const videoLayer = ref<HTMLVideoElement>()

function isSiteImage(url: URL) {
  return url.origin === 'https://oss.xiaosi.cc' && url.pathname.startsWith('/images/')
}

function previewUrl(url: URL) {
  if (!isSiteImage(url)) return
  let resize = 'l_160'
  if (url.search) {
    // Match the site's centered crop. Leave signed URLs and other operations alone.
    const process = url.searchParams.get('x-oss-process')
    if (!process || url.searchParams.size !== 1) return
    const crop = process.match(
      /^image\/resize,m_fill,w_([1-9]\d{0,4}),h_([1-9]\d{0,4})(?:\/(?:quality,[qQ]_\d+|format,\w+|interlace,[01]))*$/
    )
    if (!crop) return
    const width = Number(crop[1])
    const height = Number(crop[2])
    const scale = 160 / Math.max(width, height)
    resize = `m_fill,w_${Math.max(1, Math.round(width * scale))},h_${Math.max(1, Math.round(height * scale))}`
  }
  const thumb = new URL(url)
  thumb.search = `x-oss-process=image/resize,${resize}/blur,r_3,s_2/format,webp/quality,Q_65`
  return thumb
}

async function resolveWallpaper(
  src: string,
  signal: AbortSignal
): Promise<{ url: URL; type: 'image' | 'video' }> {
  const url = new URL(src, location.href)
  if (url.origin === 'https://img.xiaosi.cc' && url.pathname === '/random') {
    // Resolve once, keeping the configured site and image processing parameters.
    const request = new URL(url)
    request.searchParams.set('format', 'json')
    try {
      const response = await fetch(request, { credentials: 'omit', signal })
      if (response.ok) {
        const { url: href, type = 'image' } = await response.json()
        const target = new URL(href)
        if (type === 'video' && target.origin === 'https://oss.xiaosi.cc') {
          return { url: target, type }
        }
        if (type === 'image' && isSiteImage(target)) return { url: target, type }
      }
    } catch {
      // The original redirect can still work when JSON or CORS is unavailable.
    }
  }
  return { url, type: 'image' }
}

// Sampled once with Anime.js waapi.convertEase(eases.inOutSine, 24).
const sine = CSS.supports('animation-timing-function', 'linear(0, 1)')
  ? 'linear(0, .0043, .017, .0381, .067, .1033, .1464, .1956, .25, .3087, .3706, .4347, .5, .5653, .6294, .6913, .75, .8044, .8536, .8967, .933, .9619, .983, .9957, 1)'
  : 'cubic-bezier(.37, 0, .63, 1)'

function spread(container: HTMLElement, edge: HTMLElement) {
  const panel = container.closest('.glass-root')?.querySelector('#panel')
  if (!panel || !CSS.supports('mask-image', 'radial-gradient(black, transparent)')) return
  const box = panel.getBoundingClientRect()
  const bounds = container.getBoundingClientRect()
  const x = ((box.left + box.width / 2 - bounds.left) / bounds.width) * 100
  const y = ((box.top + box.height / 2 - bounds.top) / bounds.height) * 100
  // Crossfade through a fixed feathered veil. Only opacity changes per frame.
  edge.style.setProperty('--origin', x + '% ' + y + '%')
  edge.hidden = false
  container.animate({ opacity: [0, 1] }, { duration: 310, easing: sine })
  const fade = edge.animate(
    { opacity: [1, 0] },
    { duration: 340, delay: 110, fill: 'backwards', easing: sine }
  )
  fade.onfinish = () => {
    edge.hidden = true
  }
  return fade
}

async function decode(image: HTMLImageElement, url: URL) {
  image.src = url.href
  try {
    await image.decode()
    return true
  } catch {
    return false
  }
}

onMounted(() => {
  const small = preview.value!
  const full = wall.value!
  const video = videoLayer.value!
  const reduced = matchMedia('(prefers-reduced-motion: reduce)')
  const container = layers.value!
  const edge = veil.value
  watch(
    () => props.src,
    async (src, _, onCleanup) => {
      const controller = new AbortController()
      const { signal } = controller
      let reveal: Animation | undefined
      function show(media: HTMLImageElement | HTMLVideoElement, duration: number) {
        const first = small.hidden && full.hidden
        media.hidden = false
        if (reduced.matches) return
        // Reveal both layers together so the original can take over mid-animation.
        if (first && edge) {
          reveal = spread(container, edge)
          if (reveal) return
        }
        return media.animate({ opacity: [0, 1] }, { duration, easing: edge ? sine : 'ease-in-out' })
      }
      onCleanup(() => {
        controller.abort()
        if (edge) {
          edge.hidden = true
          if (reveal) {
            reveal.onfinish = null
            reveal.cancel()
          }
          container.getAnimations().forEach((animation) => animation.cancel())
        }
        for (const media of [small, full, video]) {
          media.getAnimations().forEach((animation) => animation.cancel())
          media.hidden = true
          media.removeAttribute('src')
        }
        if (video.networkState !== video.NETWORK_EMPTY) video.load()
        emit('reset')
      })
      if (!src) return
      const { url, type } = await resolveWallpaper(src, signal)
      if (signal.aborted) return

      if (type === 'video') {
        // Use live CSS glass instead of uploading a static frame to the image lens.
        function syncPlayback() {
          if (reduced.matches || document.hidden) video.pause()
          else void video.play().catch(() => {}) // Autoplay blocked: keep the decoded frame.
        }
        video.addEventListener(
          'loadeddata',
          () => {
            show(video, 480)
            emit('ready', video)
          },
          { once: true, signal }
        )
        video.muted = true
        video.src = url.href
        reduced.addEventListener('change', syncPlayback, { signal })
        document.addEventListener('visibilitychange', syncPlayback, { signal })
        syncPlayback()
        return
      }

      const thumb = previewUrl(url)
      if (thumb) {
        // The thumbnail may finish after a cached original. Still sample its
        // pixels without showing it over the original or delaying the reveal.
        async function loadPreview(thumb: URL) {
          if (props.glass) small.crossOrigin = 'anonymous'
          if (!(await decode(small, thumb))) {
            if (signal.aborted || !small.crossOrigin || !full.hidden) return
            small.removeAttribute('crossorigin')
            if (!(await decode(small, thumb))) return
          }
          if (signal.aborted) return
          if (small.crossOrigin) emit('preview', small)
          if (full.hidden) show(small, 420)
          else small.removeAttribute('src')
        }
        void loadPreview(thumb)
      }

      if (props.glass) full.crossOrigin = 'anonymous'
      if (!(await decode(full, url))) {
        if (signal.aborted || !full.crossOrigin) return
        // A non-CORS image can still be shown with CSS glass.
        full.removeAttribute('crossorigin')
        if (!(await decode(full, url))) return
      }
      if (signal.aborted) return
      const fade = show(full, props.glass ? 230 : 480)
      emit('ready', full)
      await Promise.allSettled([reveal?.finished, fade?.finished])
      if (!signal.aborted) {
        if (!small.hidden) {
          small.hidden = true
          small.removeAttribute('src')
        }
        emit('revealed')
      }
    },
    { immediate: true }
  )
})
</script>

<style scoped>
.wallpaper,
.wallpaper-images,
.veil,
.wallpaper img,
.wallpaper video {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  pointer-events: none;
}
.veil {
  opacity: 0;
  background: var(--wallpaper-base);
  mask-image: radial-gradient(
    circle farthest-corner at var(--origin),
    transparent 0%,
    rgb(0 0 0 / 12%) 25%,
    rgb(0 0 0 / 50%) 50%,
    rgb(0 0 0 / 88%) 75%,
    black 100%
  );
}
.wallpaper {
  overflow: hidden;
  background: var(--wallpaper-base);
}
.wallpaper img,
.wallpaper video {
  max-width: none;
  object-fit: cover;
  object-position: var(--crop, 50%) var(--crop, 50%);
}
</style>
