package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/mailin"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/mailparse"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/spf"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

var validLocalPartRe = regexp.MustCompile(`^[a-zA-Z0-9._+-]{1,64}$`)

type MailDetailView struct {
	Mailbox    store.MailboxItem     `json:"mailbox"`
	Recipients []store.MailRecipient `json:"recipients"`
	Parts      []store.MailPart      `json:"parts"`
	HTMLBody   string                `json:"htmlBody,omitempty"`
	TextBody   string                `json:"textBody,omitempty"`
}

func (s *Service) VerifyRecipient(ctx context.Context, address string, declaredSize int64) error {
	rt := s.Settings.Runtime(ctx)
	if !rt.MailEnabled() || !rt.Mail.ReceiveEnabled {
		return mailin.Reject(450, "mail service disabled")
	}
	if len(s.Storage.List()) == 0 {
		return mailin.Reject(452, "no active storage backend configured")
	}
	addr, err := s.DB.GetMailAddress(ctx, address)
	if err != nil {
		return mailin.Reject(550, "no such user here")
	}
	if addr.Status != "active" {
		return mailin.Reject(450, "mailbox temporarily unavailable")
	}
	u, err := s.DB.GetUserByID(ctx, addr.UserID)
	if err != nil || u.Status != store.UserEnabled {
		return mailin.Reject(550, "recipient inactive")
	}
	g, err := s.DB.GetUserGroup(ctx, u.GroupName)
	if err != nil || !perm.Has(g.Permissions, perm.MailAccess) {
		return mailin.Reject(550, "mailbox access denied")
	}
	if gmList, err := s.DB.ListGroupMailDomains(ctx, g.Name); err == nil {
		allowed := false
		for _, gm := range gmList {
			if gm.Domain == addr.Domain && gm.ReceiveEnabled {
				allowed = true
				break
			}
		}
		if !allowed {
			return mailin.Reject(450, "domain disabled for recipient group")
		}
	}
	quotas, _ := s.DB.GetGroupQuotas(ctx, g.Name)
	if limit, ok := quotas["mail_storage"]; ok && limit >= 0 && !perm.Has(g.Permissions, perm.BypassQuota) {
		used, err := s.DB.UserMailStorageUsed(ctx, u.ID)
		if err == nil && used+declaredSize > limit {
			return mailin.Reject(452, "insufficient mail storage quota")
		}
	}
	return nil
}

func (s *Service) CheckSender(ctx context.Context, remoteIP, helo, mailFrom string) (string, error) {
	domain := helo
	if idx := strings.LastIndex(mailFrom, "@"); idx >= 0 && idx+1 < len(mailFrom) {
		domain = mailFrom[idx+1:]
	}
	ip := net.ParseIP(strings.TrimSpace(remoteIP))
	if domain == "" || ip == nil {
		return "none", nil
	}
	res, err := spf.NewChecker(nil).Check(ctx, domain, ip)
	if err != nil {
		return "temperror", nil
	}
	return string(res), nil
}

func (s *Service) Receive(ctx context.Context, env mailin.Envelope, raw io.Reader) error {
	rt := s.Settings.Runtime(ctx)
	if !rt.MailEnabled() || !rt.Mail.ReceiveEnabled {
		return mailin.Reject(450, "mail receiving disabled")
	}
	parseTmp := filepath.Join(s.TempDir, "mail-"+store.NewID("mp"))
	parsed, cleanup, err := mailparse.Parse(raw, parseTmp)
	if err != nil {
		cleanup()
		_ = os.RemoveAll(parseTmp)
		return mailin.Reject(554, "invalid RFC822 message")
	}
	defer func() {
		cleanup()
		_ = os.RemoveAll(parseTmp)
	}()

	var targetUsers []int64
	seenU := make(map[int64]bool)
	for _, rcpt := range env.Recipients {
		if ma, err := s.DB.GetMailAddress(ctx, rcpt); err == nil && ma.Status == "active" {
			if !seenU[ma.UserID] {
				seenU[ma.UserID] = true
				targetUsers = append(targetUsers, ma.UserID)
			}
		}
	}
	if len(targetUsers) == 0 {
		return mailin.Reject(550, "no valid recipients")
	}

	var totalSize int64
	if len(parsed.Text) > 0 {
		totalSize += int64(len(parsed.Text))
	}
	if len(parsed.HTML) > 0 {
		totalSize += int64(len(parsed.HTML))
	}
	for _, pt := range parsed.Parts {
		totalSize += pt.Size
	}

	// 按 RFC Message-ID 幂等去重
	if parsed.MessageID != "" {
		if existing, err := s.DB.FindMessageByRFCID(ctx, parsed.MessageID); err == nil {
			for _, uid := range targetUsers {
				_ = s.DB.EnsureMailboxDelivery(ctx, existing.ID, uid, existing.SizePlain)
			}
			return nil
		}
	}

	var parts []store.MailPart
	seq := 0
	if len(parsed.Text) > 0 {
		f, err := s.ingestEncryptedBlob(ctx, 0, "", "", int64(len(parsed.Text)), bytes.NewReader(parsed.Text))
		if err != nil {
			return mailin.Reject(451, "storage unavailable")
		}
		parts = append(parts, store.MailPart{
			Seq: seq, Kind: "body", FileName: "body.txt", ContentType: "text/plain; charset=utf-8",
			SizePlain: f.SizePlain, FileChecksum: f.Checksum,
		})
		seq++
	}
	if len(parsed.HTML) > 0 {
		f, err := s.ingestEncryptedBlob(ctx, 0, "", "", int64(len(parsed.HTML)), bytes.NewReader(parsed.HTML))
		if err != nil {
			return mailin.Reject(451, "storage unavailable")
		}
		parts = append(parts, store.MailPart{
			Seq: seq, Kind: "body", FileName: "body.html", ContentType: "text/html; charset=utf-8",
			SizePlain: f.SizePlain, FileChecksum: f.Checksum,
		})
		seq++
	}
	attachCnt := 0
	for _, pt := range parsed.Parts {
		fh, err := os.Open(pt.Path)
		if err != nil {
			return mailin.Reject(451, "read part failed")
		}
		f, encErr := s.ingestEncryptedBlob(ctx, 0, "", "", pt.Size, fh)
		_ = fh.Close()
		if encErr != nil {
			return mailin.Reject(451, "storage unavailable")
		}
		kind := string(pt.Kind)
		if kind == "" {
			kind = "attachment"
		}
		if kind == "attachment" {
			attachCnt++
		}
		parts = append(parts, store.MailPart{
			Seq: seq, Kind: kind, FileName: pt.FileName, ContentType: pt.ContentType,
			ContentID: pt.ContentID, SizePlain: f.SizePlain, FileChecksum: f.Checksum,
		})
		seq++
	}

	recips := parseMailRecipients(parsed.ToRaw, "to", 0)
	recips = append(recips, parseMailRecipients(parsed.CcRaw, "cc", len(recips))...)
	if len(recips) == 0 {
		for idx, addr := range env.Recipients {
			recips = append(recips, store.MailRecipient{Kind: "to", Address: addr, Seq: idx})
		}
	}

	snippet := makeSnippet(string(parsed.Text), string(parsed.HTML))
	sentAt := parsed.SentAt.Unix()
	if sentAt <= 0 {
		sentAt = time.Now().Unix()
	}
	msg := store.MailMessage{
		MessageID:       parsed.MessageID,
		FromName:        parsed.FromName,
		FromAddress:     parsed.FromAddress,
		Subject:         parsed.Subject,
		Snippet:         snippet,
		SentAt:          sentAt,
		ThreadRoot:      parsed.ThreadRoot,
		InReplyTo:       parsed.InReplyTo,
		SizePlain:       totalSize,
		AttachmentCount: attachCnt,
		SPFResult:       env.SPFResult,
	}
	if _, err := s.DB.StoreInboundMailTx(ctx, msg, recips, parts, targetUsers); err != nil {
		return mailin.Reject(451, "store message failed")
	}
	return nil
}

func parseMailRecipients(raw, kind string, baseSeq int) []store.MailRecipient {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	addrs, err := mail.ParseAddressList(raw)
	if err != nil {
		return nil
	}
	out := make([]store.MailRecipient, 0, len(addrs))
	for i, a := range addrs {
		out = append(out, store.MailRecipient{
			Kind: kind, Name: a.Name, Address: strings.ToLower(a.Address), Seq: baseSeq + i,
		})
	}
	return out
}

func makeSnippet(plain, html string) string {
	s := strings.TrimSpace(plain)
	if s == "" {
		s = strings.TrimSpace(html)
	}
	runes := []rune(strings.Join(strings.Fields(s), " "))
	if len(runes) > 160 {
		return string(runes[:160]) + "..."
	}
	return string(runes)
}

func (s *Service) requireMailAccess(ctx context.Context, p Principal) error {
	if p.IsGuest {
		return ErrUnauthorized
	}
	if !s.Settings.Runtime(ctx).MailEnabled() {
		return ErrDisabled
	}
	return p.requirePerm(perm.MailAccess)
}

func (s *Service) ListAvailableMailDomains(ctx context.Context, p Principal) ([]string, error) {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return nil, err
	}
	if err := p.requireScope(auth.ScopeMailRead); err != nil {
		return nil, err
	}
	gmList, err := s.DB.ListGroupMailDomains(ctx, p.Group.Name)
	if err != nil {
		return nil, err
	}
	var domains []string
	for _, g := range gmList {
		if g.ReceiveEnabled {
			domains = append(domains, g.Domain)
		}
	}
	return domains, nil
}

func (s *Service) BindMyMailAddress(ctx context.Context, p Principal, localPart, domain string) (store.MailAddress, error) {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return store.MailAddress{}, err
	}
	if err := p.requireScope(auth.ScopeMailWrite); err != nil {
		return store.MailAddress{}, err
	}
	localPart = strings.ToLower(strings.TrimSpace(localPart))
	domain = strings.ToLower(strings.TrimSpace(domain))
	if !validLocalPartRe.MatchString(localPart) {
		return store.MailAddress{}, fmt.Errorf("%w: 邮箱前缀不合法", ErrBadRequest)
	}
	allowed, err := s.ListAvailableMailDomains(ctx, p)
	if err != nil {
		return store.MailAddress{}, err
	}
	ok := false
	for _, d := range allowed {
		if d == domain {
			ok = true
			break
		}
	}
	if !ok {
		return store.MailAddress{}, fmt.Errorf("%w: 当前用户组无权绑定该域名", ErrForbidden)
	}
	addr, err := s.DB.BindMailAddress(ctx, p.User.ID, localPart, domain)
	if errors.Is(err, store.ErrConflict) {
		return store.MailAddress{}, fmt.Errorf("%w: 邮箱地址已被占用", ErrConflict)
	}
	return addr, err
}

func (s *Service) RequestUnbindMail(ctx context.Context, p Principal, address, reason string) (store.MailUnbindRequest, error) {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return store.MailUnbindRequest{}, err
	}
	if err := p.requireScope(auth.ScopeMailWrite); err != nil {
		return store.MailUnbindRequest{}, err
	}
	ma, err := s.DB.GetMailAddress(ctx, address)
	if err != nil || ma.UserID != p.User.ID {
		return store.MailUnbindRequest{}, ErrNotFound
	}
	return s.DB.CreateUnbindRequest(ctx, p.User.ID, ma.Address, reason)
}

func (s *Service) ListMyMailbox(ctx context.Context, p Principal, status string, starred, unread bool, query string, limit, offset int) ([]store.MailboxItem, int64, error) {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return nil, 0, err
	}
	if err := p.requireScope(auth.ScopeMailRead); err != nil {
		return nil, 0, err
	}
	return s.DB.ListMailboxMessages(ctx, p.User.ID, status, starred, unread, query, limit, offset)
}

func (s *Service) GetMyMailDetail(ctx context.Context, p Principal, messageID string) (MailDetailView, error) {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return MailDetailView{}, err
	}
	if err := p.requireScope(auth.ScopeMailRead); err != nil {
		return MailDetailView{}, err
	}
	mb, recips, parts, err := s.DB.GetMailboxDetail(ctx, p.User.ID, messageID)
	if err != nil {
		return MailDetailView{}, ErrNotFound
	}
	if !mb.IsRead {
		t := true
		_ = s.DB.UpdateMailboxFlags(ctx, p.User.ID, messageID, &t, nil)
		mb.IsRead = true
	}
	view := MailDetailView{Mailbox: mb, Recipients: recips, Parts: parts}
	for _, pt := range parts {
		if pt.Kind != "body" {
			continue
		}
		plain, err := s.readDecryptedFileBytes(ctx, pt.FileChecksum)
		if err != nil {
			continue
		}
		if strings.Contains(pt.ContentType, "html") {
			view.HTMLBody = string(plain)
		} else {
			view.TextBody = string(plain)
		}
	}
	return view, nil
}

func (s *Service) readDecryptedFileBytes(ctx context.Context, checksum string) ([]byte, error) {
	f, err := s.DB.GetFile(ctx, checksum)
	if err != nil || f.Status == store.FilePurged {
		return nil, ErrNotFound
	}
	managed, err := s.Storage.Get(f.StorageID)
	if err != nil {
		return nil, ErrNoStorage
	}
	dek, err := s.decryptFileDEK(f)
	if err != nil {
		return nil, err
	}
	hdr := buildFileHeader(f)
	rc, err := xphSeekWhole(ctx, managed, f.ObjectKey, hdr, dek, f.SizePlain)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

func (s *Service) PrepareMailPartDelivery(ctx context.Context, p Principal, messageID string, partID int64, purpose store.Purpose, preferMode store.DeliveryMode, jwk *ClientRSAJWK) (DeliveryPlan, error) {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return DeliveryPlan{}, err
	}
	pt, err := s.DB.GetMailPartForUser(ctx, p.User.ID, messageID, partID)
	if err != nil {
		return DeliveryPlan{}, ErrNotFound
	}
	f, err := s.DB.GetFile(ctx, pt.FileChecksum)
	if err != nil {
		return DeliveryPlan{}, ErrNotFound
	}
	return s.PrepareDelivery(ctx, p, DeliveryRequest{
		File: f, FileName: pt.FileName, MimeType: pt.ContentType, Purpose: purpose,
		OwnerUserID: p.User.ID, PreferMode: preferMode, ClientJWK: jwk,
	})
}

func (s *Service) SaveMailPartToDrive(ctx context.Context, p Principal, messageID string, partID int64, parentPath, conflict string) (store.UserNode, error) {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return store.UserNode{}, err
	}
	if err := p.requirePerm(perm.ManageOwnNodes); err != nil {
		return store.UserNode{}, err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return store.UserNode{}, err
	}
	pt, err := s.DB.GetMailPartForUser(ctx, p.User.ID, messageID, partID)
	if err != nil {
		return store.UserNode{}, ErrNotFound
	}
	if err := s.checkUserStorageQuota(ctx, p, pt.SizePlain); err != nil {
		return store.UserNode{}, err
	}
	parent, err := p.resolveWorkspacePath(parentPath)
	if err != nil {
		return store.UserNode{}, err
	}
	fileName := pt.FileName
	if fileName == "" {
		fileName = fmt.Sprintf("attachment-%d.bin", pt.ID)
	}
	target, overwrite, err := s.resolveUniqueTargetPath(ctx, p.User.ID, parent, fileName, conflict)
	if err != nil {
		return store.UserNode{}, err
	}
	rt := s.Settings.Runtime(ctx)
	return s.DB.PutFileNode(ctx, p.User.ID, target, pt.FileChecksum, pt.SizePlain, overwrite, rt.Archive.RetentionDays)
}

func (s *Service) UpdateMyMailboxFlags(ctx context.Context, p Principal, messageID string, isRead, isStarred *bool, status *string) error {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return err
	}
	if err := p.requireScope(auth.ScopeMailWrite); err != nil {
		return err
	}
	if isRead != nil || isStarred != nil {
		if err := s.DB.UpdateMailboxFlags(ctx, p.User.ID, messageID, isRead, isStarred); err != nil {
			return ErrNotFound
		}
	}
	if status != nil {
		if *status != "normal" && *status != "archived" && *status != "released" {
			return ErrBadRequest
		}
		purgeDays := s.Settings.Runtime(ctx).Mail.ArchivePurgeDays
		if err := s.DB.UpdateMailboxStatus(ctx, p.User.ID, messageID, *status, purgeDays); err != nil {
			return ErrNotFound
		}
	}
	return nil
}
