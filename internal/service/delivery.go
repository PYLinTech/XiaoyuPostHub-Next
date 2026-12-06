package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/big"
	"mime"
	"net/http"
	"net/netip"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/xph"
)

// ClientRSAJWK 是前端 WebCrypto 传递的 RSA-OAEP SHA-256 临时公钥（仅 N 和 E）。
type ClientRSAJWK struct {
	Kty string `json:"kty"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// DeliveryPlan 描述一次文件/附件/分享的交付方案（direct / proxy / proxy_decrypt）。
type DeliveryPlan struct {
	TicketID    string             `json:"ticketId"`
	Mode        store.DeliveryMode `json:"mode"`
	StorageID   string             `json:"storageId"`
	FileName    string             `json:"fileName"`
	MimeType    string             `json:"mimeType"`
	SizePlain   int64              `json:"sizePlain"`
	SizeWire    int64              `json:"sizeWire"`
	ChunkSize   int                `json:"chunkSize"`
	DirectURL   string             `json:"directUrl,omitempty"`
	StreamURL   string             `json:"streamUrl,omitempty"`
	SettleURL   string             `json:"settleUrl"`
	KeyEnvelope string             `json:"keyEnvelope,omitempty"`
	ExpiresAt   int64              `json:"expiresAt"`
}

type DeliveryRequest struct {
	File        store.File
	FileName    string
	MimeType    string
	Purpose     store.Purpose
	OwnerUserID int64
	ShareID     string
	PickupCode  string
	DirectID    string
	PreferMode  store.DeliveryMode
	ClientJWK   *ClientRSAJWK
}

func wrapDEKForClient(dek []byte, jwk *ClientRSAJWK) (string, error) {
	if jwk == nil || strings.ToUpper(jwk.Kty) != "RSA" || jwk.N == "" || jwk.E == "" {
		return "", fmt.Errorf("%w: 无效的客户端 RSA JWK 公钥", ErrBadRequest)
	}
	nBytes, err := base64.RawURLEncoding.DecodeString(jwk.N)
	if err != nil {
		return "", fmt.Errorf("%w: JWK N 解码失败", ErrBadRequest)
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(jwk.E)
	if err != nil {
		return "", fmt.Errorf("%w: JWK E 解码失败", ErrBadRequest)
	}
	pub := &rsa.PublicKey{
		N: new(big.Int).SetBytes(nBytes),
		E: int(new(big.Int).SetBytes(eBytes).Int64()),
	}
	if pub.N.BitLen() < 2048 || pub.E <= 1 {
		return "", fmt.Errorf("%w: RSA 密钥强度不足（至少 2048 位）", ErrBadRequest)
	}
	wrapped, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, pub, dek, nil)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(wrapped), nil
}

func ipPrefixOf(ipStr string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(ipStr))
	if err != nil {
		return ipStr
	}
	if addr.Is4() {
		return netip.PrefixFrom(addr, 24).Masked().String()
	}
	return netip.PrefixFrom(addr, 64).Masked().String()
}

func detectMimeType(fileName, fallback string) string {
	if fallback != "" {
		return fallback
	}
	if ext := strings.ToLower(path.Ext(fileName)); ext != "" {
		if mt := mime.TypeByExtension(ext); mt != "" {
			return mt
		}
	}
	return "application/octet-stream"
}

func (s *Service) checkAndReserveTraffic(ctx context.Context, billingUserID int64, actorType store.ActorType, actorID string, size int64) (int64, error) {
	if size <= 0 {
		return 0, nil
	}
	var group store.UserGroup
	var quotas map[string]int64
	if billingUserID > 0 {
		u, err := s.DB.GetUserByID(ctx, billingUserID)
		if err == nil {
			group, _ = s.DB.GetUserGroup(ctx, u.GroupName)
			quotas, _ = s.DB.GetGroupQuotas(ctx, u.GroupName)
		}
	} else {
		group, _ = s.DB.GetUserGroup(ctx, perm.GroupGuest)
		quotas, _ = s.DB.GetGroupQuotas(ctx, perm.GroupGuest)
	}
	if perm.Has(group.Permissions, perm.BypassQuota) {
		return 0, nil
	}

	now := time.Now().UTC()
	dayPeriod := now.Format("2006-01-02")
	monthPeriod := now.Format("2006-01")
	targetID := actorID
	targetType := actorType
	if billingUserID > 0 {
		targetType = store.ActorUser
		targetID = formatInt64(billingUserID)
	}

	if dayLimit, ok := quotas["traffic_daily"]; ok && dayLimit >= 0 {
		used, err := s.DB.GetQuotaUsage(ctx, targetType, targetID, "traffic_daily", dayPeriod)
		if err != nil {
			return 0, err
		}
		if used+size > dayLimit {
			return 0, fmt.Errorf("%w: 今日下载/预览流量配额已用尽", ErrQuotaExceeded)
		}
	}
	if monLimit, ok := quotas["traffic_monthly"]; ok && monLimit >= 0 {
		used, err := s.DB.GetQuotaUsage(ctx, targetType, targetID, "traffic_monthly", monthPeriod)
		if err != nil {
			return 0, err
		}
		if used+size > monLimit {
			return 0, fmt.Errorf("%w: 本月下载/预览流量配额已用尽", ErrQuotaExceeded)
		}
	}
	if err := s.DB.AddQuotaUsage(ctx, targetType, targetID, "traffic_daily", dayPeriod, size); err != nil {
		return 0, err
	}
	if err := s.DB.AddQuotaUsage(ctx, targetType, targetID, "traffic_monthly", monthPeriod, size); err != nil {
		return 0, err
	}
	return size, nil
}

// PrepareDelivery 统一生成 3 模式（direct / proxy / proxy_decrypt）下载/预览票据与计划。
func (s *Service) PrepareDelivery(ctx context.Context, p Principal, req DeliveryRequest) (DeliveryPlan, error) {
	if req.File.Status == store.FileDisabled {
		return DeliveryPlan{}, ErrDisabled
	}
	if req.File.Status == store.FilePurged || req.File.Status == store.FileUploading {
		return DeliveryPlan{}, ErrNotFound
	}
	managed, err := s.Storage.Get(req.File.StorageID)
	if err != nil || managed.Config.Status == storage.StatusDisabled {
		return DeliveryPlan{}, fmt.Errorf("%w: 文件所在存储池不可用", ErrDisabled)
	}

	billingUserID := int64(0)
	if !p.IsGuest {
		billingUserID = p.User.ID
	} else if req.OwnerUserID > 0 {
		billingUserID = 0 // 访客流量按 guest 策略或由系统计费
	}
	reserved, err := s.checkAndReserveTraffic(ctx, billingUserID, p.ActorType(), p.ActorID(), req.File.SizePlain)
	if err != nil {
		return DeliveryPlan{}, err
	}

	hasClientJWK := req.ClientJWK != nil && req.ClientJWK.N != "" && req.ClientJWK.E != ""
	policy := managed.Config.EffectiveDeliveryPolicy()
	canDirect := managed.Config.CanPresign()

	var mode store.DeliveryMode
	switch {
	case req.PreferMode == store.DeliveryProxyDecrypt:
		mode = store.DeliveryProxyDecrypt
	case policy == storage.DeliveryProxyDecryptOnly || !hasClientJWK:
		mode = store.DeliveryProxyDecrypt
	case req.PreferMode == store.DeliveryDirect && canDirect:
		mode = store.DeliveryDirect
	case req.PreferMode == store.DeliveryProxy:
		mode = store.DeliveryProxy
	case policy == storage.DeliveryDirectPreferred && canDirect:
		mode = store.DeliveryDirect
	default:
		mode = store.DeliveryProxy
	}

	rt := s.Settings.Runtime(ctx)
	ttl := rt.Delivery.TicketTTL
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	exp := time.Now().Add(ttl).Unix()
	mimeType := detectMimeType(req.FileName, req.MimeType)

	var keyEnvelope string
	var directURL string
	if mode == store.DeliveryDirect || mode == store.DeliveryProxy {
		dek, err := s.decryptFileDEK(req.File)
		if err != nil {
			return DeliveryPlan{}, err
		}
		keyEnvelope, err = wrapDEKForClient(dek, req.ClientJWK)
		if err != nil {
			return DeliveryPlan{}, err
		}
	}

	if mode == store.DeliveryDirect {
		presigner, ok := managed.Store.(storage.Presigner)
		if !ok {
			mode = store.DeliveryProxy
		} else {
			presignTTL := ttl
			if managed.Config.COS != nil && managed.Config.COS.PresignTTLSeconds > 0 {
				presignTTL = time.Duration(managed.Config.COS.PresignTTLSeconds) * time.Second
			}
			u, err := presigner.PresignGet(ctx, req.File.ObjectKey, presignTTL, storage.PresignOptions{
				ContentType: "application/octet-stream",
			})
			if err != nil {
				mode = store.DeliveryProxy
			} else {
				directURL = u
			}
		}
	}

	ticket, err := s.DB.CreateDownloadTicket(ctx, store.DownloadTicket{
		FileChecksum:  req.File.Checksum,
		StorageID:     req.File.StorageID,
		ActorType:     p.ActorType(),
		ActorID:       p.ActorID(),
		OwnerUserID:   req.OwnerUserID,
		BillingUserID: billingUserID,
		Purpose:       req.Purpose,
		Mode:          mode,
		FileName:      req.FileName,
		MimeType:      mimeType,
		IPPrefix:      ipPrefixOf(p.IP),
		ShareID:       req.ShareID,
		PickupCode:    req.PickupCode,
		DirectLinkID:  req.DirectID,
		ReservedBytes: reserved,
		MaxUses:       rt.Delivery.TicketMaxUses,
		ExpiresAt:     exp,
	})
	if err != nil {
		return DeliveryPlan{}, err
	}

	plan := DeliveryPlan{
		TicketID:    ticket.ID,
		Mode:        mode,
		StorageID:   req.File.StorageID,
		FileName:    req.FileName,
		MimeType:    mimeType,
		SizePlain:   req.File.SizePlain,
		SizeWire:    req.File.SizeWire,
		ChunkSize:   1 << buildFileHeader(req.File).BlockLog2,
		DirectURL:   directURL,
		StreamURL:   "/api/fs/stream?ticket=" + ticket.ID,
		SettleURL:   "/api/fs/settle",
		KeyEnvelope: keyEnvelope,
		ExpiresAt:   exp,
	}
	if mode == store.DeliveryDirect {
		plan.StreamURL = ""
	}
	return plan, nil
}

// StreamTicket 向 HTTP 响应写出 Range 密文流（proxy）或解密后的 Range 明文流（proxy_decrypt）。
func (s *Service) StreamTicket(ctx context.Context, ticketID, ip string, w http.ResponseWriter, r *http.Request) error {
	ticket, err := s.DB.ConsumeDownloadTicketUse(ctx, ticketID, time.Now().Unix())
	if err != nil {
		return ErrNotFound
	}
	if ticket.IPPrefix != "" && ticket.IPPrefix != ipPrefixOf(ip) {
		return ErrForbidden
	}
	f, err := s.DB.GetFile(ctx, ticket.FileChecksum)
	if err != nil || f.Status == store.FileDisabled || f.Status == store.FilePurged {
		return ErrDisabled
	}
	managed, err := s.Storage.Get(ticket.StorageID)
	if err != nil {
		return ErrNoStorage
	}

	totalSize := f.SizePlain
	if ticket.Mode == store.DeliveryProxy {
		totalSize = f.SizeWire
	}

	start, end, isRange, err := parseSingleRange(r.Header.Get("Range"), totalSize)
	if err != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", totalSize))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return nil
	}

	length := int64(0)
	if totalSize > 0 {
		length = end - start + 1
	}

	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", "private, no-store")
	if ticket.Mode == store.DeliveryProxy {
		w.Header().Set("Content-Type", "application/octet-stream")
	} else {
		w.Header().Set("Content-Type", ticket.MimeType)
		disp := "attachment"
		if ticket.Purpose == store.PurposePreview {
			disp = "inline"
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": ticket.FileName}))
	}

	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
		if isRange {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, totalSize))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.WriteHeader(http.StatusOK)
		}
		return nil
	}

	release, err := managed.AcquireDownload(ctx)
	if err != nil {
		return err
	}
	defer release()

	var body io.ReadCloser
	if ticket.Mode == store.DeliveryProxy {
		body, _, err = managed.Store.OpenRange(ctx, f.ObjectKey, start, length)
		if err != nil {
			return err
		}
	} else {
		dek, err := s.decryptFileDEK(f)
		if err != nil {
			return err
		}
		hdr := buildFileHeader(f)
		body, err = xph.DecryptSeek(ctx, func(octx context.Context, off, ln int64) (io.ReadCloser, error) {
			rc, _, e := managed.Store.OpenRange(octx, f.ObjectKey, off, ln)
			return rc, e
		}, hdr, dek, start, length)
		if err != nil {
			return err
		}
	}
	defer body.Close()

	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	if isRange {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, totalSize))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.WriteHeader(http.StatusOK)
	}

	written, err := io.Copy(w, body)
	if written > 0 && !isRange {
		_, _ = s.SettleTicket(ctx, ticket.ID, written, ip)
	} else if written > 0 && isRange && ticket.DirectLinkID != "" {
		deltaDL := int64(0)
		if start == 0 {
			deltaDL = 1
		}
		_ = s.DB.RecordDirectLinkServe(ctx, ticket.DirectLinkID, deltaDL, written)
	}
	return err
}

// PrepareUserFileDelivery 为用户自身文件准备下载或预览交付计划。
func (s *Service) PrepareUserFileDelivery(ctx context.Context, p Principal, logicalPath string, purpose store.Purpose, preferMode store.DeliveryMode, jwk *ClientRSAJWK) (DeliveryPlan, error) {
	if p.IsGuest {
		return DeliveryPlan{}, ErrUnauthorized
	}
	if purpose == store.PurposePreview {
		if err := p.requirePerm(perm.Preview); err != nil {
			return DeliveryPlan{}, err
		}
	} else {
		purpose = store.PurposeDownload
		if err := p.requirePerm(perm.Download); err != nil {
			return DeliveryPlan{}, err
		}
	}
	if err := p.requireScope(auth.ScopeDeliveryPlan); err != nil {
		return DeliveryPlan{}, err
	}
	norm, err := p.resolveWorkspacePath(logicalPath)
	if err != nil {
		return DeliveryPlan{}, err
	}
	node, err := s.DB.GetNode(ctx, p.User.ID, norm)
	if err != nil || node.NodeType != store.NodeFile {
		return DeliveryPlan{}, ErrNotFound
	}
	f, err := s.DB.GetFile(ctx, node.FileChecksum)
	if err != nil {
		return DeliveryPlan{}, ErrNotFound
	}
	return s.PrepareDelivery(ctx, p, DeliveryRequest{
		File:        f,
		FileName:    node.Name,
		Purpose:     purpose,
		OwnerUserID: p.User.ID,
		PreferMode:  preferMode,
		ClientJWK:   jwk,
	})
}

func (s *Service) SettleTicket(ctx context.Context, ticketID string, actualBytes int64, ip string) (store.DownloadTicket, error) {
	t, err := s.DB.MarkTicketSettled(ctx, ticketID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.DownloadTicket{}, ErrNotFound
		}
		return store.DownloadTicket{}, err
	}
	if actualBytes < 0 {
		actualBytes = 0
	}
	_ = s.DB.RecordTraffic(ctx, store.TrafficLog{
		ActorType:    string(t.ActorType),
		ActorID:      t.ActorID,
		OwnerUserID:  t.OwnerUserID,
		Purpose:      string(t.Purpose),
		Mode:         string(t.Mode),
		FileChecksum: t.FileChecksum,
		Bytes:        actualBytes,
		IP:           ip,
	})
	if t.DirectLinkID != "" && actualBytes > 0 {
		_ = s.DB.RecordDirectLinkServe(ctx, t.DirectLinkID, 1, actualBytes)
	}
	if t.ShareID != "" {
		_ = s.DB.IncrementShareDownloads(ctx, t.ShareID)
		_ = s.DB.RecordShareAccess(ctx, store.ShareAccess{
			ShareID: t.ShareID, Action: string(t.Purpose), ActorType: string(t.ActorType),
			ActorID: t.ActorID, IP: ip, TargetPath: t.FileName, Bytes: actualBytes,
		})
	}
	return t, nil
}

func parseSingleRange(hdr string, total int64) (start, end int64, isRange bool, err error) {
	if hdr == "" {
		if total == 0 {
			return 0, 0, false, nil
		}
		return 0, total - 1, false, nil
	}
	if !strings.HasPrefix(hdr, "bytes=") {
		return 0, 0, true, fmt.Errorf("unsupported unit")
	}
	spec := strings.TrimPrefix(hdr, "bytes=")
	if strings.Contains(spec, ",") {
		return 0, 0, true, fmt.Errorf("multipart range not supported")
	}
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 || total == 0 {
		return 0, 0, true, fmt.Errorf("invalid range")
	}
	if parts[0] == "" {
		suffix, e := strconv.ParseInt(parts[1], 10, 64)
		if e != nil || suffix <= 0 {
			return 0, 0, true, fmt.Errorf("invalid suffix")
		}
		if suffix > total {
			suffix = total
		}
		return total - suffix, total - 1, true, nil
	}
	sVal, e := strconv.ParseInt(parts[0], 10, 64)
	if e != nil || sVal < 0 || sVal >= total {
		return 0, 0, true, fmt.Errorf("invalid start")
	}
	if parts[1] == "" {
		return sVal, total - 1, true, nil
	}
	eVal, e := strconv.ParseInt(parts[1], 10, 64)
	if e != nil || eVal < sVal {
		return 0, 0, true, fmt.Errorf("invalid end")
	}
	if eVal >= total {
		eVal = total - 1
	}
	return sVal, eVal, true, nil
}
