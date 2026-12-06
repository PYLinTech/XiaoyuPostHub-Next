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
	MaxViews     int64  `json:"maxViews"`
	MaxDownloads int64  `json:"maxDownloads"`
	ExpiresInSec int64  `json:"expiresInSec"`
}

type SharePublicMeta struct {
	ID           string `json:"id"`
	SharerName   string `json:"sharerName"`
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	AccessMode   string `json:"accessMode"`
	RequiresAuth bool   `json:"requiresAuth"`
	MarkdownBody string `json:"markdownBody,omitempty"`
	ExpiresAt    int64  `json:"expiresAt"`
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
	norm, err := p.resolveWorkspacePath(req.RootPath)
	if err != nil {
		return store.Share{}, err
	}
	node, err := s.DB.GetNode(ctx, p.User.ID, norm)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.Share{}, ErrNotFound
		}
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
	rt := s.Settings.Runtime(ctx)
	if rt.Share.MarkdownMaxChars > 0 && len([]rune(req.MarkdownBody)) > rt.Share.MarkdownMaxChars {
		return store.Share{}, fmt.Errorf("%w: 分享说明超出字符上限", ErrBadRequest)
	}
	kind := "file"
	if node.NodeType == store.NodeFolder {
		kind = "folder"
	}
	exp := int64(0)
	if req.ExpiresInSec > 0 {
		exp = time.Now().Unix() + req.ExpiresInSec
	}
	sharerName := p.User.DisplayName
	if sharerName == "" {
		sharerName = p.User.Account
	}
	return s.DB.CreateShare(ctx, store.Share{
		UserID: p.User.ID, SharerName: sharerName, Kind: kind, RootPath: norm, Name: node.Name,
		AccessMode: mode, PasswordHash: passHash, MarkdownBody: req.MarkdownBody,
		MaxViews: req.MaxViews, MaxDownloads: req.MaxDownloads, Status: 1, ExpiresAt: exp,
	})
}

func (s *Service) validateShareAccess(sh store.Share, p Principal, password string, byPickup bool) error {
	now := time.Now().Unix()
	if sh.Status != 1 || (sh.ExpiresAt > 0 && sh.ExpiresAt <= now) {
		return ErrNotFound
	}
	switch sh.AccessMode {
	case "login":
		if p.IsGuest {
			return ErrUnauthorized
		}
	case "restricted":
		if p.IsGuest || (p.User.ID != sh.UserID && !p.HasPerm(perm.AdminFiles)) {
			return ErrForbidden
		}
	case "password":
		if !byPickup && p.User.ID != sh.UserID && !auth.VerifyPassword(sh.PasswordHash, password) {
			return fmt.Errorf("%w: 访问密码错误", ErrForbidden)
		}
	}
	return nil
}

func (s *Service) OpenShare(ctx context.Context, p Principal, shareID, password string) (SharePublicMeta, []store.UserNode, error) {
	return s.openShareInternal(ctx, p, shareID, password, false)
}

func (s *Service) openShareInternal(ctx context.Context, p Principal, shareID, password string, byPickup bool) (SharePublicMeta, []store.UserNode, error) {
	sh, err := s.DB.GetShare(ctx, shareID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return SharePublicMeta{}, nil, ErrNotFound
		}
		return SharePublicMeta{}, nil, err
	}
	if sh.Status != 1 || (sh.ExpiresAt > 0 && sh.ExpiresAt <= time.Now().Unix()) {
		return SharePublicMeta{}, nil, ErrNotFound
	}
	if err := s.validateShareAccess(sh, p, password, byPickup); err != nil {
		return SharePublicMeta{
			ID: sh.ID, SharerName: sh.SharerName, Kind: sh.Kind, Name: sh.Name,
			AccessMode: sh.AccessMode, RequiresAuth: true, ExpiresAt: sh.ExpiresAt,
		}, nil, err
	}
	if sh.MaxViews > 0 && sh.Views >= sh.MaxViews {
		return SharePublicMeta{}, nil, fmt.Errorf("%w: 分享查看次数已达上限", ErrForbidden)
	}
	_ = s.DB.IncrementShareViews(ctx, sh.ID)
	_ = s.DB.RecordShareAccess(ctx, store.ShareAccess{
		ShareID: sh.ID, Action: "view", ActorType: string(p.ActorType()), ActorID: p.ActorID(), IP: p.IP, UserAgent: p.UserAgent,
	})

	var nodes []store.UserNode
	if sh.Kind == "file" {
		n, err := s.DB.GetNode(ctx, sh.UserID, sh.RootPath)
		if err != nil {
			return SharePublicMeta{}, nil, ErrNotFound
		}
		nodes = []store.UserNode{n}
	} else {
		nodes, err = s.DB.ListTreeNodes(ctx, sh.UserID, sh.RootPath)
		if err != nil {
			return SharePublicMeta{}, nil, err
		}
	}

	return SharePublicMeta{
		ID: sh.ID, SharerName: sh.SharerName, Kind: sh.Kind, Name: sh.Name,
		AccessMode: sh.AccessMode, MarkdownBody: sh.MarkdownBody,
		ExpiresAt: sh.ExpiresAt, Views: sh.Views + 1, Downloads: sh.Downloads,
	}, nodes, nil
}

func (s *Service) PrepareShareDelivery(ctx context.Context, p Principal, shareID, password, targetPath string, purpose store.Purpose, preferMode store.DeliveryMode, jwk *ClientRSAJWK) (DeliveryPlan, error) {
	sh, err := s.DB.GetShare(ctx, shareID)
	if err != nil {
		return DeliveryPlan{}, ErrNotFound
	}
	if err := s.validateShareAccess(sh, p, password, false); err != nil {
		return DeliveryPlan{}, err
	}
	if sh.MaxDownloads > 0 && sh.Downloads >= sh.MaxDownloads {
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
		if targetPath == "" {
			return DeliveryPlan{}, fmt.Errorf("%w: 目录分享需指定 targetPath", ErrBadRequest)
		}
		norm, err := vpath.Normalize(targetPath)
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
		ShareID: sh.ID, PreferMode: preferMode, ClientJWK: jwk,
	})
}

func randomSixDigits() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func (s *Service) CreatePickupCode(ctx context.Context, p Principal, shareID string, maxUses, ttlSec int64) (store.PickupCode, error) {
	if p.IsGuest {
		return store.PickupCode{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.Pickup); err != nil {
		return store.PickupCode{}, err
	}
	sh, err := s.DB.GetShare(ctx, shareID)
	if err != nil {
		return store.PickupCode{}, ErrNotFound
	}
	if sh.UserID != p.User.ID && !p.HasPerm(perm.AdminFiles) {
		return store.PickupCode{}, ErrForbidden
	}
	rt := s.Settings.Runtime(ctx)
	exp := int64(0)
	if ttlSec > 0 {
		exp = time.Now().Unix() + ttlSec
	} else if rt.Share.PickupTTL > 0 {
		exp = time.Now().Add(rt.Share.PickupTTL).Unix()
	}

	for attempt := 0; attempt < 8; attempt++ {
		code, err := randomSixDigits()
		if err != nil {
			return store.PickupCode{}, err
		}
		pc := store.PickupCode{
			Code: code, ShareID: shareID, UserID: p.User.ID, MaxUses: maxUses, ExpiresAt: exp,
		}
		if err := s.DB.CreatePickupCode(ctx, pc); err == nil {
			return pc, nil
		}
	}
	return store.PickupCode{}, ErrConflict
}

func (s *Service) ResolvePickupCode(ctx context.Context, p Principal, code string) (SharePublicMeta, []store.UserNode, error) {
	pc, err := s.DB.ConsumePickupCode(ctx, strings.TrimSpace(code), time.Now().Unix())
	if err != nil {
		return SharePublicMeta{}, nil, ErrNotFound
	}
	return s.openShareInternal(ctx, p, pc.ShareID, "", true)
}

func (s *Service) CreateDirectLink(ctx context.Context, p Principal, logicalPath string, maxDownloads, expiresInSec int64) (store.DirectLink, error) {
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
	exp := int64(0)
	if expiresInSec > 0 {
		exp = time.Now().Unix() + expiresInSec
	}
	return s.DB.CreateDirectLink(ctx, store.DirectLink{
		Token: tok, UserID: p.User.ID, LogicalPath: norm, FileChecksum: node.FileChecksum,
		FileName: node.Name, MimeType: detectMimeType(node.Name, ""), MaxDownloads: maxDownloads, Enabled: true, ExpiresAt: exp,
	})
}

// ServeDirectLink 处理公共直链 /d/{token}，始终以服务端流式解密返回原文并支持 HTTP 206 Range。
func (s *Service) ServeDirectLink(ctx context.Context, token, ip string, w http.ResponseWriter, r *http.Request) error {
	if !s.Settings.Runtime(ctx).Site.DirectLinkEnabled {
		return ErrDisabled
	}
	dl, err := s.DB.GetDirectLinkByToken(ctx, strings.TrimSpace(token))
	if err != nil {
		return ErrNotFound
	}
	now := time.Now().Unix()
	if !dl.Enabled || (dl.ExpiresAt > 0 && dl.ExpiresAt <= now) {
		return ErrNotFound
	}
	if dl.MaxDownloads > 0 && dl.Downloads >= dl.MaxDownloads {
		return fmt.Errorf("%w: 直链下载次数已达上限", ErrForbidden)
	}
	f, err := s.DB.GetFile(ctx, dl.FileChecksum)
	if err != nil || f.Status != store.FileNormal {
		return ErrDisabled
	}
	guestP := Principal{IsGuest: true, IP: ip}
	plan, err := s.PrepareDelivery(ctx, guestP, DeliveryRequest{
		File: f, FileName: path.Base(dl.FileName), MimeType: dl.MimeType,
		Purpose: store.PurposeDownload, OwnerUserID: dl.UserID, DirectID: dl.ID,
		PreferMode: store.DeliveryProxyDecrypt,
	})
	if err != nil {
		return err
	}
	return s.StreamTicket(ctx, plan.TicketID, ip, w, r)
}
