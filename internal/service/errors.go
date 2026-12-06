package service

import (
	"errors"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

var (
	ErrUnauthorized    = errors.New("未登录或凭证无效")
	ErrForbidden       = errors.New("权限不足")
	ErrNotFound        = errors.New("目标不存在")
	ErrConflict        = errors.New("目标已存在或状态冲突")
	ErrBadRequest      = errors.New("请求参数不合法")
	ErrQuotaExceeded   = errors.New("已超出配额限制")
	ErrNoStorage       = errors.New("系统尚未配置可用存储池")
	ErrDisabled        = errors.New("资源或功能已被禁用")
	ErrTooManyRequests = errors.New("请求过于频繁，请稍后重试")
)

// Principal 描述当前 HTTP 请求的身份上下文。
type Principal struct {
	IsGuest   bool
	User      store.User
	Group     store.UserGroup
	Quotas    map[string]int64
	APIKeyID  string
	Scopes    string
	Workspace string
	IP        string
	UserAgent string
}

func (p Principal) HasPerm(bit perm.Bit) bool {
	return perm.Has(p.Group.Permissions, bit)
}

func (p Principal) ActorType() store.ActorType {
	if p.IsGuest {
		return store.ActorGuest
	}
	return store.ActorUser
}

func (p Principal) ActorID() string {
	if p.IsGuest {
		return "guest:" + p.IP
	}
	return formatInt64(p.User.ID)
}
