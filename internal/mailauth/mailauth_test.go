package mailauth

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"
)

type fakeTXTResolver struct {
	txt map[string][]string
	err error
}

func (f *fakeTXTResolver) LookupTXT(_ context.Context, domain string) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	recs, ok := f.txt[strings.ToLower(domain)]
	if !ok {
		return nil, ErrNXDOMAIN
	}
	return recs, nil
}

func signTestEmailRSA(t *testing.T, priv *rsa.PrivateKey, domain, selector, canon, hdrs, body string, exp int64) string {
	t.Helper()
	// 按测试构造好的标准格式先对 body 做 canonicalize 并计算 bh，再签出真实 DKIM-Signature。
	bState := newBodyHashState("sha256", strings.Split(canon, "/")[1], -1)
	if err := streamBodyHashes(strings.NewReader(body), []*bodyHashState{bState}); err != nil {
		t.Fatal(err)
	}
	bh, ok := bState.finish()
	if !ok {
		t.Fatal("body hash failed")
	}

	rawBaseHeaders := "From: Sender <alice@" + domain + ">\r\n" +
		"To: <bob@ph.pylin.cn>\r\n" +
		"Subject: Hello DKIM\r\n" +
		"Date: Sun, 13 Dec 2026 18:00:00 +0800\r\n"

	sigHeaderPrefix := fmt.Sprintf(
		"DKIM-Signature: v=1; a=rsa-sha256; c=%s; d=%s; s=%s; h=%s; bh=%s;",
		canon, domain, selector, hdrs, base64.StdEncoding.EncodeToString(bh),
	)
	if exp > 0 {
		sigHeaderPrefix += fmt.Sprintf(" x=%d;", exp)
	}
	sigHeaderTemplate := sigHeaderPrefix + " b=\r\n"

	hc := strings.Split(canon, "/")[0]
	fields := parseRawHeaders([]byte(rawBaseHeaders + sigHeaderTemplate))
	h := sha256.New()
	used := make([]bool, len(fields))
	for _, want := range strings.Split(hdrs, ":") {
		want = strings.ToLower(strings.TrimSpace(want))
		for i := len(fields) - 1; i >= 0; i-- {
			if used[i] || fields[i].lowerName != want {
				continue
			}
			used[i] = true
			_, _ = h.Write([]byte(canonicalizeHeaderField(fields[i].raw, hc) + "\r\n"))
			break
		}
	}
	_, _ = h.Write([]byte(canonicalizeHeaderField(sigHeaderTemplate, hc)))
	digest := h.Sum(nil)
	sigBytes, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest)
	if err != nil {
		t.Fatal(err)
	}
	fullSigHeader := sigHeaderPrefix + " b=" + base64.StdEncoding.EncodeToString(sigBytes) + "\r\n"
	return fullSigHeader + rawBaseHeaders + "\r\n" + body
}

func TestDKIMAndDMARCRSAVerifyAndTamper(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	res := &fakeTXTResolver{
		txt: map[string][]string{
			"sel1._domainkey.mail.example.com": {
				"v=DKIM1; k=rsa; p=" + base64.StdEncoding.EncodeToString(pubDER),
			},
			"_dmarc.example.com": {
				"v=DMARC1; p=reject; sp=reject; adkim=r; aspf=r",
			},
		},
	}

	for _, canon := range []string{"relaxed/relaxed", "simple/simple", "relaxed/simple"} {
		t.Run(canon, func(t *testing.T) {
			raw := signTestEmailRSA(t, priv, "mail.example.com", "sel1", canon, "from:to:subject", "Hello World\r\n\r\n", 0)
			out, err := EvaluateMessage(context.Background(), res, strings.NewReader(raw), "fail", "bounce@other.example", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if out.DKIM.Result != ResultPass {
				t.Fatalf("DKIM = %+v, want pass", out.DKIM)
			}
			// mail.example.com 与 example.com 在 relaxed adkim 下同属组织根域 example.com -> DMARC pass
			if out.DMARC.Result != ResultPass || !out.DMARC.AlignedDKIM || out.DMARC.EffectivePolicy != PolicyReject {
				t.Fatalf("DMARC = %+v, want pass with aligned DKIM", out.DMARC)
			}

			// 篡改正文应立即导致 DKIM fail + DMARC fail
			tampered := strings.Replace(raw, "Hello World", "Tampered!", 1)
			badOut, err := EvaluateMessage(context.Background(), res, strings.NewReader(tampered), "fail", "bounce@other.example", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if badOut.DKIM.Result != ResultFail || badOut.DMARC.Result != ResultFail {
				t.Fatalf("tampered = %+v, want dkim=fail dmarc=fail", badOut)
			}
		})
	}
}

func TestDKIMEd25519AndExpiredAndRevoked(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	body := "Ed25519 body\r\n"
	bState := newBodyHashState("sha256", "relaxed", -1)
	_ = streamBodyHashes(strings.NewReader(body), []*bodyHashState{bState})
	bh, _ := bState.finish()

	rawHeaders := "From: <u@ed.example>\r\nSubject: EdTest\r\n"
	now := time.Unix(1700000000, 0)
	sigPrefix := fmt.Sprintf("DKIM-Signature: v=1; a=ed25519-sha256; c=relaxed/relaxed; d=ed.example; s=ed1; x=%d; h=from:subject; bh=%s;",
		now.Unix()+300, base64.StdEncoding.EncodeToString(bh))
	tmpl := sigPrefix + " b=\r\n"

	h := sha256.New()
	_, _ = h.Write([]byte("from:<u@ed.example>\r\nsubject:EdTest\r\n"))
	_, _ = h.Write([]byte(canonicalizeHeaderField(tmpl, "relaxed")))
	sig := ed25519.Sign(priv, h.Sum(nil))
	rawMsg := sigPrefix + " b=" + base64.StdEncoding.EncodeToString(sig) + "\r\n" + rawHeaders + "\r\n" + body

	res := &fakeTXTResolver{txt: map[string][]string{
		"ed1._domainkey.ed.example": {"v=DKIM1; k=ed25519; p=" + base64.StdEncoding.EncodeToString(pub)},
		"_dmarc.ed.example":         {"v=DMARC1; p=quarantine; adkim=s"},
	}}
	out, err := EvaluateMessage(context.Background(), res, strings.NewReader(rawMsg), "none", "", now)
	if err != nil || out.DKIM.Result != ResultPass || out.DMARC.Result != ResultPass {
		t.Fatalf("ed25519 valid failed: err=%v out=%+v", err, out)
	}

	// 过期应判 fail
	expOut, _ := EvaluateMessage(context.Background(), res, strings.NewReader(rawMsg), "none", "", now.Add(time.Hour))
	if expOut.DKIM.Result != ResultFail || expOut.DMARC.Result != ResultFail {
		t.Fatalf("expired signature should fail: %+v", expOut)
	}

	// 空 p=（吊销公钥）应判 fail
	res.txt["ed1._domainkey.ed.example"] = []string{"v=DKIM1; k=ed25519; p="}
	revOut, _ := EvaluateMessage(context.Background(), res, strings.NewReader(rawMsg), "none", "", now)
	if revOut.DKIM.Result != ResultFail {
		t.Fatalf("revoked key should fail: %+v", revOut)
	}
}

func TestDMARCSPFAlignmentAndSubdomains(t *testing.T) {
	res := &fakeTXTResolver{txt: map[string][]string{
		"_dmarc.com.cn":        {"v=DMARC1; p=none"}, // 应查组织根域而非公共后缀
		"_dmarc.pylin.com.cn":  {"v=DMARC1; p=reject; sp=quarantine; aspf=r"},
	}}
	// 子域发信 mail.pylin.com.cn 对齐 bounce.pylin.com.cn -> 组织根域均是 pylin.com.cn
	out := EvaluateDMARC(context.Background(), res, "mail.pylin.com.cn", "pass", "bounce.pylin.com.cn", nil)
	if out.Result != ResultPass || !out.AlignedSPF || out.EffectivePolicy != PolicyQuarantine {
		t.Fatalf("subdomain SPF alignment failed: %+v", out)
	}

	// 严格对齐下子域不匹配
	res.txt["_dmarc.pylin.com.cn"] = []string{"v=DMARC1; p=reject; aspf=s"}
	strictFail := EvaluateDMARC(context.Background(), res, "pylin.com.cn", "pass", "bounce.pylin.com.cn", nil)
	if strictFail.Result != ResultFail || strictFail.AlignedSPF || strictFail.EffectivePolicy != PolicyReject {
		t.Fatalf("strict SPF alignment should fail: %+v", strictFail)
	}

	// 非 UTF-8 RFC2047 From 头（如 GB2312）仍应正常抽取出域名
	if got := ExtractFromDomain("=?gb2312?b?wglhb21pie1ptw8gv6q3xca9zkg=?= <support-mimo@xiaomi.com>"); got != "xiaomi.com" {
		t.Fatalf("ExtractFromDomain gb2312 = %q, want xiaomi.com", got)
	}
}
