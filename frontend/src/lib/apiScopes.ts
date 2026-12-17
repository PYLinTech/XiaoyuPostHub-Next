export interface ApiKeyScopeMeta {
  code: string
  shortLabel: string
  label: string
}

export interface ApiKeyScopeGroup {
  id: string
  title: string
  cols: 2 | 3
  items: readonly ApiKeyScopeMeta[]
}

export const API_KEY_SCOPES: readonly ApiKeyScopeMeta[] = [
  { code: 'fs:read', shortLabel: '文件读取', label: '读取文件与目录' },
  { code: 'fs:write', shortLabel: '文件写入', label: '上传、移动、删除与云下载' },
  { code: 'delivery:plan', shortLabel: '下载预览', label: '签发下载与预览' },
  { code: 'share:write', shortLabel: '分享管理', label: '创建与管理分享' },
  { code: 'direct_link:write', shortLabel: '直链管理', label: '创建与管理直链' },
  { code: 'mail:read', shortLabel: '邮件读取', label: '读取邮件与附件' },
  { code: 'mail:write', shortLabel: '邮件管理', label: '管理邮箱与消息' },
]

const SCOPE_META_MAP = new Map<string, ApiKeyScopeMeta>(
  API_KEY_SCOPES.map((item) => [item.code, item]),
)

function requireScopeMeta(code: string): ApiKeyScopeMeta {
  const item = SCOPE_META_MAP.get(code)
  if (!item) {
    throw new Error(`Unknown API key scope: ${code}`)
  }
  return item
}

export const API_KEY_SCOPE_GROUPS: readonly ApiKeyScopeGroup[] = [
  {
    id: 'storage',
    title: '文件存储',
    cols: 2,
    items: [requireScopeMeta('fs:read'), requireScopeMeta('fs:write')],
  },
  {
    id: 'distribution',
    title: '分发与共享',
    cols: 3,
    items: [
      requireScopeMeta('delivery:plan'),
      requireScopeMeta('share:write'),
      requireScopeMeta('direct_link:write'),
    ],
  },
  {
    id: 'mail',
    title: '邮箱服务',
    cols: 2,
    items: [requireScopeMeta('mail:read'), requireScopeMeta('mail:write')],
  },
]

export function parseApiKeyScopes(scopesCsv: string): string[] {
  if (!scopesCsv.trim()) return []
  return scopesCsv
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean)
}

export function formatApiKeyScope(code: string): string {
  const clean = code.trim()
  return SCOPE_META_MAP.get(clean)?.shortLabel ?? clean
}

export function formatApiKeyScopeDesc(code: string): string {
  const clean = code.trim()
  return SCOPE_META_MAP.get(clean)?.label ?? clean
}
