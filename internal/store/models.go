package store

import (
	"database/sql"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
)

// Int64Ptr 返回 int64 指针（nil 表示显式"不限制 / 永不过期"）。
func Int64Ptr(v int64) *int64 { return &v }

func nullInt64Arg(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullIntArg(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func fromNullInt64(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

func fromNullInt(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}

type FileStatus int

const (
	FileUploading FileStatus = 0
	FileNormal    FileStatus = 1
	FileDisabled  FileStatus = 2
	FileArchive   FileStatus = 3
	FilePurged    FileStatus = 4
)

type FileSyncState int

const (
	FileSyncSynced FileSyncState = 0
	FileSyncCached FileSyncState = 1
)

type NodeType int

const (
	NodeFile   NodeType = 0
	NodeFolder NodeType = 1
)

type UserStatus int

const (
	UserDisabled UserStatus = 0
	UserEnabled  UserStatus = 1
)

type ActorType string

const (
	ActorUser  ActorType = "user"
	ActorGuest ActorType = "guest"
)

type Purpose string

const (
	PurposeDownload Purpose = "download"
	PurposePreview  Purpose = "preview"
)

type DeliveryMode string

const (
	DeliveryDirect       DeliveryMode = "direct"
	DeliveryProxy        DeliveryMode = "proxy"
	DeliveryProxyDecrypt DeliveryMode = "proxy_decrypt"
)

type ArchiveState int

const (
	ArchiveStaged  ArchiveState = 1
	ArchiveDeleted ArchiveState = 2
)

// StorageBackendRecord 表示持久化在 storage_backends 表中的存储池行。
type StorageBackendRecord struct {
	ID                  string                 `json:"id"`
	Name                string                 `json:"name"`
	Driver              storage.Driver         `json:"driver"`
	Status              storage.Status         `json:"status"`
	IsDefault           bool                   `json:"isDefault"`
	Priority            int                    `json:"priority"`
	QuotaBytes          *int64                 `json:"quotaBytes"`
	MaxFileBytes        *int64                 `json:"maxFileBytes"`
	UploadChunkBytes    int64                  `json:"uploadChunkBytes"`
	UploadConcurrency   int                    `json:"uploadConcurrency"`
	DownloadConcurrency int                    `json:"downloadConcurrency"`
	DeliveryPolicy      storage.DeliveryPolicy `json:"deliveryPolicy"`
	ConfigEncJSON       string                 `json:"-"`
	CreatedAt           int64                  `json:"createdAt"`
	UpdatedAt           int64                  `json:"updatedAt"`
}

type File struct {
	Checksum       string
	StorageID      string
	ObjectKey      string
	SizePlain      int64
	SizeWire       int64
	EncAlgo        string
	EncChunkLog2   int
	EncNoncePrefix int64  `json:"-"`
	EncSalt        []byte `json:"-"`
	DEKEnvelope    []byte `json:"-"`
	KEKKeyID       int64
	Status         FileStatus
	SyncState      FileSyncState
	DisableReason  string
	DisabledBy     int64
	DisabledAt     int64
	RefCount       int64
	ArchivePurgeAt int64
	CreatedBy      int64
	CreatedAt      int64
	UpdatedAt      int64
}

type UserGroup struct {
	Name             string
	DisplayName      string
	Permissions      int64
	PermissionExt    string
	Priority         int
	DefaultStorageID string
	CreatedAt        int64
	UpdatedAt        int64
}

type User struct {
	ID           int64
	Account      string
	DisplayName  string
	PasswordHash string `json:"-"`
	GroupName    string
	Status       UserStatus
	CreatedAt    int64
	UpdatedAt    int64
	LastLoginAt  int64
}
