import { Perm } from '@/api/types'

export const GroupLevel = {
  Guest: 0,
  MinCustom: 1,
  Normal: 100,
  MaxCustom: 999,
  Admin: 1000,
} as const

export const ADMIN_PERM_MASK =
  Perm.AdminFiles |
  Perm.AdminUsers |
  Perm.AdminGroups |
  Perm.AdminAnnouncements |
  Perm.AdminInvites |
  Perm.AdminStorage |
  Perm.AdminSystem |
  Perm.AdminAudit |
  Perm.AdminMail |
  Perm.AdminUnbind

export function isBuiltinGroup(name: string): boolean {
  return name === 'admin' || name === 'normal' || name === 'guest'
}

export function isAdminPermBit(bit: number): boolean {
  return (bit & ADMIN_PERM_MASK) !== 0
}

export function canGrantAdminPerms(actorPerms: number, targetPerms: number): boolean {
  const req = targetPerms & ADMIN_PERM_MASK
  return ((actorPerms & ADMIN_PERM_MASK) & req) === req
}

export interface GroupActorContext {
  id?: number
  groupName?: string
  groupPriority?: number
  permissions: number
}

export function canManageGroup(
  actor: GroupActorContext,
  target: { Name: string; Priority: number; Permissions: number },
): boolean {
  if (actor.groupName === 'admin') {
    return true
  }
  const actorLevel = actor.groupPriority ?? 0
  if (target.Priority >= actorLevel) {
    return false
  }
  return canGrantAdminPerms(actor.permissions, target.Permissions)
}

export function canManageUser(
  actor: GroupActorContext,
  target: { id: number; groupName: string; groupPriority?: number; permissions: number },
): boolean {
  if (actor.groupName === 'admin') {
    return true
  }
  if (actor.id !== undefined && target.id === actor.id) {
    return false
  }
  const actorLevel = actor.groupPriority ?? 0
  const targetLevel = target.groupPriority ?? 0
  if (targetLevel >= actorLevel) {
    return false
  }
  return canGrantAdminPerms(actor.permissions, target.permissions)
}

/**
 * 从用户组列表中挑选最合理的默认用户组标识，优先选择 normal，并避开 guest。
 */
export function pickDefaultGroupName(groups: readonly { Name: string }[]): string {
  if (groups.some((g) => g.Name === 'normal')) {
    return 'normal'
  }
  const nonGuest = groups.find((g) => g.Name !== 'guest')
  return nonGuest?.Name || groups[0]?.Name || 'normal'
}
