const AUDIT_ACTION_LABELS: Record<string, string> = {
  'system.setup': '系统初始化',
  'user.register': '用户注册',
  'admin.user.create': '创建用户',
  'admin.user.update': '编辑用户',
  'admin.group.upsert': '保存用户组',
  'admin.group.delete': '删除用户组',
  'admin.file.purge': '彻底删除文件',
  'admin.file.purge_all': '清空系统回收站',
  'admin.mail.purge': '彻底删除邮件',
  'admin.mail.purge_all': '清空系统邮件回收站',
  'admin.crypto.key.add': '新增文件密钥',
  'admin.crypto.key.replace': '轮换文件密钥',
  'admin.crypto.key.delete': '删除文件密钥',
  'storage.create': '新建存储池',
  'storage.update': '更新存储池',
  'storage.set_default': '设为默认存储池',
  'storage.delete': '删除存储池',
}

const TRAFFIC_ACTOR_LABELS: Record<string, string> = {
  user: '登录用户',
  share: '公开分享',
  direct: '直链下载',
  pickup: '取件码',
  guest: '匿名访客',
}

export const TRAFFIC_CHANNEL_COLORS: Record<string, string> = {
  user: '#4c7ef3',
  share: '#2eb886',
  direct: '#e59934',
  pickup: '#8b6ce8',
  guest: '#7e8a9a',
}

const DELIVERY_MODE_LABELS: Record<string, string> = {
  direct: '直出下载',
  proxy: '代理传输',
  proxy_decrypt: '服务端解密',
}

const DELIVERY_PURPOSE_LABELS: Record<string, string> = {
  download: '下载',
  preview: '在线预览',
}

export function formatAuditAction(action: string): string {
  const clean = action.trim()
  return AUDIT_ACTION_LABELS[clean] ?? (clean || '系统操作')
}

export function formatTrafficActor(actorType: string): string {
  const clean = actorType.trim()
  return TRAFFIC_ACTOR_LABELS[clean] ?? (clean || '其他渠道')
}

export function formatDeliveryMode(mode: string): string {
  const clean = mode.trim()
  return DELIVERY_MODE_LABELS[clean] ?? (clean || '默认模式')
}

export function formatDeliveryPurpose(purpose: string): string {
  const clean = purpose.trim()
  return DELIVERY_PURPOSE_LABELS[clean] ?? (clean || '访问')
}
