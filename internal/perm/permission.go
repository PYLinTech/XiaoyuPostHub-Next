// Package perm 定义权限位与预设用户组。
//
// 权限用整数位掩码而不是逗号串：判定是位运算，可以直接塞进会话令牌，也少一层
// 字符串解析。位掩码约束在 63 位内，动态权限留在 user_groups.permission_ext。
package perm

// Bit 是一个权限位。
type Bit int64

// 权限位定义。新增权限只能追加，不得改动既有位，否则存量组的语义会漂移。
const (
	// Upload 允许上传（占用存储配额）。
	Upload Bit = 1 << iota
	// Download 允许下载。
	Download
	// Preview 允许在线预览。
	Preview
	// Share 允许创建分享。
	Share
	// Pickup 允许创建取件码。
	Pickup
	// ManageOwnNodes 允许增删改自己的文件与目录。
	ManageOwnNodes
	// BypassQuota 不受配额限制。
	BypassQuota
	// AdminFiles 允许拉黑/回收文件。
	AdminFiles
	// AdminUsers 允许管理账号。
	AdminUsers
	// AdminGroups 允许管理用户组与配额。
	AdminGroups
	// AdminAnnouncements 允许管理公告与消息。
	AdminAnnouncements
	// AdminInvites 允许管理邀请码。
	AdminInvites
	// AdminStorage 允许管理存储后端与迁移。
	AdminStorage
	// AdminSystem 允许修改系统配置。
	AdminSystem
	// AdminAudit 允许查看审计与流量记录。
	AdminAudit
	// MailAccess 允许访问邮件功能（持有邮箱地址、收件箱、阅读邮件）。
	MailAccess
	// AdminMail 允许后台管理收件域名与全局收件视图。
	AdminMail
	// AdminUnbind 允许审核邮箱地址解绑申请。
	//
	// 独立于 AdminMail：域名配置是日常设置，解绑审核是逐条表态的动作。一个
	// 能改域名的管理员未必该有权删掉别人已注册的地址——那会让外部发信人
	// 立刻收到退信，而误删的代价不由管理员承担。
	AdminUnbind
	// DirectLink 允许创建直链。
	//
	// 与 Share 并列但独立成位：直链的出口是服务端中转解密，流量从服务器出去，
	// 代价与暴露面都高于「浏览器本地解密」的分享。它是追加位而不是插在
	// Share 旁边——改动既有位会让存量组的语义漂移。
	DirectLink
	// API 允许用 API Key 调用用户侧接口。
	//
	// 与登录会话并列但独立成位：会话凭据由本人登录换取，而 API Key 一旦泄露
	// 可被长期复用，因此需要单独授予、单独回收。预设的 normal 组不含此位，
	// 管理员必须显式打开。
	API
)

// AdminAll 是全部后台管理中心权限位的并集。
//
// 后台管理权限与普通业务能力（上传/下载/直链/API/邮箱/免配额等）严格分离：
// - 系统管理员组（admin）始终锁定持有全部 AdminAll，防止误操作自锁；业务能力可按需开关。
// - 访客组（guest）禁止持有任何 AdminAll。
// - 非顶层委托管理员编辑下级组时，业务能力不限制，仅 AdminAll 不可超出自身已有管理权限。
const AdminAll Bit = AdminFiles | AdminUsers | AdminGroups | AdminAnnouncements |
	AdminInvites | AdminStorage | AdminSystem | AdminAudit | AdminMail | AdminUnbind

// All 是全部已定义权限的并集。
const All Bit = Upload | Download | Preview | Share | Pickup | ManageOwnNodes |
	BypassQuota | AdminAll | MailAccess | DirectLink | API

// Has 判断掩码中是否包含指定权限。
func Has(mask int64, bit Bit) bool {
	return mask&int64(bit) != 0
}

// Of 把若干权限位合成掩码。
func Of(bits ...Bit) int64 {
	var mask int64
	for _, b := range bits {
		mask |= int64(b)
	}
	return mask
}

// AdminBits 提取掩码中的后台管理权限部分。
func AdminBits(mask int64) int64 {
	return mask & int64(AdminAll)
}

// CanGrantAdminPerms 判断操作者是否可以授予或管理包含 targetMask 中后台管理权限的目标。
// 普通业务能力权限不参与此校验。
func CanGrantAdminPerms(actorMask, targetMask int64) bool {
	req := AdminBits(targetMask)
	return (AdminBits(actorMask) & req) == req
}

// 预设组的名称（也是 user_groups 主键）。这三个组不可删除、不可改名。
const (
	// GroupGuest 是访客组。访客没有账号，"属于访客组"由"无有效会话"隐式推出。
	GroupGuest = "guest"
	// GroupNormal 是默认注册用户组。
	GroupNormal = "normal"
	// GroupAdmin 是管理员组。
	GroupAdmin = "admin"
)

// 用户组级别边界（复用 user_groups.priority，数值越大级别越高）。
const (
	// LevelGuest 访客组固定级别（最低）。
	LevelGuest = 0
	// LevelMinCustom 普通组与自定义组的最低允许级别。
	LevelMinCustom = 1
	// LevelNormal 默认普通用户组级别。
	LevelNormal = 100
	// LevelMaxCustom 普通组与自定义组的最高允许级别（严格低于 admin）。
	LevelMaxCustom = 999
	// LevelAdmin 系统管理员组固定级别（唯一最高）。
	LevelAdmin = 1000
)

// IsBuiltinGroup 判断给定组名是否为不可删除、不可改名的系统预设用户组。
func IsBuiltinGroup(name string) bool {
	switch name {
	case GroupGuest, GroupNormal, GroupAdmin:
		return true
	default:
		return false
	}
}

// BuiltinGroup 描述一个预设组的初始配置。
type BuiltinGroup struct {
	Name        string
	DisplayName string
	Permissions int64
	Priority    int
}

// BuiltinGroups 返回预设组及其默认权限。
//
// Permissions 只是初始值：预设组不可删除、不可改名；其中 admin 锁定最高级别与全部后台管理权限，
// guest 锁定最低级别且禁止授予后台管理权限。
func BuiltinGroups() []BuiltinGroup {
	return []BuiltinGroup{
		{
			Name:        GroupGuest,
			DisplayName: "访客",
			Permissions: Of(Download, Preview),
			Priority:    LevelGuest,
		},
		{
			Name:        GroupNormal,
			DisplayName: "普通用户",
			Permissions: Of(Upload, Download, Preview, Share, Pickup, DirectLink, ManageOwnNodes, MailAccess),
			Priority:    LevelNormal,
		},
		{
			Name:        GroupAdmin,
			DisplayName: "管理员",
			Permissions: int64(All),
			Priority:    LevelAdmin,
		},
	}
}
