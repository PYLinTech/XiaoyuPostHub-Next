package store

import "errors"

var (
	ErrNotFound         = errors.New("store: 记录不存在")
	ErrConflict         = errors.New("store: 记录冲突或已存在")
	ErrForbidden        = errors.New("store: 无权访问目标资源")
	ErrQuotaExceeded    = errors.New("store: 超出配额上限")
	ErrStorageInUse     = errors.New("store: 存储池下仍有未清理对象，禁止删除")
	ErrStorageImmutable = errors.New("store: 存储池下已有对象，禁止修改底层存储标识或驱动类型")
)
