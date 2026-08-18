// Проверка раскрытия составных переменных: предпросмотр в редакторе обязан
// совпадать с тем, что сделает бэкенд (internal/core/envexpand.go).
import { expandValue, envScope, hasRef } from '../.cache/envExpand.mjs'

let failed = 0
const check = (label, got, want) => {
  const g = JSON.stringify(got)
  const w = JSON.stringify(want)
  if (g !== w) {
    failed++
    console.log(`FAIL  ${label}\n        получено:  ${g}\n        ожидалось: ${w}`)
  } else {
    console.log(`ok    ${label}`)
  }
}

const space = [
  { key: 'DATABASE_HOST', value: 'postgres-db', secret: false, enabled: true },
  { key: 'DATABASE_PORT', value: '5432', secret: false, enabled: true },
  { key: 'OFF', value: 'нельзя-использовать', secret: false, enabled: false },
]
const env = envScope(space)

check('выключенная переменная в область видимости не попадает', env.OFF, undefined)
check(
  'склейка',
  expandValue('postgres://${DATABASE_HOST}:${DATABASE_PORT}/shop', env),
  'postgres://postgres-db:5432/shop',
)
check('короткая форма', expandValue('$DATABASE_HOST/path', env), 'postgres-db/path')
check('умолчание', expandValue('${MISSING:-8080}', env), '8080')
check('неизвестная остаётся как есть', expandValue('${MISSING}', env), '${MISSING}')
check('выключенная не подставляется', expandValue('${OFF}', env), '${OFF}')
check('экранированный доллар', expandValue('$$HOME', env), '$$HOME')
check('одинокий доллар', expandValue('цена 100$', env), 'цена 100$')
check('ссылка на себя не разворачивается', expandValue('${SELF}/x', { SELF: 'a' }, 'SELF'), '${SELF}/x')
check('вложенное умолчание', expandValue('${A:-${DATABASE_PORT}}', env), '5432')

check('hasRef: обычное значение', hasRef('просто строка'), false)
check('hasRef: составное', hasRef('${A}'), true)
check('hasRef: короткая форма', hasRef('$A/b'), true)
check('hasRef: экранированный доллар не считается', hasRef('$$A'), false)

console.log(failed === 0 ? '\nВСЁ ЗЕЛЁНОЕ' : `\nПРОВАЛОВ: ${failed}`)
process.exit(failed === 0 ? 0 : 1)
