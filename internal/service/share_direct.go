package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/vpath"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/xph"
)

type CreateShareRequest struct {
	RootPath     string `json:"rootPath"`
	AccessMode   string `json:"accessMode"`
	Password     string `json:"password"`
	MarkdownBody string `json:"markdownBody"`
	MaxViews     *int64 `json:"maxViews"`
	MaxDownloads *int64 `json:"maxDownloads"`
	ExpiresInSec *int64 `json:"expiresInSec"`
}

type SharePublicMeta struct {
	ID           string `json:"id"`
	SharerName   string `json:"sharerName"`
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	AccessMode   string `json:"accessMode"`
	RequiresAuth bool   `json:"requiresAuth"`
	MarkdownBody string `json:"markdownBody,omitempty"`
	MaxDownloads *int64 `json:"maxDownloads"`
	ExpiresAt    *int64 `json:"expiresAt"`
	Views        int64  `json:"views"`
	Downloads    int64  `json:"downloads"`
}

func (s *Service) CreateShare(ctx context.Context, p Principal, req CreateShareRequest) (store.Share, error) {
	if p.IsGuest {
		return store.Share{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.Share); err != nil {
		return store.Share{}, err
	}
	if err := p.requireScope(auth.ScopeShareWrite); err != nil {
		return store.Share{}, err
	}
	kind, norm, name, err := s.resolveShareRootNode(ctx, p, req.RootPath)
	if err != nil {
		return store.Share{}, err
	}
	mode := req.AccessMode
	if mode == "" {
		mode = "public"
	}
	if mode != "public" && mode != "password" && mode != "login" && mode != "restricted" {
		return store.Share{}, fmt.Errorf("%w: 不支持的分享访问模式", ErrBadRequest)
	}
	var passHash string
	if mode == "password" {
		if len(req.Password) < 4 {
			return store.Share{}, fmt.Errorf("%w: 密码分享至少需 4 位密码", ErrBadRequest)
		}
		passHash, err = auth.HashSharePassword(req.Password)
		if err != nil {
			return store.Share{}, fmt.Errorf("%w: %v", ErrBadRequest, err)
		}
	}
	if req.MaxViews != nil && *req.MaxViews <= 0 {
		return store.Share{}, fmt.Errorf("%w: maxViews 必须大于 0（不限制请留空）", ErrBadRequest)
	}
	if req.MaxDownloads != nil && *req.MaxDownloads <= 0 {
		return store.Share{}, fmt.Errorf("%w: maxDownloads 必须大于 0（不限制请留空）", ErrBadRequest)
	}
	if req.ExpiresInSec != nil && *req.ExpiresInSec <= 0 {
		return store.Share{}, fmt.Errorf("%w: expiresInSec 必须大于 0（永不过期请留空）", ErrBadRequest)
	}
	rt := s.Settings.Runtime(ctx)
	if rt.Share.MarkdownMaxChars > 0 && len([]rune(req.MarkdownBody)) > rt.Share.MarkdownMaxChars {
		return store.Share{}, fmt.Errorf("%w: 分享说明超出字符上限", ErrBadRequest)
	}
	var exp *int64
	if req.ExpiresInSec != nil {
		exp = store.Int64Ptr(time.Now().Unix() + *req.ExpiresInSec)
	}
	sharerName := p.User.DisplayName
	if sharerName == "" {
		sharerName = p.User.Account
	}
	return s.DB.CreateShare(ctx, store.Share{
		UserID: p.User.ID, SharerName: sharerName, Kind: kind, RootPath: norm, Name: name,
		AccessMode: mode, PasswordHash: passHash, MarkdownBody: req.MarkdownBody,
		MaxViews: req.MaxViews, MaxDownloads: req.MaxDownloads, Status: 1, ExpiresAt: exp,
	})
}

func (s *Service) resolveShareRootNode(ctx context.Context, p Principal, rawPath string) (kind, normPath, name string, err error) {
	norm, err := p.resolveWorkspacePath(rawPath)
	if err != nil {
		return "", "", "", err
	}
	node, err := s.DB.GetNode(ctx, p.User.ID, norm)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "", "", "", ErrNotFound
		}
		return "", "", "", err
	}
	kind = "file"
	if node.NodeType == store.NodeFolder {
		kind = "folder"
	}
	return kind, norm, node.Name, nil
}

func (s *Service) ListShares(ctx context.Context, p Principal) ([]store.Share, error) {
	if p.IsGuest {
		return nil, ErrUnauthorized
	}
	if err := p.requirePerm(perm.Share); err != nil {
		return nil, err
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return nil, err
	}
	items, err := s.DB.ListSharesByUser(ctx, p.User.ID)
	if err != nil {
		return nil, err
	}
	if p.hasScopedWorkspace() {
		filtered := make([]store.Share, 0, len(items))
		for _, it := range items {
			if vpath.IsAncestor(p.Workspace, it.RootPath) {
				filtered = append(filtered, it)
			}
		}
		return filtered, nil
	}
	return items, nil
}

func (s *Service) GetOwnedShare(ctx context.Context, p Principal, id string) (store.Share, error) {
	if p.IsGuest {
		return store.Share{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.Share); err != nil {
		return store.Share{}, err
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return store.Share{}, err
	}
	sh, err := s.DB.GetShare(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.Share{}, ErrNotFound
		}
		return store.Share{}, err
	}
	isAdminOverride := p.APIKeyID == "" && p.HasPerm(perm.AdminFiles)
	if sh.UserID != p.User.ID && !isAdminOverride {
		return store.Share{}, ErrForbidden
	}
	if sh.UserID == p.User.ID {
		if err := p.allowsAbsolutePath(sh.RootPath); err != nil {
			return store.Share{}, err
		}
	}
	return sh, nil
}

type UpdateShareInput struct {
	RootPath        *string
	AccessMode      *string
	Password        *string
	MarkdownBody    *string
	MaxViews        *int64
	ClearMaxViews   bool
	MaxDownloads    *int64
	ClearMaxDown    bool
	Status          *int
	ExpiresInSec    *int64
	ClearExpiration bool
	ExpectUpdatedAt int64
}

func (s *Service) UpdateShare(ctx context.Context, p Principal, id string, in UpdateShareInput) (store.Share, error) {
	if p.IsGuest {
		return store.Share{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.Share); err != nil {
		return store.Share{}, err
	}
	if err := p.requireScope(auth.ScopeShareWrite); err != nil {
		return store.Share{}, err
	}
	sh, err := s.DB.GetShare(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.Share{}, ErrNotFound
		}
		return store.Share{}, err
	}
	if sh.UserID != p.User.ID {
		return store.Share{}, ErrForbidden
	}
	if err := p.allowsAbsolutePath(sh.RootPath); err != nil {
		return store.Share{}, err
	}
	if in.ExpectUpdatedAt > 0 && sh.UpdatedAt != in.ExpectUpdatedAt {
		return store.Share{}, ErrConflict
	}
	if in.RootPath != nil {
		kind, normPath, name, err := s.resolveShareRootNode(ctx, p, *in.RootPath)
		if err != nil {
			return store.Share{}, err
		}
		sh.Kind = kind
		sh.RootPath = normPath
		sh.Name = name
	}
	if in.AccessMode != nil {
		m := *in.AccessMode
		if m != "public" && m != "password" && m != "login" && m != "restricted" {
			return store.Share{}, fmt.Errorf("%w: 不支持的分享访问模式", ErrBadRequest)
		}
		sh.AccessMode = m
		if m != "password" {
			sh.PasswordHash = ""
		}
	}
	if in.Password != nil && *in.Password != "" {
		hash, err := auth.HashSharePassword(*in.Password)
		if err != nil {
			return store.Share{}, fmt.Errorf("%w: %v", ErrBadRequest, err)
		}
		sh.PasswordHash = hash
	}
	if sh.AccessMode != "password" {
		sh.PasswordHash = ""
	}
	if sh.AccessMode == "password" && sh.PasswordHash == "" {
		return store.Share{}, fmt.Errorf("%w: 密码分享需设置不少于 4 位的访问密码", ErrBadRequest)
	}
	if in.MarkdownBody != nil {
		rt := s.Settings.Runtime(ctx)
		if rt.Share.MarkdownMaxChars > 0 && len([]rune(*in.MarkdownBody)) > rt.Share.MarkdownMaxChars {
			return store.Share{}, fmt.Errorf("%w: 分享说明超出字符上限", ErrBadRequest)
		}
		sh.MarkdownBody = *in.MarkdownBody
	}
	if in.ClearMaxViews {
		sh.MaxViews = nil
	} else if in.MaxViews != nil {
		if *in.MaxViews <= 0 {
			return store.Share{}, fmt.Errorf("%w: maxViews 必须大于 0（不限制请留空）", ErrBadRequest)
		}
		sh.MaxViews = in.MaxViews
	}
	if in.ClearMaxDown {
		sh.MaxDownloads = nil
	} else if in.MaxDownloads != nil {
		if *in.MaxDownloads <= 0 {
			return store.Share{}, fmt.Errorf("%w: maxDownloads 必须大于 0（不限制请留空）", ErrBadRequest)
		}
		sh.MaxDownloads = in.MaxDownloads
	}
	if in.Status != nil {
		if *in.Status != 0 && *in.Status != 1 {
			return store.Share{}, fmt.Errorf("%w: 非法分享状态", ErrBadRequest)
		}
		sh.Status = *in.Status
	}
	if in.ClearExpiration {
		sh.ExpiresAt = nil
	} else if in.ExpiresInSec != nil {
		if *in.ExpiresInSec <= 0 {
			return store.Share{}, fmt.Errorf("%w: expiresInSec 必须大于 0（永不过期请留空）", ErrBadRequest)
		}
		sh.ExpiresAt = store.Int64Ptr(time.Now().Unix() + *in.ExpiresInSec)
	}
	if err := s.DB.UpdateShare(ctx, sh); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.Share{}, ErrNotFound
		}
		return store.Share{}, err
	}
	return sh, nil
}

func (s *Service) DeleteShare(ctx context.Context, p Principal, id string) error {
	if p.IsGuest {
		return ErrUnauthorized
	}
	if err := p.requirePerm(perm.Share); err != nil {
		return err
	}
	if err := p.requireScope(auth.ScopeShareWrite); err != nil {
		return err
	}
	sh, err := s.DB.GetShare(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if sh.UserID != p.User.ID {
		return ErrForbidden
	}
	if err := p.allowsAbsolutePath(sh.RootPath); err != nil {
		return err
	}
	return s.DB.DeleteShare(ctx, p.User.ID, id)
}

func (s *Service) ListShareAccesses(ctx context.Context, p Principal, id string, limit int) ([]store.ShareAccess, error) {
	if _, err := s.GetOwnedShare(ctx, p, id); err != nil {
		return nil, err
	}
	return s.DB.ListShareAccesses(ctx, id, limit)
}

func (s *Service) ListPickupCodesByShare(ctx context.Context, p Principal, shareID string) ([]store.PickupCode, error) {
	if _, err := s.GetOwnedShare(ctx, p, shareID); err != nil {
		return nil, err
	}
	return s.DB.ListPickupCodesByShare(ctx, shareID)
}

func (s *Service) DeletePickupCode(ctx context.Context, p Principal, code string) error {
	if p.IsGuest {
		return ErrUnauthorized
	}
	if err := p.requirePerm(perm.Pickup); err != nil {
		return err
	}
	if err := p.requireScope(auth.ScopeShareWrite); err != nil {
		return err
	}
	pc, err := s.DB.GetPickupCode(ctx, strings.TrimSpace(code))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if pc.UserID != p.User.ID {
		return ErrNotFound
	}
	if sh, serr := s.DB.GetShare(ctx, pc.ShareID); serr == nil {
		if err := p.allowsAbsolutePath(sh.RootPath); err != nil {
			return err
		}
	}
	err = s.DB.DeletePickupCode(ctx, p.User.ID, pc.Code)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

type DirectLinkQuotaSummary struct {
	Bypass           bool   `json:"bypass"`
	MonthlyUsed      int64  `json:"monthlyUsed"`
	MonthlyLimit     *int64 `json:"monthlyLimit"`
	TotalBytesServed int64  `json:"totalBytesServed"`
	MonthPeriod      string `json:"monthPeriod"`
}

func directLinkIPKey(ip string) string {
	raw := strings.TrimSpace(ip)
	if addr := ipAddrOrInvalid(raw); addr.IsValid() {
		return addr.Unmap().String()
	}
	if raw == "" {
		return "unknown"
	}
	return raw
}

func (s *Service) GetDirectLinkQuotaSummary(ctx context.Context, p Principal, items []store.DirectLink) (DirectLinkQuotaSummary, error) {
	if p.IsGuest {
		return DirectLinkQuotaSummary{}, ErrUnauthorized
	}
	monthPeriod := time.Now().UTC().Format("2006-01")
	used, err := s.DB.GetQuotaUsage(ctx, store.ActorUser, formatInt64(p.User.ID), "direct_traffic_monthly", monthPeriod)
	if err != nil {
		return DirectLinkQuotaSummary{}, err
	}
	var totalBytes int64
	for _, it := range items {
		totalBytes += it.BytesServed
	}
	bypass := p.HasPerm(perm.BypassQuota)
	var limit *int64
	if !bypass {
		if q := p.Quotas["direct_traffic_monthly"]; q != nil {
			v := *q
			limit = &v
		}
	}
	return DirectLinkQuotaSummary{
		Bypass:           bypass,
		MonthlyUsed:      used,
		MonthlyLimit:     limit,
		TotalBytesServed: totalBytes,
		MonthPeriod:      monthPeriod,
	}, nil
}

func (s *Service) ListDirectLinks(ctx context.Context, p Principal) ([]store.DirectLink, error) {
	if p.IsGuest {
		return nil, ErrUnauthorized
	}
	if err := p.requirePerm(perm.DirectLink); err != nil {
		return nil, err
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return nil, err
	}
	items, err := s.DB.ListDirectLinksByUser(ctx, p.User.ID)
	if err != nil {
		return nil, err
	}
	if p.hasScopedWorkspace() {
		filtered := make([]store.DirectLink, 0, len(items))
		for _, it := range items {
			if vpath.IsAncestor(p.Workspace, it.LogicalPath) {
				filtered = append(filtered, it)
			}
		}
		return filtered, nil
	}
	return items, nil
}

func (s *Service) ListDirectLinksByChecksums(ctx context.Context, p Principal, checksums []string) ([]store.DirectLink, error) {
	if p.IsGuest {
		return nil, ErrUnauthorized
	}
	if err := p.requirePerm(perm.DirectLink); err != nil {
		return nil, err
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return nil, err
	}
	items, err := s.DB.ListDirectLinksByChecksums(ctx, p.User.ID, checksums)
	if err != nil {
		return nil, err
	}
	if p.hasScopedWorkspace() {
		filtered := make([]store.DirectLink, 0, len(items))
		for _, it := range items {
			if vpath.IsAncestor(p.Workspace, it.LogicalPath) {
				filtered = append(filtered, it)
			}
		}
		return filtered, nil
	}
	return items, nil
}

func (s *Service) GetDirectLinkForCaller(ctx context.Context, p Principal, idOrToken string) (store.DirectLink, error) {
	if p.IsGuest {
		return store.DirectLink{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.DirectLink); err != nil {
		return store.DirectLink{}, err
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return store.DirectLink{}, err
	}
	dl, err := s.DB.GetDirectLinkByIDOrToken(ctx, p.User.ID, strings.TrimSpace(idOrToken))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.DirectLink{}, ErrNotFound
		}
		return store.DirectLink{}, err
	}
	if err := p.allowsAbsolutePath(dl.LogicalPath); err != nil {
		return store.DirectLink{}, err
	}
	return dl, nil
}

func (s *Service) DescribeDirectLinkTarget(ctx context.Context, dl store.DirectLink) (sizePlain int64, available bool) {
	f, err := s.DB.GetFile(ctx, dl.FileChecksum)
	if err != nil {
		return 0, false
	}
	if f.Status != store.FileNormal {
		return f.SizePlain, false
	}
	node, err := s.DB.GetNode(ctx, dl.UserID, dl.LogicalPath)
	available = err == nil && node.NodeType == store.NodeFile && node.FileChecksum == dl.FileChecksum
	return f.SizePlain, available
}

func (s *Service) HasEncryptionReady() bool {
	return s.hasAnyKEK()
}

func (s *Service) HasActiveStorage() bool {
	for _, p := range s.Storage.List() {
		if p.Status == "active" {
			return true
		}
	}
	return false
}

func (s *Service) DeleteDirectLink(ctx context.Context, p Principal, id string) error {
	if p.IsGuest {
		return ErrUnauthorized
	}
	if err := p.requirePerm(perm.DirectLink); err != nil {
		return err
	}
	if err := p.requireScope(auth.ScopeDirectWrite); err != nil {
		return err
	}
	dl, err := s.DB.GetDirectLinkByIDOrToken(ctx, p.User.ID, strings.TrimSpace(id))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if err := p.allowsAbsolutePath(dl.LogicalPath); err != nil {
		return err
	}
	return s.DB.DeleteDirectLink(ctx, p.User.ID, dl.ID)
}

func (s *Service) validateShareAccess(sh store.Share, p Principal, password string, byPickup bool) error {
	now := time.Now().Unix()
	if sh.Status != 1 || (sh.ExpiresAt != nil && *sh.ExpiresAt <= now) {
		return ErrNotFound
	}
	switch sh.AccessMode {
	case "login":
		if p.IsGuest {
			return ErrUnauthorized
		}
	case "restricted":
		isAdminOverride := p.APIKeyID == "" && p.HasPerm(perm.AdminFiles)
		if p.IsGuest || (p.User.ID != sh.UserID && !isAdminOverride) {
			return ErrForbidden
		}
	case "password":
		if !byPickup && p.User.ID != sh.UserID {
			if password == "" {
				return fmt.Errorf("%w: 需要访问密码", ErrForbidden)
			}
			tKey := fmt.Sprintf("share|%s|%s", sh.ID, ipPrefixOf(p.IP))
			tNow := time.Now()
			if wait := s.Throttle.Check(tKey, tNow); wait > 0 {
				return fmt.Errorf("%w: 请 %d 秒后再试", ErrTooManyRequests, int(wait.Seconds())+1)
			}
			if !auth.VerifyPassword(sh.PasswordHash, password) {
				s.Throttle.RecordFailure(tKey, tNow)
				return fmt.Errorf("%w: 访问密码错误", ErrForbidden)
			}
			s.Throttle.Reset(tKey)
		}
	}
	return nil
}

func (s *Service) OpenShare(ctx context.Context, p Principal, shareID, password string) (SharePublicMeta, []store.UserNode, error) {
	return s.openShareInternal(ctx, p, shareID, password, false)
}

func (s *Service) loadAccessibleShare(ctx context.Context, p Principal, shareID, password string, byPickup bool) (store.Share, SharePublicMeta, error) {
	sh, err := s.DB.GetShare(ctx, shareID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.Share{}, SharePublicMeta{}, ErrNotFound
		}
		return store.Share{}, SharePublicMeta{}, err
	}
	if err := s.validateShareAccess(sh, p, password, byPickup); err != nil {
		if sh.AccessMode == "restricted" || errors.Is(err, ErrNotFound) {
			return store.Share{}, SharePublicMeta{}, err
		}
		return store.Share{}, SharePublicMeta{
			ID: sh.ID, SharerName: sh.SharerName, Kind: sh.Kind, Name: sh.Name,
			AccessMode: sh.AccessMode, RequiresAuth: true, ExpiresAt: sh.ExpiresAt,
		}, err
	}
	if sh.MaxViews != nil && sh.Views >= *sh.MaxViews {
		return store.Share{}, SharePublicMeta{}, fmt.Errorf("%w: 分享查看次数已达上限", ErrForbidden)
	}
	return sh, SharePublicMeta{}, nil
}

// ListShareNodes 按相对目录列出分享下的直接子节点（不计入查看次数）。
func (s *Service) ListShareNodes(ctx context.Context, p Principal, shareID, relPath, password string) ([]store.UserNode, error) {
	sh, _, err := s.loadAccessibleShare(ctx, p, shareID, password, false)
	if err != nil {
		return nil, err
	}
	if sh.Kind == "file" {
		n, err := s.DB.GetNode(ctx, sh.UserID, sh.RootPath)
		if err != nil {
			return nil, ErrNotFound
		}
		return []store.UserNode{n}, nil
	}
	if _, err := s.DB.GetNode(ctx, sh.UserID, sh.RootPath); err != nil {
		return nil, ErrNotFound
	}
	targetParent := sh.RootPath
	if rel := strings.TrimSpace(relPath); rel != "" && rel != "/" {
		joined, jerr := vpath.JoinRel(sh.RootPath, rel)
		if jerr != nil {
			return nil, fmt.Errorf("%w: %v", ErrBadRequest, jerr)
		}
		targetParent = joined
	}
	return s.DB.ListNodes(ctx, sh.UserID, targetParent)
}

func (s *Service) openShareInternal(ctx context.Context, p Principal, shareID, password string, byPickup bool) (SharePublicMeta, []store.UserNode, error) {
	sh, authMeta, err := s.loadAccessibleShare(ctx, p, shareID, password, byPickup)
	if err != nil {
		return authMeta, nil, err
	}

	var nodes []store.UserNode
	if sh.Kind == "file" {
		n, err := s.DB.GetNode(ctx, sh.UserID, sh.RootPath)
		if err != nil {
			return SharePublicMeta{}, nil, ErrNotFound
		}
		nodes = []store.UserNode{n}
	} else {
		if _, err := s.DB.GetNode(ctx, sh.UserID, sh.RootPath); err != nil {
			return SharePublicMeta{}, nil, ErrNotFound
		}
		nodes, err = s.DB.ListTreeNodes(ctx, sh.UserID, sh.RootPath)
		if err != nil {
			return SharePublicMeta{}, nil, err
		}
	}

	if err := s.DB.TryIncrementShareViews(ctx, sh.ID); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return SharePublicMeta{}, nil, fmt.Errorf("%w: 分享查看次数已达上限", ErrForbidden)
		}
		return SharePublicMeta{}, nil, err
	}
	_ = s.DB.RecordShareAccess(ctx, store.ShareAccess{
		ShareID: sh.ID, Action: "view", ActorType: string(p.ActorType()), ActorID: p.ActorID(), IP: p.IP, UserAgent: p.UserAgent,
	})

	return SharePublicMeta{
		ID: sh.ID, SharerName: sh.SharerName, Kind: sh.Kind, Name: sh.Name,
		AccessMode: sh.AccessMode, MarkdownBody: sh.MarkdownBody,
		MaxDownloads: sh.MaxDownloads, ExpiresAt: sh.ExpiresAt,
		Views: sh.Views + 1, Downloads: sh.Downloads,
	}, nodes, nil
}

func resolveShareTargetPath(sh store.Share, targetPath, relPath string) string {
	cand := strings.TrimSpace(targetPath)
	if cand == "" {
		cand = strings.TrimSpace(relPath)
	}
	if sh.Kind != "folder" || cand == "" || cand == "/" {
		return sh.RootPath
	}
	if norm, err := vpath.Normalize(cand); err == nil && vpath.IsWithin(sh.RootPath, norm) {
		return norm
	}
	if joined, jerr := vpath.JoinRel(sh.RootPath, cand); jerr == nil {
		return joined
	}
	return cand
}

func (s *Service) PrepareShareDelivery(ctx context.Context, p Principal, shareID, password, targetPath, relPath string, purpose store.Purpose, preferMode store.DeliveryMode, clientPublicKey string) (DeliveryPlan, error) {
	sh, err := s.DB.GetShare(ctx, shareID)
	if err != nil {
		return DeliveryPlan{}, ErrNotFound
	}
	if err := s.validateShareAccess(sh, p, password, false); err != nil {
		return DeliveryPlan{}, err
	}
	return s.prepareShareTargetDelivery(ctx, p, sh, targetPath, relPath, purpose, preferMode, clientPublicKey, "")
}

func (s *Service) prepareShareTargetDelivery(ctx context.Context, p Principal, sh store.Share, targetPath, relPath string, purpose store.Purpose, preferMode store.DeliveryMode, clientPublicKey, pickupCode string) (DeliveryPlan, error) {
	if sh.MaxDownloads != nil && sh.Downloads >= *sh.MaxDownloads {
		return DeliveryPlan{}, fmt.Errorf("%w: 分享下载次数已达上限", ErrForbidden)
	}
	rt := s.Settings.Runtime(ctx)
	if p.IsGuest {
		if purpose == store.PurposeDownload && !rt.Site.GuestDownload {
			return DeliveryPlan{}, ErrForbidden
		}
		if purpose == store.PurposePreview && !rt.Site.GuestPreview {
			return DeliveryPlan{}, ErrForbidden
		}
	}

	lookupPath := sh.RootPath
	if sh.Kind == "folder" {
		resolved := resolveShareTargetPath(sh, targetPath, relPath)
		if strings.TrimSpace(targetPath) == "" && strings.TrimSpace(relPath) == "" {
			return DeliveryPlan{}, fmt.Errorf("%w: 目录分享需指定 targetPath", ErrBadRequest)
		}
		norm, err := vpath.Normalize(resolved)
		if err != nil || !vpath.IsWithin(sh.RootPath, norm) {
			return DeliveryPlan{}, ErrForbidden
		}
		lookupPath = norm
	}

	node, err := s.DB.GetNode(ctx, sh.UserID, lookupPath)
	if err != nil || node.NodeType != store.NodeFile {
		return DeliveryPlan{}, ErrNotFound
	}
	f, err := s.DB.GetFile(ctx, node.FileChecksum)
	if err != nil {
		return DeliveryPlan{}, ErrNotFound
	}
	return s.PrepareDelivery(ctx, p, DeliveryRequest{
		File: f, FileName: node.Name, Purpose: purpose, OwnerUserID: sh.UserID,
		ShareID: sh.ID, PickupCode: pickupCode, PreferMode: preferMode, ClientPublicKey: clientPublicKey,
	})
}

func randomSixDigits() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func (s *Service) CreatePickupCode(ctx context.Context, p Principal, shareID string, maxUses, ttlSec *int64) (store.PickupCode, error) {
	if p.IsGuest {
		return store.PickupCode{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.Pickup); err != nil {
		return store.PickupCode{}, err
	}
	if err := p.requireScope(auth.ScopeShareWrite); err != nil {
		return store.PickupCode{}, err
	}
	if maxUses != nil && *maxUses <= 0 {
		return store.PickupCode{}, fmt.Errorf("%w: maxUses 必须大于 0（不限制请留空）", ErrBadRequest)
	}
	if ttlSec != nil && *ttlSec <= 0 {
		return store.PickupCode{}, fmt.Errorf("%w: ttlSec 必须大于 0（永不过期请留空）", ErrBadRequest)
	}
	sh, err := s.DB.GetShare(ctx, shareID)
	if err != nil {
		return store.PickupCode{}, ErrNotFound
	}
	isAdminOverride := p.APIKeyID == "" && p.HasPerm(perm.AdminFiles)
	if sh.UserID != p.User.ID && !isAdminOverride {
		return store.PickupCode{}, ErrForbidden
	}
	if sh.UserID == p.User.ID {
		if err := p.allowsAbsolutePath(sh.RootPath); err != nil {
			return store.PickupCode{}, err
		}
	}
	rt := s.Settings.Runtime(ctx)
	var exp *int64
	if ttlSec != nil {
		exp = store.Int64Ptr(time.Now().Unix() + *ttlSec)
	} else if rt.Share.PickupTTL != nil {
		exp = store.Int64Ptr(time.Now().Add(*rt.Share.PickupTTL).Unix())
	}

	for attempt := 0; attempt < 8; attempt++ {
		code, err := randomSixDigits()
		if err != nil {
			return store.PickupCode{}, err
		}
		pc := store.PickupCode{
			Code: code, ShareID: shareID, UserID: p.User.ID, MaxUses: maxUses, ExpiresAt: exp,
		}
		cerr := s.DB.CreatePickupCode(ctx, pc)
		if cerr == nil {
			return pc, nil
		}
		if !errors.Is(cerr, store.ErrConflict) {
			return store.PickupCode{}, cerr
		}
	}
	return store.PickupCode{}, ErrConflict
}

func (s *Service) getValidPickupCode(ctx context.Context, code string) (store.PickupCode, error) {
	pc, err := s.DB.GetPickupCode(ctx, strings.TrimSpace(code))
	if err != nil {
		return store.PickupCode{}, ErrNotFound
	}
	now := time.Now().Unix()
	if (pc.ExpiresAt != nil && *pc.ExpiresAt <= now) || (pc.MaxUses != nil && pc.Uses >= *pc.MaxUses) {
		return store.PickupCode{}, ErrNotFound
	}
	return pc, nil
}

// ResolvePickupCode 解析取件码并返回关联分享元信息（查看内容不扣减取件码可用次数）。
func (s *Service) ResolvePickupCode(ctx context.Context, p Principal, code string) (SharePublicMeta, []store.UserNode, store.PickupCode, error) {
	tKey := "pickup|" + ipPrefixOf(p.IP)
	tNow := time.Now()
	if wait := s.Throttle.Check(tKey, tNow); wait > 0 {
		return SharePublicMeta{}, nil, store.PickupCode{}, fmt.Errorf("%w: 请 %d 秒后再试", ErrTooManyRequests, int(wait.Seconds())+1)
	}
	pc, err := s.getValidPickupCode(ctx, code)
	if err != nil {
		s.Throttle.RecordFailure(tKey, tNow)
		return SharePublicMeta{}, nil, store.PickupCode{}, ErrNotFound
	}
	s.Throttle.Reset(tKey)
	meta, nodes, err := s.openShareInternal(ctx, p, pc.ShareID, "", true)
	if err != nil {
		return SharePublicMeta{}, nil, store.PickupCode{}, err
	}
	return meta, nodes, pc, nil
}

// PreparePickupDelivery 通过取件码签发下载或预览交付计划；仅下载会扣减一次取件码次数。
func (s *Service) PreparePickupDelivery(ctx context.Context, p Principal, code, targetPath, relPath string, purpose store.Purpose, preferMode store.DeliveryMode, clientPublicKey string) (DeliveryPlan, error) {
	tKey := "pickup|" + ipPrefixOf(p.IP)
	tNow := time.Now()
	if wait := s.Throttle.Check(tKey, tNow); wait > 0 {
		return DeliveryPlan{}, fmt.Errorf("%w: 请 %d 秒后再试", ErrTooManyRequests, int(wait.Seconds())+1)
	}
	normCode := strings.TrimSpace(code)
	pc, err := s.getValidPickupCode(ctx, normCode)
	if err != nil {
		s.Throttle.RecordFailure(tKey, tNow)
		return DeliveryPlan{}, ErrNotFound
	}
	s.Throttle.Reset(tKey)
	sh, err := s.DB.GetShare(ctx, pc.ShareID)
	if err != nil {
		return DeliveryPlan{}, ErrNotFound
	}
	if err := s.validateShareAccess(sh, p, "", true); err != nil {
		return DeliveryPlan{}, err
	}
	if purpose == store.PurposeDownload {
		consumed, err := s.DB.ConsumePickupCode(ctx, normCode, time.Now().Unix())
		if err != nil {
			return DeliveryPlan{}, ErrNotFound
		}
		pc = consumed
		plan, err := s.prepareShareTargetDelivery(ctx, p, sh, targetPath, relPath, purpose, preferMode, clientPublicKey, pc.Code)
		if err != nil {
			_ = s.DB.DecrementPickupCodeUses(ctx, pc.Code)
			return DeliveryPlan{}, err
		}
		return plan, nil
	}
	return s.prepareShareTargetDelivery(ctx, p, sh, targetPath, relPath, purpose, preferMode, clientPublicKey, pc.Code)
}

func (s *Service) CreateDirectLink(ctx context.Context, p Principal, logicalPath string, maxDownloads, maxBytesPerIPDaily, expiresInSec *int64) (store.DirectLink, error) {
	if p.IsGuest {
		return store.DirectLink{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.DirectLink); err != nil {
		return store.DirectLink{}, err
	}
	if err := p.requireScope(auth.ScopeDirectWrite); err != nil {
		return store.DirectLink{}, err
	}
	if !s.Settings.Runtime(ctx).Site.DirectLinkEnabled {
		return store.DirectLink{}, ErrDisabled
	}
	if maxDownloads != nil && *maxDownloads <= 0 {
		return store.DirectLink{}, fmt.Errorf("%w: maxDownloads 必须大于 0（不限制请留空）", ErrBadRequest)
	}
	if maxBytesPerIPDaily != nil && *maxBytesPerIPDaily <= 0 {
		return store.DirectLink{}, fmt.Errorf("%w: maxBytesPerIpDaily 必须大于 0（不限制请留空）", ErrBadRequest)
	}
	if expiresInSec != nil && *expiresInSec <= 0 {
		return store.DirectLink{}, fmt.Errorf("%w: expiresInSec 必须大于 0（永不过期请留空）", ErrBadRequest)
	}
	norm, err := p.resolveWorkspacePath(logicalPath)
	if err != nil {
		return store.DirectLink{}, err
	}
	node, err := s.DB.GetNode(ctx, p.User.ID, norm)
	if err != nil || node.NodeType != store.NodeFile {
		return store.DirectLink{}, ErrNotFound
	}
	tok, err := xph.RandomToken(24)
	if err != nil {
		return store.DirectLink{}, err
	}
	var exp *int64
	if expiresInSec != nil {
		exp = store.Int64Ptr(time.Now().Unix() + *expiresInSec)
	}
	dl, err := s.DB.CreateDirectLink(ctx, store.DirectLink{
		Token: tok, UserID: p.User.ID, LogicalPath: norm, FileChecksum: node.FileChecksum,
		FileName: node.Name, MimeType: detectMimeType(node.Name, ""),
		MaxDownloads: maxDownloads, MaxBytesPerIPDaily: maxBytesPerIPDaily, Enabled: true, ExpiresAt: exp,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return store.DirectLink{}, ErrConflict
		}
		return store.DirectLink{}, err
	}
	if f, ferr := s.DB.GetFile(ctx, node.FileChecksum); ferr == nil {
		dl.SizePlain = f.SizePlain
		dl.TargetAvailable = f.Status == store.FileNormal
	}
	return dl, nil
}

type UpdateDirectLinkInput struct {
	Path                  *string
	Enabled               *bool
	MaxDownloadsSet       bool
	MaxDownloads          *int64
	MaxBytesPerIPDailySet bool
	MaxBytesPerIPDaily    *int64
	ExpiresAtSet          bool
	ExpiresAt             *int64
	ExpectUpdatedAt       int64
}

func (s *Service) UpdateDirectLink(ctx context.Context, p Principal, id string, in UpdateDirectLinkInput) (store.DirectLink, error) {
	if p.IsGuest {
		return store.DirectLink{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.DirectLink); err != nil {
		return store.DirectLink{}, err
	}
	if err := p.requireScope(auth.ScopeDirectWrite); err != nil {
		return store.DirectLink{}, err
	}
	if !s.Settings.Runtime(ctx).Site.DirectLinkEnabled {
		return store.DirectLink{}, ErrDisabled
	}
	dl, err := s.DB.GetDirectLinkByIDOrToken(ctx, p.User.ID, strings.TrimSpace(id))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.DirectLink{}, ErrNotFound
		}
		return store.DirectLink{}, err
	}
	if err := p.allowsAbsolutePath(dl.LogicalPath); err != nil {
		return store.DirectLink{}, err
	}
	if in.ExpectUpdatedAt > 0 && dl.UpdatedAt != in.ExpectUpdatedAt {
		return store.DirectLink{}, ErrConflict
	}
	if in.Path != nil {
		norm, err := p.resolveWorkspacePath(*in.Path)
		if err != nil {
			return store.DirectLink{}, err
		}
		node, err := s.DB.GetNode(ctx, p.User.ID, norm)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return store.DirectLink{}, ErrNotFound
			}
			return store.DirectLink{}, err
		}
		if node.NodeType != store.NodeFile {
			return store.DirectLink{}, fmt.Errorf("%w: 直链仅支持绑定文件", ErrBadRequest)
		}
		dl.LogicalPath = norm
		dl.FileChecksum = node.FileChecksum
		dl.FileName = node.Name
		dl.MimeType = detectMimeType(node.Name, "")
	}
	if in.Enabled != nil {
		dl.Enabled = *in.Enabled
	}
	if in.MaxDownloadsSet {
		if in.MaxDownloads != nil && *in.MaxDownloads <= 0 {
			return store.DirectLink{}, fmt.Errorf("%w: maxDownloads 必须大于 0（不限制请留空）", ErrBadRequest)
		}
		dl.MaxDownloads = in.MaxDownloads
	}
	if in.MaxBytesPerIPDailySet {
		if in.MaxBytesPerIPDaily != nil && *in.MaxBytesPerIPDaily <= 0 {
			return store.DirectLink{}, fmt.Errorf("%w: maxBytesPerIpDaily 必须大于 0（不限制请留空）", ErrBadRequest)
		}
		dl.MaxBytesPerIPDaily = in.MaxBytesPerIPDaily
	}
	if in.ExpiresAtSet {
		if in.ExpiresAt != nil && *in.ExpiresAt <= 0 {
			return store.DirectLink{}, fmt.Errorf("%w: expiresAt 必须大于 0（永不过期请留空）", ErrBadRequest)
		}
		dl.ExpiresAt = in.ExpiresAt
	}
	updated, err := s.DB.UpdateDirectLink(ctx, dl)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.DirectLink{}, ErrNotFound
		}
		return store.DirectLink{}, err
	}
	updated.SizePlain, updated.TargetAvailable = s.DescribeDirectLinkTarget(ctx, updated)
	monthPeriod := time.Now().UTC().Format("2006-01")
	if mb, merr := s.DB.GetDirectLinkMonthlyBytes(ctx, updated.ID, monthPeriod); merr == nil {
		updated.BytesServedMonth = mb
	}
	return updated, nil
}

// ServeDirectLink 处理公共直链 /d/{token}，始终以服务端流式解密返回原文并支持 HTTP 206 Range。
// 直链流量配额单独按所有者所属用户组的 direct_traffic_monthly 计费，与常规下行及访客配额隔离；
// 同时支持单条直链的单 IP 每日流量支出限制（与下载次数上限并存）。
func (s *Service) ServeDirectLink(ctx context.Context, token, ip string, w http.ResponseWriter, r *http.Request) error {
	if !s.Settings.Runtime(ctx).Site.DirectLinkEnabled {
		return ErrDisabled
	}
	dl, err := s.DB.GetDirectLinkByToken(ctx, strings.TrimSpace(token))
	if err != nil {
		return ErrNotFound
	}
	now := time.Now().Unix()
	if !dl.Enabled || (dl.ExpiresAt != nil && *dl.ExpiresAt <= now) {
		return ErrNotFound
	}
	if dl.MaxDownloads != nil && dl.Downloads >= *dl.MaxDownloads {
		return fmt.Errorf("%w: 直链下载次数已达上限", ErrForbidden)
	}
	owner, err := s.DB.GetUserByID(ctx, dl.UserID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if owner.Status != store.UserEnabled {
		return ErrDisabled
	}
	// 确认绑定的用户节点依然存在，避免文件被删除但物理对象因其他用户去重存在时仍可通过直链下载。
	node, err := s.DB.GetNode(ctx, dl.UserID, dl.LogicalPath)
	if err != nil || node.NodeType != store.NodeFile || node.FileChecksum != dl.FileChecksum {
		return ErrNotFound
	}
	f, err := s.DB.GetFile(ctx, dl.FileChecksum)
	if err != nil || f.Status != store.FileNormal {
		return ErrDisabled
	}
	managed, err := s.Storage.Get(f.StorageID)
	if err != nil {
		return fmt.Errorf("%w: 文件所在存储池不可用", ErrDisabled)
	}

	totalSize := f.SizePlain
	start, end, isRange, rerr := parseSingleRange(r.Header.Get("Range"), totalSize)
	if rerr != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", totalSize))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return nil
	}
	fileName := path.Base(dl.FileName)
	mimeType := detectMimeType(fileName, dl.MimeType)

	if r.Method == http.MethodHead {
		_, _, preErr := s.streamFileResponse(
			ctx, w, r, managed, f,
			store.DeliveryProxyDecrypt, "", store.PurposeDownload, fileName, mimeType,
			start, end, totalSize, isRange,
		)
		return preErr
	}

	ownerGroup, err := s.DB.GetUserGroup(ctx, owner.GroupName)
	if err != nil {
		return err
	}
	ownerQuotas, err := s.DB.GetGroupQuotas(ctx, ownerGroup.Name)
	if err != nil {
		return err
	}
	ownerIDStr := formatInt64(owner.ID)
	nowUTC := time.Now().UTC()
	dayPeriod := nowUTC.Format("2006-01-02")
	monthPeriod := nowUTC.Format("2006-01")

	var chargeBytes int64
	if totalSize > 0 {
		chargeBytes = end - start + 1
	}
	if err := s.DB.TryIncrementDirectLinkDownloads(ctx, dl.ID); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return fmt.Errorf("%w: 直链下载次数已达上限", ErrForbidden)
		}
		return err
	}

	var ipKey string
	var reservedIPBytes int64
	if dl.MaxBytesPerIPDaily != nil && chargeBytes > 0 {
		ipKey = directLinkIPKey(ip)
		if err := s.DB.ReserveDirectLinkIPQuotaTx(ctx, dl.ID, ipKey, dayPeriod, *dl.MaxBytesPerIPDaily, chargeBytes); err != nil {
			_ = s.DB.DecrementDirectLinkDownloads(ctx, dl.ID)
			if errors.Is(err, store.ErrQuotaExceeded) {
				return fmt.Errorf("%w: 该直链单 IP 今日流量已达上限", ErrTooManyRequests)
			}
			return err
		}
		reservedIPBytes = chargeBytes
	}

	var ownerMonthlyLimit *int64
	if !perm.Has(ownerGroup.Permissions, perm.BypassQuota) {
		ownerMonthlyLimit = ownerQuotas["direct_traffic_monthly"]
	}
	var reservedOwnerBytes int64
	if chargeBytes > 0 {
		if err := s.DB.ReserveDirectTrafficMonthlyTx(ctx, ownerIDStr, monthPeriod, ownerMonthlyLimit, chargeBytes); err != nil {
			if reservedIPBytes > 0 {
				_ = s.DB.AddDirectLinkIPUsage(ctx, dl.ID, ipKey, dayPeriod, -reservedIPBytes)
			}
			_ = s.DB.DecrementDirectLinkDownloads(ctx, dl.ID)
			if errors.Is(err, store.ErrQuotaExceeded) {
				return fmt.Errorf("%w: %v", ErrQuotaExceeded, err)
			}
			return err
		}
		reservedOwnerBytes = chargeBytes
	}

	written, copyErr, preErr := s.streamFileResponse(
		ctx, w, r, managed, f,
		store.DeliveryProxyDecrypt, "", store.PurposeDownload, fileName, mimeType,
		start, end, totalSize, isRange,
	)
	if preErr != nil {
		if reservedOwnerBytes > 0 {
			_ = s.DB.AddQuotaUsage(ctx, store.ActorUser, ownerIDStr, "direct_traffic_monthly", monthPeriod, -reservedOwnerBytes)
		}
		if reservedIPBytes > 0 {
			_ = s.DB.AddDirectLinkIPUsage(ctx, dl.ID, ipKey, dayPeriod, -reservedIPBytes)
		}
		_ = s.DB.DecrementDirectLinkDownloads(ctx, dl.ID)
		return preErr
	}
	if reservedOwnerBytes > 0 && written < reservedOwnerBytes {
		_ = s.DB.AddQuotaUsage(ctx, store.ActorUser, ownerIDStr, "direct_traffic_monthly", monthPeriod, written-reservedOwnerBytes)
	}
	if reservedIPBytes > 0 && written < reservedIPBytes {
		_ = s.DB.AddDirectLinkIPUsage(ctx, dl.ID, ipKey, dayPeriod, written-reservedIPBytes)
	}
	if copyErr == nil || written > 0 {
		_ = s.DB.RecordTraffic(ctx, store.TrafficLog{
			ActorType:    string(store.ActorUser),
			ActorID:      ownerIDStr,
			OwnerUserID:  dl.UserID,
			Purpose:      string(store.PurposeDownload),
			Mode:         string(store.DeliveryProxyDecrypt),
			FileChecksum: f.Checksum,
			Bytes:        written,
			IP:           ip,
		})
		if written > 0 {
			_ = s.DB.AddDirectLinkBytesServed(ctx, dl.ID, monthPeriod, written)
		}
	}
	return nil
}
