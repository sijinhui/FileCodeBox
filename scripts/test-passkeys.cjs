// Run against a disposable Docker container only. No credentials are logged.
const { chromium } = require('playwright')
const { execFileSync } = require('node:child_process')
const { createServer } = require('node:net')
const assert = require('node:assert/strict')
const docker = (...args) => execFileSync('docker', args, { encoding: 'utf8' }).trim()
const codePattern = /(?:[A-Z2-7]{4}-){7}[A-Z2-7]{4}/
async function test() {
  const server = createServer()
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  const port = server.address().port
  await new Promise(resolve => server.close(resolve))
  const base = 'http://localhost:' + port
  const id = docker('run', '-d', '--memory=64m', '--memory-swap=64m', '-v', '/app/data',
    '-p', '127.0.0.1:' + port + ':12345', '-e', 'FCB_PASSKEY_ORIGIN=' + base, process.argv[2] || 'filecodebox:passkeys-check')
  let browser, page
  const issue = () => docker('exec', id, 'filecodebox', 'admin', 'recover').match(codePattern)[0]
  const sample = stage => console.log(stage, docker('stats', '--no-stream', '--format', '{{.MemUsage}}', id),
    docker('exec', id, 'sh', '-c', 'grep -E "^Vm(RSS|HWM)" /proc/1/status; grep ^oom /sys/fs/cgroup/memory.events'))
  try {
    browser = await chromium.launch({ channel: 'chrome', headless: true })
    const context = await browser.newContext()
    page = await context.newPage()
    page.setDefaultTimeout(9000)
    page.on('dialog', d => d.accept())
    await context.route('**/*', r => new URL(r.request().url()).origin === base ? r.continue() : r.abort())
    const cdp = await context.newCDPSession(page)
    await cdp.send('WebAuthn.enable')
    let authenticatorId
    async function device() {
      if (authenticatorId) await cdp.send('WebAuthn.removeVirtualAuthenticator', { authenticatorId })
      ;({ authenticatorId } = await cdp.send('WebAuthn.addVirtualAuthenticator', { options: {
        protocol:'ctap2', transport:'internal', hasResidentKey:true, hasUserVerification:true,
        isUserVerified:true, automaticPresenceSimulation:true
      }}))
    }
    const click = name => page.getByRole('button', { name, exact:true }).click()
    const token = () => page.evaluate(() => localStorage.getItem('token'))
    const api = async (path, jwt, body, method) => {
      const headers = { Origin:base }
      if (jwt) headers.Authorization = 'Bearer ' + jwt
      return context.request.fetch(base + path, { method: method || (body ? 'POST' : 'GET'), data: body, headers })
    }
    const verify = async (jwt, status) => assert.equal((await api('/admin/verify',jwt)).status(),status)
    async function recover(code, name, rotate) {
      await device()
      await page.goto(base + '/#/admin/recovery')
      await page.locator('input[autocomplete=one-time-code]').fill(code)
      await page.getByPlaceholder('例如，个人设备').fill(name)
      await click('绑定新通行密钥')
      let codes
      if (rotate) {
        await page.locator('.codes code').first().waitFor()
        codes = await page.locator('.codes code').allTextContents()
        assert.equal(new Set(codes).size,10)
        assert(codes.every(v => codePattern.test(v)))
        await click('我已安全保存')
      }
      await page.locator(".key strong").filter({hasText:name}).waitFor()
      assert.equal(await page.locator('.key').count(),1)
      await verify(await token(),200)
      return codes
    }
    async function login() {
      await page.goto(base + '/#/login')
      await click('使用通行密钥登录')
      await page.waitForURL('**/#/admin/dashboard')
      const jwt = await token()
      await verify(jwt,200)
      assert.equal((await api('/admin/dashboard',jwt)).status(),200)
      return jwt
    }
    sample('idle')
    const first = issue()
    const codes = await recover(first,'first',true)
    const original = await token()
    assert.equal((await api('/admin/passkeys/begin',null,{action:'recover',code:first})).status(),403)
    assert.equal((await api('/admin/login',null,{})).status(),403)
    const config = await (await api('/admin/config/get', original)).json()
    assert(!JSON.stringify(config).includes('"passkeys"'))
    sample('enrolled')
    await page.getByPlaceholder('例如，备用安全密钥').fill('second')
    await click('验证身份并添加密钥')
    await page.getByText('继续创建新通行密钥').waitFor()
    await device()
    await click('继续创建新通行密钥')
    await page.getByText('second',{exact:true}).waitFor()
    assert.equal(await page.locator('.key').count(),2)
    await click('移除 first')
    await page.getByText('first',{exact:true}).waitFor({state:'detached'})
    await verify(original,401)
    assert(await page.getByRole('button',{name:'移除 second'}).isDisabled())
    await click('重新生成恢复码')
    await page.locator('.codes code').first().waitFor()
    const next = await page.locator('.codes code').allTextContents()
    await click('我已安全保存')
    assert.equal((await api('/admin/passkeys/begin',null,{action:'recover',code:codes[0]})).status(),403)
    const before = await token()
    const changeTheme = async theme => {
      const res = await api('/admin/config/update',await token(),{themes_select:'themes/'+theme},'PATCH')
      assert.equal(res.status(),200)
      await page.goto(base + '/#/login')
      await page.reload({waitUntil:'domcontentloaded'})
      await page.getByText('使用通行密钥登录').waitFor()
    }
    await changeTheme('glass')
    await api('/admin/logout',before,{})
    await verify(before,401)
    console.log('Multiple keys, removal, rotation and logout passed')
    for(let i=0;i<10;i++) await login()
    const old = await token()
    sample('10 logins')
    await recover(next[0],'offline',false)
    await verify(old,401)
    assert.equal((await api('/admin/passkeys/begin',null,{action:'recover',code:next[0]})).status(),403)
    assert.equal((await (await api('/admin/passkeys',await token())).json()).detail.remaining,9)
    const prior = await token()
    await recover(issue(),'ssh',true)
    await verify(prior,401)
    assert.equal((await api('/admin/passkeys/begin',null,{action:'recover',code:next[1]})).status(),403)
    sample('offline + SSH recovery')
    const current = await token()
    docker('restart',id)
    await new Promise(resolve => setTimeout(resolve,1200))
    await verify(current,200)
    await login()
    assert.equal(docker('inspect','-f','{{.State.OOMKilled}}',id),'false')
    await changeTheme('2023')
    await click('使用通行密钥登录')
    await page.waitForURL(/#\/admin\/dashboard$/)
    await verify(await token(),200)
    console.log('Recovery, revocation, restart and all three themes passed')
  } catch (error) {
    console.error(page?.url().split('?')[0], error.name)
    throw error
  } finally {
    await browser?.close()
    docker('rm','-fv',id)
  }
}
test().catch(err => {console.error(err.name, err.stack.split('\n').filter(l=>l.includes('test-passkeys.cjs'))); process.exitCode=1})
