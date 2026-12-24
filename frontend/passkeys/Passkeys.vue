<script setup lang="ts">
import { computed, ref, onMounted, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { FingerprintIcon, KeyRoundIcon, ShieldCheckIcon, DownloadIcon, Trash2Icon } from 'lucide-vue-next'
import { copyToClipboard } from '@/utils/clipboard'
import { useAdminStore } from '@/stores/adminStore'
import { passkeyOrigin, request, respond, type Prompt, type Result, type Summary } from './client'

const store = useAdminStore()
const route = useRoute()
const router = useRouter()
const recovery = computed(() => route.path === '/admin/recovery')
const manage = computed(() => route.path === '/admin/security')
const busy = ref(false)
const error = ref('')
const notice = ref('')
const label = ref('')
const code = ref('')
const prompt = ref<Prompt>()
const codes = ref<string[]>([])
const summary = ref<Summary>({keys: [], remaining: 0})
const format = (ts: number) => new Date(ts * 1000).toLocaleString()
watch(() => route.path, () => {
  prompt.value = undefined
  code.value = label.value = error.value = notice.value = ''
  codes.value = []
})
const origin = passkeyOrigin
const returnPath = () => {
  const path = route.query.redirect
  return typeof path === 'string' && /^\/(?:admin(?:\/|$)|send$)/.test(path) ? path : '/admin/dashboard'
}
async function refresh() {
  summary.value = await request<Summary>('')
}
onMounted(() => {
  if (manage.value) void refresh().catch(e => { error.value = e.message })
})
async function accept(result: Result) {
  if (result.signed_out) {
    store.logout()
    await router.replace('/login')
    return
  }
  if (result.user) store.login(result.user)
  code.value = ''
  label.value = ''
  if (result.codes) codes.value = result.codes
  if (manage.value) {
    await refresh()
    notice.value = '安全设置已更新'
  } else if (!codes.value.length) {
    await router.replace(recovery.value ? '/admin/security' : returnPath())
  }
}
async function run(action: string, target?: string) {
  if (busy.value) return
  busy.value = true
  error.value = notice.value = ''
  try {
    const step = prompt.value ?? await request<Prompt>('/begin', {
      action, target, label: label.value, code: action === 'recover' ? code.value.trim() : undefined
    })
    prompt.value = undefined
    const result = await respond(step)
    if ('flow' in result) prompt.value = result
    else await accept(result)
  } catch (e) {
    if (e instanceof DOMException && e.name === 'NotAllowedError') error.value = '操作已取消或超时，请重试。'
    else if (e instanceof DOMException && e.name === 'InvalidStateError') error.value = '这把密钥已绑定，请选择其他设备或密码管理器。'
    else error.value = e instanceof Error ? e.message : '操作失败，请重试。'
  } finally {
    busy.value = false
  }
}
function remove(id: string) {
  if (confirm('移除此通行密钥会撤销现有会话。请确认另一把密钥可以使用。')) void run('remove', id)
}
function renew() {
  if (confirm('生成新恢复码后，原有恢复码及临时绑定码全部失效。')) void run('codes')
}
async function copyToken() {
  if (!store.token || !confirm('此令牌拥有完整管理员权限。仅在受信任的设备上复制，切勿发到聊天或公开配置。')) return
  try {
    if (!await copyToClipboard(store.token, {showMsg:false})) throw new Error()
    notice.value = '已复制当前会话令牌，请妥善保管。'
  } catch {
    error.value = '复制失败，请检查浏览器剪贴板权限。'
  }
}
function download() {
  const link = document.createElement('a')
  link.href = URL.createObjectURL(new Blob([origin + '\nFileCodeBox 管理员恢复码（每个仅可使用一次）\n\n' + codes.value.join('\n') + '\n'], {type:'text/plain'}))
  link.download = 'FileCodeBox-recovery.txt'
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}
function done() {
  codes.value = []
  if (!manage.value) void router.replace('/admin/security')
}
</script>

<template>
  <div class="pk-page theme-page theme-text-strong" :class="{ standalone: !manage }">
    <section class="pk-card theme-surface">
      <div class="eyebrow"><ShieldCheckIcon :size="18" /> FileCodeBox · 管理员</div>
      <template v-if="codes.length">
        <h1>保存恢复码</h1>
        <p>仅显示这一次。请下载并离线保管，每个恢复码只能使用一次。请勿将恢复码发给他人。</p>
        <div class="codes"><code v-for="value in codes" :key="value">{{ value }}</code></div>
        <button class="primary" @click="download"><DownloadIcon :size="18"/>下载恢复码</button>
        <button @click="done">我已安全保存</button>
      </template>
      <template v-else-if="manage">
        <h1>通行密钥</h1>
        <p>可使用设备锁、指纹或安全密钥登录。建议在不同的凭据提供方各保存一把。</p>
        <div class="key" v-for="k in summary.keys" :key="k.id">
          <KeyRoundIcon :size="19"/>
          <div><strong>{{ k.name }}</strong><small>添加于 {{ format(k.created) }}</small>
            <small>最近使用 {{ k.last_used ? format(k.last_used) : '尚未使用' }}</small></div>
          <button class="remove" :aria-label="'移除 '+k.name" :disabled="busy || !!prompt || summary.keys.length < 2" @click="remove(k.id)"><Trash2Icon :size="18"/></button>
        </div>
        <label>新密钥名称<input v-model.trim="label" maxlength="60" placeholder="例如，备用安全密钥" :disabled="busy || !!prompt" /></label>
        <button class="primary" :disabled="busy" @click="run('add')"><FingerprintIcon :size="20"/>{{ prompt ? '继续创建新通行密钥' : '验证身份并添加密钥' }}</button>
        <button v-if="prompt" @click="prompt = undefined">取消添加</button>
        <h2>一次性恢复码</h2>
        <p>剩余 {{ summary.remaining }} 个。重新生成需要验证已有通行密钥。</p>
        <button :disabled="busy || !!prompt" @click="renew">重新生成恢复码</button>
        <h2>MCP 访问</h2>
        <p>当前会话令牌拥有完整管理员权限。退出登录或会话过期后，使用它的客户端需更新令牌。</p>
        <button :disabled="busy || !!prompt" @click="copyToken">复制当前会话令牌</button>
      </template>
      <template v-else-if="recovery">
        <h1>首次绑定或恢复访问</h1>
        <p>输入离线恢复码或服务器生成的 10 分钟临时绑定码，再按设备提示创建通行密钥。</p>
        <p class="warn">注册成功后，原有通行密钥和登录会话将全部失效。添加备用密钥请先登录，在「账号安全」中操作。</p>
        <form @submit.prevent="run('recover')">
          <label>一次性绑定码或恢复码<input v-model="code" type="password" autocomplete="one-time-code" autocapitalize="characters" spellcheck="false" required maxlength="80" /></label>
          <label>通行密钥名称<input v-model.trim="label" autocomplete="off" maxlength="60" placeholder="例如，个人设备" /></label>
          <button class="primary" :disabled="busy"><KeyRoundIcon :size="19"/>绑定新通行密钥</button>
        </form>
        <router-link to="/login">返回登录</router-link>
      </template>
      <template v-else>
        <h1>管理员登录</h1>
        <p>使用已绑定的通行密钥，通过设备验证登录。</p>
        <button class="primary" :disabled="busy" @click="run('login')"><FingerprintIcon :size="21"/>使用通行密钥登录</button>
        <router-link to="/admin/recovery">首次绑定或使用恢复码</router-link>
        <router-link to="/">返回首页</router-link>
      </template>
      <p role="status" v-if="busy">正在等待验证…</p>
      <p role="alert" v-if="error" class="warn">{{ error }}</p>
      <p role="status" v-if="notice">{{ notice }}</p>
    </section>
  </div>
</template>

<style scoped>
.pk-page{padding:clamp(18px,5vw,56px) 14px;display:flex;justify-content:center;align-items:flex-start}
.standalone{min-height:100dvh;align-items:center;padding-block:72px}
.pk-card{width:min(100%,610px);border:1px solid #8884;border-radius:24px;padding:clamp(20px,4vw,36px);box-shadow:0 14px 55px #0000000b;overflow-wrap:anywhere}
.standalone .pk-card{max-width:468px}
.eyebrow,.key,button{display:flex;align-items:center;gap:10px}
.eyebrow,small,p{opacity:.78}
.eyebrow,label,small{font-size:13px;font-weight:500}
h1,h2{font-weight:700;margin:20px 0 8px;font-size:24px}
h2{font-size:18px;margin-top:30px}
p,a,button{font-size:14px;line-height:1.7}
button,input{border:1px solid #8886;padding:11px 14px;border-radius:13px;width:100%;margin-top:12px;color:inherit;background:transparent;justify-content:center}
label,small,a{display:block}
label{margin-top:20px}
input{font-size:16px;margin-top:6px}
a{text-align:center;margin-top:16px;text-decoration:underline;text-underline-offset:4px}
.primary{background:#18604c;color:#fff;border-color:transparent;font-weight:600;margin-top:22px}
button:disabled{opacity:.48;cursor:not-allowed}
.warn{color:#be542b;opacity:1;margin-top:14px}
.key{border-bottom:1px solid #8884;padding:18px 0}
.key div{flex:1;min-width:0}
.key svg{flex-shrink:0}
.remove{width:auto;margin:0;padding:10px}
.codes{padding:12px;background:#81818113;border-radius:14px;margin-top:18px;text-align:center;user-select:all}
code{display:block;font:clamp(10px,2.7vw,13px)/2 monospace}
</style>
