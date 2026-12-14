package mailauth

import (
	"context"
	"errors"
	"strings"
)

const (
	PolicyNone       = "none"
	PolicyQuarantine = "quarantine"
	PolicyReject     = "reject"
)

// DMARCOutcome 描述单封邮件的 RFC 7489 DMARC 评估结果。
type DMARCOutcome struct {
	Result          string // none / pass / fail / temperror / permerror
	EffectivePolicy string // none / quarantine / reject
	RecordDomain    string // 命中的 DMARC 记录域
	AlignedSPF      bool
	AlignedDKIM     bool
}

var commonTwoLevelSuffixes = map[string]struct{}{
	"com.cn": {}, "net.cn": {}, "org.cn": {}, "gov.cn": {}, "edu.cn": {}, "ac.cn": {},
	"co.uk": {}, "org.uk": {}, "me.uk": {}, "ac.uk": {}, "gov.uk": {},
	"co.jp": {}, "ne.jp": {}, "or.jp": {}, "ac.jp": {},
	"com.hk": {}, "edu.hk": {}, "org.hk": {},
	"com.tw": {}, "org.tw": {}, "edu.tw": {},
	"com.au": {}, "net.au": {}, "org.au": {},
	"co.kr": {}, "com.sg": {}, "com.br": {}, "co.in": {}, "co.nz": {},
}

// OrganizationalDomain 按常见公共后缀表推算域名的组织根域（如 sub.mail.qq.com -> qq.com）。
func OrganizationalDomain(domain string) string {
	d := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if d == "" {
		return ""
	}
	labels := strings.Split(d, ".")
	if len(labels) <= 2 {
		return d
	}
	lastTwo := labels[len(labels)-2] + "." + labels[len(labels)-1]
	if _, ok := commonTwoLevelSuffixes[lastTwo]; ok && len(labels) >= 3 {
		return labels[len(labels)-3] + "." + lastTwo
	}
	return lastTwo
}

// DomainsAlign 判断两个域名在给定对齐模式（strict=true 精确匹配，false 组织根域匹配）下是否对齐。
func DomainsAlign(a, b string, strict bool) bool {
	na := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(a), "."))
	nb := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(b), "."))
	if na == "" || nb == "" {
		return false
	}
	if strict {
		return na == nb
	}
	return OrganizationalDomain(na) == OrganizationalDomain(nb)
}

type dmarcRecord struct {
	policy    string
	subPolicy string
	adkim     string // r | s
	aspf      string // r | s
}

func parseDMARCRecord(txt string) (dmarcRecord, bool) {
	tags := parseTagList(txt)
	if !strings.EqualFold(stripWS(tags["v"]), "DMARC1") {
		return dmarcRecord{}, false
	}
	p := normalizePolicy(tags["p"])
	if p == "" {
		return dmarcRecord{}, false
	}
	sp := normalizePolicy(tags["sp"])
	if sp == "" {
		sp = p
	}
	adkim := "r"
	if strings.EqualFold(stripWS(tags["adkim"]), "s") {
		adkim = "s"
	}
	aspf := "r"
	if strings.EqualFold(stripWS(tags["aspf"]), "s") {
		aspf = "s"
	}
	return dmarcRecord{
		policy:    p,
		subPolicy: sp,
		adkim:     adkim,
		aspf:      aspf,
	}, true
}

func normalizePolicy(raw string) string {
	switch strings.ToLower(stripWS(raw)) {
	case PolicyNone:
		return PolicyNone
	case PolicyQuarantine:
		return PolicyQuarantine
	case PolicyReject:
		return PolicyReject
	default:
		return ""
	}
}

// EvaluateDMARC 评估发件域 DMARC 记录与 SPF/DKIM 对齐情况。
func EvaluateDMARC(ctx context.Context, r TXTResolver, fromDomain, spfResult, mailFromDomain string, dkimPassDomains []string) DMARCOutcome {
	res := defaultResolver(r)
	fromDomain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(fromDomain), "."))
	if fromDomain == "" {
		return DMARCOutcome{Result: ResultNone, EffectivePolicy: PolicyNone}
	}

	rec, recDom, status := lookupDMARC(ctx, res, fromDomain)
	if status != ResultPass {
		return DMARCOutcome{Result: status, EffectivePolicy: PolicyNone}
	}

	effPolicy := rec.policy
	if recDom != fromDomain {
		effPolicy = rec.subPolicy
	}

	alignedSPF := strings.EqualFold(spfResult, ResultPass) &&
		DomainsAlign(mailFromDomain, fromDomain, rec.aspf == "s")

	alignedDKIM := false
	for _, d := range dkimPassDomains {
		if DomainsAlign(d, fromDomain, rec.adkim == "s") {
			alignedDKIM = true
			break
		}
	}

	resWord := ResultFail
	if alignedSPF || alignedDKIM {
		resWord = ResultPass
	}
	return DMARCOutcome{
		Result:          resWord,
		EffectivePolicy: effPolicy,
		RecordDomain:    recDom,
		AlignedSPF:      alignedSPF,
		AlignedDKIM:     alignedDKIM,
	}
}

func lookupDMARC(ctx context.Context, r TXTResolver, fromDomain string) (dmarcRecord, string, string) {
	candidates := []string{fromDomain}
	if org := OrganizationalDomain(fromDomain); org != "" && org != fromDomain {
		candidates = append(candidates, org)
	}
	for _, dom := range candidates {
		txts, err := r.LookupTXT(ctx, "_dmarc."+dom)
		if err != nil {
			if errors.Is(err, ErrNXDOMAIN) {
				continue
			}
			return dmarcRecord{}, "", ResultTempError
		}
		var valid []dmarcRecord
		for _, txt := range txts {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(txt)), "v=dmarc1") {
				rec, ok := parseDMARCRecord(txt)
				if !ok {
					return dmarcRecord{}, "", ResultPermError
				}
				valid = append(valid, rec)
			}
		}
		if len(valid) > 1 {
			// RFC 7489 §6.6.3：存在多条 DMARC 记录时按无记录处理。
			return dmarcRecord{}, "", ResultNone
		}
		if len(valid) == 1 {
			return valid[0], dom, ResultPass
		}
	}
	return dmarcRecord{}, "", ResultNone
}
