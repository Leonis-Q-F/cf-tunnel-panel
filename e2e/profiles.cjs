const assert = require('node:assert/strict')
const { test } = require('node:test')
const { join } = require('node:path')
const { chromium } = require('playwright')

const desktop = { width: 1440, height: 900 }
const mobile = { width: 390, height: 844 }
const profiles = '**/api/v1/cloudflare/profiles'
const button = (root, name) => root.getByRole('button', { name, exact: true })
const text = (root, value) => root.getByText(value, { exact: true })
const credential = (page, name) => page.locator('.item').filter({ has: text(page, name) })
const fail = (route) => route.abort('failed')

async function pauseRequest(page, pattern) {
  const gate = Promise.withResolvers()
  await page.route(
    pattern,
    async (route) => {
      await gate.promise
      await fail(route)
    },
    { times: 1 },
  )
  return gate.resolve
}

async function save(page, name, token, create) {
  const dialog = page.getByRole('dialog')
  if (create) {
    await button(page, '添加凭据').click()
    await dialog.locator('[name=name]').fill(name)
    await dialog.locator('[name=account]').fill((name === '主账号' ? '1' : '2').repeat(32))
    await dialog.locator('[name=active]').setChecked(name === '主账号')
  } else await button(credential(page, name), '编辑').click()
  await dialog.locator('[name=token]').fill(token)
  await button(dialog, '保存凭据').click()
  await dialog.waitFor({ state: 'hidden' })
}

async function checkAudit(page, action, latest) {
  const rows = page.locator('.timeline li')
  const before = await rows.count()
  await action()
  await page.waitForFunction((n) => document.querySelectorAll('.timeline li').length > n, before)
  assert.equal((await rows.first().locator('summary').innerText()).trim(), latest)
}

async function checkCentered(page) {
  const heading = text(page.locator('main'), '暂无隧道')
  await heading.waitFor()
  const distance = await heading.evaluate((h) => {
    const range = document.createRange()
    range.selectNodeContents(h)
    const title = range.getBoundingClientRect()
    const buttons = h.parentElement.querySelectorAll('button')
    const left = buttons[0].getBoundingClientRect().left
    const right = buttons[1].getBoundingClientRect().right
    return Math.abs((title.left + title.right - left - right) / 2)
  })
  assert.ok(distance < 2)
}

test('凭据、权限验证与隧道工作区', async (t) => {
  const port = Number(process.env.PANEL_E2E_PORT)
  assert.ok(Number.isInteger(port) && port > 1024 && port <= 65535 && port !== 8080)
  const browser = await chromium.launch({ channel: 'chrome' })
  t.after(() => browser.close())
  const context = await browser.newContext({
    baseURL: 'http://127.0.0.1:' + port,
    colorScheme: 'light',
    viewport: desktop,
  })
  context.setDefaultTimeout(8000)
  const errors = []
  context.on('weberror', (event) => errors.push(event.error().message))
  context.on('console', (message) => {
    if (
      ['error', 'warning'].includes(message.type()) &&
      !message.text().startsWith('Failed to load resource:')
    )
      errors.push(message.text())
  })
  const page = await context.newPage()
  const main = page.locator('main')
  const sidebar = page.locator('aside')
  const modal = page.getByRole('dialog')
  const capture = async (name) => {
    const dir = process.env.PANEL_E2E_SCREENSHOTS
    if (!dir) return
    await page.locator('[data-sonner-toast]').first().waitFor({ state: 'detached' })
    await page.screenshot({ path: join(dir, name + '.png'), animations: 'disabled' })
  }
  await page.goto('/')
  await page.locator('[name=username]').fill('qa')
  await page.locator('[name=password]').fill('isolated-qa-only')
  await button(page, '登录').click()
  await text(main, '未配置').waitFor()
  assert.match(await page.title(), /Tunnel Panel/)
  const info = await context.request.get('/api/v1/system/info')
  assert.equal((await info.json()).cloudflare_api_base_url, 'http://fake:8787/client/v4')
  await text(sidebar, '尚未启用 Cloudflare 凭据。').waitFor()
  await capture('no-profile')

  for (const path of ['/', '/settings']) {
    const release = await pauseRequest(page, profiles)
    await page.goto(path)
    await text(main, path === '/' ? '读取中…' : '正在读取凭据…').waitFor()
    const empty = text(main, path === '/' ? '未配置' : '尚未添加管理凭据')
    assert.equal(await empty.count(), 0)
    release()
    await button(main, '重试').waitFor()
    assert.equal(await empty.count(), 0)
    await capture(path === '/' ? 'overview-error' : 'profiles-error')
    await button(main, '重试').click()
    await empty.waitFor()
  }
  await page.locator('.timeline li').first().waitFor()
  await checkAudit(page, () => save(page, '主账号', 'real-write', true), '添加凭据')
  await text(sidebar, 'nas-prod').waitFor()
  await checkAudit(page, () => save(page, '备用账号', 'real-read', true), '添加凭据')
  await credential(page, '备用账号').waitFor()
  const cancelled = page.waitForEvent('requestfailed', (r) => r.url().endsWith('/cloudflare/accounts'))
  await page.route('**/api/v1/cloudflare/accounts', () => {}, { times: 1 })
  await page.reload()
  await text(sidebar, '正在读取账号…').waitFor()
  await page.locator('.timeline li').first().waitFor()
  await page.route(profiles, fail, { times: 1 })
  await checkAudit(page, () => save(page, '备用账号', 'real-read', false), '管理凭据')
  await button(main, '重试').waitFor()
  await cancelled
  await capture('reload-error')
  await button(main, '重试').click()
  await text(sidebar, 'nas-prod').waitFor()
  await page.evaluate(() => window.scrollTo(0, 0))
  await capture('recovered')

  const other = await context.newPage()
  await other.goto('/settings')
  const activate = async (name) => {
    await button(credential(other, name), '启用').click()
    await text(credential(other, name), '使用中').waitFor()
  }
  const verify = (name) => button(credential(page, name), '验证权限').click()
  const close = async () => {
    await modal.locator('[data-slot=dialog-close]').waitFor()
    await page.keyboard.press('Escape')
    await modal.waitFor({ state: 'hidden' })
  }
  for (const [digit, tunnel] of [
    ['2', 'other'],
    ['1', 'nas-prod'],
  ]) {
    const account = digit.repeat(32)
    await button(credential(other, '主账号'), '编辑').click()
    await other.locator('[name=account]').fill(account)
    await button(other, '保存凭据').click()
    await text(other.locator('aside'), tunnel).waitFor()
    assert.ok(!(await credential(page, '主账号').innerText()).includes(account))
    await verify('主账号')
    await text(modal, '使用中').waitFor()
    await credential(page, '主账号').getByText(account, { exact: false }).waitFor()
    await text(sidebar, tunnel).waitFor()
    await close()
  }
  await activate('备用账号')
  await checkAudit(page, () => verify('备用账号'), '验证凭据')
  await text(modal, '使用中').waitFor()
  await text(sidebar, 'other').waitFor()
  await close()
  await activate('主账号')
  await verify('备用账号')
  await text(modal, '未启用').waitFor()
  await text(sidebar, 'nas-prod').waitFor()
  await checkAudit(page, () => button(modal, '启用此凭据').click(), '管理凭据')
  await text(sidebar, 'other').waitFor()
  await button(credential(page, '主账号'), '启用').click()
  await text(sidebar, 'nas-prod').waitFor()
  await button(credential(page, '备用账号'), '删除').click()
  await checkAudit(page, () => button(modal, '确认删除').click(), '管理凭据')
  await credential(page, '备用账号').waitFor({ state: 'detached' })

  for (const theme of ['light', 'dark']) {
    if (theme === 'dark') await button(page, '切换深色模式').click()
    await verify('主账号')
    await text(modal, '可读写').first().waitFor()
    assert.equal(await modal.locator('.permission').count(), 4)
    for (const [size, viewport] of Object.entries({ desktop, mobile })) {
      await page.setViewportSize(viewport)
      await capture('verify-' + theme + '-' + size)
      const columns = await modal
        .locator('.permission')
        .first()
        .evaluate((el) => getComputedStyle(el.parentElement).gridTemplateColumns.split(' ').length)
      assert.equal(columns, size === 'desktop' ? 2 : 1)
    }
    await page.setViewportSize(desktop)
    await close()
  }
  await button(page, '切换浅色模式').click()
  await save(page, '主账号', 'malformed', false)
  await text(sidebar, 'legacy').waitFor()
  await text(sidebar, '隧道管理').click()
  await page.getByLabel('配置来源').selectOption('cloudflare')
  const legacy = main.locator('tr').filter({ hasText: 'legacy' })
  await text(legacy, '远程托管（只读）').waitFor()
  assert.ok(await button(legacy, '删除').isDisabled())
  await capture('legacy-filter')

  await text(sidebar, '凭据与安全设置').click()
  await save(page, '主账号', 'no-tunnels', false)
  await button(sidebar, '重试').waitFor()
  await text(sidebar, '隧道管理').click()
  await main.getByText(/无权读取隧道/).waitFor()
  assert.equal(await text(main, '暂无隧道').count(), 0)
  await capture('tunnel-denied')
  await text(sidebar, '凭据与安全设置').click()
  await save(page, '主账号', 'warp', false)
  await text(sidebar, '暂无隧道').waitFor()
  await text(sidebar, '隧道管理').click()
  await checkCentered(page)
  await capture('empty')
  await page.setViewportSize(mobile)
  await checkCentered(page)
  await capture('empty-mobile')
  assert.equal(await page.locator('vite-error-overlay').count(), 0)
  assert.deepEqual(errors, [])
})
