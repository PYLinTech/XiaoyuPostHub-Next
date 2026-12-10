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
