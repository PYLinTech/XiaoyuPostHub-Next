package storage

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// cosSignHeader 生成腾讯云 COS 请求所需的 Authorization 签名头。
func cosSignHeader(secretID, secretKey, method, uriPath string, query url.Values, headers http.Header, now time.Time, ttl time.Duration) string {
	start := now.Add(-60 * time.Second).Unix()
	end := now.Add(ttl).Unix()
	signTime := fmt.Sprintf("%d;%d", start, end)

	signKey := hmacSHA1Hex([]byte(secretKey), []byte(signTime))

	paramList, canonicalParams := canonicalizeValues(query)
	headerList, canonicalHeaders := canonicalizeHeaders(headers)

	httpString := strings.ToLower(method) + "\n" +
		uriPath + "\n" +
		canonicalParams + "\n" +
		canonicalHeaders + "\n"

	h := sha1.Sum([]byte(httpString))
	stringToSign := "sha1\n" + signTime + "\n" + hex.EncodeToString(h[:]) + "\n"
	signature := hmacSHA1Hex([]byte(signKey), []byte(stringToSign))

	return fmt.Sprintf(
		"q-sign-algorithm=sha1&q-ak=%s&q-sign-time=%s&q-key-time=%s&q-header-list=%s&q-url-param-list=%s&q-signature=%s",
		secretID, signTime, signTime, headerList, paramList, signature,
	)
}

// cosPresignURL 生成腾讯云 COS 预签名直链 URL（签名参数全部置于 QueryString）。
func cosPresignURL(secretID, secretKey string, base *url.URL, uriPath string, query url.Values, now time.Time, ttl time.Duration) string {
	start := now.Add(-60 * time.Second).Unix()
	end := now.Add(ttl).Unix()
	signTime := fmt.Sprintf("%d;%d", start, end)
	signKey := hmacSHA1Hex([]byte(secretKey), []byte(signTime))

	headers := http.Header{}
	headers.Set("Host", base.Host)

	paramList, canonicalParams := canonicalizeValues(query)
	headerList, canonicalHeaders := canonicalizeHeaders(headers)

	httpString := "get\n" + uriPath + "\n" + canonicalParams + "\n" + canonicalHeaders + "\n"
	h := sha1.Sum([]byte(httpString))
	stringToSign := "sha1\n" + signTime + "\n" + hex.EncodeToString(h[:]) + "\n"
	signature := hmacSHA1Hex([]byte(signKey), []byte(stringToSign))

	outQuery := url.Values{}
	for k, vals := range query {
		for _, v := range vals {
			outQuery.Add(k, v)
		}
	}
	outQuery.Set("q-sign-algorithm", "sha1")
	outQuery.Set("q-ak", secretID)
	outQuery.Set("q-sign-time", signTime)
	outQuery.Set("q-key-time", signTime)
	outQuery.Set("q-header-list", headerList)
	outQuery.Set("q-url-param-list", paramList)
	outQuery.Set("q-signature", signature)

	u := *base
	u.Path = uriPath
	u.RawQuery = outQuery.Encode()
	return u.String()
}

func canonicalizeValues(vals url.Values) (keyList, canonical string) {
	if len(vals) == 0 {
		return "", ""
	}
	type pair struct {
		k string
		v string
	}
	var pairs []pair
	keySet := make(map[string]struct{}, len(vals))
	for k, vs := range vals {
		lk := strings.ToLower(k)
		keySet[lk] = struct{}{}
		if len(vs) == 0 {
			pairs = append(pairs, pair{k: lk, v: ""})
			continue
		}
		for _, v := range vs {
			pairs = append(pairs, pair{k: lk, v: v})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].k != pairs[j].k {
			return pairs[i].k < pairs[j].k
		}
		return pairs[i].v < pairs[j].v
	})
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, cosURIEncode(k))
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(pairs))
	for _, p := range pairs {
		parts = append(parts, cosURIEncode(p.k)+"="+cosURIEncode(p.v))
	}
	return strings.Join(keys, ";"), strings.Join(parts, "&")
}

func canonicalizeHeaders(hdrs http.Header) (keyList, canonical string) {
	if len(hdrs) == 0 {
		return "", ""
	}
	type pair struct {
		k string
		v string
	}
	var pairs []pair
	for k, vs := range hdrs {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" {
			continue
		}
		joined := strings.TrimSpace(strings.Join(vs, ","))
		pairs = append(pairs, pair{k: lk, v: joined})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].k < pairs[j].k })

	keys := make([]string, 0, len(pairs))
	parts := make([]string, 0, len(pairs))
	for _, p := range pairs {
		ek := cosURIEncode(p.k)
		keys = append(keys, ek)
		parts = append(parts, ek+"="+cosURIEncode(p.v))
	}
	return strings.Join(keys, ";"), strings.Join(parts, "&")
}

// cosURIEncode 按 RFC 3986 编码（空格编码为 %20，保留 unreserved 字符 - . _ ~）。
func cosURIEncode(s string) string {
	esc := url.QueryEscape(s)
	esc = strings.ReplaceAll(esc, "+", "%20")
	esc = strings.ReplaceAll(esc, "*", "%2A")
	esc = strings.ReplaceAll(esc, "%7E", "~")
	return esc
}

func hmacSHA1Hex(key, data []byte) string {
	m := hmac.New(sha1.New, key)
	_, _ = m.Write(data)
	return hex.EncodeToString(m.Sum(nil))
}
