// Раскрытие ссылок в значениях переменных — то же, что делает бэкенд перед деплоем
// (internal/core/envexpand.go). Здесь оно нужно предпросмотру: пользователь должен
// видеть, во что превратится `${DATABASE_HOST}:${DATABASE_PORT}`, не сохраняя стек.

import type { EnvVar } from '@/api/types'

const MAX_PASSES = 10

/** Есть ли в значении хоть одна подстановка — по этому признаку строка получает предпросмотр. */
export function hasRef(value: string): boolean {
  return /\$\{?[A-Za-z_]/.test(value.replace(/\$\$/g, ''))
}

/** Включённые переменные слоями: пространство, затем стек — последний слой сильнее. */
export function envScope(...layers: (EnvVar[] | null | undefined)[]): Record<string, string> {
  const out: Record<string, string> = {}
  for (const layer of layers ?? []) {
    for (const v of layer ?? []) {
      if (!v.key || v.enabled === false) continue
      out[v.key] = v.value
    }
  }
  return out
}

export function expandValue(value: string, env: Record<string, string>, self = ''): string {
  let out = value
  for (let pass = 0; pass < MAX_PASSES; pass++) {
    const next = onePass(out, env, self)
    if (next === out) break
    out = next
  }
  return out
}

function onePass(value: string, env: Record<string, string>, self: string): string {
  let out = ''
  for (let i = 0; i < value.length; i++) {
    const c = value[i]
    if (c !== '$') {
      out += c
      continue
    }
    if (value[i + 1] === '$') {
      out += '$$'
      i++
      continue
    }
    const ref = parseRef(value, i)
    if (!ref) {
      out += c
      continue
    }
    const val = env[ref.name]
    if (ref.name === self) out += value.slice(i, ref.end)
    else if (val) out += val
    else if (ref.hasDefault) out += ref.def
    else if (val === '') out += ''
    else out += value.slice(i, ref.end)
    i = ref.end - 1
  }
  return out
}

interface Ref {
  name: string
  def: string
  hasDefault: boolean
  end: number
}

function parseRef(s: string, start: number): Ref | null {
  let i = start + 1
  if (i >= s.length) return null

  if (s[i] !== '{') {
    let j = i
    while (j < s.length && isNameChar(s[j])) j++
    if (j === i) return null
    return { name: s.slice(i, j), def: '', hasDefault: false, end: j }
  }

  // Вложенные скобки: `${A:-${B}}` не должно оборваться на первой закрывающей.
  let depth = 1
  let j = i + 1
  for (; j < s.length; j++) {
    if (s[j] === '{') depth++
    else if (s[j] === '}' && --depth === 0) break
  }
  if (j >= s.length) return null

  const body = s.slice(i + 1, j)
  const end = j + 1

  const colonDash = body.indexOf(':-')
  if (colonDash >= 0) {
    return { name: body.slice(0, colonDash), def: body.slice(colonDash + 2), hasDefault: true, end }
  }
  const colonErr = body.indexOf(':?')
  if (colonErr > 0) return { name: body.slice(0, colonErr), def: '', hasDefault: false, end }
  const dash = body.indexOf('-')
  if (dash > 0) {
    return { name: body.slice(0, dash), def: body.slice(dash + 1), hasDefault: true, end }
  }
  if (!/^[A-Za-z0-9_]+$/.test(body)) return null
  return { name: body, def: '', hasDefault: false, end }
}

function isNameChar(c: string): boolean {
  return /[A-Za-z0-9_]/.test(c)
}
