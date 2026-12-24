// Apply to the pinned upstream checkout before either the 2024 or Glass build.
import { cpSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
const src=join(process.argv[2], 'src')
cpSync(new URL('./passkeys/',import.meta.url),join(src,'passkeys'),{recursive:true})
function patch(file, pairs) {
  const path=join(src,file)
  let source=readFileSync(path,'utf8')
  for (const [from,to] of pairs) {
    const changed=source.replace(from,to)
    if (changed===source) throw new Error('Unexpected FileCodeBoxFronted source in '+file)
    source=changed
  }
  writeFileSync(path,source)
}
// A pickup code is not a login OTP. Keep password managers out of the 2024 pickup form.
patch('components/common/RetrieveForm.vue', [
  ['autocomplete="one-time-code"', `autocomplete="off"
        data-1p-ignore="true"
        data-bwignore="true"
        data-lpignore="true"`]
])
const runtime="import { passkeyOrigin } from '@/passkeys/client'\n"
patch('router/index.ts',[
  ["import { createRouter",runtime+"import { createRouter"],
  ["const routes: RouteRecordRaw[] = [",`const routes: RouteRecordRaw[] = [
  ...(passkeyOrigin ? [{
    path: '/admin/recovery', name: 'AdminRecovery',
    component: () => import('@/passkeys/Passkeys.vue'), meta: { title: 'login' }
  }] : []),`],
  ["children: [",`children: [
      ...(passkeyOrigin ? [{
        path: 'security', name: 'AdminSecurity',
        component: () => import('@/passkeys/Passkeys.vue'), meta: { ...adminPageMeta, title: 'settings' }
      }] : []),`],
  ["component: () => import('@/views/manage/LoginView.vue')","component: passkeyOrigin ? () => import('@/passkeys/Passkeys.vue') : () => import('@/views/manage/LoginView.vue')"]
])
patch('layout/AdminLayout/AdminLayout.vue',[
  ['import { computed',runtime+'import { computed'],
  ['  NetworkIcon\n','  KeyRoundIcon,\n  NetworkIcon\n'],
  ['const currentPageTitle =',`if (passkeyOrigin) menuItems.push({id:'AdminSecurity',name:'账号安全',icon:KeyRoundIcon,redirect:'/admin/security'})
const currentPageTitle =`]
])
patch('views/manage/SystemSettingsView.vue',[
  ['import { computed',runtime+'import { computed'],
  [/<div class="space-y-2">(?=\s*<label[^>]*>\s*{{ t\('admin.settings.adminPassword'\))/, `<router-link v-if="passkeyOrigin" class="theme-text-strong underline" to="/admin/security">管理通行密钥和恢复码</router-link>
          <div v-else class="space-y-2">`]
])
