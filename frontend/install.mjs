// Overlay on a clean, pinned FileCodeBoxFronted checkout. Leave its admin routes intact.
import { appendFileSync, cpSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

const root = process.argv[2]
if (!root) throw new Error('Pass the 2024 frontend checkout directory')
const indexPath = join(root, 'index.html')
// Seed the public config from the server-rendered page before the first Vue render.
const index = readFileSync(indexPath, 'utf8').replace(
  '<div id="app">',
  '<div id="app" data-background="{{background}}">'
)
const appPath = join(root, 'src/App.vue')
const app = readFileSync(appPath, 'utf8')
const patched = app
  .replace(
    '<script setup lang="ts">',
    `<script setup lang="ts">
import Glass from './glass/Glass.vue'
import { useRoute } from 'vue-router'`
  )
  .replace(
    'const configStore = useConfigStore()',
    `const currentRoute = useRoute()
const glassPage = computed(() => [ROUTES.HOME, ROUTES.SEND].some(path => currentRoute.path === path))
const configStore = useConfigStore()
const initialBackground = document.getElementById('app')?.dataset.background
if (initialBackground !== undefined && initialBackground !== '{{background}}') {
  configStore.config.background = initialBackground
}`
  )
  .replace('v-if="showGlobalControls"', 'v-if="showGlobalControls && !glassPage"')
  .replace('<RouterView v-slot=', '<Glass v-if="glassPage" />\n    <RouterView v-else v-slot=')
if (
  !index.includes('data-background="{{background}}"') ||
  !patched.includes('<Glass v-if=') ||
  !patched.includes('const glassPage =') ||
  !patched.includes('&& !glassPage') ||
  !patched.includes('import Glass from')
) {
  throw new Error('Unexpected upstream index.html or App.vue')
}
cpSync(new URL('./glass/', import.meta.url), join(root, 'src/glass'), { recursive: true })
writeFileSync(indexPath, index)
writeFileSync(appPath, patched)
appendFileSync(
  join(root, 'src/utils/clipboard.ts'),
  '\nexport const readClipboardText = () => navigator.clipboard.readText()\n'
)
