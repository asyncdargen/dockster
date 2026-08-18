import { chromium } from 'playwright'
import fs from 'node:fs'

const BASE = 'http://127.0.0.1:8777'
const OUT = '/tmp/shots'
fs.rmSync(OUT, { recursive: true, force: true })
fs.mkdirSync(OUT, { recursive: true })

const width = Number(process.env.W || 1440)
const height = Number(process.env.H || 900)

const browser = await chromium.launch()
const ctx = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: 1 })
const page = await ctx.newPage()

const problems = []
page.on('console', (m) => {
  if (m.type() === 'error') problems.push(`CONSOLE: ${m.text()}`)
})
page.on('pageerror', (e) => problems.push(`PAGEERROR: ${e.message}`))

async function shot(name, path, action) {
  await page.goto(BASE + path, { waitUntil: 'networkidle' }).catch(() => {})
  if (action) await action().catch((e) => problems.push(`ACTION ${name}: ${e.message}`))
  await page.waitForTimeout(700)
  await page.screenshot({ path: `${OUT}/${name}.png`, fullPage: true })

  // Ищем горизонтальное переполнение — типовая причина «едет вёрстка»
  const overflow = await page.evaluate(() => {
    const docW = document.documentElement.clientWidth
    const bad = []
    for (const el of document.querySelectorAll('*')) {
      const r = el.getBoundingClientRect()
      if (r.width === 0 || r.height === 0) continue
      if (r.right > docW + 2 || r.left < -2) {
        bad.push({
          tag: el.tagName.toLowerCase(),
          cls: (el.className && String(el.className).slice(0, 90)) || '',
          left: Math.round(r.left),
          right: Math.round(r.right),
          w: Math.round(r.width),
        })
      }
    }
    return {
      scrollW: document.documentElement.scrollWidth,
      clientW: docW,
      bad: bad.slice(0, 12),
    }
  })
  if (overflow.scrollW > overflow.clientW + 2) {
    problems.push(
      `OVERFLOW ${name}: scrollWidth=${overflow.scrollW} > clientWidth=${overflow.clientW}\n` +
        overflow.bad.map((b) => `    <${b.tag} class="${b.cls}"> left=${b.left} right=${b.right} w=${b.w}`).join('\n')
    )
  }
}

// Вход
await page.goto(BASE + '/login', { waitUntil: 'networkidle' })
await page.screenshot({ path: `${OUT}/00-login.png`, fullPage: true })
await page.fill('input[autocomplete="username"]', 'admin')
await page.fill('input[type="password"]', 'devpassword')
await page.click('button[type="submit"]')
await page.waitForTimeout(1500)

await shot('01-dashboard', '/')
await shot('02-spaces', '/spaces')
await shot('03-space-detail', '/spaces/1')
await shot('04-space-env', '/spaces/1', async () => {
  await page.getByText('Переменные', { exact: false }).first().click()
})
await shot('05-space-networks', '/spaces/1', async () => {
  await page.getByText('Сети', { exact: false }).first().click()
})
await shot('06-stack-overview', '/stacks/1')
await shot('07-stack-compose', '/stacks/1', async () => {
  await page.getByText('Compose', { exact: false }).first().click()
  await page.waitForTimeout(1200)
})
await shot('08-stack-services', '/stacks/1', async () => {
  await page.getByText('Редактор', { exact: false }).first().click()
  await page.waitForTimeout(900)
})
await shot('09-stack-env', '/stacks/1', async () => {
  await page.getByText('Переменные', { exact: false }).first().click()
})
await shot('10-stack-containers', '/stacks/1', async () => {
  await page.getByText('Контейнеры', { exact: false }).first().click()
})
await shot('11-stack-history', '/stacks/1', async () => {
  await page.getByText('История', { exact: false }).first().click()
})
await shot('12-networks', '/networks')
await shot('13-images', '/images')
await shot('14-cloudflare', '/cloudflare')
await shot('15-settings', '/settings')

console.log(problems.length ? problems.join('\n\n') : 'проблем не обнаружено')
await browser.close()
