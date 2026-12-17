package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/netip"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/clientip"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/xph"
)

// DeliveryPlan 描述一次文件/附件/分享的交付方案（direct / proxy / proxy_decrypt）。
type DeliveryPlan struct {
	TicketID             string             `json:"ticketId"`
	Purpose              store.Purpose      `json:"purpose"`
	Mode                 store.DeliveryMode `json:"mode"`
	FileName             string             `json:"fileName"`
	MimeType             string             `json:"mimeType"`
	Checksum             string             `json:"checksum"`
	SizePlain            int64              `json:"sizePlain"`
	SizeWire             int64              `json:"sizeWire"`
	ChunkLog2            int                `json:"chunkLog2"`
	NoncePrefix          uint32             `json:"noncePrefix"`
	ReservedBytes        int64              `json:"reservedBytes"`
	ContentForm          string             `json:"contentForm"`
	DirectURL            string             `json:"directUrl,omitempty"`
	StreamURL            string             `json:"streamUrl,omitempty"`
	SettleURL            string             `json:"settleUrl"`
	KeyEnvelope          string             `json:"keyEnvelope,omitempty"`
	LocalDecryptMaxBytes int64              `json:"localDecryptMaxBytes"`
	ExpiresAt            int64              `json:"expiresAt"`
}

type DeliveryRequest struct {
	File            store.File
	FileName        string
	MimeType        string
	Purpose         store.Purpose
	OwnerUserID     int64
	ShareID         string
	PickupCode      string
	PreferMode      store.DeliveryMode
	ClientPublicKey string
	ClientIP        string
}

func wrapDEKForClientPublicKey(dek []byte, rawSPKI string) (string, error) {
	rawSPKI = strings.TrimSpace(rawSPKI)
	if rawSPKI == "" {
		return "", fmt.Errorf("%w: 客户端公钥不能为空", ErrBadRequest)
	}
	der, err := base64.StdEncoding.DecodeString(rawSPKI)
	if err != nil {
		if urlDer, uerr := base64.RawURLEncoding.DecodeString(rawSPKI); uerr == nil {
			der = urlDer
		} else {
			return "", fmt.Errorf("%w: 客户端公钥 Base64 解码失败", ErrBadRequest)
		}
	}
	parsed, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return "", fmt.Errorf("%w: 客户端公钥 SPKI 格式无效", ErrBadRequest)
	}
	pub, ok := parsed.(*rsa.PublicKey)
	if !ok {
		return "", fmt.Errorf("%w: 客户端公钥必须为 RSA 类型", ErrBadRequest)
	}
	bits := pub.N.BitLen()
	if bits < 2048 || bits > 4096 || pub.E < 3 || pub.E%2 == 0 {
		return "", fmt.Errorf("%w: RSA 公钥参数不合法（需 2048~4096 位且指数为 >=3 的奇数）", ErrBadRequest)
	}
	wrapped, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, pub, dek, nil)
	if err != nil {
		return "", fmt.Errorf("%w: RSA 密钥加密失败: %v", ErrBadRequest, err)
	}
	return base64.StdEncoding.EncodeToString(wrapped), nil
}

func ipPrefixOf(ipStr string) string {
	return clientip.Prefix(ipAddrOrInvalid(ipStr), 24, 64)
}

func isActiveWebMimeType(mimeType string) bool {
	mt, _, err := mime.ParseMediaType(mimeType)
	if err != nil {
		mt = strings.ToLower(strings.TrimSpace(mimeType))
	}
	mt = strings.ToLower(mt)
	switch mt {
	case "text/html", "application/xhtml+xml", "image/svg+xml",
		"text/javascript", "application/javascript", "application/ecmascript":
		return true
	default:
		return false
	}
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

func trafficBillingTarget(p Principal) (store.ActorType, string) {
	if !p.IsGuest {
		return store.ActorUser, formatInt64(p.User.ID)
	}
	return p.ActorType(), p.ActorID()
}

func (s *Service) checkAndReserveTraffic(ctx context.Context, p Principal, size int64) (int64, error) {
	if size <= 0 {
		return 0, nil
	}
	group := p.Group
	quotas := p.Quotas
	if group.Name == "" {
		groupName := perm.GroupGuest
		if !p.IsGuest {
			groupName = p.User.GroupName
		}
		group, _ = s.DB.GetUserGroup(ctx, groupName)
		quotas, _ = s.DB.GetGroupQuotas(ctx, groupName)
	}
	if perm.Has(group.Permissions, perm.BypassQuota) {
		return 0, nil
	}

	now := time.Now().UTC()
	dayPeriod := now.Format("2006-01-02")
	monthPeriod := now.Format("2006-01")
	targetType, targetID := trafficBillingTarget(p)

	if err := s.DB.ReserveTrafficQuotaTx(ctx, targetType, targetID, dayPeriod, monthPeriod, quotas["traffic_daily"], quotas["traffic_monthly"], size); err != nil {
		if errors.Is(err, store.ErrQuotaExceeded) {
			return 0, fmt.Errorf("%w: %v", ErrQuotaExceeded, err)
		}
		return 0, err
	}
	return size, nil
}

func (s *Service) refundTraffic(ctx context.Context, p Principal, size int64) {
	if size <= 0 {
		return
	}
	now := time.Now().UTC()
	dayPeriod := now.Format("2006-01-02")
	monthPeriod := now.Format("2006-01")
	targetType, targetID := trafficBillingTarget(p)
	_ = s.DB.AddQuotaUsage(ctx, targetType, targetID, "traffic_daily", dayPeriod, -size)
	_ = s.DB.AddQuotaUsage(ctx, targetType, targetID, "traffic_monthly", monthPeriod, -size)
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
	if err != nil {
		return DeliveryPlan{}, fmt.Errorf("%w: 文件所在存储池不可用", ErrDisabled)
	}

	billingUserID := int64(0)
	if !p.IsGuest {
		billingUserID = p.User.ID
	}

	rt := s.Settings.Runtime(ctx)

	hasClientKey := strings.TrimSpace(req.ClientPublicKey) != ""
	policy := managed.Config.EffectiveDeliveryPolicy()
	canDirect := managed.Config.CanPresign() && req.File.SyncState != store.FileSyncCached

	var mode store.DeliveryMode
	switch {
	case req.PreferMode == store.DeliveryProxyDecrypt:
		mode = store.DeliveryProxyDecrypt
	case policy == storage.DeliveryProxyDecryptOnly || !hasClientKey:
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
	if req.Purpose == store.PurposeDownload &&
		mode != store.DeliveryProxyDecrypt &&
		rt.Delivery.LocalDecryptMaxBytes > 0 &&
		req.File.SizePlain > rt.Delivery.LocalDecryptMaxBytes {
		mode = store.DeliveryProxyDecrypt
	}

	var keyEnvelope string
	if mode == store.DeliveryDirect || mode == store.DeliveryProxy {
		dek, err := s.decryptFileDEK(req.File)
		if err != nil {
			return DeliveryPlan{}, err
		}
		keyEnvelope, err = wrapDEKForClientPublicKey(dek, req.ClientPublicKey)
		if err != nil {
			return DeliveryPlan{}, err
		}
	}

	bindIP := p.IP
	if p.APIKeyID != "" && strings.TrimSpace(req.ClientIP) != "" {
		rawClientIP := strings.TrimSpace(req.ClientIP)
		if _, perr := netip.ParseAddr(rawClientIP); perr != nil {
			return DeliveryPlan{}, fmt.Errorf("%w: clientIp 格式无效", ErrBadRequest)
		}
		bindIP = rawClientIP
	}

	// 在 JWK、clientIp 等参数验证无误后再扣除/预占流量配额，避免无效请求白白扣减用户额度。
	reserved, err := s.checkAndReserveTraffic(ctx, p, req.File.SizePlain)
	if err != nil {
		return DeliveryPlan{}, err
	}

	shareDownReserved := false
	if req.ShareID != "" && req.Purpose == store.PurposeDownload {
		if err := s.DB.TryIncrementShareDownloads(ctx, req.ShareID); err != nil {
			s.refundTraffic(ctx, p, reserved)
			if errors.Is(err, store.ErrConflict) {
				return DeliveryPlan{}, fmt.Errorf("%w: 分享下载次数已达上限", ErrForbidden)
			}
			return DeliveryPlan{}, err
		}
		shareDownReserved = true
	}

	ttl := rt.Delivery.TicketTTL
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	exp := time.Now().Add(ttl).Unix()
	mimeType := detectMimeType(req.FileName, req.MimeType)

	var directURL string

	if mode == store.DeliveryDirect {
		presigner, ok := managed.Store.(storage.Presigner)
		if !ok {
			mode = store.DeliveryProxy
		} else {
			presignTTL := ttl
			if managed.Config.Object != nil && managed.Config.Object.PresignTTLSeconds > 0 {
				presignTTL = time.Duration(managed.Config.Object.PresignTTLSeconds) * time.Second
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
		IPPrefix:      ipPrefixOf(bindIP),
		ShareID:       req.ShareID,
		PickupCode:    req.PickupCode,
		ReservedBytes: reserved,
		MaxUses:       rt.Delivery.TicketMaxUses,
		ExpiresAt:     exp,
	})
	if err != nil {
		if shareDownReserved {
			_ = s.DB.DecrementShareDownloads(ctx, req.ShareID)
		}
		s.refundTraffic(ctx, p, reserved)
		return DeliveryPlan{}, err
	}

	chunkLog2 := req.File.EncChunkLog2
	if chunkLog2 == 0 {
		chunkLog2 = int(xph.DefaultBlockLog2)
	}
	contentForm := "ciphertext"
	if mode == store.DeliveryProxyDecrypt {
		contentForm = "plaintext"
	}
	plan := DeliveryPlan{
		TicketID:             ticket.ID,
		Purpose:              req.Purpose,
		Mode:                 mode,
		FileName:             req.FileName,
		MimeType:             mimeType,
		Checksum:             req.File.Checksum,
		SizePlain:            req.File.SizePlain,
		SizeWire:             req.File.SizeWire,
		ChunkLog2:            chunkLog2,
		NoncePrefix:          uint32(req.File.EncNoncePrefix),
		ReservedBytes:        reserved,
		ContentForm:          contentForm,
		DirectURL:            directURL,
		StreamURL:            "/api/fs/stream?ticket=" + ticket.ID,
		SettleURL:            "/api/fs/settle",
		KeyEnvelope:          keyEnvelope,
		LocalDecryptMaxBytes: rt.Delivery.LocalDecryptMaxBytes,
		ExpiresAt:            exp,
	}
	if mode == store.DeliveryDirect {
		plan.StreamURL = ""
	}
	return plan, nil
}

func (s *Service) streamFileResponse(
	ctx context.Context, w http.ResponseWriter, r *http.Request,
	managed *storage.ManagedStore, f store.File,
	mode store.DeliveryMode, ticketID string, purpose store.Purpose, fileName, mimeType string,
	start, end, totalSize int64, isRange bool,
) (written int64, copyErr error, preErr error) {
	length := int64(0)
	if totalSize > 0 {
		length = end - start + 1
	}

	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("X-XPH-Content-SHA256", f.Checksum)
	if ticketID != "" {
		w.Header().Set("X-XPH-Ticket", ticketID)
	}
	if mode == store.DeliveryProxy {
		w.Header().Set("X-XPH-Content-Form", "ciphertext")
		w.Header().Set("Content-Type", "application/octet-stream")
	} else {
		w.Header().Set("X-XPH-Content-Form", "plaintext")
		w.Header().Set("Content-Type", mimeType)
		disp := "attachment"
		if purpose == store.PurposePreview && !isActiveWebMimeType(mimeType) {
			disp = "inline"
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": fileName}))
	}

	writeStatus := func() {
		w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
		if isRange {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, totalSize))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.WriteHeader(http.StatusOK)
		}
	}

	if r.Method == http.MethodHead {
		writeStatus()
		return 0, nil, nil
	}

	release, err := managed.AcquireDownload(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer release()

	var body io.ReadCloser
	if mode == store.DeliveryProxy {
		body, _, err = s.openFileRange(ctx, managed, f, start, length)
	} else {
		dek, derr := s.decryptFileDEK(f)
		if derr != nil {
			return 0, nil, derr
		}
		hdr := buildFileHeader(f)
		body, err = xph.DecryptSeek(ctx, func(octx context.Context, off, ln int64) (io.ReadCloser, error) {
			rc, _, e := s.openFileRange(octx, managed, f, off, ln)
			return rc, e
		}, hdr, dek, start, length)
	}
	if err != nil {
		return 0, nil, err
	}
	defer body.Close()

	writeStatus()

	written, copyErr = io.Copy(w, body)
	return written, copyErr, nil
}

// StreamTicket 向 HTTP 响应写出 Range 密文流（proxy）或解密后的 Range 明文流（proxy_decrypt）。
func (s *Service) StreamTicket(ctx context.Context, ticketID, ip string, w http.ResponseWriter, r *http.Request) error {
	now := time.Now().Unix()
	ticket, err := s.DB.GetDownloadTicket(ctx, ticketID)
	if err != nil || ticket.ExpiresAt <= now {
		return ErrNotFound
	}
	if ticket.Mode == store.DeliveryDirect {
		return ErrBadRequest
	}
	if ticket.IPPrefix != "" && ticket.IPPrefix != ipPrefixOf(ip) {
		return ErrForbidden
	}
	hasRange := r.Header.Get("Range") != ""
	if r.Method == http.MethodHead {
		if ticket.MaxUses <= 0 || ticket.Uses >= ticket.MaxUses {
			return ErrNotFound
		}
	} else if !hasRange || ticket.Uses == 0 {
		ticket, err = s.DB.ConsumeDownloadTicketUse(ctx, ticketID, now)
		if err != nil {
			return ErrNotFound
		}
	} else {
		ticket, err = s.DB.ConsumeDownloadTicketRangeUse(ctx, ticketID, now)
		if err != nil {
			return ErrNotFound
		}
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

	written, copyErr, preErr := s.streamFileResponse(
		ctx, w, r, managed, f,
		ticket.Mode, ticket.ID, ticket.Purpose, ticket.FileName, ticket.MimeType,
		start, end, totalSize, isRange,
	)
	if preErr != nil {
		return preErr
	}
	if r.Method == http.MethodHead {
		return nil
	}

	if (copyErr == nil || written > 0) && (ticket.Mode == store.DeliveryProxyDecrypt || !isRange) {
		_, _ = s.settleTicketRecord(ctx, ticket, f.SizePlain, f.SizeWire, written, ip)
	}
	if copyErr != nil {
		// 响应头与字节流已写出，切忌再次返回给 HTTP handler 触发 writeErr 二次写 JSON。
		log.Printf("[WARN] stream ticket=%s interrupted after %d bytes: %v", ticket.ID, written, copyErr)
	}
	return nil
}

// PrepareUserFileDelivery 为用户自身文件准备下载或预览交付计划。
func (s *Service) PrepareUserFileDelivery(ctx context.Context, p Principal, logicalPath string, purpose store.Purpose, preferMode store.DeliveryMode, clientPublicKey, clientIP string) (DeliveryPlan, error) {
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
		File:            f,
		FileName:        node.Name,
		Purpose:         purpose,
		OwnerUserID:     p.User.ID,
		PreferMode:      preferMode,
		ClientPublicKey: clientPublicKey,
		ClientIP:        clientIP,
	})
}

func (s *Service) SettleTicket(ctx context.Context, p Principal, ticketID string, actualBytes int64, ip string) (store.DownloadTicket, error) {
	cur, err := s.DB.GetDownloadTicket(ctx, ticketID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.DownloadTicket{}, ErrNotFound
		}
		return store.DownloadTicket{}, err
	}
	if cur.Mode == store.DeliveryProxyDecrypt {
		return store.DownloadTicket{}, fmt.Errorf("%w: 明文流由服务端自动结算，不接受客户端回执", ErrForbidden)
	}
	ipMatch := cur.IPPrefix == "" || cur.IPPrefix == ipPrefixOf(ip)
	callerMatch := !p.IsGuest && cur.ActorType == p.ActorType() && cur.ActorID == p.ActorID()
	if !ipMatch && !callerMatch {
		return store.DownloadTicket{}, ErrForbidden
	}
	if actualBytes <= 0 && cur.ReservedBytes > 0 {
		actualBytes = cur.ReservedBytes
	}
	var sizePlain, sizeWire int64
	if f, ferr := s.DB.GetFile(ctx, cur.FileChecksum); ferr == nil {
		sizePlain = f.SizePlain
		sizeWire = f.SizeWire
	}
	return s.settleTicketRecord(ctx, cur, sizePlain, sizeWire, actualBytes, ip)
}

func (s *Service) settleTicketRecord(ctx context.Context, cur store.DownloadTicket, sizePlain, sizeWire, actualBytes int64, ip string) (store.DownloadTicket, error) {
	maxCap := cur.ReservedBytes
	if sizeWire > maxCap {
		maxCap = sizeWire
	}
	if sizePlain > maxCap {
		maxCap = sizePlain
	}
	if actualBytes < 0 {
		actualBytes = 0
	}
	if maxCap > 0 && actualBytes > maxCap {
		actualBytes = maxCap
	}

	newlySettled, err := s.DB.MarkTicketSettled(ctx, cur.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.DownloadTicket{}, ErrNotFound
		}
		return store.DownloadTicket{}, err
	}
	if !newlySettled {
		return cur, nil
	}
	cur.Settled = true
	_ = s.DB.RecordTraffic(ctx, store.TrafficLog{
		ActorType:    string(cur.ActorType),
		ActorID:      cur.ActorID,
		OwnerUserID:  cur.OwnerUserID,
		Purpose:      string(cur.Purpose),
		Mode:         string(cur.Mode),
		FileChecksum: cur.FileChecksum,
		Bytes:        actualBytes,
		IP:           ip,
	})
	if cur.ShareID != "" {
		_ = s.DB.RecordShareAccess(ctx, store.ShareAccess{
			ShareID: cur.ShareID, Action: string(cur.Purpose), ActorType: string(cur.ActorType),
			ActorID: cur.ActorID, IP: ip, TargetPath: cur.FileName, Bytes: actualBytes,
		})
	}
	return cur, nil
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
