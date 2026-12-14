package mailauth

import (
	"bufio"
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"hash"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/mailparse"
)

const (
	ResultNone      = "none"
	ResultPass      = "pass"
	ResultFail      = "fail"
	ResultTempError = "temperror"
	ResultPermError = "permerror"
)

const (
	maxRawHeaderBytes   = 1 << 20 // 1 MiB
	maxDKIMSignatures   = 10
	dkimVerifyCopyChunk = 32 << 10
)

// DKIMOutcome 描述一封邮件的 DKIM 验签汇总结果。
type DKIMOutcome struct {
	Result      string   // none / pass / fail / temperror / permerror
	PassDomains []string // 所有验签通过的签名域 d=（小写去重）
}

// MessageOutcome 汇总一封邮件的 DKIM 与 DMARC 认证结果。
type MessageOutcome struct {
	FromDomain string
	DKIM       DKIMOutcome
	DMARC      DMARCOutcome
}

type rawHeaderField struct {
	lowerName string
	raw       string // 含原始折叠与结尾 \r\n（裸 \n 已归一化为 \r\n）
}

type dkimSignature struct {
	headerIdx   int
	rawHeader   string
	algo        string // rsa-sha256 | rsa-sha1 | ed25519-sha256
	hashAlgo    string // sha256 | sha1
	keyType     string // rsa | ed25519
	headerCanon string // simple | relaxed
	bodyCanon   string // simple | relaxed
	domain      string // d=
	selector    string // s=
	agentID     string // i=
	headers     []string
	bodyHash    []byte
	sigBytes    []byte
	bodyLimit   int64 // -1 表示未设置 l=
	expiresAt   int64 // 0 表示未设置 x=
}

// EvaluateMessage 对原始 RFC822 流执行流式 DKIM 验签与 DMARC 评估。
func EvaluateMessage(ctx context.Context, r TXTResolver, raw io.Reader, spfResult, mailFrom string, now time.Time) (MessageOutcome, error) {
	res := defaultResolver(r)
	if now.IsZero() {
		now = time.Now()
	}

	rawHdrBytes, bodyReader, err := splitRawHeaderAndBody(raw)
	if err != nil {
		return MessageOutcome{
			DKIM:  DKIMOutcome{Result: ResultPermError},
			DMARC: DMARCOutcome{Result: ResultNone, EffectivePolicy: PolicyNone},
		}, err
	}

	hdrFields := parseRawHeaders(rawHdrBytes)
	fromHeaderVal := firstHeaderValue(hdrFields, "from")
	fromDomain := ExtractFromDomain(fromHeaderVal)

	dkimOut := verifyDKIM(ctx, res, hdrFields, bodyReader, now)

	mailFromDomain := ""
	if idx := strings.LastIndex(mailFrom, "@"); idx >= 0 && idx+1 < len(mailFrom) {
		mailFromDomain = strings.ToLower(strings.TrimSpace(mailFrom[idx+1:]))
	}
	dmarcOut := EvaluateDMARC(ctx, res, fromDomain, spfResult, mailFromDomain, dkimOut.PassDomains)
	return MessageOutcome{
		FromDomain: fromDomain,
		DKIM:       dkimOut,
		DMARC:      dmarcOut,
	}, nil
}

// splitRawHeaderAndBody 读取到首个空行作为原始头部，其余作为流式正文 Reader 返回（不会把正文整封读入内存）。
func splitRawHeaderAndBody(raw io.Reader) ([]byte, io.Reader, error) {
	br := bufio.NewReaderSize(raw, 16<<10)
	var hdr bytes.Buffer
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if hdr.Len()+len(line) > maxRawHeaderBytes {
				return nil, nil, fmt.Errorf("mailauth: header exceeds %d bytes", maxRawHeaderBytes)
			}
			trimmed := bytes.TrimRight(line, "\r\n")
			if len(trimmed) == 0 {
				break
			}
			hdr.Write(trimmed)
			hdr.WriteString("\r\n")
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, nil, err
		}
	}
	if buffered := br.Buffered(); buffered > 0 {
		peeked, _ := br.Peek(buffered)
		restCopy := append([]byte(nil), peeked...)
		return hdr.Bytes(), io.MultiReader(bytes.NewReader(restCopy), raw), nil
	}
	return hdr.Bytes(), raw, nil
}

func parseRawHeaders(raw []byte) []rawHeaderField {
	var fields []rawHeaderField
	s := string(raw)
	for len(s) > 0 {
		nl := strings.IndexByte(s, '\n')
		var line string
		if nl < 0 {
			line = s
			s = ""
		} else {
			line = s[:nl+1]
			s = s[nl+1:]
		}
		if len(fields) > 0 && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) {
			fields[len(fields)-1].raw += line
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(line[:colon]))
		fields = append(fields, rawHeaderField{
			lowerName: name,
			raw:       line,
		})
	}
	return fields
}

func firstHeaderValue(fields []rawHeaderField, lowerName string) string {
	for _, f := range fields {
		if f.lowerName == lowerName {
			if _, val, ok := strings.Cut(f.raw, ":"); ok {
				return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(val, "\r\n", " "), "\n", " "))
			}
		}
	}
	return ""
}

func verifyDKIM(ctx context.Context, r TXTResolver, fields []rawHeaderField, body io.Reader, now time.Time) DKIMOutcome {
	var sigs []*dkimSignature
	hasSyntaxError := false
	for idx, f := range fields {
		if f.lowerName != "dkim-signature" {
			continue
		}
		if len(sigs) >= maxDKIMSignatures {
			break
		}
		sig, err := parseDKIMSignature(idx, f.raw)
		if err != nil {
			hasSyntaxError = true
			continue
		}
		sigs = append(sigs, sig)
	}
	if len(sigs) == 0 {
		if _, err := io.Copy(io.Discard, body); err != nil {
			return DKIMOutcome{Result: ResultFail}
		}
		if hasSyntaxError {
			return DKIMOutcome{Result: ResultPermError}
		}
		return DKIMOutcome{Result: ResultNone}
	}

	type bodyKey struct {
		hashAlgo  string
		bodyCanon string
		limit     int64
	}
	uniqueBodies := make(map[bodyKey]*bodyHashState)
	for _, sig := range sigs {
		k := bodyKey{hashAlgo: sig.hashAlgo, bodyCanon: sig.bodyCanon, limit: sig.bodyLimit}
		if _, ok := uniqueBodies[k]; !ok {
			uniqueBodies[k] = newBodyHashState(sig.hashAlgo, sig.bodyCanon, sig.bodyLimit)
		}
	}

	states := make([]*bodyHashState, 0, len(uniqueBodies))
	for _, st := range uniqueBodies {
		states = append(states, st)
	}
	if err := streamBodyHashes(body, states); err != nil {
		return DKIMOutcome{Result: ResultFail}
	}

	passSeen := make(map[string]struct{})
	var passDomains []string
	sawTempErr := false
	sawFail := false

	for _, sig := range sigs {
		if sig.expiresAt > 0 && now.Unix() > sig.expiresAt {
			sawFail = true
			continue
		}
		st := uniqueBodies[bodyKey{hashAlgo: sig.hashAlgo, bodyCanon: sig.bodyCanon, limit: sig.bodyLimit}]
		digest, bodyOK := st.finish()
		if !bodyOK || subtle.ConstantTimeCompare(digest, sig.bodyHash) != 1 {
			sawFail = true
			continue
		}
		pubKey, status := lookupDKIMPublicKey(ctx, r, sig.selector, sig.domain, sig.algo)
		switch status {
		case ResultTempError:
			sawTempErr = true
			continue
		case ResultFail, ResultPermError:
			sawFail = true
			continue
		}
		if err := verifyHeaderSignature(fields, sig, pubKey); err != nil {
			sawFail = true
			continue
		}
		if _, dup := passSeen[sig.domain]; !dup {
			passSeen[sig.domain] = struct{}{}
			passDomains = append(passDomains, sig.domain)
		}
	}

	if len(passDomains) > 0 {
		return DKIMOutcome{Result: ResultPass, PassDomains: passDomains}
	}
	if sawTempErr && !sawFail {
		return DKIMOutcome{Result: ResultTempError}
	}
	if sawFail || hasSyntaxError {
		return DKIMOutcome{Result: ResultFail}
	}
	return DKIMOutcome{Result: ResultNone}
}

func parseDKIMSignature(idx int, rawField string) (*dkimSignature, error) {
	_, rawVal, ok := strings.Cut(rawField, ":")
	if !ok {
		return nil, errors.New("missing colon")
	}
	tags := parseTagList(rawVal)
	if tags["v"] != "1" {
		return nil, errors.New("unsupported dkim version")
	}
	algo := strings.ToLower(stripWS(tags["a"]))
	var hashAlgo, keyType string
	switch algo {
	case "rsa-sha256":
		hashAlgo, keyType = "sha256", "rsa"
	case "rsa-sha1":
		hashAlgo, keyType = "sha1", "rsa"
	case "ed25519-sha256":
		hashAlgo, keyType = "sha256", "ed25519"
	default:
		return nil, fmt.Errorf("unsupported algorithm %q", algo)
	}

	hdrCanon, bodyCanon := "simple", "simple"
	if c := strings.ToLower(stripWS(tags["c"])); c != "" {
		hc, bc, hasSlash := strings.Cut(c, "/")
		if hc != "simple" && hc != "relaxed" {
			return nil, fmt.Errorf("unsupported header canon %q", hc)
		}
		hdrCanon = hc
		if hasSlash {
			if bc != "simple" && bc != "relaxed" {
				return nil, fmt.Errorf("unsupported body canon %q", bc)
			}
			bodyCanon = bc
		}
	}

	domain := strings.ToLower(strings.TrimSuffix(stripWS(tags["d"]), "."))
	selector := strings.TrimSuffix(stripWS(tags["s"]), ".")
	if domain == "" || selector == "" {
		return nil, errors.New("missing d= or s=")
	}
	if agent := strings.ToLower(stripWS(tags["i"])); agent != "" {
		if _, adom, hasAt := strings.Cut(agent, "@"); !hasAt || !domainMatchesOrSubdomain(adom, domain) {
			return nil, errors.New("i= domain mismatch with d=")
		}
	}

	rawH := stripWS(tags["h"])
	if rawH == "" {
		return nil, errors.New("missing h=")
	}
	var hdrList []string
	hasFrom := false
	for _, h := range strings.Split(rawH, ":") {
		lh := strings.ToLower(strings.TrimSpace(h))
		if lh == "" {
			continue
		}
		if lh == "from" {
			hasFrom = true
		}
		hdrList = append(hdrList, lh)
	}
	if !hasFrom {
		return nil, errors.New("h= must include from")
	}

	bhRaw := stripWS(tags["bh"])
	bRaw := stripWS(tags["b"])
	if bhRaw == "" || bRaw == "" {
		return nil, errors.New("missing b= or bh=")
	}
	bhBytes, err := base64.StdEncoding.DecodeString(bhRaw)
	if err != nil {
		return nil, err
	}
	bBytes, err := base64.StdEncoding.DecodeString(bRaw)
	if err != nil {
		return nil, err
	}

	bodyLimit := int64(-1)
	if lRaw := stripWS(tags["l"]); lRaw != "" {
		n, err := strconv.ParseInt(lRaw, 10, 64)
		if err != nil || n < 0 {
			return nil, errors.New("invalid l=")
		}
		bodyLimit = n
	}
	var exp int64
	if xRaw := stripWS(tags["x"]); xRaw != "" {
		n, err := strconv.ParseInt(xRaw, 10, 64)
		if err != nil || n <= 0 {
			return nil, errors.New("invalid x=")
		}
		exp = n
	}

	return &dkimSignature{
		headerIdx:   idx,
		rawHeader:   rawField,
		algo:        algo,
		hashAlgo:    hashAlgo,
		keyType:     keyType,
		headerCanon: hdrCanon,
		bodyCanon:   bodyCanon,
		domain:      domain,
		selector:    selector,
		agentID:     stripWS(tags["i"]),
		headers:     hdrList,
		bodyHash:    bhBytes,
		sigBytes:    bBytes,
		bodyLimit:   bodyLimit,
		expiresAt:   exp,
	}, nil
}

func domainMatchesOrSubdomain(candidate, parent string) bool {
	candidate = strings.ToLower(strings.TrimSuffix(candidate, "."))
	parent = strings.ToLower(strings.TrimSuffix(parent, "."))
	return candidate == parent || strings.HasSuffix(candidate, "."+parent)
}

func parseTagList(raw string) map[string]string {
	out := make(map[string]string)
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		if k != "" {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out
}

func stripWS(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, s)
}

func lookupDKIMPublicKey(ctx context.Context, r TXTResolver, selector, domain, algo string) (any, string) {
	qName := selector + "._domainkey." + domain
	txts, err := r.LookupTXT(ctx, qName)
	if err != nil {
		if errors.Is(err, ErrNXDOMAIN) {
			return nil, ResultFail
		}
		return nil, ResultTempError
	}
	if len(txts) == 0 {
		return nil, ResultFail
	}
	tags := parseTagList(strings.Join(txts, ""))
	if v := stripWS(tags["v"]); v != "" && v != "DKIM1" {
		return nil, ResultPermError
	}
	if hAllowed := strings.ToLower(stripWS(tags["h"])); hAllowed != "" {
		wantHash := "sha256"
		if algo == "rsa-sha1" {
			wantHash = "sha1"
		}
		matched := false
		for _, tok := range strings.Split(hAllowed, ":") {
			if tok == wantHash {
				matched = true
				break
			}
		}
		if !matched {
			return nil, ResultFail
		}
	}
	kType := strings.ToLower(stripWS(tags["k"]))
	if kType == "" {
		kType = "rsa"
	}
	wantType := "rsa"
	if strings.HasPrefix(algo, "ed25519-") {
		wantType = "ed25519"
	}
	if kType != wantType {
		return nil, ResultFail
	}
	pRaw := stripWS(tags["p"])
	if pRaw == "" {
		// 空 p= 代表发件域显式吊销该 selector 公钥。
		return nil, ResultFail
	}
	pBytes, err := base64.StdEncoding.DecodeString(pRaw)
	if err != nil {
		return nil, ResultPermError
	}
	switch kType {
	case "ed25519":
		if len(pBytes) != ed25519.PublicKeySize {
			return nil, ResultPermError
		}
		return ed25519.PublicKey(pBytes), ResultPass
	default:
		pub, err := x509.ParsePKIXPublicKey(pBytes)
		if err != nil {
			return nil, ResultPermError
		}
		rsaPub, ok := pub.(*rsa.PublicKey)
		if !ok {
			return nil, ResultPermError
		}
		return rsaPub, ResultPass
	}
}

func verifyHeaderSignature(fields []rawHeaderField, sig *dkimSignature, pubKey any) error {
	h := newHash(sig.hashAlgo)

	// RFC 6376 §5.4：若 h= 出现重复头字段名，按出现顺序自下而上依次消耗头部。
	used := make([]bool, len(fields))
	for _, wantName := range sig.headers {
		for i := len(fields) - 1; i >= 0; i-- {
			if used[i] || fields[i].lowerName != wantName {
				continue
			}
			used[i] = true
			canon := canonicalizeHeaderField(fields[i].raw, sig.headerCanon)
			_, _ = h.Write([]byte(canon))
			_, _ = h.Write([]byte("\r\n"))
			break
		}
	}

	// RFC 6376 §3.7：DKIM-Signature 自身置空 b= 后置于末尾，不附带尾部 CRLF。
	stripped := emptyBTagValue(sig.rawHeader)
	canonSig := canonicalizeHeaderField(stripped, sig.headerCanon)
	_, _ = h.Write([]byte(canonSig))
	digest := h.Sum(nil)

	switch sig.algo {
	case "rsa-sha256":
		rsaPub, ok := pubKey.(*rsa.PublicKey)
		if !ok {
			return errors.New("unexpected public key type")
		}
		return rsa.VerifyPKCS1v15(rsaPub, crypto.SHA256, digest, sig.sigBytes)
	case "rsa-sha1":
		rsaPub, ok := pubKey.(*rsa.PublicKey)
		if !ok {
			return errors.New("unexpected public key type")
		}
		return rsa.VerifyPKCS1v15(rsaPub, crypto.SHA1, digest, sig.sigBytes)
	case "ed25519-sha256":
		edPub, ok := pubKey.(ed25519.PublicKey)
		if !ok {
			return errors.New("unexpected public key type")
		}
		if !ed25519.Verify(edPub, digest, sig.sigBytes) {
			return errors.New("ed25519 signature verification failed")
		}
		return nil
	default:
		return errors.New("unsupported algo")
	}
}

func canonicalizeHeaderField(raw string, canon string) string {
	noTrail := strings.TrimRight(raw, "\r\n")
	if canon == "simple" {
		return noTrail
	}
	name, val, ok := strings.Cut(noTrail, ":")
	if !ok {
		return noTrail
	}
	name = strings.ToLower(strings.TrimSpace(name))
	unfolded := strings.ReplaceAll(strings.ReplaceAll(val, "\r\n", ""), "\n", "")
	collapsed := collapseWSP(unfolded)
	collapsed = strings.Trim(collapsed, " \t")
	return name + ":" + collapsed
}

func collapseWSP(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inWSP := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' {
			if !inWSP {
				b.WriteByte(' ')
				inWSP = true
			}
			continue
		}
		inWSP = false
		b.WriteByte(c)
	}
	return b.String()
}

// emptyBTagValue 将 DKIM-Signature 头字段内 b=<sig> 的签名值置空，保留 bh= 等其余标签及格式。
func emptyBTagValue(rawHeader string) string {
	colon := strings.IndexByte(rawHeader, ':')
	if colon < 0 {
		return rawHeader
	}
	prefix := rawHeader[:colon+1]
	rest := rawHeader[colon+1:]

	i := 0
	for i < len(rest) {
		for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t' || rest[i] == '\r' || rest[i] == '\n' || rest[i] == ';') {
			i++
		}
		if i >= len(rest) {
			break
		}
		nameStart := i
		for i < len(rest) && rest[i] != '=' && rest[i] != ';' {
			i++
		}
		if i >= len(rest) || rest[i] != '=' {
			for i < len(rest) && rest[i] != ';' {
				i++
			}
			continue
		}
		tagName := strings.ToLower(strings.TrimSpace(rest[nameStart:i]))
		valStart := i + 1
		valEnd := valStart
		for valEnd < len(rest) && rest[valEnd] != ';' {
			valEnd++
		}
		if tagName == "b" {
			return prefix + rest[:valStart] + rest[valEnd:]
		}
		i = valEnd
	}
	return rawHeader
}

func newHash(hashAlgo string) hash.Hash {
	if hashAlgo == "sha1" {
		return sha1.New()
	}
	return sha256.New()
}

type bodyHashState struct {
	canon      string
	limit      int64
	h          hash.Hash
	hashed     int64
	hasNonEmpty bool
	pendingEmptyLines int
}

func newBodyHashState(hashAlgo, canon string, limit int64) *bodyHashState {
	return &bodyHashState{
		canon: canon,
		limit: limit,
		h:     newHash(hashAlgo),
	}
}

func (b *bodyHashState) writeLimited(data []byte) {
	if len(data) == 0 {
		return
	}
	if b.limit >= 0 {
		rem := b.limit - b.hashed
		if rem <= 0 {
			return
		}
		if int64(len(data)) > rem {
			data = data[:rem]
		}
	}
	_, _ = b.h.Write(data)
	b.hashed += int64(len(data))
}

func (b *bodyHashState) feedLine(lineContent []byte, hadNewline bool) {
	var canonLine []byte
	if b.canon == "relaxed" {
		trimmed := bytes.TrimRight(lineContent, " \t")
		canonLine = []byte(collapseWSP(string(trimmed)))
	} else {
		canonLine = lineContent
	}

	if len(canonLine) == 0 && hadNewline {
		b.pendingEmptyLines++
		return
	}
	if len(canonLine) == 0 && !hadNewline {
		return
	}

	for b.pendingEmptyLines > 0 {
		b.writeLimited([]byte("\r\n"))
		b.pendingEmptyLines--
	}
	b.hasNonEmpty = true
	b.writeLimited(canonLine)
	b.writeLimited([]byte("\r\n"))
}

func (b *bodyHashState) finish() ([]byte, bool) {
	if !b.hasNonEmpty && b.canon == "simple" {
		// RFC 6376 §3.4.3：simple 下全空正文规范化为单个 CRLF。
		b.writeLimited([]byte("\r\n"))
	}
	if b.limit >= 0 && b.hashed < b.limit {
		return nil, false
	}
	return b.h.Sum(nil), true
}

func streamBodyHashes(r io.Reader, states []*bodyHashState) error {
	br := bufio.NewReaderSize(r, dkimVerifyCopyChunk)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			hadNL := line[len(line)-1] == '\n'
			content := bytes.TrimRight(line, "\r\n")
			for _, st := range states {
				st.feedLine(content, hadNL)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// ExtractFromDomain 从原始 From 头抽取发件域名；存在多个不同域或格式不合法时返回空串。
func ExtractFromDomain(fromHeader string) string {
	fromHeader = strings.TrimSpace(fromHeader)
	if fromHeader == "" {
		return ""
	}
	var addr string
	if addrs, err := mailparse.ParseAddressList(fromHeader); err == nil {
		if len(addrs) != 1 {
			return ""
		}
		addr = strings.TrimSpace(addrs[0].Address)
	} else {
		_, addr = mailparse.DecodeFrom("", fromHeader)
	}
	idx := strings.LastIndex(addr, "@")
	if idx < 0 || idx+1 >= len(addr) {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(addr[idx+1:]), "."))
}
