export type SystemMode = 'both' | 'files_only'
export type DeliveryPolicy = 'proxy_preferred' | 'direct_preferred' | 'proxy_decrypt_only'

export interface ApiErrorShape {
  code?: string
  message: string
  detail?: string
}

export interface ApiEnvelope<T> {
  ok?: boolean
  data?: T
  error?: ApiErrorShape
}

export interface ObjectProviderInfo {
  id: string
  name: string
  description: string
}

export interface SetupStatus {
  needsSetup: boolean
  siteName: string
  systemMode: SystemMode
  mailEnabled: boolean
  registerMode: string
  guestDownload: boolean
  guestPreview: boolean
  directLinkEnabled: boolean
  apiEnabled: boolean
  localDecryptMaxBytes: number
  storageConfigured: boolean
  storageCount: number
  encryptionConfigured?: boolean
  objectProviders: ObjectProviderInfo[]
}

export interface PublicUserView {
  id: number
  account: string
  displayName: string
  groupName: string
  groupDisplayName: string
  groupPriority?: number
  permissions: number
  permissionExt?: string
  defaultStorageId?: string
  quotas?: Record<string, number | null>
  storageUsed: number
  mailStorageUsed: number
  status: number
  createdAt: number
  lastLoginAt: number
}

export interface AuthSessionResult {
  token: string
  expiresAt: number
  user: PublicUserView
  keyId?: number
  encryptionKey?: string
  encryptionGenerated?: boolean
}

export interface ProfileResult {
  isGuest: boolean
  user?: PublicUserView
  permissions?: number
  quotas?: Record<string, number | null>
  storageUsed?: number
  storageLimit?: number
  actorKey?: string
}

export interface SetupInitRequest {
  token: string
  account: string
  password: string
  displayName?: string
  siteName: string
  systemMode: SystemMode
  encryptionKey?: string
}

export interface StoragePoolCreateRequest {
  name: string
  driver: 'local' | 'object'
  status: 'active' | 'readonly' | 'disabled'
  isDefault: boolean
  priority: number
  quotaBytes: number | null
  maxFileBytes: number | null
  uploadChunkBytes: number
  uploadConcurrency: number
  downloadConcurrency: number
  deliveryPolicy: DeliveryPolicy
  verify?: boolean
  local?: {
    rootDir: string
    atomicWrite: boolean
    reserveFreeBytes: number
  }
  object?: {
    provider: string
    accessKeyId: string
    accessKeySecret: string
    bucket: string
    region: string
    prefix: string
    endpointInternal: string
    endpointPublic: string
    serverFetchMode: 'internal' | 'public'
    directDownloadEnabled: boolean
    presignTtlSeconds: number
  }
}

export interface SharePublicMeta {
  id: string
  sharerName: string
  kind: 'file' | 'folder'
  name: string
  accessMode: 'public' | 'password' | 'login' | 'restricted'
  requiresAuth: boolean
  markdownBody?: string
  maxDownloads: number | null
  expiresAt: number | null
  views: number
  downloads: number
}

export type ShareNodeItem = UserNode

export interface PickupCodeInfo {
  code: string
  shareId: string
  maxUses: number
  usedCount: number
  expiresAt: number
  disabled: boolean
  createdBy: number
  createdAt: number
}

export interface PickupResolveResult {
  meta: SharePublicMeta
  nodes: ShareNodeItem[]
  pickup?: PickupCodeInfo
}

export interface DeliveryEncryptionMeta {
  chunkLog2: number
  plainSize: number
  cipherSize: number
  noncePrefix: number
  checksum: string
  keyEnvelope: string
}

export interface DeliveryPlan {
  purpose: 'download' | 'preview'
  fileName: string
  mimeType: string
  checksum: string
  mode: 'direct' | 'proxy' | 'proxy_decrypt'
  contentForm: 'ciphertext' | 'plaintext'
  url?: string
  streamUrl?: string
  encryption?: DeliveryEncryptionMeta
  ticketId: string
  expiresAt: number
  plainSize: number
  reservedBytes: number
  localDecryptMaxBytes?: number
  settleUrl?: string
}

export const Perm = {
  Upload: 1 << 0,
  Download: 1 << 1,
  Preview: 1 << 2,
  Share: 1 << 3,
  Pickup: 1 << 4,
  ManageOwnNodes: 1 << 5,
  BypassQuota: 1 << 6,
  AdminFiles: 1 << 7,
  AdminUsers: 1 << 8,
  AdminGroups: 1 << 9,
  AdminAnnouncements: 1 << 10,
  AdminInvites: 1 << 11,
  AdminStorage: 1 << 12,
  AdminSystem: 1 << 13,
  AdminAudit: 1 << 14,
  MailAccess: 1 << 15,
  AdminMail: 1 << 16,
  AdminUnbind: 1 << 17,
  DirectLink: 1 << 18,
  API: 1 << 19,
} as const

export interface UserNode {
  userId: number
  path: string
  nodeType: 0 | 1
  checksum?: string
  name: string
  parentPath: string
  size: number
  mtime: number
  createdAt: number
}

export interface FileObjectMeta {
  checksum: string
  storageId: string
  sizePlain: number
  sizeWire: number
  status: number
}

export interface NodeStatResult {
  node: UserNode
  file?: FileObjectMeta
}

export interface InitUploadResponse {
  dedup: boolean
  node?: UserNode
  sessionId?: string
  chunkSize?: number
  chunkTotal?: number
  received?: number[]
  expiresAt?: number
  concurrency?: number
}

export interface MailAddress {
  address: string
  localPart: string
  domain: string
  userId: number
  status: string
  createdAt: number
  updatedAt: number
}

export interface MailUnbindRequest {
  id: number
  address: string
  userId: number
  status: string
  reason: string
  note: string
  reviewedBy: number
  createdAt: number
  reviewedAt: number
}

export interface MailMessage {
  id: string
  messageId: string
  fromName: string
  fromAddress: string
  subject: string
  snippet: string
  sentAt: number
  createdAt: number
  threadRoot: string
  inReplyTo: string
  sizePlain: number
  attachmentCount: number
  spfResult: string
  dkimResult?: string
  dmarcResult?: string
  tlsUsed?: boolean
  remoteIp?: string
}

export interface MailInboundLog {
  id: number
  connId: string
  remoteIp: string
  helo: string
  tlsUsed: boolean
  mailFrom: string
  recipients: string
  stage: string
  code: number
  outcome: string
  spfResult: string
  dkimResult: string
  dmarcResult: string
  messageId: string
  detail: string
  sizeBytes: number
  durationMs: number
  createdAt: number
}

export interface MailRecipient {
  id: number
  messageId: string
  kind: string
  name: string
  address: string
  seq: number
}

export interface MailPart {
  id: number
  messageId: string
  seq: number
  kind: string
  fileName: string
  contentType: string
  contentId: string
  sizePlain: number
  fileChecksum: string
}

export interface MailboxItem {
  id: number
  messageId: string
  userId: number
  role: string
  isRead: boolean
  isStarred: boolean
  status: string
  chargedBytes: number
  archivedAt: number
  purgeAt: number
  createdAt: number
  message: MailMessage
}

export interface MailListResult {
  items: MailboxItem[] | null
  total: number
}

export interface MailDetailView {
  mailbox: MailboxItem
  recipients: MailRecipient[] | null
  parts: MailPart[] | null
  htmlBody?: string
  textBody?: string
}

export type ShareAccessMode = 'public' | 'password' | 'login' | 'restricted'

export interface ShareItem {
  id: string
  ownerId: number
  rootPath: string
  kind: 'file' | 'folder'
  name: string
  accessMode: ShareAccessMode
  hasPassword: boolean
  sharerName: string
  customMarkdown: string
  expiresAt: number
  maxViews: number
  views: number
  maxDeliveries: number
  deliveries: number
  disabled: boolean
  createdAt: number
  updatedAt: number
}

export interface ShareAccessLog {
  id: number
  shareId: string
  action: string
  actorType: string
  actorId: string
  ip: string
  userAgent: string
  targetPath: string
  bytes: number
  createdAt: number
}

export interface ShareOpenResult {
  meta: SharePublicMeta
  nodes: ShareNodeItem[] | null
}

export interface CreateShareRequest {
  path: string
  accessMode: ShareAccessMode
  password?: string
  customMarkdown?: string
  maxViews: number
  maxDeliveries: number
  expiresAt: number
}

export interface DirectLinkItem {
  id: string
  ownerId: number
  checksum: string
  sourcePath: string
  sourceName: string
  mimeType: string
  size: number
  expiresAt: number
  maxHits: number
  maxBytesPerIpDaily: number
  hits: number
  bytesServed: number
  bytesServedMonth: number
  disabled: boolean
  createdAt: number
  updatedAt: number
  targetAvailable: boolean
}

export interface DirectLinkQuotaSummary {
  bypass: boolean
  monthlyUsed: number
  monthlyLimit: number | null
  totalBytesServed: number
  monthPeriod: string
}

export interface CreateDirectLinkRequest {
  path: string
  maxHits: number
  maxBytesPerIpDaily?: number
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
  purgedAt: number
}

export interface APIKeyRecord {
  id: string
  userId: number
  name: string
  keyPrefix: string
  scopes: string
  workspace: string
  lastUsedAt: number
  expiresAt: number | null
  createdAt: number
}

export interface CreateAPIKeyRequest {
  name: string
  scopes: string[]
  workspace: string
  ttlSec: number | null
}

export interface UpdateAPIKeyRequest {
  name?: string
  scopes?: string[]
}

export interface CreateAPIKeyResult {
  key: string
  record: APIKeyRecord
}

export interface StorageUsageStat {
  objectCount: number
  usedBytes: number
}

export interface OverviewRuntime {
  startedAt: number
  dbBytes: number
  walBytes: number
  siteMode: string
  registerMode: string
  directLinkEnabled: boolean
  apiEnabled: boolean
  mailReceiveEnabled: boolean
  guestDownload: boolean
  guestPreview: boolean
}

export interface OverviewStats {
  users: number
  activeUsers: number
  disabledUsers: number
  newUsers7d: number
  activeUsers7d: number
  files: number
  disabledFiles: number
  plainBytes: number
  wireBytes: number
  archiveBatches: number
  archiveBytes: number
  shares: number
  activeShares: number
  directLinks: number
  activeDirectLinks: number
  mailMessages: number
  mail7d: number
  pendingUnbindRequests: number
  activeInvites: number
  storageUsed: Record<string, StorageUsageStat>
  runtime?: OverviewRuntime
}

export interface LocalStorageConfig {
  rootDir: string
  atomicWrite: boolean
  reserveFreeBytes?: number
}

export interface ObjectStorageConfig {
  provider: string
  accessKeyId: string
  accessKeySecret: string
  bucket: string
  region: string
  prefix?: string
  endpointInternal?: string
  endpointPublic?: string
  serverFetchMode: 'internal' | 'public'
  directDownloadEnabled: boolean
  presignTtlSeconds?: number
}

export interface StoragePoolView {
  id: string
  name: string
  driver: 'local' | 'object'
  status: 'active' | 'readonly' | 'disabled'
  isDefault: boolean
  priority: number
  quotaBytes: number | null
  maxFileBytes: number | null
  uploadChunkBytes: number
  uploadConcurrency: number
  downloadConcurrency: number
  deliveryPolicy: DeliveryPolicy
  local?: LocalStorageConfig
  object?: ObjectStorageConfig
  hasAccessKeyId: boolean
  hasAccessKeySecret: boolean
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

export interface GroupWithQuotas {
  Name: string
  DisplayName: string
  Permissions: number
  PermissionExt: string
  Priority: number
  DefaultStorageID: string
  CreatedAt?: number
  UpdatedAt?: number
  quotas: Record<string, number | null>
}

export interface AdminFileRecord {
  Checksum: string
  StorageID: string
  ObjectKey: string
  SizePlain: number
  SizeWire: number
  Status: number
  DisableReason: string
  DisabledBy: number
  DisabledAt: number
  RefCount: number
  ArchivePurgeAt: number
  CreatedBy: number
  CreatedAt: number
  UpdatedAt: number
}

export interface InviteCode {
  id: number
  code: string
  groupName: string
  maxUses: number | null
  usedCount: number
  status: number
  note: string
  createdBy: number
  expiresAt: number | null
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
  createdBy: number
  expiresAt: number | null
  createdAt: number
  updatedAt: number
  targetUserIds?: number[]
  isRead: boolean
}

export interface MailDomain {
  domain: string
  createdAt: number
}

export interface GroupMailDomain {
  groupName: string
  domain: string
  receiveEnabled: boolean
  createdAt: number
  updatedAt: number
}

export interface TrafficDaily {
  day: string
  actorType: string
  bytes: number
  requests: number
}

export interface TrafficLog {
  id: number
  actorType: string
  actorId: string
  ownerUserId: number
  purpose: string
  mode: string
  fileChecksum: string
  bytes: number
  ip: string
  createdAt: number
}

export interface AuditLog {
  id: number
  actorId: number
  actorName: string
  action: string
  target: string
  detail: string
  ip: string
  createdAt: number
}

export interface DBStats {
  path: string
  sizeBytes: number
  walBytes: number
  shmBytes: number
  pageSize: number
  pageCount: number
}

export interface CryptoKeySummary {
  id: number
  fingerprint: string
  fileCount: number
  uploadTaskCount: number
}

export interface CryptoKeyringView {
  ready: boolean
  keyCount: number
  totalEncryptedFiles: number
  keys: CryptoKeySummary[]
}

export interface AdminConfigureCryptoKeyRequest {
  mode: 'generate' | 'custom'
  encryptionKey?: string
}

export interface AdminConfigureCryptoKeyResult {
  keyId: number
  fingerprint: string
  generated: boolean
  encryptionKey?: string
  keyring: CryptoKeyringView
}

export interface UploadCacheJobItem {
  checksum: string
  storageId: string
  objectKey: string
  sizeWire: number
  state: 'pending' | 'syncing' | 'failed'
  attempts: number
  nextRetryAt: number
  lastError: string
  createdAt: number
  updatedAt: number
}

export interface UploadCacheSyncQueueStats {
  pending: number
  syncing: number
  failed: number
  pendingBytes: number
  recentJobs: UploadCacheJobItem[]
}

export interface UploadCacheStatusView {
  enabled: boolean
  dir: string
  maxBytes: number
  healthy: boolean
  healthNote?: string
  diskFreeBytes: number | null
  stagingBytes: number
  pendingSyncBytes: number
  usedBytes: number
  queue: UploadCacheSyncQueueStats
}

export interface UploadCacheConfigRequest {
  enabled: boolean
  dir: string
  maxBytes: number
}

export interface SystemTrashedMail {
  id: string
  messageId: string
  fromName: string
  fromAddress: string
  recipients: string
  subject: string
  snippet: string
  sentAt: number
  sizePlain: number
  attachmentCount: number
  systemDeletedAt: number
  systemPurgeAt: number
}

export type CloudDownloadState =
  | 'queued'
  | 'downloading'
  | 'saving'
  | 'done'
  | 'failed'
  | 'canceled'

export type CloudDownloadConflictAction = 'rename' | 'overwrite' | 'skip'

export type CloudDownloadNode = UserNode

export interface CloudDownloadTask {
  id: string
  url: string
  finalUrl: string
  parentPath: string
  fileName: string
  requestedFileName: string
  conflictAction: CloudDownloadConflictAction
  state: CloudDownloadState
  downloadedBytes: number
  totalBytes: number
  contentType: string
  errorCode: string
  error: string
  attempts: number
  resultPath: string
  checksum: string
  createdAt: number
  startedAt: number
  finishedAt: number
  updatedAt: number
  node?: CloudDownloadNode
}

export interface CreateCloudDownloadRequest {
  url: string
  parentPath?: string
  fileName?: string
  conflictAction?: CloudDownloadConflictAction
}

export interface CloudDownloadListResult {
  items: CloudDownloadTask[]
  total: number
}

export interface CloudDownloadTaskResult {
  task: CloudDownloadTask
}
