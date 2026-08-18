import { ref } from 'vue'
import { api, errorMessage } from '@/api'
import type { StackAction, StackStatus } from '@/api/types'
import { useToastStore } from '@/stores/toasts'
import { useConfirmStore } from '@/stores/confirm'

export const ACTION_LABELS: Record<StackAction, string> = {
  up: 'Запустить',
  down: 'Остановить',
  stop: 'Стоп',
  start: 'Старт',
  restart: 'Перезапустить',
  recreate: 'Пересоздать',
  pull: 'Скачать образы',
  update: 'Обновить',
  rolling: 'Rolling-обновление',
}

/** Полное пояснение к down — в подсказке кнопки, а не в её подписи. */
export const DOWN_HINT = 'Остановит и удалит контейнеры; тома и данные сохранятся'

/**
 * Стек считается поднятым, если хотя бы часть контейнеров жива
 * либо compose оставил их в ошибочном состоянии — в обоих случаях нужен down.
 */
export function isStackUp(status: StackStatus): boolean {
  return status === 'running' || status === 'partial' || status === 'error'
}

/** Опасные действия требуют подтверждения. */
const CONFIRMS: Partial<
  Record<StackAction, { title: string; text: string; confirmLabel: string }>
> = {
  down: {
    title: 'Остановить стек?',
    text: 'Контейнеры стека будут остановлены и удалены. Тома и данные сохранятся.',
    confirmLabel: 'Остановить',
  },
  recreate: {
    title: 'Пересоздать стек?',
    text: 'Контейнеры будут пересозданы с нуля.',
    confirmLabel: 'Пересоздать',
  },
}

/**
 * Запуск действий над стеком с открытием панели живого лога деплоя.
 */
export function useStackActions() {
  const toasts = useToastStore()
  const confirm = useConfirmStore()
  const deploymentId = ref<number | null>(null)
  const busy = ref<StackAction | null>(null)

  async function run(
    stackId: number,
    action: StackAction,
    services?: string[],
  ): Promise<number | null> {
    const ask = CONFIRMS[action]
    if (ask) {
      const res = await confirm.ask({
        title: ask.title,
        text: ask.text,
        danger: true,
        confirmLabel: ask.confirmLabel,
      })
      if (!res.ok) return null
    }

    busy.value = action
    try {
      const res = await api.stacks.action(stackId, action, services)
      deploymentId.value = res.deployment_id
      return res.deployment_id
    } catch (e) {
      toasts.error(`Не удалось выполнить «${ACTION_LABELS[action]}»`, errorMessage(e))
      return null
    } finally {
      busy.value = null
    }
  }

  /** Rolling-обновление одного сервиса. */
  async function rollingService(stackId: number, service: string): Promise<number | null> {
    busy.value = 'rolling'
    try {
      const res = await api.stacks.rollingService(stackId, service)
      deploymentId.value = res.deployment_id
      return res.deployment_id
    } catch (e) {
      toasts.error(`Rolling для ${service} не запущен`, errorMessage(e))
      return null
    } finally {
      busy.value = null
    }
  }

  function closePanel(): void {
    deploymentId.value = null
  }

  return { deploymentId, busy, run, rollingService, closePanel }
}
