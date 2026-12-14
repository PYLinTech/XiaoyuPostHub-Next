package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/mailauth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/mailin"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/mailparse"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/smtpd"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/spf"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/xph"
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
	if !s.HasActiveStorage() {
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
	gmList, err := s.DB.ListGroupMailDomains(ctx, g.Name)
	if err != nil {
		return mailin.Reject(451, "temporary domain lookup error")
	}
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
	quotas, _ := s.DB.GetGroupQuotas(ctx, g.Name)
	if limit, ok := quotas["mail_storage"]; ok && limit != nil && !perm.Has(g.Permissions, perm.BypassQuota) {
		used, err := s.DB.UserMailStorageUsed(ctx, u.ID)
		if err != nil {
			return mailin.Reject(451, "temporary quota lookup error")
		}
		if used+declaredSize > *limit {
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
	spfCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	res := spf.NewChecker(nil).Check(spfCtx, domain, ip)
	return string(res), nil
}

func (s *Service) recordInboundOutcome(ctx context.Context, env mailin.Envelope, authOut mailauth.MessageOutcome, rfcMsgID string, sizeBytes int64, start time.Time, rerr error, dupOnly bool) {
	durMs := time.Since(start).Milliseconds()
	code := 250
	outcome := "delivered"
	detail := "queued"
	if dupOnly {
		detail = "duplicate message-id ignored"
	} else if rerr != nil {
		if se := mailin.AsStatusError(rerr); se != nil {
			code = se.Code
			detail = se.Message
		} else {
			code = 451
			detail = rerr.Error()
		}
		if code >= 500 {
			outcome = "rejected"
		} else {
			outcome = "temp_error"
		}
	}

	log.Printf("[SMTP] conn=%s ip=%s helo=%q tls=%v from=%q rcpt=%q code=%d outcome=%s spf=%s dkim=%s dmarc=%s size=%d dur=%dms msg=%q detail=%q",
		env.ConnID, env.RemoteIP, env.Helo, env.TLSUsed, env.MailFrom, strings.Join(env.Recipients, ","),
		code, outcome, env.SPFResult, authOut.DKIM.Result, authOut.DMARC.Result, sizeBytes, durMs, rfcMsgID, detail,
	)

	logCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_ = s.DB.InsertMailInboundLog(logCtx, store.MailInboundLog{
		ConnID:      env.ConnID,
		RemoteIP:    env.RemoteIP,
		Helo:        env.Helo,
		TLSUsed:     env.TLSUsed,
		MailFrom:    env.MailFrom,
		Recipients:  strings.Join(env.Recipients, ","),
		Stage:       "data",
		Code:        code,
		Outcome:     outcome,
		SPFResult:   env.SPFResult,
		DKIMResult:  authOut.DKIM.Result,
		DMARCResult: authOut.DMARC.Result,
		MessageID:   rfcMsgID,
		Detail:      detail,
		SizeBytes:   sizeBytes,
		DurationMS:  durMs,
	})
}

// HandleSMTPEvent 记录 SMTP 协议层连接拒收、STARTTLS、MAIL/RCPT 拒收与投递完成日志。
func (s *Service) HandleSMTPEvent(ctx context.Context, ev smtpd.Event) {
	if ev.Stage == "starttls" {
		if ev.Code == 220 {
			log.Printf("[SMTP] conn=%s ip=%s helo=%q stage=starttls code=220 version=%s cipher=%s",
				ev.ConnID, ev.RemoteIP, ev.Helo, ev.TLSVersion, ev.TLSCipher)
			return
		}
		log.Printf("[SMTP] conn=%s ip=%s helo=%q stage=starttls code=%d err=%q",
			ev.ConnID, ev.RemoteIP, ev.Helo, ev.Code, ev.Message)
	} else if ev.Stage != "data_ok" && ev.Stage != "data_receive_reject" {
		log.Printf("[SMTP] conn=%s ip=%s helo=%q tls=%v stage=%s code=%d from=%q rcpt=%q spf=%s msg=%q",
			ev.ConnID, ev.RemoteIP, ev.Helo, ev.TLS, ev.Stage, ev.Code, ev.MailFrom, ev.Recipient, ev.SPF, ev.Message)
	}

	// data_ok / data_receive_reject 已由 Receive 带着完整 DKIM/DMARC/MessageID 落库，避免重复计数。
	if ev.Stage == "data_ok" || ev.Stage == "data_receive_reject" {
		return
	}

	outcome := "rejected"
	if ev.Code >= 400 && ev.Code < 500 {
		outcome = "temp_error"
	}
	rcpt := ev.Recipient
	if rcpt == "" && len(ev.Recipients) > 0 {
		rcpt = strings.Join(ev.Recipients, ",")
	}
	logCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_ = s.DB.InsertMailInboundLog(logCtx, store.MailInboundLog{
		ConnID:     ev.ConnID,
		RemoteIP:   ev.RemoteIP,
		Helo:       ev.Helo,
		TLSUsed:    ev.TLS,
		MailFrom:   ev.MailFrom,
		Recipients: rcpt,
		Stage:      ev.Stage,
		Code:       ev.Code,
		Outcome:    outcome,
		SPFResult:  ev.SPF,
		Detail:     ev.Message,
		SizeBytes:  ev.Bytes,
		DurationMS: ev.Duration.Milliseconds(),
	})
}

func (s *Service) Receive(ctx context.Context, env mailin.Envelope, raw io.Reader) (retErr error) {
	start := time.Now()
	var (
		authOut   mailauth.MessageOutcome
		rfcMsgID  string
		totalSize int64
		dupOnly   bool
	)
	defer func() {
		s.recordInboundOutcome(ctx, env, authOut, rfcMsgID, totalSize, start, retErr, dupOnly)
	}()

	rt := s.Settings.Runtime(ctx)
	if !rt.MailEnabled() || !rt.Mail.ReceiveEnabled {
		return mailin.Reject(450, "mail receiving disabled")
	}
	parseTmp := filepath.Join(s.TempDir, "mail-"+store.NewID("mp"))
	if err := os.MkdirAll(parseTmp, 0o700); err != nil {
		return mailin.Reject(451, "local spool unavailable")
	}
	defer func() {
		_ = os.RemoveAll(parseTmp)
	}()

	rs, seekable := raw.(io.ReadSeeker)
	if !seekable {
		spoolPath := filepath.Join(parseTmp, "raw.eml")
		sf, err := os.OpenFile(spoolPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
		if err != nil {
			return mailin.Reject(451, "local spool unavailable")
		}
		defer sf.Close()
		if _, err := io.Copy(sf, raw); err != nil {
			return mailin.Reject(451, "read message failed")
		}
		if _, err := sf.Seek(0, io.SeekStart); err != nil {
			return mailin.Reject(451, "local spool error")
		}
		rs = sf
	} else if _, err := rs.Seek(0, io.SeekStart); err != nil {
		return mailin.Reject(451, "local spool error")
	}

	authCtx, authCancel := context.WithTimeout(ctx, 15*time.Second)
	authOut, _ = mailauth.EvaluateMessage(authCtx, s.MailAuthResolver, rs, env.SPFResult, env.MailFrom, time.Now())
	authCancel()

	switch rt.Mail.AuthPolicy {
	case settings.MailAuthRejectDMARC:
		if authOut.DMARC.Result == mailauth.ResultFail && authOut.DMARC.EffectivePolicy == mailauth.PolicyReject {
			return mailin.Reject(550, "5.7.1 Message rejected by DMARC policy")
		}
	case settings.MailAuthRejectStrict:
		if strings.EqualFold(env.SPFResult, "fail") ||
			(authOut.DMARC.Result == mailauth.ResultFail &&
				(authOut.DMARC.EffectivePolicy == mailauth.PolicyReject || authOut.DMARC.EffectivePolicy == mailauth.PolicyQuarantine)) {
			return mailin.Reject(550, "5.7.1 Message rejected by sender authentication policy")
		}
	}

	if _, err := rs.Seek(0, io.SeekStart); err != nil {
		return mailin.Reject(451, "local spool error")
	}
	parsed, cleanup, err := mailparse.Parse(rs, parseTmp)
	if err != nil {
		return mailin.Reject(554, "invalid RFC822 message")
	}
	defer cleanup()
	rfcMsgID = parsed.MessageID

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

	var msgSize int64
	if len(parsed.Text) > 0 {
		msgSize += int64(len(parsed.Text))
	}
	if len(parsed.HTML) > 0 {
		msgSize += int64(len(parsed.HTML))
	}
	for _, pt := range parsed.Parts {
		msgSize += pt.Size
	}
	totalSize = msgSize

	// 仅对“当前收件用户自身是否已投递过同一 RFC Message-ID”做幂等去重，严禁跨用户复用避免邮件内容越权泄露，同时复核实际体积配额。
	var eligibleUsers []int64
	allDup := true
	for _, uid := range targetUsers {
		u, uerr := s.DB.GetUserByID(ctx, uid)
		if uerr != nil || u.Status != store.UserEnabled {
			allDup = false
			continue
		}
		g, gerr := s.DB.GetUserGroup(ctx, u.GroupName)
		if gerr != nil || !perm.Has(g.Permissions, perm.MailAccess) {
			allDup = false
			continue
		}
		if parsed.MessageID != "" {
			if dup, derr := s.DB.HasUserReceivedRFCMessageID(ctx, uid, parsed.MessageID); derr == nil && dup {
				continue
			}
		}
		allDup = false
		quotas, _ := s.DB.GetGroupQuotas(ctx, g.Name)
		if limit, ok := quotas["mail_storage"]; ok && limit != nil && !perm.Has(g.Permissions, perm.BypassQuota) {
			used, qerr := s.DB.UserMailStorageUsed(ctx, u.ID)
			if qerr != nil || used+totalSize > *limit {
				continue
			}
		}
		eligibleUsers = append(eligibleUsers, uid)
	}
	if len(eligibleUsers) == 0 {
		if allDup {
			dupOnly = true
			return nil
		}
		return mailin.Reject(452, "no eligible recipients within mail quota")
	}
	targetUsers = eligibleUsers

	var parts []store.MailPart
	var ingestedChecksums []string
	cleanupIngested := func() {
		for _, cs := range ingestedChecksums {
			s.cleanupUnreferencedFile(ctx, cs)
		}
	}
	seq := 0
	if len(parsed.Text) > 0 {
		f, err := s.ingestEncryptedBlob(ctx, 0, "", "", int64(len(parsed.Text)), bytes.NewReader(parsed.Text))
		if err != nil {
			return mailin.Reject(451, "storage unavailable")
		}
		ingestedChecksums = append(ingestedChecksums, f.Checksum)
		parts = append(parts, store.MailPart{
			Seq: seq, Kind: "body", FileName: "body.txt", ContentType: "text/plain; charset=utf-8",
			SizePlain: f.SizePlain, FileChecksum: f.Checksum,
		})
		seq++
	}
	if len(parsed.HTML) > 0 {
		f, err := s.ingestEncryptedBlob(ctx, 0, "", "", int64(len(parsed.HTML)), bytes.NewReader(parsed.HTML))
		if err != nil {
			cleanupIngested()
			return mailin.Reject(451, "storage unavailable")
		}
		ingestedChecksums = append(ingestedChecksums, f.Checksum)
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
			cleanupIngested()
			return mailin.Reject(451, "read part failed")
		}
		f, encErr := s.ingestEncryptedBlob(ctx, 0, "", "", pt.Size, fh)
		_ = fh.Close()
		if encErr != nil {
			cleanupIngested()
			return mailin.Reject(451, "storage unavailable")
		}
		ingestedChecksums = append(ingestedChecksums, f.Checksum)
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
		DKIMResult:      authOut.DKIM.Result,
		DMARCResult:     authOut.DMARC.Result,
		TLSUsed:         env.TLSUsed,
		RemoteIP:        env.RemoteIP,
	}
	if _, err := s.DB.StoreInboundMailTx(ctx, msg, recips, parts, targetUsers); err != nil {
		cleanupIngested()
		return mailin.Reject(451, "store message failed")
	}
	return nil
}

func parseMailRecipients(raw, kind string, baseSeq int) []store.MailRecipient {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	addrs, err := mailparse.ParseAddressList(raw)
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

func (s *Service) availableMailDomainsForGroup(ctx context.Context, groupName string) ([]string, error) {
	gmList, err := s.DB.ListGroupMailDomains(ctx, groupName)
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

func (s *Service) ListAvailableMailDomains(ctx context.Context, p Principal) ([]string, error) {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return nil, err
	}
	if err := p.requireScope(auth.ScopeMailRead); err != nil {
		return nil, err
	}
	return s.availableMailDomainsForGroup(ctx, p.Group.Name)
}

func (s *Service) ListMyMailAddresses(ctx context.Context, p Principal) ([]store.MailAddress, error) {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return nil, err
	}
	if err := p.requireScope(auth.ScopeMailRead); err != nil {
		return nil, err
	}
	return s.DB.ListMailAddressesByUser(ctx, p.User.ID)
}

func (s *Service) ListMyUnbindRequests(ctx context.Context, p Principal) ([]store.MailUnbindRequest, error) {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return nil, err
	}
	if err := p.requireScope(auth.ScopeMailRead); err != nil {
		return nil, err
	}
	return s.DB.ListUnbindRequests(ctx, p.User.ID, "")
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
	allowed, err := s.availableMailDomainsForGroup(ctx, p.Group.Name)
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
	if pending, err := s.DB.HasPendingUnbindRequest(ctx, p.User.ID, ma.Address); err == nil && pending {
		return store.MailUnbindRequest{}, fmt.Errorf("%w: 该地址已有待审核的解绑申请", ErrConflict)
	}
	return s.DB.CreateUnbindRequest(ctx, p.User.ID, ma.Address, reason)
}

func normalizeMailMessage(m *store.MailMessage) {
	if s := mailparse.DecodeHeader(m.Subject); s != "" {
		m.Subject = s
	}
	m.FromName, m.FromAddress = mailparse.DecodeFrom(m.FromName, m.FromAddress)
}

func (s *Service) ListMyMailbox(ctx context.Context, p Principal, status string, starred, unread bool, address, query string, limit, offset int) ([]store.MailboxItem, int64, error) {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return nil, 0, err
	}
	if err := p.requireScope(auth.ScopeMailRead); err != nil {
		return nil, 0, err
	}
	items, total, err := s.DB.ListMailboxMessages(ctx, p.User.ID, status, starred, unread, address, query, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	for i := range items {
		normalizeMailMessage(&items[i].Message)
	}
	return items, total, nil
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
	normalizeMailMessage(&mb.Message)
	for i := range recips {
		recips[i].Name, recips[i].Address = mailparse.DecodeFrom(recips[i].Name, recips[i].Address)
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
		ctLower := strings.ToLower(pt.ContentType)
		_, params, _ := mime.ParseMediaType(pt.ContentType)
		decoded := string(mailparse.DecodeCharsetBytes(plain, params["charset"]))
		if strings.Contains(ctLower, "html") {
			view.HTMLBody = decoded
		} else {
			view.TextBody = decoded
		}
	}
	return view, nil
}

const maxMailBodyReadBytes = 16 << 20

func (s *Service) readDecryptedFileBytes(ctx context.Context, checksum string) ([]byte, error) {
	f, err := s.DB.GetFile(ctx, checksum)
	if err != nil || f.Status != store.FileNormal {
		return nil, ErrNotFound
	}
	managed, err := s.Storage.Get(f.StorageID)
	if err != nil {
		return nil, ErrNoStorage
	}
	release, err := managed.AcquireDownload(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	dek, err := s.decryptFileDEK(f)
	if err != nil {
		return nil, err
	}
	hdr := buildFileHeader(f)
	limit := f.SizePlain
	if limit > maxMailBodyReadBytes {
		limit = maxMailBodyReadBytes
	}
	rc, err := xph.DecryptSeek(ctx, func(octx context.Context, off, ln int64) (io.ReadCloser, error) {
		orc, _, oerr := s.openFileRange(octx, managed, f, off, ln)
		return orc, oerr
	}, hdr, dek, 0, limit)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, maxMailBodyReadBytes))
}

func (s *Service) PrepareMailPartDelivery(ctx context.Context, p Principal, messageID string, partID int64, purpose store.Purpose, preferMode store.DeliveryMode, clientPublicKey string) (DeliveryPlan, error) {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return DeliveryPlan{}, err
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
	if err := p.requireScope(auth.ScopeMailRead); err != nil {
		return DeliveryPlan{}, err
	}
	if err := p.requireScope(auth.ScopeDeliveryPlan); err != nil {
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
		OwnerUserID: p.User.ID, PreferMode: preferMode, ClientPublicKey: clientPublicKey,
	})
}

func sanitizeAttachmentFileName(name string, partID int64) string {
	s := strings.TrimSpace(strings.ReplaceAll(name, "\\", "/"))
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.TrimSpace(s)
	if s == "" || s == "." || s == ".." {
		return fmt.Sprintf("attachment-%d.bin", partID)
	}
	return s
}

func (s *Service) SaveMailPartToDrive(ctx context.Context, p Principal, messageID string, partID int64, parentPath, conflict string) (store.UserNode, error) {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return store.UserNode{}, err
	}
	if err := p.requirePerm(perm.ManageOwnNodes); err != nil {
		return store.UserNode{}, err
	}
	if err := p.requireScope(auth.ScopeMailRead); err != nil {
		return store.UserNode{}, err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return store.UserNode{}, err
	}
	pt, err := s.DB.GetMailPartForUser(ctx, p.User.ID, messageID, partID)
	if err != nil {
		return store.UserNode{}, ErrNotFound
	}
	f, err := s.DB.GetFile(ctx, pt.FileChecksum)
	if err != nil || f.Status == store.FilePurged {
		return store.UserNode{}, ErrNotFound
	}
	if f.Status == store.FileDisabled {
		return store.UserNode{}, ErrDisabled
	}
	if err := s.checkUserStorageQuota(ctx, p, pt.SizePlain); err != nil {
		return store.UserNode{}, err
	}
	parent, err := p.resolveWorkspacePath(parentPath)
	if err != nil {
		return store.UserNode{}, err
	}
	fileName := sanitizeAttachmentFileName(pt.FileName, pt.ID)
	target, overwrite, err := s.resolveUniqueTargetPath(ctx, p.User.ID, parent, fileName, conflict)
	if err != nil {
		return store.UserNode{}, err
	}
	rt := s.Settings.Runtime(ctx)
	node, err := s.DB.PutFileNode(ctx, p.User.ID, target, pt.FileChecksum, pt.SizePlain, overwrite, rt.Archive.SystemPurgeDays)
	if errors.Is(err, store.ErrConflict) {
		return store.UserNode{}, ErrConflict
	}
	if err != nil {
		return store.UserNode{}, err
	}
	return p.mapNodeForCaller(node), nil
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
		rt := s.Settings.Runtime(ctx)
		if err := s.DB.UpdateMailboxStatus(ctx, p.User.ID, messageID, *status, rt.Mail.ArchivePurgeDays, rt.Archive.SystemPurgeDays); err != nil {
			return ErrNotFound
		}
	}
	return nil
}

const maxBatchMailIDs = 500

// BatchUpdateMyArchivedMail 对当前用户的已归档邮件执行批量移回收件箱（restore）或批量删除（release）。
func (s *Service) BatchUpdateMyArchivedMail(ctx context.Context, p Principal, messageIDs []string, action string) (int64, error) {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return 0, err
	}
	if err := p.requireScope(auth.ScopeMailWrite); err != nil {
		return 0, err
	}
	if action != "restore" && action != "release" {
		return 0, fmt.Errorf("%w: 不支持的批量邮件操作", ErrBadRequest)
	}
	seen := make(map[string]struct{}, len(messageIDs))
	dedup := make([]string, 0, len(messageIDs))
	for _, raw := range messageIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		dedup = append(dedup, id)
	}
	if len(dedup) == 0 {
		return 0, fmt.Errorf("%w: 请至少选择一封邮件", ErrBadRequest)
	}
	if len(dedup) > maxBatchMailIDs {
		return 0, fmt.Errorf("%w: 单次批量操作最多支持 %d 封邮件", ErrBadRequest, maxBatchMailIDs)
	}
	rt := s.Settings.Runtime(ctx)
	return s.DB.BatchUpdateArchivedMailboxes(ctx, p.User.ID, dedup, action, rt.Archive.SystemPurgeDays)
}

// ClearMyArchivedMail 清空当前用户的已归档邮件（可选按收信地址过滤）。
func (s *Service) ClearMyArchivedMail(ctx context.Context, p Principal, address string) (int64, error) {
	if err := s.requireMailAccess(ctx, p); err != nil {
		return 0, err
	}
	if err := p.requireScope(auth.ScopeMailWrite); err != nil {
		return 0, err
	}
	rt := s.Settings.Runtime(ctx)
	return s.DB.ClearArchivedMailboxes(ctx, p.User.ID, address, rt.Archive.SystemPurgeDays)
}

// AdminListMailInboundLogs 分页读取 SMTP 入站日志（供管理员排障与审计）。
func (s *Service) AdminListMailInboundLogs(ctx context.Context, admin Principal, outcome, query string, limit, offset int) ([]store.MailInboundLog, int64, error) {
	if admin.IsGuest {
		return nil, 0, ErrUnauthorized
	}
	if err := admin.requirePerm(perm.AdminMail); err != nil {
		return nil, 0, err
	}
	return s.DB.ListMailInboundLogs(ctx, outcome, query, limit, offset)
}

type AdminPurgeMailAllResult struct {
	Purged      int64 `json:"purged"`
	FreedBytes  int64 `json:"freedBytes"`
	PurgedFiles int64 `json:"purgedFiles"`
}

func (s *Service) purgeReleasedMailFiles(ctx context.Context, checksums []string) int64 {
	if len(checksums) == 0 {
		return 0
	}
	seen := make(map[string]struct{}, len(checksums))
	var purged int64
	for _, cs := range checksums {
		if cs == "" {
			continue
		}
		if _, ok := seen[cs]; ok {
			continue
		}
		seen[cs] = struct{}{}
		claimed, err := s.DB.ClaimFileForPurge(ctx, cs, true)
		if err != nil {
			continue
		}
		if derr := s.deleteClaimedPhysicalObject(ctx, claimed); derr != nil {
			continue
		}
		purged++
	}
	return purged
}

// AdminListSystemTrashMails 分页列出系统邮件回收站中的邮件。
func (s *Service) AdminListSystemTrashMails(ctx context.Context, admin Principal, query string, limit, offset int) ([]store.SystemTrashedMail, int64, int64, error) {
	if admin.IsGuest {
		return nil, 0, 0, ErrUnauthorized
	}
	if err := admin.requirePerm(perm.AdminMail); err != nil {
		return nil, 0, 0, err
	}
	return s.DB.ListSystemTrashedMails(ctx, query, limit, offset)
}

// AdminPurgeSystemTrashMail 管理员彻底删除系统邮件回收站中的单封邮件，并立即物理清理已无引用的正文与附件对象。
func (s *Service) AdminPurgeSystemTrashMail(ctx context.Context, admin Principal, msgID string) error {
	if admin.IsGuest {
		return ErrUnauthorized
	}
	if err := admin.requirePerm(perm.AdminMail); err != nil {
		return err
	}
	msgID = strings.TrimSpace(msgID)
	if msgID == "" {
		return ErrNotFound
	}
	sizePlain, checksums, err := s.DB.PurgeSystemTrashedMailMessage(ctx, msgID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		if errors.Is(err, store.ErrConflict) {
			return fmt.Errorf("%w: 该邮件不在系统回收站中，不可删除", ErrConflict)
		}
		return err
	}
	purgedFiles := s.purgeReleasedMailFiles(ctx, checksums)
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID:   admin.User.ID,
		ActorName: admin.User.Account,
		Action:    "admin.mail.purge",
		Target:    msgID,
		Detail:    fmt.Sprintf("sizePlain=%d purgedFiles=%d", sizePlain, purgedFiles),
		IP:        admin.IP,
	})
	return nil
}

// AdminPurgeAllSystemTrashMails 管理员一键清空系统邮件回收站。
func (s *Service) AdminPurgeAllSystemTrashMails(ctx context.Context, admin Principal) (AdminPurgeMailAllResult, error) {
	if admin.IsGuest {
		return AdminPurgeMailAllResult{}, ErrUnauthorized
	}
	if err := admin.requirePerm(perm.AdminMail); err != nil {
		return AdminPurgeMailAllResult{}, err
	}
	var out AdminPurgeMailAllResult
	for {
		ids, err := s.DB.ListAllSystemTrashedMailIDs(ctx, 200)
		if err != nil {
			return out, err
		}
		if len(ids) == 0 {
			break
		}
		for _, id := range ids {
			sizePlain, checksums, perr := s.DB.PurgeSystemTrashedMailMessage(ctx, id)
			if perr != nil {
				continue
			}
			out.Purged++
			out.FreedBytes += sizePlain
			out.PurgedFiles += s.purgeReleasedMailFiles(ctx, checksums)
		}
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID:   admin.User.ID,
		ActorName: admin.User.Account,
		Action:    "admin.mail.purge_all",
		Target:    "system_mail_trash",
		Detail:    fmt.Sprintf("purged=%d freedBytes=%d purgedFiles=%d", out.Purged, out.FreedBytes, out.PurgedFiles),
		IP:        admin.IP,
	})
	return out, nil
}

// PurgeDueSystemTrashedMails 后台定时清理已到期的系统邮件回收站邮件及其无引用物理对象。
func (s *Service) PurgeDueSystemTrashedMails(ctx context.Context, now int64) {
	ids, err := s.DB.ListDueSystemTrashedMailIDs(ctx, now, 100)
	if err != nil {
		return
	}
	for _, id := range ids {
		_, checksums, perr := s.DB.PurgeSystemTrashedMailMessage(ctx, id)
		if perr != nil {
			continue
		}
		s.purgeReleasedMailFiles(ctx, checksums)
	}
}
