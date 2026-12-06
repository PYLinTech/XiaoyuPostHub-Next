package storage

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const cosSinglePutLimit int64 = 32 << 20 // >= 32 MiB 自动走原生 Multipart Upload

// COSStore 是基于纯标准库实现的腾讯云 COS 存储驱动（支持内网免费直连与公网预签名直发）。
type COSStore struct {
	cfg           COSConfig
	chunkBytes    int64
	concurrency   int
	serverBaseURL *url.URL
	publicBaseURL *url.URL
	client        *http.Client
}

// NewCOSStore 构造腾讯云 COS 存储驱动。
func NewCOSStore(cfg COSConfig, chunkBytes int64, concurrency int) (*COSStore, error) {
	if chunkBytes <= 0 {
		chunkBytes = DefaultUploadChunkBytes
	}
	if concurrency <= 0 {
		concurrency = DefaultUploadConcurrency
	}
	var internalURL, publicURL *url.URL
	var err error
	if cfg.EndpointInternal != "" {
		internalURL, err = resolveCOSBaseURL(cfg.EndpointInternal, cfg.Bucket)
		if err != nil {
			return nil, fmt.Errorf("%w: 解析 endpointInternal 失败: %v", ErrInvalidConfig, err)
		}
	}
	if cfg.EndpointPublic != "" {
		publicURL, err = resolveCOSBaseURL(cfg.EndpointPublic, cfg.Bucket)
		if err != nil {
			return nil, fmt.Errorf("%w: 解析 endpointPublic 失败: %v", ErrInvalidConfig, err)
		}
	}

	serverBase := internalURL
	if cfg.ServerFetchMode == FetchPublic || serverBase == nil {
		serverBase = publicURL
	}
	if serverBase == nil {
		return nil, fmt.Errorf("%w: 无法确定服务端 COS 访问端点", ErrInvalidConfig)
	}

	return &COSStore{
		cfg:           cfg,
		chunkBytes:    chunkBytes,
		concurrency:   concurrency,
		serverBaseURL: serverBase,
		publicBaseURL: publicURL,
		client: &http.Client{
			Timeout: 0,
			Transport: &http.Transport{
				Proxy: http.ProxyFromEnvironment,
				DialContext: (&net.Dialer{
					Timeout:   15 * time.Second,
					KeepAlive: 30 * time.Second,
				}).DialContext,
				TLSHandshakeTimeout:   15 * time.Second,
				ResponseHeaderTimeout: 60 * time.Second,
				IdleConnTimeout:       90 * time.Second,
				MaxIdleConns:          concurrency * 4,
				MaxIdleConnsPerHost:   concurrency * 4,
			},
		},
	}, nil
}

func resolveCOSBaseURL(rawEndpoint, bucket string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(rawEndpoint), "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("无效地址 %q", rawEndpoint)
	}
	host := u.Hostname()
	// 仅对标准裸 COS 域名（如 cos.ap-shanghai.myqcloud.com）自动补全 <bucket>. 前缀；
	// 已含桶名前缀、自定义 CDN 域名及测试 IP/localhost 原样保留。
	if (strings.HasPrefix(host, "cos.") || strings.HasPrefix(host, "cos-internal.")) &&
		(strings.HasSuffix(host, ".myqcloud.com") || strings.HasSuffix(host, ".tencentcos.cn")) &&
		!strings.HasPrefix(host, bucket+".") {
		if port := u.Port(); port != "" {
			u.Host = bucket + "." + host + ":" + port
		} else {
			u.Host = bucket + "." + host
		}
	}
	return u, nil
}

func (s *COSStore) Kind() Driver { return DriverCOS }

func (s *COSStore) objectURIPath(key string) (string, error) {
	rel, err := cleanObjectKey(key)
	if err != nil {
		return "", err
	}
	if s.cfg.Prefix != "" {
		rel = s.cfg.Prefix + "/" + rel
	}
	basePath := strings.TrimRight(s.serverBaseURL.Path, "/")
	return basePath + "/" + rel, nil
}

func (s *COSStore) doSigned(ctx context.Context, method, uriPath string, query url.Values, body io.Reader, contentLen int64, extraHeaders http.Header) (*http.Response, error) {
	target := *s.serverBaseURL
	target.Path = uriPath
	if len(query) > 0 {
		target.RawQuery = encodeCOSQuery(query)
	}

	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, err
	}
	req.Host = s.serverBaseURL.Host
	if contentLen >= 0 {
		req.ContentLength = contentLen
	}

	signHdrs := http.Header{}
	signHdrs.Set("Host", s.serverBaseURL.Host)
	for k, vs := range extraHeaders {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
		lk := strings.ToLower(k)
		if lk == "content-type" || lk == "content-md5" || strings.HasPrefix(lk, "x-cos-") {
			signHdrs[k] = append([]string(nil), vs...)
		}
	}

	auth := cosSignHeader(s.cfg.SecretID, s.cfg.SecretKey, method, uriPath, query, signHdrs, time.Now(), 10*time.Minute)
	req.Header.Set("Authorization", auth)

	return s.client.Do(req)
}

func encodeCOSQuery(vals url.Values) string {
	var parts []string
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		vs := vals[k]
		if len(vs) == 0 {
			parts = append(parts, cosURIEncode(k))
			continue
		}
		for _, v := range vs {
			if v == "" {
				parts = append(parts, cosURIEncode(k))
			} else {
				parts = append(parts, cosURIEncode(k)+"="+cosURIEncode(v))
			}
		}
	}
	return strings.Join(parts, "&")
}

func (s *COSStore) Put(ctx context.Context, key string, r io.Reader, size int64, opts PutOptions) error {
	if r == nil {
		return fmt.Errorf("%w: 上传流为空", ErrInvalidConfig)
	}
	if size >= 0 && size <= cosSinglePutLimit {
		return s.putSingle(ctx, key, r, size, opts)
	}
	return s.putMultipartStream(ctx, key, r, opts)
}

func (s *COSStore) putSingle(ctx context.Context, key string, r io.Reader, size int64, opts PutOptions) error {
	uriPath, err := s.objectURIPath(key)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if size >= 0 && int64(len(data)) != size {
		return fmt.Errorf("cos: 上传字节长度不匹配 got=%d want=%d", len(data), size)
	}
	hdrs := http.Header{}
	ct := opts.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	hdrs.Set("Content-Type", ct)

	res, err := s.doSigned(ctx, http.MethodPut, uriPath, nil, bytes.NewReader(data), int64(len(data)), hdrs)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return cosHTTPError("put", res)
	}
	return nil
}

func (s *COSStore) putMultipartStream(ctx context.Context, key string, r io.Reader, opts PutOptions) error {
	uploadID, err := s.InitMultipart(ctx, key, opts.ContentType)
	if err != nil {
		return err
	}

	chunkSize := s.chunkBytes
	if chunkSize < 5<<20 {
		chunkSize = 5 << 20
	}

	type partJob struct {
		partNo int
		data   []byte
	}
	jobs := make(chan partJob)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		parts    []UploadedPart
		firstErr error
	)
	workers := s.concurrency
	if workers <= 0 {
		workers = 1
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				if ctx.Err() != nil {
					continue
				}
				up, uerr := s.UploadPart(ctx, key, uploadID, job.partNo, bytes.NewReader(job.data), int64(len(job.data)))
				if uerr != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = uerr
					}
					mu.Unlock()
					cancel()
					continue
				}
				mu.Lock()
				parts = append(parts, up)
				mu.Unlock()
			}
		}()
	}

	partNo := 0
	for {
		buf := make([]byte, chunkSize)
		n, rerr := io.ReadFull(r, buf)
		if n > 0 {
			partNo++
			select {
			case jobs <- partJob{partNo: partNo, data: buf[:n]}:
			case <-ctx.Done():
			}
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			break
		}
		if rerr != nil {
			mu.Lock()
			if firstErr == nil {
				firstErr = rerr
			}
			mu.Unlock()
			cancel()
			break
		}
		if ctx.Err() != nil {
			break
		}
	}
	close(jobs)
	wg.Wait()

	if firstErr != nil {
		_ = s.AbortMultipart(context.Background(), key, uploadID)
		return firstErr
	}
	if partNo == 0 {
		_ = s.AbortMultipart(context.Background(), key, uploadID)
		return s.putSingle(ctx, key, bytes.NewReader(nil), 0, opts)
	}
	if err := s.CompleteMultipart(ctx, key, uploadID, parts); err != nil {
		_ = s.AbortMultipart(context.Background(), key, uploadID)
		return err
	}
	return nil
}

type cosInitMultipartXML struct {
	UploadID string `xml:"UploadId"`
}

func (s *COSStore) InitMultipart(ctx context.Context, key string, contentType string) (string, error) {
	uriPath, err := s.objectURIPath(key)
	if err != nil {
		return "", err
	}
	hdrs := http.Header{}
	if contentType != "" {
		hdrs.Set("Content-Type", contentType)
	}
	query := url.Values{"uploads": {""}}
	res, err := s.doSigned(ctx, http.MethodPost, uriPath, query, nil, 0, hdrs)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", cosHTTPError("init_multipart", res)
	}
	var out cosInitMultipartXML
	if err := xml.NewDecoder(res.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("cos: 解析 InitMultipart 响应失败: %w", err)
	}
	if strings.TrimSpace(out.UploadID) == "" {
		return "", fmt.Errorf("cos: InitMultipart 未返回 UploadId")
	}
	return out.UploadID, nil
}

func (s *COSStore) UploadPart(ctx context.Context, key, uploadID string, partNo int, r io.Reader, size int64) (UploadedPart, error) {
	if partNo <= 0 || partNo > 10000 {
		return UploadedPart{}, fmt.Errorf("%w: COS partNo 必须在 1..10000 之间", ErrInvalidConfig)
	}
	uriPath, err := s.objectURIPath(key)
	if err != nil {
		return UploadedPart{}, err
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return UploadedPart{}, err
	}
	if size >= 0 && int64(len(data)) != size {
		return UploadedPart{}, fmt.Errorf("cos: 分片长度不匹配 got=%d want=%d", len(data), size)
	}
	query := url.Values{
		"partNumber": {strconv.Itoa(partNo)},
		"uploadId":   {uploadID},
	}
	res, err := s.doSigned(ctx, http.MethodPut, uriPath, query, bytes.NewReader(data), int64(len(data)), nil)
	if err != nil {
		return UploadedPart{}, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return UploadedPart{}, cosHTTPError("upload_part", res)
	}
	etag := strings.Trim(strings.TrimSpace(res.Header.Get("ETag")), `"`)
	return UploadedPart{
		PartNumber: partNo,
		ETag:       etag,
		Size:       int64(len(data)),
	}, nil
}

type cosCompleteMultipartReq struct {
	XMLName xml.Name          `xml:"CompleteMultipartUpload"`
	Parts   []cosCompletePart `xml:"Part"`
}

type cosCompletePart struct {
	PartNumber int    `xml:"PartNumber"`
	ETag       string `xml:"ETag"`
}

func (s *COSStore) CompleteMultipart(ctx context.Context, key, uploadID string, parts []UploadedPart) error {
	if len(parts) == 0 {
		return fmt.Errorf("%w: 分片列表不能为空", ErrInvalidConfig)
	}
	uriPath, err := s.objectURIPath(key)
	if err != nil {
		return err
	}
	sorted := append([]UploadedPart(nil), parts...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].PartNumber < sorted[j].PartNumber })

	reqDoc := cosCompleteMultipartReq{Parts: make([]cosCompletePart, 0, len(sorted))}
	for _, p := range sorted {
		etag := strings.Trim(p.ETag, `"`)
		reqDoc.Parts = append(reqDoc.Parts, cosCompletePart{
			PartNumber: p.PartNumber,
			ETag:       `"` + etag + `"`,
		})
	}
	raw, err := xml.Marshal(reqDoc)
	if err != nil {
		return err
	}
	hdrs := http.Header{}
	hdrs.Set("Content-Type", "application/xml")
	query := url.Values{"uploadId": {uploadID}}
	res, err := s.doSigned(ctx, http.MethodPost, uriPath, query, bytes.NewReader(raw), int64(len(raw)), hdrs)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return cosHTTPError("complete_multipart", res)
	}
	return nil
}

func (s *COSStore) AbortMultipart(ctx context.Context, key, uploadID string) error {
	uriPath, err := s.objectURIPath(key)
	if err != nil {
		return err
	}
	query := url.Values{"uploadId": {uploadID}}
	res, err := s.doSigned(ctx, http.MethodDelete, uriPath, query, nil, 0, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound || (res.StatusCode >= 200 && res.StatusCode < 300) {
		return nil
	}
	return cosHTTPError("abort_multipart", res)
}

func (s *COSStore) OpenRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, int64, error) {
	if offset < 0 || length < 0 {
		return nil, 0, fmt.Errorf("%w: 非法 Range 参数", ErrInvalidConfig)
	}
	uriPath, err := s.objectURIPath(key)
	if err != nil {
		return nil, 0, err
	}
	hdrs := http.Header{}
	if offset > 0 || length > 0 {
		if length > 0 {
			hdrs.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, offset+length-1))
		} else {
			hdrs.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}
	}
	res, err := s.doSigned(ctx, http.MethodGet, uriPath, nil, nil, 0, hdrs)
	if err != nil {
		return nil, 0, err
	}
	if res.StatusCode == http.StatusNotFound {
		_ = res.Body.Close()
		return nil, 0, ErrNotFound
	}
	if res.StatusCode != http.StatusPartialContent && res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		return nil, 0, cosHTTPError("open_range", res)
	}
	total := res.ContentLength
	if res.StatusCode == http.StatusPartialContent {
		if parsedTotal, ok := parseTotalFromContentRange(res.Header.Get("Content-Range")); ok {
			total = parsedTotal
		}
	}
	return res.Body, total, nil
}

func parseTotalFromContentRange(cr string) (int64, bool) {
	slash := strings.LastIndex(cr, "/")
	if slash < 0 {
		return 0, false
	}
	part := strings.TrimSpace(cr[slash+1:])
	if part == "*" || part == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(part, 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func (s *COSStore) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	uriPath, err := s.objectURIPath(key)
	if err != nil {
		return ObjectInfo{}, err
	}
	res, err := s.doSigned(ctx, http.MethodHead, uriPath, nil, nil, 0, nil)
	if err != nil {
		return ObjectInfo{}, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return ObjectInfo{}, ErrNotFound
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return ObjectInfo{}, cosHTTPError("stat", res)
	}
	var mod time.Time
	if lm := res.Header.Get("Last-Modified"); lm != "" {
		mod, _ = http.ParseTime(lm)
	}
	return ObjectInfo{
		Size:         res.ContentLength,
		ETag:         strings.Trim(strings.TrimSpace(res.Header.Get("ETag")), `"`),
		LastModified: mod,
	}, nil
}

func (s *COSStore) Delete(ctx context.Context, key string) error {
	uriPath, err := s.objectURIPath(key)
	if err != nil {
		return err
	}
	res, err := s.doSigned(ctx, http.MethodDelete, uriPath, nil, nil, 0, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound || (res.StatusCode >= 200 && res.StatusCode < 300) {
		return nil
	}
	return cosHTTPError("delete", res)
}

func (s *COSStore) Health(ctx context.Context) (map[string]any, error) {
	res, err := s.doSigned(ctx, http.MethodHead, "/", nil, nil, 0, nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, cosHTTPError("health", res)
	}
	return map[string]any{
		"bucket":                s.cfg.Bucket,
		"region":                s.cfg.Region,
		"serverFetchMode":       s.cfg.ServerFetchMode,
		"serverEndpoint":        s.serverBaseURL.Host,
		"directDownloadEnabled": s.cfg.DirectDownloadEnabled,
	}, nil
}

func (s *COSStore) PresignGet(_ context.Context, key string, ttl time.Duration, opts PresignOptions) (string, error) {
	if !s.cfg.DirectDownloadEnabled || s.publicBaseURL == nil {
		return "", ErrPresignUnsupported
	}
	rel, err := cleanObjectKey(key)
	if err != nil {
		return "", err
	}
	if s.cfg.Prefix != "" {
		rel = s.cfg.Prefix + "/" + rel
	}
	if ttl <= 0 {
		ttl = time.Duration(s.cfg.PresignTTLSeconds) * time.Second
		if ttl <= 0 {
			ttl = time.Duration(DefaultPresignTTLSeconds) * time.Second
		}
	}
	q := url.Values{}
	if opts.FileName != "" {
		disp := "attachment"
		if opts.Inline {
			disp = "inline"
		}
		q.Set("response-content-disposition", fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`,
			disp, sanitizeASCIIFileName(opts.FileName), cosURIEncode(opts.FileName)))
	}
	if opts.ContentType != "" {
		q.Set("response-content-type", opts.ContentType)
	}
	uriPath := strings.TrimRight(s.publicBaseURL.Path, "/") + "/" + rel
	return cosPresignURL(s.cfg.SecretID, s.cfg.SecretKey, s.publicBaseURL, uriPath, q, time.Now(), ttl), nil
}

func sanitizeASCIIFileName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r >= 0x20 && r <= 0x7e && r != '"' && r != '\\' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "download"
	}
	return b.String()
}

func cosHTTPError(op string, res *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	msg := strings.TrimSpace(string(raw))
	if len(msg) > 240 {
		msg = msg[:240]
	}
	if msg == "" {
		return fmt.Errorf("cos %s: HTTP %d", op, res.StatusCode)
	}
	return fmt.Errorf("cos %s: HTTP %d: %s", op, res.StatusCode, msg)
}
