import { chromium } from 'playwright'

const BASE = 'http://127.0.0.1:8777'
const browser = await chromium.launch()
const page = await browser.newContext({ viewport: { width: 1440, height: 900 } }).then((c) => c.newPage())

await page.goto(BASE + '/login', { waitUntil: 'networkidle' })
await page.fill('input[autocomplete="username"]', 'admin')
await page.fill('input[type="password"]', 'devpassword')
await page.click('button[type="submit"]')
await page.waitForTimeout(1500)

await page.goto(BASE + '/settings', { waitUntil: 'networkidle' })
await page.waitForTimeout(800)

const res = await page.evaluate(() => {
  const card = document.querySelector('.card')
  if (!card) return { error: 'карточка не найдена' }
  const body = card.querySelector(':scope > div')
  const header = card.querySelector(':scope > header')
  const cs = (el) => {
    if (!el) return null
    const s = getComputedStyle(el)
    const r = el.getBoundingClientRect()
    return {
      cls: String(el.className),
      padding: `${s.paddingTop} ${s.paddingRight} ${s.paddingBottom} ${s.paddingLeft}`,
      rect: `x=${Math.round(r.x)} w=${Math.round(r.width)}`,
      display: s.display,
    }
  }
  // проверим, применяется ли произвольная утилита к тестовому элементу
  const probe = document.createElement('div')
  probe.className = 'p-4 mt-2 text-sm'
  document.body.appendChild(probe)
  const ps = getComputedStyle(probe)
  const probeInfo = { padding: ps.padding, marginTop: ps.marginTop, fontSize: ps.fontSize }
  probe.remove()

  const label = card.querySelector('.label')
  const field = card.querySelector('.field')

  return {
    card: cs(card),
    header: cs(header),
    body: cs(body),
    label: label ? cs(label) : null,
    field: field ? cs(field) : null,
    probe: probeInfo,
    spacingVar: getComputedStyle(document.documentElement).getPropertyValue('--spacing'),
    sheets: [...document.styleSheets].map((s) => s.href || 'inline').slice(0, 5),
  }
})

console.log(JSON.stringify(res, null, 2))
await browser.close()
