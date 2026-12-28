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

// COSStore 是基于纯标准库实现的腾讯云 COS 对象存储适配器（支持内网直连与公网预签名直发）。
type COSStore struct {
	cfg           ObjectConfig
	chunkBytes    int64
	concurrency   int
	serverBaseURL *url.URL
	publicBaseURL *url.URL
	client        *http.Client
}

// NewCOSStore 构造腾讯云 COS 对象存储适配器。
func NewCOSStore(cfg ObjectConfig, chunkBytes int64, concurrency int) (*COSStore, error) {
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

	cfg.Prefix = strings.Trim(strings.TrimSpace(cfg.Prefix), "/")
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

func (s *COSStore) Kind() Driver { return DriverObject }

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

	auth := cosSignHeader(s.cfg.AccessKeyID, s.cfg.AccessKeySecret, method, uriPath, query, signHdrs, time.Now(), 10*time.Minute)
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

func (s *COSStore) CloseIdleConnections() {
	if s.client != nil {
		s.client.CloseIdleConnections()
	}
}

func drainAndClose(rc io.ReadCloser) {
	if rc == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(rc, 64<<10))
	_ = rc.Close()
}

func (s *COSStore) Put(ctx context.Context, key string, r io.Reader, size int64, opts PutOptions) error {
	if r == nil {
		return fmt.Errorf("%w: 上传流为空", ErrInvalidConfig)
	}
	if size >= 0 && size <= cosSinglePutLimit {
		return s.putSingle(ctx, key, r, size, opts)
	}
	return s.putMultipartStream(ctx, key, r, size, opts)
}

func (s *COSStore) putSingle(ctx context.Context, key string, r io.Reader, size int64, opts PutOptions) error {
	uriPath, err := s.objectURIPath(key)
	if err != nil {
		return err
	}
	var body io.ReadSeeker
	if br, ok := r.(*bytes.Reader); ok && int64(br.Len()) == size {
		body = br
	} else {
		buf := make([]byte, size)
		if _, err := io.ReadFull(r, buf); err != nil {
			return fmt.Errorf("cos: 读取上传内容失败: %w", err)
		}
		var extra [1]byte
		if n, _ := r.Read(extra[:]); n > 0 {
			return fmt.Errorf("cos: 上传字节长度超出声明 want=%d", size)
		}
		body = bytes.NewReader(buf)
	}
	hdrs := http.Header{}
	ct := opts.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	hdrs.Set("Content-Type", ct)
	if opts.ForbidOverwrite {
		hdrs.Set("x-cos-forbid-overwrite", "true")
	}

	res, err := s.doSigned(ctx, http.MethodPut, uriPath, nil, body, size, hdrs)
	if err != nil {
		return err
	}
	defer drainAndClose(res.Body)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if opts.ForbidOverwrite && res.StatusCode == http.StatusConflict {
			return ErrObjectExists
		}
		return cosHTTPError("put", res)
	}
	return nil
}

func (s *COSStore) putMultipartStream(ctx context.Context, key string, r io.Reader, expectedSize int64, opts PutOptions) error {
	uploadID, err := s.InitMultipart(ctx, key, opts.ContentType, opts)
	if err != nil {
		return err
	}

	chunkSize := s.chunkBytes
	if chunkSize < 5<<20 {
		chunkSize = 5 << 20
	}

	workers := s.concurrency
	if workers <= 0 {
		workers = 1
	}

	bufPool := &sync.Pool{
		New: func() any {
			return make([]byte, chunkSize)
		},
	}

	type partJob struct {
		partNo int
		buf    []byte
		n      int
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
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				if ctx.Err() != nil {
					bufPool.Put(job.buf)
					continue
				}
				data := job.buf[:job.n]
				up, uerr := s.UploadPart(ctx, key, uploadID, job.partNo, bytes.NewReader(data), int64(len(data)))
				bufPool.Put(job.buf)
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
	var totalRead int64
	for {
		buf := bufPool.Get().([]byte)
		if int64(len(buf)) != chunkSize {
			buf = make([]byte, chunkSize)
		}
		n, rerr := io.ReadFull(r, buf)
		if n > 0 {
			totalRead += int64(n)
			partNo++
			select {
			case jobs <- partJob{partNo: partNo, buf: buf, n: n}:
			case <-ctx.Done():
				bufPool.Put(buf)
			}
		} else {
			bufPool.Put(buf)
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

	abortWithTimeout := func() {
		actx, acancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer acancel()
		_ = s.AbortMultipart(actx, key, uploadID)
	}

	if firstErr != nil {
		abortWithTimeout()
		return firstErr
	}
	if expectedSize >= 0 && totalRead != expectedSize {
		abortWithTimeout()
		return fmt.Errorf("cos: 流式上传字节长度不匹配 got=%d want=%d", totalRead, expectedSize)
	}
	if partNo == 0 {
		abortWithTimeout()
		return s.putSingle(ctx, key, bytes.NewReader(nil), 0, opts)
	}
	if err := s.CompleteMultipart(ctx, key, uploadID, parts, opts); err != nil {
		abortWithTimeout()
		return err
	}
	return nil
}

type cosInitMultipartXML struct {
	UploadID string `xml:"UploadId"`
}

func (s *COSStore) InitMultipart(ctx context.Context, key string, contentType string, opts ...PutOptions) (string, error) {
	uriPath, err := s.objectURIPath(key)
	if err != nil {
		return "", err
	}
	hdrs := http.Header{}
	if contentType != "" {
		hdrs.Set("Content-Type", contentType)
	}
	forbidOverwrite := len(opts) > 0 && opts[0].ForbidOverwrite
	if forbidOverwrite {
		hdrs.Set("x-cos-forbid-overwrite", "true")
	}
	query := url.Values{"uploads": {""}}
	res, err := s.doSigned(ctx, http.MethodPost, uriPath, query, nil, 0, hdrs)
	if err != nil {
		return "", err
	}
	defer drainAndClose(res.Body)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if forbidOverwrite && res.StatusCode == http.StatusConflict {
			return "", ErrObjectExists
		}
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
	var body io.ReadSeeker
	actualSize := size
	if br, ok := r.(*bytes.Reader); ok && (size < 0 || int64(br.Len()) == size) {
		actualSize = int64(br.Len())
		body = br
	} else if size >= 0 {
		buf := make([]byte, size)
		if _, err := io.ReadFull(r, buf); err != nil {
			return UploadedPart{}, fmt.Errorf("cos: 读取分片失败: %w", err)
		}
		var extra [1]byte
		if n, _ := r.Read(extra[:]); n > 0 {
			return UploadedPart{}, fmt.Errorf("cos: 分片长度超出声明 want=%d", size)
		}
		body = bytes.NewReader(buf)
	} else {
		data, err := io.ReadAll(r)
		if err != nil {
			return UploadedPart{}, err
		}
		actualSize = int64(len(data))
		body = bytes.NewReader(data)
	}
	query := url.Values{
		"partNumber": {strconv.Itoa(partNo)},
		"uploadId":   {uploadID},
	}
	res, err := s.doSigned(ctx, http.MethodPut, uriPath, query, body, actualSize, nil)
	if err != nil {
		return UploadedPart{}, err
	}
	defer drainAndClose(res.Body)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return UploadedPart{}, cosHTTPError("upload_part", res)
	}
	etag := strings.Trim(strings.TrimSpace(res.Header.Get("ETag")), `"`)
	return UploadedPart{
		PartNumber: partNo,
		ETag:       etag,
		Size:       actualSize,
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

type cosErrorXML struct {
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
}

func (s *COSStore) CompleteMultipart(ctx context.Context, key, uploadID string, parts []UploadedPart, opts ...PutOptions) error {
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
	for i, p := range sorted {
		if p.PartNumber <= 0 {
			return fmt.Errorf("%w: 非法分片序号 %d", ErrInvalidConfig, p.PartNumber)
		}
		if i > 0 && p.PartNumber == sorted[i-1].PartNumber {
			return fmt.Errorf("%w: 重复分片序号 %d", ErrInvalidConfig, p.PartNumber)
		}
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
	forbidOverwrite := len(opts) > 0 && opts[0].ForbidOverwrite
	if forbidOverwrite {
		hdrs.Set("x-cos-forbid-overwrite", "true")
	}
	query := url.Values{"uploadId": {uploadID}}
	res, err := s.doSigned(ctx, http.MethodPost, uriPath, query, bytes.NewReader(raw), int64(len(raw)), hdrs)
	if err != nil {
		return err
	}
	defer drainAndClose(res.Body)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if forbidOverwrite && res.StatusCode == http.StatusConflict {
			return ErrObjectExists
		}
		if res.StatusCode == http.StatusNotFound {
			return ErrNotFound
		}
		return cosHTTPError("complete_multipart", res)
	}
	// COS / S3 在 200 OK 分片合并阶段若出错可能返回 <Error> XML 体。
	body, err := io.ReadAll(io.LimitReader(res.Body, 256<<10))
	if err != nil {
		return err
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && bytes.Contains(trimmed, []byte("<Error")) {
		var cerr cosErrorXML
		if uerr := xml.Unmarshal(trimmed, &cerr); uerr == nil && (cerr.Code != "" || cerr.Message != "") {
			if forbidOverwrite && (cerr.Code == "FileAlreadyExists" || cerr.Code == "ObjectAlreadyExists") {
				return ErrObjectExists
			}
			return fmt.Errorf("cos complete_multipart: %s: %s", cerr.Code, cerr.Message)
		}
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
	defer drainAndClose(res.Body)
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
	rangeRequested := offset > 0 || length > 0
	if rangeRequested {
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
		drainAndClose(res.Body)
		return nil, 0, ErrNotFound
	}
	if res.StatusCode != http.StatusPartialContent && res.StatusCode != http.StatusOK {
		defer drainAndClose(res.Body)
		return nil, 0, cosHTTPError("open_range", res)
	}
	if offset > 0 && res.StatusCode != http.StatusPartialContent {
		drainAndClose(res.Body)
		return nil, 0, fmt.Errorf("cos open_range: 请求偏移 %d 但服务端未返回 206 Partial Content (status=%d)", offset, res.StatusCode)
	}
	total := res.ContentLength
	body := res.Body
	if res.StatusCode == http.StatusPartialContent {
		if parsedTotal, ok := parseTotalFromContentRange(res.Header.Get("Content-Range")); ok {
			total = parsedTotal
		}
	} else if length > 0 {
		body = struct {
			io.Reader
			io.Closer
		}{
			Reader: io.LimitReader(res.Body, length),
			Closer: res.Body,
		}
	}
	return body, total, nil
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
	defer drainAndClose(res.Body)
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
	defer drainAndClose(res.Body)
	if res.StatusCode == http.StatusNotFound || (res.StatusCode >= 200 && res.StatusCode < 300) {
		return nil
	}
	return cosHTTPError("delete", res)
}

func (s *COSStore) Health(ctx context.Context) (map[string]any, error) {
	healthPath := strings.TrimRight(s.serverBaseURL.Path, "/")
	if healthPath == "" {
		healthPath = "/"
	}
	res, err := s.doSigned(ctx, http.MethodHead, healthPath, nil, nil, 0, nil)
	if err != nil {
		return nil, err
	}
	defer drainAndClose(res.Body)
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
		q.Set("response-content-disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`,
			sanitizeASCIIFileName(opts.FileName), cosURIEncode(opts.FileName)))
	}
	if opts.ContentType != "" {
		q.Set("response-content-type", opts.ContentType)
	}
	uriPath := strings.TrimRight(s.publicBaseURL.Path, "/") + "/" + rel
	return cosPresignURL(s.cfg.AccessKeyID, s.cfg.AccessKeySecret, s.publicBaseURL, uriPath, q, time.Now(), ttl), nil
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
