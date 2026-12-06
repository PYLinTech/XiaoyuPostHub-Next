export const Perm = {
  Upload: 1n << 0n,
  Download: 1n << 1n,
  Preview: 1n << 2n,
  Share: 1n << 3n,
  Pickup: 1n << 4n,
  ManageOwnNodes: 1n << 5n,
  BypassQuota: 1n << 6n,
  AdminFiles: 1n << 7n,
  AdminUsers: 1n << 8n,
  AdminGroups: 1n << 9n,
  AdminAnnouncements: 1n << 10n,
  AdminInvites: 1n << 11n,
  AdminStorage: 1n << 12n,
  AdminSystem: 1n << 13n,
  AdminAudit: 1n << 14n,
  MailAccess: 1n << 15n,
  AdminMail: 1n << 16n,
  AdminUnbind: 1n << 17n,
  DirectLink: 1n << 18n,
  API: 1n << 19n,
} as const

export const PermLabels: Array<{ key: string; bit: bigint; label: string }> = [
  { key: 'upload', bit: Perm.Upload, label: '上传文件' },
  { key: 'download', bit: Perm.Download, label: '下载文件' },
  { key: 'preview', bit: Perm.Preview, label: '在线预览' },
  { key: 'share', bit: Perm.Share, label: '创建分享' },
  { key: 'pickup', bit: Perm.Pickup, label: '生成取件码' },
  { key: 'manageNodes', bit: Perm.ManageOwnNodes, label: '目录管理' },
  { key: 'directLink', bit: Perm.DirectLink, label: '直链分发' },
  { key: 'mailAccess', bit: Perm.MailAccess, label: '使用邮箱' },
  { key: 'api', bit: Perm.API, label: 'API Key 访问' },
  { key: 'bypassQuota', bit: Perm.BypassQuota, label: '免配额限制' },
  { key: 'adminStorage', bit: Perm.AdminStorage, label: '管理存储池' },
  { key: 'adminFiles', bit: Perm.AdminFiles, label: '管理文件池' },
  { key: 'adminUsers', bit: Perm.AdminUsers, label: '管理用户' },
  { key: 'adminGroups', bit: Perm.AdminGroups, label: '管理用户组' },
  { key: 'adminMail', bit: Perm.AdminMail, label: '管理域名邮箱' },
  { key: 'adminUnbind', bit: Perm.AdminUnbind, label: '审核解绑申请' },
  { key: 'adminInvites', bit: Perm.AdminInvites, label: '管理邀请码' },
  { key: 'adminAnnouncements', bit: Perm.AdminAnnouncements, label: '管理公告' },
  { key: 'adminAudit', bit: Perm.AdminAudit, label: '审计日志' },
  { key: 'adminSystem', bit: Perm.AdminSystem, label: '系统与数据库' },
]

export function hasPermMask(mask: number, bit: bigint): boolean {
  return (BigInt(mask || 0) & bit) !== 0n
}

export interface SetupStatus {
  needsSetup: boolean
  siteName: string
  systemMode: 'both' | 'files_only'
  mailEnabled: boolean
  registerMode: 'invite' | 'open' | 'closed'
  guestDownload: boolean
  guestPreview: boolean
  directLinkEnabled: boolean
  apiEnabled: boolean
  storageConfigured: boolean
  storageCount: number
}

export interface PublicUser {
  id: number
  account: string
  displayName: string
  groupName: string
  permissions: number
  permissionExt: string
  defaultStorageId?: string
  quotas: Record<string, number>
  storageUsed: number
  mailStorageUsed: number
  status: number
  createdAt: number
  lastLoginAt: number
}

export interface AuthSessionResult {
  token: string
  expiresAt: number
  user: PublicUser
}

export type StorageDriver = 'local' | 'cos'
export type StorageStatus = 'active' | 'readonly' | 'disabled'
export type DeliveryPolicy = 'direct_preferred' | 'proxy_preferred' | 'proxy_decrypt_only'
export type DeliveryMode = 'direct' | 'proxy' | 'proxy_decrypt'

export interface LocalStorageConfig {
  rootDir: string
  atomicWrite: boolean
  reserveFreeBytes?: number
}

export interface COSStorageConfig {
  secretId: string
  secretKey: string
  bucket: string
  region: string
  prefix?: string
  endpointInternal?: string
  endpointPublic?: string
  serverFetchMode: 'internal' | 'public'
  directDownloadEnabled: boolean
  presignTtlSeconds?: number
}

export interface StorageBackendConfig {
  id?: string
  name: string
  driver: StorageDriver
  status: StorageStatus
  isDefault: boolean
  priority: number
  quotaBytes: number
  maxFileBytes: number
  uploadChunkBytes: number
  uploadConcurrency: number
  downloadConcurrency: number
  deliveryPolicy: DeliveryPolicy
  local?: LocalStorageConfig
  cos?: COSStorageConfig
}

export interface StoragePoolView extends StorageBackendConfig {
  id: string
  hasCosSecretId: boolean
  hasCosSecretKey: boolean
  objectCount: number
  usedBytes: number
  createdAt: number
  updatedAt: number
}

export interface StorageProbeResult {
  ok: boolean
  latencyMs: number
  presignOk: boolean
  presignNote?: string
  detail?: Record<string, unknown>
}

export interface UserNode {
  userId: number
  path: string
  nodeType: 0 | 1 // 0=file, 1=folder
  checksum?: string
  name: string
  parentPath: string
  size: number
  mtime: number
  createdAt: number
}

export interface UploadTask {
  id: string
  storageId: string
  checksum: string
  sizePlain: number
  sizeWire: number
  chunkSize: number
  chunkTotal: number
  targetParentPath: string
  targetName: string
  state: string
}

export interface InitUploadResponse {
  deduplicated: boolean
  node?: UserNode
  task?: UploadTask
  storageId?: string
  chunkSize?: number
  chunkTotal?: number
  concurrency?: number
}

export interface DeliveryPlan {
  ticketId: string
  mode: DeliveryMode
  storageId: string
  fileName: string
  mimeType: string
  sizePlain: number
  sizeWire: number
  chunkSize: number
  directUrl?: string
  streamUrl?: string
  settleUrl: string
  keyEnvelope?: string
  expiresAt: number
}

export interface ArchiveBatch {
  id: string
  userId: number
  userAccount: string
  rootName: string
  rootPath: string
  nodeType: 0 | 1
  sizeTotal: number
  deletedAt: number
  state: number
  purgeAt: number
}

export interface Share {
  id: string
  userId: number
  sharerName: string
  kind: 'file' | 'folder'
  rootPath: string
  name: string
  accessMode: 'public' | 'password' | 'login' | 'restricted'
  markdownBody: string
  maxViews: number
  views: number
  maxDownloads: number
  downloads: number
  status: number
  expiresAt: number
  createdAt: number
}

export interface SharePublicMeta {
  id: string
  sharerName: string
  kind: 'file' | 'folder'
  name: string
  accessMode: string
  requiresAuth: boolean
  markdownBody?: string
  expiresAt: number
  views: number
  downloads: number
}

export interface PickupCode {
  code: string
  shareId: string
  maxUses: number
  uses: number
  expiresAt: number
  createdAt: number
}

export interface DirectLink {
  id: string
  token: string
  userId: number
  logicalPath: string
  fileChecksum: string
  fileName: string
  mimeType: string
  maxDownloads: number
  downloads: number
  bytesServed: number
  enabled: boolean
  expiresAt: number
  createdAt: number
}

export interface MailAddress {
  address: string
  localPart: string
  domain: string
  userId: number
  status: 'active' | 'frozen'
  createdAt: number
}

export interface MailUnbindRequest {
  id: number
  address: string
  userId: number
  status: 'pending' | 'approved' | 'rejected'
  reason: string
  note: string
  createdAt: number
  reviewedAt: number
}

export interface MailboxItem {
  id: number
  messageId: string
  userId: number
  isRead: boolean
  isStarred: boolean
  status: 'normal' | 'archived' | 'released'
  chargedBytes: number
  createdAt: number
  message: {
    id: string
    messageId: string
    fromName: string
    fromAddress: string
    subject: string
    snippet: string
    sentAt: number
    sizePlain: number
    attachmentCount: number
    spfResult: string
  }
}

export interface MailRecipient {
  id: number
  kind: 'to' | 'cc'
  name: string
  address: string
}

export interface MailPart {
  id: number
  seq: number
  kind: 'body' | 'attachment' | 'inline'
  fileName: string
  contentType: string
  contentId: string
  sizePlain: number
  fileChecksum: string
}

export interface MailDetailView {
  mailbox: MailboxItem
  recipients: MailRecipient[]
  parts: MailPart[]
  htmlBody?: string
  textBody?: string
}

export interface APIKeyRecord {
  id: string
  name: string
  keyPrefix: string
  scopes: string
  workspace: string
  lastUsedAt: number
  expiresAt: number
  createdAt: number
}

export interface Announcement {
  id: number
  kind: 'ticker' | 'announcement' | 'message'
  audience: 'all' | 'users'
  title: string
  body: string
  pinned: boolean
  status: number
  expiresAt: number
  createdAt: number
  isRead: boolean
}

export interface GroupWithQuotas {
  Name: string
  DisplayName: string
  Permissions: number
  PermissionExt: string
  Priority: number
  DefaultStorageID: string
  quotas: Record<string, number>
}

export interface AdminFileRecord {
  Checksum: string
  StorageID: string
  ObjectKey: string
  SizePlain: number
  SizeWire: number
  Status: number
  DisableReason: string
  RefCount: number
  CreatedAt: number
}
