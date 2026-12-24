// Install the shared wallpaper before building the 2024 and Glass themes.
import { copyFileSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

const root = process.argv[2]
function patch(file, edits) {
  const path = join(root, file)
  let source = readFileSync(path, 'utf8')
  for (const [from, to] of edits) {
    if (!source.includes(from)) throw new Error('Unexpected upstream ' + file)
    source = source.replace(from, to)
  }
  writeFileSync(path, source)
}

copyFileSync(
  new URL('./Wallpaper.vue', import.meta.url),
  join(root, 'src/components/Wallpaper.vue')
)
// Keep the first paint neutral. Only the actual wallpaper should introduce colour.
patch('index.html', [
  [
    '</head>',
    `  <script data-theme="2024">
    try {
      const root = document.documentElement
      if (document.currentScript.dataset.theme === 'glass') {
        const prefs = JSON.parse(localStorage.getItem('xiaosi.glass.appearance.v1'))
        const light = prefs?.light === true
        const value = light ? prefs.lightMask : prefs?.darkMask
        const transparency = Number.isInteger(value) && value >= 0 && value <= 100 ? value : light ? 100 : 55
        root.style.setProperty('--wallpaper-mask', 'rgb(' + (light ? '255 255 255' : '9 9 11') + ' / ' + (100 - transparency) + '%)')
      } else {
        const mode = localStorage.getItem('colorMode')
        if (mode === 'light' || (mode !== 'dark' && !matchMedia('(prefers-color-scheme: dark)').matches))
          root.style.setProperty('--wallpaper-mask', 'rgb(255 255 255 / 20%)')
      }
    } catch {}
  </script>
  <style>
    :root {
      --wallpaper-base: radial-gradient(ellipse at 50% 35%, #a2a2a2, #777);
      --wallpaper-mask: rgb(9 9 11 / 45%);
      --wallpaper-start: linear-gradient(var(--wallpaper-mask), var(--wallpaper-mask)), var(--wallpaper-base);
    }
    #app:not([data-background=""]):empty::before {
      content: "";
      position: fixed;
      inset: 0;
      background: var(--wallpaper-start);
    }
  </style>
</head>`
  ],
  ['<div id="app">', '<div id="app" data-background="{{background}}">']
])
patch('src/App.vue', [
  [
    `['app-container', isDarkMode ? 'dark' : 'light']`,
    `['app-container', isDarkMode ? 'dark' : 'light', { 'waiting-for-route': config.background && !$route.matched.length }]`
  ],
  [
    '.app-container {',
    `.app-container.waiting-for-route {
  background: var(--wallpaper-start);
}

.app-container {`
  ],
  [
    'const configStore = useConfigStore()',
    `const configStore = useConfigStore()
const initialBackground = document.getElementById('app')?.dataset.background
if (initialBackground !== undefined && initialBackground !== '{{background}}') {
  configStore.config.background = initialBackground
}`
  ]
])
for (const view of ['RetrievewFileView', 'SendFileView']) {
  patch('src/views/' + view + '.vue', [
    [
      '<script setup lang="ts">',
      `<script setup lang="ts">
import Wallpaper from '@/components/Wallpaper.vue'`
    ],
    ['hasBackground, backgroundStyle', 'hasBackground, backgroundUrl'],
    ['    :style="backgroundStyle"\n', ''],
    [
      '    <div\n      v-if="hasBackground"',
      `    <Wallpaper v-if="hasBackground" :src="backgroundUrl" />
    <div
      v-if="hasBackground"`
    ]
  ])
}
