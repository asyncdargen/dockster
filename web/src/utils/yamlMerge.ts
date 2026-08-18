// Обратная запись модели в исходный YAML.
//
// Наивный `stringify(model)` теряет комментарии и порядок ключей: файл, который
// пользователь писал руками, после первой же правки в конструкторе выглядел бы
// чужим. Поэтому исходный документ разбирается с сохранением комментариев, а
// модель вливается в него точечно — переписываются только те узлы, значение
// которых действительно изменилось.

import { isMap, isScalar, isSeq, parseDocument, stringify } from 'yaml'
import type { Document, Node, Pair, YAMLMap, YAMLSeq } from 'yaml'

/** Значение модели → сравнимое представление: в модели встречаются готовые Scalar. */
function toPlain(v: unknown): unknown {
  if (isScalar(v)) return v.value
  if (Array.isArray(v)) return v.map(toPlain)
  if (v && typeof v === 'object') {
    const src = v as { toJSON?: () => unknown }
    if (typeof src.toJSON === 'function') return toPlain(src.toJSON())
    const out: Record<string, unknown> = {}
    for (const [k, val] of Object.entries(v as Record<string, unknown>)) out[k] = toPlain(val)
    return out
  }
  return v
}

function same(a: unknown, b: unknown): boolean {
  return JSON.stringify(toPlain(a)) === JSON.stringify(toPlain(b))
}

function isPlainObject(v: unknown): v is Record<string, unknown> {
  return !!v && typeof v === 'object' && !Array.isArray(v) && !isScalar(v)
}

function keyOf(p: Pair): string | null {
  const k = p.key
  if (isScalar(k)) return String(k.value)
  if (typeof k === 'string') return k
  return null
}

/** Комментарии живут на узле; при замене значения переносим их на новое. */
function carryComments(from: unknown, to: unknown): void {
  const src = from as Node | undefined
  const dst = to as Node | undefined
  if (!src || !dst || typeof dst !== 'object') return
  if (src.commentBefore && !dst.commentBefore) dst.commentBefore = src.commentBefore
  if (src.comment && !dst.comment) dst.comment = src.comment
}

function makeNode(doc: Document, v: unknown): unknown {
  // Готовый узел (например, порт в двойных кавычках) отдаём как есть.
  if (isScalar(v) || isMap(v) || isSeq(v)) return v
  return doc.createNode(v)
}

/**
 * Элементы списка сопоставляются по значению: правка одного порта не должна
 * стирать комментарии у соседних.
 */
function mergeSeq(doc: Document, node: YAMLSeq, target: unknown[]): void {
  if (same(node.items, target)) return

  const comments = new Map<string, Node>()
  for (const item of node.items) {
    const n = item as Node
    if (!n || typeof n !== 'object') continue
    if (!n.commentBefore && !n.comment) continue
    comments.set(JSON.stringify(toPlain(item)), n)
  }

  node.items = target.map((v) => {
    const created = makeNode(doc, v)
    const old = comments.get(JSON.stringify(toPlain(v)))
    if (old) carryComments(old, created)
    return created
  }) as YAMLSeq['items']
}

function mergeMap(doc: Document, node: YAMLMap, target: Record<string, unknown>): void {
  const wanted = new Set(Object.keys(target))
  // Ключи, которых в модели больше нет: пара уходит вместе со своими комментариями.
  node.items = node.items.filter((p) => {
    const k = keyOf(p)
    return k !== null && wanted.has(k)
  })

  for (const [k, v] of Object.entries(target)) {
    if (v === undefined) continue
    const pair = node.items.find((p) => keyOf(p) === k)
    if (!pair) {
      node.items.push(doc.createPair(k, makeNode(doc, v)))
      continue
    }
    const cur = pair.value
    if (isMap(cur) && isPlainObject(v)) {
      mergeMap(doc, cur, v)
      continue
    }
    if (isSeq(cur) && Array.isArray(v)) {
      mergeSeq(doc, cur, v)
      continue
    }
    if (same(cur, v)) continue
    const created = makeNode(doc, v)
    carryComments(cur, created)
    pair.value = created as Pair['value']
  }
}

/**
 * Вливает модель в исходный текст. Если исходника нет или он не разобрался,
 * документ генерируется с нуля — терять при этом нечего.
 */
export function mergeYaml(source: string, target: Record<string, unknown>): string {
  const hasContent = Object.keys(target).some((k) => target[k] !== undefined)
  if (!source.trim()) return hasContent ? stringify(target, { lineWidth: 0 }) : ''

  const doc = parseDocument(source)
  if (doc.errors.length || !isMap(doc.contents)) {
    return hasContent ? stringify(target, { lineWidth: 0 }) : ''
  }

  mergeMap(doc, doc.contents, target)
  if (!doc.contents.items.length) return ''
  return doc.toString({ lineWidth: 0 })
}
