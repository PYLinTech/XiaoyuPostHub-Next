import { useSession } from '@/stores/session'

export const DEFAULT_LOCAL_DECRYPT_MAX_BYTES = 300 * 1024 * 1024

function isPositiveFiniteNumber(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value) && value > 0
}

export function currentLocalDecryptMaxBytes(): number {
  const configured = useSession().state.setup?.localDecryptMaxBytes
  return isPositiveFiniteNumber(configured) ? configured : DEFAULT_LOCAL_DECRYPT_MAX_BYTES
}

export function resolvePlanLocalDecryptLimit(
  plan?: { localDecryptMaxBytes?: number } | null,
): number {
  const fromPlan = plan?.localDecryptMaxBytes
  if (isPositiveFiniteNumber(fromPlan)) {
    return fromPlan
  }
  return currentLocalDecryptMaxBytes()
}
