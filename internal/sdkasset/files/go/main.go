// XiaoyuPostHub-Next Go SDK 示例（v6）。
//
// 站点地址默认从 ../config.json 读取，可在 NewClient 的 baseURL 参数覆盖；
// API Key 只来自参数或 XIAOYU_API_KEY。
// 版本查询是公开接口，不需要 API Key；其余请求都需要 Key。
// 所有 path 参数都相对于 Key 的工作区，"/" 就是工作区根目录。
// 只做存储集成时直接使用 Upload/Download，无需创建分享或直链。
// 覆盖文件树、上传任务、下载/预览、云下载、分享与取件码、直链、归档和公告等用户侧操作。
// 密文计划在本地完成 XPH 解密并核对文件头与交付记录；明文计划同样核对
// 长度和 SHA-256，校验通过后才替换目标文件。
//
// 两类交付示例：
//
//	--serve-relay   方式 1：后端直连，由后端做中转（密文计划在本地解密，文件字节经本服务转发）；
//	--serve-direct  方式 2：后端只请求地址，浏览器拿对象存储直出地址直接取密文并本地解密。
package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	uploadWorkers = 3
)

// APIError 是服务端返回的业务错误；Status 为 0 表示网络层失败。
type APIError struct {
	Status     int    `json:"status,omitempty"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message,omitempty"`
	Detail     string `json:"detail,omitempty"`
	RetryAfter int    `json:"retryAfter,omitempty"`
}

func (e *APIError) Error() string {
	msg := e.Message
	if e.Code != "" {
		msg = fmt.Sprintf("[%s] %s", e.Code, msg)
	}
	if e.Detail != "" {
		return fmt.Sprintf("%s：%s", msg, e.Detail)
	}
	return msg
}

// Client 是一枚 API Key 对应的用户侧客户端。
type Client struct {
	BaseURL string
	APIKey  string
	HTTP    *http.Client
}

// NewClient 构造客户端。apiKey / baseURL 为空时回落到环境变量与 config.json。
func NewClient(apiKey, baseURL string) (*Client, error) {
	if apiKey == "" {
		apiKey = os.Getenv("XIAOYU_API_KEY")
	}
	if apiKey == "" {
		return nil, errors.New("缺少 API Key：设置 XIAOYU_API_KEY 或传入 apiKey")
	}
	resolved, err := resolveBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	return &Client{
		BaseURL: resolved,
		APIKey:  apiKey,
		HTTP:    &http.Client{Timeout: 0},
	}, nil
}

func resolveBaseURL(baseURL string) (string, error) {
	if baseURL == "" {
		var err error
		baseURL, err = loadBaseURL()
		if err != nil {
			return "", err
		}
	}
	baseURL = strings.TrimRight(baseURL, "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", errors.New("站点地址必须以 http:// 或 https:// 开头")
	}
	return baseURL, nil
}

func loadBaseURL() (string, error) {
	_, file, _, _ := runtime.Caller(0)
	data, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "config.json"))
	if err != nil {
		return "", fmt.Errorf("读取 config.json 失败: %w", err)
	}
	var cfg struct {
		BaseURL string `json:"baseUrl"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return "", fmt.Errorf("解析 config.json 失败: %w", err)
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return "", errors.New("config.json 缺少 baseUrl")
	}
	return cfg.BaseURL, nil
}

type envelope struct {
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	} `json:"error"`
}

func (c *Client) do(ctx context.Context, method, endpoint string, body any, out any) error {
	return requestJSON(ctx, c.HTTP, c.BaseURL, c.APIKey, method, endpoint, body, out)
}

func requestJSON(ctx context.Context, httpClient *http.Client, baseURL, apiKey, method, endpoint string, body, out any) error {
	var reader io.Reader
	contentType := ""
	switch value := body.(type) {
	case nil:
	case []byte:
		reader = bytes.NewReader(value)
		contentType = "application/octet-stream"
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
		contentType = "application/json"
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+endpoint, reader)
	if err != nil {
		return err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return &APIError{Status: 0, Message: "网络连接失败，请检查网络后重试", Detail: err.Error()}
	}
	defer resp.Body.Close()
	return readEnvelopeResponse(resp, out)
}

func readEnvelopeResponse(resp *http.Response, out any) error {
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	var env envelope
	_ = json.Unmarshal(raw, &env)
	if resp.StatusCode >= 400 || env.Error != nil {
		code := ""
		message := fmt.Sprintf("HTTP %d", resp.StatusCode)
		detail := string(raw)
		if env.Error != nil {
			code = env.Error.Code
			if env.Error.Message != "" {
				message = env.Error.Message
			}
			if env.Error.Detail != "" {
				detail = env.Error.Detail
			}
		}
		return &APIError{
			Status:     resp.StatusCode,
			Code:       code,
			Message:    message,
			Detail:     detail,
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
		}
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return err
		}
	}
	return nil
}

func parseRetryAfter(raw string) int {
	seconds, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || seconds <= 0 {
		return 0
	}
	return seconds
}

// SDKVersion 查询站点公开的示例 SDK 版本，不需要 API Key。
func SDKVersion(ctx context.Context, baseURL string) (string, error) {
	resolved, err := resolveBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	return fetchSDKVersion(ctx, http.DefaultClient, resolved)
}

// SDKVersion 使用方法所属 Client 的地址查询版本；该公开接口不发送 API Key。
func (c *Client) SDKVersion(ctx context.Context) (string, error) {
	return fetchSDKVersion(ctx, c.HTTP, c.BaseURL)
}

func fetchSDKVersion(ctx context.Context, httpClient *http.Client, baseURL string) (string, error) {
	var out struct {
		Version string `json:"version"`
	}
	if err := requestJSON(ctx, httpClient, baseURL, "", http.MethodGet, "/api/sdk/version", nil, &out); err != nil {
		return "", err
	}
	return out.Version, nil
}

// ---------------------------------------------------------------- 文件树

func (c *Client) Profile(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodGet, "/api/auth/profile", nil, &out)
	return out, err
}

func (c *Client) List(ctx context.Context, path string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodGet, "/api/fs/list?path="+url.QueryEscape(path), nil, &out)
	return out, err
}

func (c *Client) Stat(ctx context.Context, path string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodGet, "/api/fs/stat?path="+url.QueryEscape(path), nil, &out)
	return out, err
}

func (c *Client) Stats(ctx context.Context, path string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodGet, "/api/fs/stats?path="+url.QueryEscape(path), nil, &out)
	return out, err
}

func (c *Client) Search(ctx context.Context, query string) ([]map[string]any, error) {
	var out []map[string]any
	err := c.do(ctx, http.MethodGet, "/api/fs/search?q="+url.QueryEscape(query), nil, &out)
	return out, err
}

func (c *Client) Mkdir(ctx context.Context, parent, name string) error {
	return c.do(ctx, http.MethodPost, "/api/fs/mkdir", map[string]any{"parentPath": parent, "name": name}, nil)
}

func (c *Client) Rename(ctx context.Context, path, newName string) error {
	return c.do(ctx, http.MethodPost, "/api/fs/rename", map[string]any{"path": path, "newName": newName}, nil)
}

func (c *Client) Move(ctx context.Context, path, destParent string) error {
	return c.do(ctx, http.MethodPost, "/api/fs/move", map[string]any{"path": path, "destParent": destParent}, nil)
}

func (c *Client) Remove(ctx context.Context, path string) error {
	return c.do(ctx, http.MethodPost, "/api/fs/delete", map[string]any{"path": path}, nil)
}

// ---------------------------------------------------------------- 上传

// UploadDirect 单次流式 multipart 直传（POST /api/fs/upload）；返回创建的节点信息。
func (c *Client) UploadDirect(ctx context.Context, localPath, parent, conflictAction string) (map[string]any, error) {
	return c.uploadDirect(ctx, localPath, parent, conflictAction, "")
}

func (c *Client) uploadDirect(ctx context.Context, localPath, parent, conflictAction, storageID string) (map[string]any, error) {
	if parent == "" {
		parent = "/"
	}
	if conflictAction == "" {
		conflictAction = "rename"
	}
	file, err := os.Open(localPath)
	if err != nil {
		return nil, err
	}

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	contentType := mw.FormDataContentType()

	writeErrCh := make(chan error, 1)
	go func() {
		defer file.Close()
		var writeErr error
		defer func() {
			if closeErr := mw.Close(); writeErr == nil && closeErr != nil {
				writeErr = closeErr
			}
			if writeErr != nil {
				_ = pw.CloseWithError(writeErr)
			} else {
				_ = pw.Close()
			}
			writeErrCh <- writeErr
		}()
		if err := mw.WriteField("parentPath", parent); err != nil {
			writeErr = err
			return
		}
		if err := mw.WriteField("conflictAction", conflictAction); err != nil {
			writeErr = err
			return
		}
		if storageID != "" {
			if err := mw.WriteField("storageId", storageID); err != nil {
				writeErr = err
				return
			}
		}
		part, err := mw.CreateFormFile("file", filepath.Base(localPath))
		if err != nil {
			writeErr = err
			return
		}
		if _, err := io.Copy(part, file); err != nil {
			writeErr = err
			return
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/fs/upload", pr)
	if err != nil {
		_ = pr.CloseWithError(err)
		<-writeErrCh
		return nil, err
	}
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		_ = pr.CloseWithError(err)
		writeErr := <-writeErrCh
		if writeErr != nil && !errors.Is(writeErr, io.ErrClosedPipe) && !errors.Is(writeErr, err) {
			return nil, writeErr
		}
		return nil, &APIError{Status: 0, Message: "网络连接失败，请检查网络后重试", Detail: err.Error()}
	}
	defer resp.Body.Close()
	_ = pr.Close()
	writeErr := <-writeErrCh

	var node map[string]any
	if err := readEnvelopeResponse(resp, &node); err != nil {
		return nil, err
	}
	if writeErr != nil && !errors.Is(writeErr, io.ErrClosedPipe) {
		return nil, writeErr
	}
	return node, nil
}

// UploadResult 是初始化秒传或收尾轮询的完整响应。
type UploadResult struct {
	Dedup         bool           `json:"dedup"`
	Node          map[string]any `json:"node,omitempty"`
	SessionID     string         `json:"sessionId,omitempty"`
	ChunkSize     int64          `json:"chunkSize,omitempty"`
	ChunkTotal    int            `json:"chunkTotal,omitempty"`
	Received      []int          `json:"received,omitempty"`
	ExpiresAt     int64          `json:"expiresAt,omitempty"`
	State         string         `json:"state,omitempty"`
	FileName      string         `json:"fileName,omitempty"`
	Message       string         `json:"message,omitempty"`
	Error         string         `json:"error,omitempty"`
	ProgressBytes int64          `json:"progressBytes,omitempty"`
	TotalBytes    int64          `json:"totalBytes,omitempty"`
}

// Upload 完成一次完整上传：秒传探测、分片、收尾与状态轮询。
func (c *Client) Upload(ctx context.Context, localPath, parent, name, conflictAction string) (UploadResult, error) {
	if parent == "" {
		parent = "/"
	}
	if name == "" {
		name = filepath.Base(localPath)
	}
	if conflictAction == "" {
		conflictAction = "rename"
	}
	file, err := os.Open(localPath)
	if err != nil {
		return UploadResult{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return UploadResult{}, err
	}
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return UploadResult{}, err
	}
	var init UploadResult
	if err := c.do(ctx, http.MethodPost, "/api/upload/init", map[string]any{
		"checksum":       hex.EncodeToString(digest.Sum(nil)),
		"sizePlain":      info.Size(),
		"parentPath":     parent,
		"name":           name,
		"conflictAction": conflictAction,
	}, &init); err != nil {
		return UploadResult{}, err
	}
	if init.Dedup {
		return init, nil
	}
	received := make(map[int]bool, len(init.Received))
	for _, index := range init.Received {
		received[index] = true
	}
	pending := make([]int, 0, init.ChunkTotal)
	for index := 0; index < init.ChunkTotal; index++ {
		if !received[index] {
			pending = append(pending, index)
		}
	}
	session := url.PathEscape(init.SessionID)
	if len(pending) > 0 {
		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		jobs := make(chan int, len(pending))
		for _, index := range pending {
			jobs <- index
		}
		close(jobs)
		var wg sync.WaitGroup
		var once sync.Once
		var firstErr error
		fail := func(err error) {
			once.Do(func() {
				firstErr = err
				cancel()
			})
		}
		for worker := 0; worker < min(uploadWorkers, len(pending)); worker++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for index := range jobs {
					if runCtx.Err() != nil {
						return
					}
					offset := int64(index) * init.ChunkSize
					length := init.ChunkSize
					if remain := info.Size() - offset; remain < length {
						length = remain
					}
					if length < 0 || (length == 0 && (index > 0 || info.Size() > 0)) {
						fail(errors.New("读取本地文件失败：文件在上传过程中被截断"))
						return
					}
					buf := make([]byte, length)
					if length > 0 {
						n, err := file.ReadAt(buf, offset)
						if err != nil && !errors.Is(err, io.EOF) {
							fail(err)
							return
						}
						if n != len(buf) {
							fail(fmt.Errorf("读取本地文件失败：偏移 %d 期望 %d 字节，实得 %d 字节",
								offset, len(buf), n))
							return
						}
					}
					if err := c.do(runCtx, http.MethodPut,
						fmt.Sprintf("/api/upload/%s/chunk/%d", session, index), buf, nil); err != nil {
						fail(err)
						return
					}
				}
			}()
		}
		wg.Wait()
		if firstErr != nil {
			return UploadResult{}, firstErr
		}
	}
	var done UploadResult
	if err := c.do(ctx, http.MethodPost, "/api/upload/"+session+"/complete", nil, &done); err != nil {
		return UploadResult{}, err
	}
	if done.State == "done" {
		return done, nil
	}
	if done.State == "error" {
		return UploadResult{}, fmt.Errorf("上传失败：%s", done.Error)
	}
	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		var job UploadResult
		if err := c.do(ctx, http.MethodGet, "/api/upload/"+session, nil, &job); err != nil {
			return UploadResult{}, err
		}
		switch job.State {
		case "done":
			return job, nil
		case "error":
			return UploadResult{}, fmt.Errorf("上传失败：%s", job.Error)
		}
		select {
		case <-ctx.Done():
			return UploadResult{}, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return UploadResult{}, errors.New("上传收尾超时")
}

func (c *Client) UploadTasks(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodGet, "/api/upload/tasks", nil, &out)
	return out, err
}

func (c *Client) UploadStatus(ctx context.Context, session string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodGet, "/api/upload/"+url.PathEscape(session), nil, &out)
	return out, err
}

func (c *Client) CancelUpload(ctx context.Context, session string) error {
	return c.do(ctx, http.MethodPost, "/api/upload/"+url.PathEscape(session)+"/cancel", nil, nil)
}

func (c *Client) ResolveUpload(ctx context.Context, session, checksum string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodPost, "/api/upload/"+url.PathEscape(session)+"/resolve",
		map[string]any{"checksum": checksum}, &out)
	return out, err
}

// ---------------------------------------------------------------- 下载

type DeliveryMeta struct {
	ChunkLog2   int    `json:"chunkLog2"`
	PlainSize   int64  `json:"plainSize"`
	CipherSize  int64  `json:"cipherSize"`
	NoncePrefix uint32 `json:"noncePrefix"`
	Checksum    string `json:"checksum"`
	KeyEnvelope string `json:"keyEnvelope"`
}

// DeliveryPlan 是站点返回的下载或预览交付计划。
// LocalDecryptMaxBytes 来自服务端动态配置（delivery.local_decrypt_max_bytes），
// 表示客户端允许在本地解密的最大明文字节数；超过该上限时应改走 proxy_decrypt 明文流。
type DeliveryPlan struct {
	Purpose              string        `json:"purpose"`
	FileName             string        `json:"fileName"`
	MimeType             string        `json:"mimeType"`
	Checksum             string        `json:"checksum"`
	Mode                 string        `json:"mode"`
	URL                  string        `json:"url"`
	StreamURL            string        `json:"streamUrl"`
	ContentForm          string        `json:"contentForm"`
	Encryption           *DeliveryMeta `json:"encryption"`
	TicketID             string        `json:"ticketId"`
	PlainSize            int64         `json:"plainSize"`
	LocalDecryptMaxBytes int64         `json:"localDecryptMaxBytes"`
	ReservedBytes        int64         `json:"reservedBytes"`
	ExpiresAt            int64         `json:"expiresAt"`
	SettleURL            string        `json:"settleUrl,omitempty"`
}

// PrepareDownload 请求交付计划；函数只协商通道与密钥，不下载任何字节。
//
// 实际下载方式与本地解密上限由服务端配置及交付计划中的 localDecryptMaxBytes 字段决定；
// 下载用途中若明文大小超过该上限，服务端会自动降级为 proxy_decrypt 明文流计划。
//
// clientPublicKey 是调用方现场生成的临时公钥（base64 SPKI DER）。密文计划会
// 附带用该公钥封装的内容密钥信封；明文计划不含密钥材料。
//
// clientIP 代传终端用户的真实地址（仅 API Key 身份生效），可省略或传空串表示不代传。
func (c *Client) PrepareDownload(ctx context.Context, path, clientPublicKey string, preview bool, clientIP ...string) (DeliveryPlan, error) {
	return c.PrepareDownloadWithMode(ctx, path, clientPublicKey, preview, "", clientIP...)
}

// PrepareDownloadWithMode 与 PrepareDownload 相同，但允许显式指定 preferMode（direct / proxy / proxy_decrypt）。
func (c *Client) PrepareDownloadWithMode(ctx context.Context, path, clientPublicKey string, preview bool, preferMode string, clientIP ...string) (DeliveryPlan, error) {
	endpoint := "/api/fs/download"
	if preview {
		endpoint = "/api/fs/preview"
	}
	body := map[string]any{
		"path":            path,
		"clientPublicKey": clientPublicKey,
	}
	if mode := strings.TrimSpace(preferMode); mode != "" {
		body["preferMode"] = mode
	}
	var declaredIP string
	if len(clientIP) > 0 {
		declaredIP = strings.TrimSpace(clientIP[0])
	}
	if declaredIP != "" {
		body["clientIp"] = declaredIP
	}
	var plan DeliveryPlan
	if err := c.do(ctx, http.MethodPost, endpoint, body, &plan); err != nil {
		return DeliveryPlan{}, err
	}
	return plan, nil
}

// Settle 回执一张交付票据；actualBytes 为实收字节（<= 0 时按票据预扣全额结算）。
// 明文通道（proxy_decrypt）由服务端自动结算，客户端回执会被拒绝。
func (c *Client) Settle(ctx context.Context, ticketID string, actualBytes int64) error {
	ticketID = strings.TrimSpace(ticketID)
	if ticketID == "" {
		return nil
	}
	if actualBytes < 0 {
		actualBytes = 0
	}
	return c.do(ctx, http.MethodPost, "/api/fs/settle", map[string]any{
		"ticketId": ticketID, "bytes": actualBytes,
	}, nil)
}

// Download 下载并（除服务端明文交付外）在本地解密，返回交付计划。
// 下载方式与本地解密上限由服务端配置及交付计划中的 localDecryptMaxBytes 决定；
// 若拿到超限的密文计划会自动以 preferMode="proxy_decrypt" 重新申请明文流。
// 本方法由后端自己取字节，票据按后端自身网段绑定，不接受代传访客 IP。
func (c *Client) Download(ctx context.Context, path, dest string, preview bool) (DeliveryPlan, error) {
	return c.DownloadWithMode(ctx, path, dest, preview, "")
}

// DownloadWithMode 与 Download 相同，但允许显式指定 preferMode（direct / proxy / proxy_decrypt）。
// 下载方式与本地解密上限由服务端配置与交付计划 localDecryptMaxBytes 决定；若返回密文计划且
// 明文体积超过 localDecryptMaxBytes，会自动改用 preferMode="proxy_decrypt" 重新申请。
func (c *Client) DownloadWithMode(ctx context.Context, path, dest string, preview bool, preferMode string) (DeliveryPlan, error) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return DeliveryPlan{}, err
	}
	pub, err := x509.MarshalPKIXPublicKey(&privateKey.PublicKey)
	if err != nil {
		return DeliveryPlan{}, err
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	plan, err := c.PrepareDownloadWithMode(ctx, path, pubB64, preview, preferMode)
	if err != nil {
		return DeliveryPlan{}, err
	}
	if plan.ContentForm != "plaintext" && plan.LocalDecryptMaxBytes > 0 && plan.PlainSize > plan.LocalDecryptMaxBytes {
		plan, err = c.PrepareDownloadWithMode(ctx, path, pubB64, preview, "proxy_decrypt")
		if err != nil {
			return DeliveryPlan{}, err
		}
		if plan.ContentForm != "plaintext" && plan.LocalDecryptMaxBytes > 0 && plan.PlainSize > plan.LocalDecryptMaxBytes {
			return DeliveryPlan{}, fmt.Errorf(
				"明文大小（%d 字节）超过服务端配置的本地解密上限（%d 字节），且服务端未返回明文流计划",
				plan.PlainSize, plan.LocalDecryptMaxBytes,
			)
		}
	}
	if plan.ContentForm == "plaintext" {
		if plan.StreamURL == "" {
			return DeliveryPlan{}, errors.New("交付计划缺少可下载地址")
		}
		return plan, c.savePlain(ctx, plan.StreamURL, dest, plan)
	}
	if plan.Encryption == nil {
		return DeliveryPlan{}, errors.New("交付计划缺少解密材料")
	}
	temp, err := os.CreateTemp("", "xph-*.bin")
	if err != nil {
		return DeliveryPlan{}, err
	}
	tempPath := temp.Name()
	_ = temp.Close()
	defer os.Remove(tempPath)
	// 失败时不回执：密文票据一旦回执即按预扣全额结算，不回执则到期退款。
	switch {
	case plan.Mode == "direct" && plan.URL != "":
		if err := c.saveURL(ctx, plan.URL, tempPath, false); err != nil {
			return DeliveryPlan{}, err
		}
	case plan.StreamURL != "":
		if err := c.saveURL(ctx, plan.StreamURL, tempPath, true); err != nil {
			return DeliveryPlan{}, err
		}
	default:
		return DeliveryPlan{}, errors.New("交付计划缺少可下载地址")
	}
	if err := decryptFile(tempPath, dest, plan, privateKey); err != nil {
		return DeliveryPlan{}, err
	}
	if plan.TicketID != "" {
		_ = c.Settle(ctx, plan.TicketID, plan.PlainSize)
	}
	return plan, nil
}

func (c *Client) resolveDownloadURL(rawURL string) (string, error) {
	target := rawURL
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		target = c.BaseURL + target
	}
	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", errors.New("不支持的下载地址协议")
	}
	return target, nil
}

// siteURL 只接受站内相对路径：认证请求不能把 API Key 发往交付计划里的外部地址。
func (c *Client) siteURL(raw string) (string, error) {
	if !strings.HasPrefix(raw, "/") {
		return "", errors.New("交付计划的中转地址不正确")
	}
	return c.BaseURL + raw, nil
}

func downloadResponseError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var env envelope
	_ = json.Unmarshal(raw, &env)
	code := ""
	message := "下载失败"
	detail := strings.TrimSpace(string(raw))
	if env.Error != nil {
		code = env.Error.Code
		if env.Error.Message != "" {
			message = env.Error.Message
		}
		if env.Error.Detail != "" {
			detail = env.Error.Detail
		}
	}
	return &APIError{
		Status:     resp.StatusCode,
		Code:       code,
		Message:    message,
		Detail:     detail,
		RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
	}
}

func (c *Client) saveURL(ctx context.Context, rawURL, dest string, auth bool) error {
	var target string
	var err error
	if auth {
		target, err = c.siteURL(rawURL)
	} else {
		target, err = c.resolveDownloadURL(rawURL)
	}
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return &APIError{Status: 0, Message: "网络连接失败，请检查网络后重试", Detail: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return downloadResponseError(resp)
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, resp.Body)
	return err
}

func (c *Client) savePlain(ctx context.Context, rawURL, dest string, plan DeliveryPlan) error {
	target, err := c.siteURL(rawURL)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return &APIError{Status: 0, Message: "网络连接失败，请检查网络后重试", Detail: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return downloadResponseError(resp)
	}
	temp, err := os.CreateTemp(filepath.Dir(dest), "."+filepath.Base(dest)+".xph-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	keep := false
	defer func() {
		_ = temp.Close()
		if !keep {
			_ = os.Remove(tempPath)
		}
	}()
	digest := sha256.New()
	written, err := io.Copy(io.MultiWriter(temp, digest), resp.Body)
	if err != nil {
		return err
	}
	if plan.PlainSize > 0 && written != plan.PlainSize {
		return fmt.Errorf("下载长度不匹配：期望 %d 字节，实得 %d 字节", plan.PlainSize, written)
	}
	expected := plan.Checksum
	if expected != "" && !strings.EqualFold(hex.EncodeToString(digest.Sum(nil)), expected) {
		return errors.New("下载内容校验失败：SHA-256 与交付计划不一致")
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, dest); err != nil {
		return err
	}
	keep = true
	return nil
}

func decryptFile(cipherPath, dest string, plan DeliveryPlan, privateKey *rsa.PrivateKey) error {
	meta := plan.Encryption
	if meta == nil {
		return errors.New("交付计划缺少解密材料")
	}
	in, err := os.Open(cipherPath)
	if err != nil {
		return err
	}
	defer in.Close()
	header := make([]byte, 64)
	if _, err := io.ReadFull(in, header); err != nil {
		return fmt.Errorf("读取密文文件头失败: %w", err)
	}
	if string(header[:8]) != "XPHCRPT1" {
		return errors.New("密文文件头无效")
	}
	if header[8] != 1 {
		return fmt.Errorf("不支持的加密算法标识 %d", header[8])
	}
	blockLog2 := int(header[9])
	if blockLog2 < 9 || blockLog2 > 26 {
		return fmt.Errorf("非法的块大小指数 %d", blockLog2)
	}
	rawPlainSize := binary.LittleEndian.Uint64(header[28:36])
	if rawPlainSize > 1<<62 {
		return errors.New("非法的明文长度")
	}
	plainSize := int64(rawPlainSize)
	noncePrefix := binary.LittleEndian.Uint32(header[36:40])
	blockSize := int64(1) << blockLog2
	blockCount := int64(0)
	if plainSize > 0 {
		blockCount = (plainSize + blockSize - 1) / blockSize
	}
	cipherSize := int64(64) + plainSize + blockCount*16
	var problems []string
	if blockLog2 != meta.ChunkLog2 {
		problems = append(problems, fmt.Sprintf("块大小指数 头=%d 记录=%d", blockLog2, meta.ChunkLog2))
	}
	if plainSize != meta.PlainSize {
		problems = append(problems, fmt.Sprintf("明文长度 头=%d 记录=%d", plainSize, meta.PlainSize))
	}
	if cipherSize != meta.CipherSize {
		problems = append(problems, fmt.Sprintf("密文长度 头=%d 记录=%d", cipherSize, meta.CipherSize))
	}
	if noncePrefix != meta.NoncePrefix {
		problems = append(problems, fmt.Sprintf("nonce 前缀 头=%d 记录=%d", noncePrefix, meta.NoncePrefix))
	}
	if len(problems) > 0 {
		return fmt.Errorf("对象与记录不一致，已中止（%s）", strings.Join(problems, "；"))
	}
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if info.Size() != cipherSize {
		return fmt.Errorf("密文长度与文件头不一致：期望 %d 字节，实得 %d 字节", cipherSize, info.Size())
	}
	envelope, err := base64.StdEncoding.DecodeString(meta.KeyEnvelope)
	if err != nil {
		return err
	}
	dek, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, privateKey, envelope, nil)
	if err != nil {
		return fmt.Errorf("解开内容密钥失败: %w", err)
	}
	block, err := aes.NewCipher(dek)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	aad := header[:40]
	out, err := os.CreateTemp(filepath.Dir(dest), "."+filepath.Base(dest)+".xph-*")
	if err != nil {
		return err
	}
	outPath := out.Name()
	keep := false
	defer func() {
		_ = out.Close()
		if !keep {
			_ = os.Remove(outPath)
		}
	}()
	digest := sha256.New()
	remaining := plainSize
	for index := int64(0); remaining > 0; index++ {
		take := blockSize
		if remaining < take {
			take = remaining
		}
		encrypted := make([]byte, int(take)+gcm.Overhead())
		if _, err := io.ReadFull(in, encrypted); err != nil {
			return fmt.Errorf("密文被截断: %w", err)
		}
		nonce := make([]byte, 12)
		binary.BigEndian.PutUint32(nonce[:4], noncePrefix)
		binary.BigEndian.PutUint64(nonce[4:], uint64(index))
		plain, err := gcm.Open(nil, nonce, encrypted, aad)
		if err != nil {
			return fmt.Errorf("第 %d 块解密失败: %w", index, err)
		}
		if _, err := out.Write(plain); err != nil {
			return err
		}
		digest.Write(plain)
		remaining -= take
	}
	expected := plan.Checksum
	if expected == "" {
		expected = meta.Checksum
	}
	if expected != "" && !strings.EqualFold(hex.EncodeToString(digest.Sum(nil)), expected) {
		return errors.New("下载内容校验失败：SHA-256 与交付计划不一致")
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Rename(outPath, dest); err != nil {
		return err
	}
	keep = true
	return nil
}

// ---------------------------------------------------------------- 分享与直链

type Share struct {
	CustomMarkdown string `json:"customMarkdown"`
	ID             string `json:"id"`
	OwnerID        int64  `json:"ownerId"`
	RootPath       string `json:"rootPath"`
	Kind           string `json:"kind"`
	Name           string `json:"name"`
	AccessMode     string `json:"accessMode"`
	HasPassword    bool   `json:"hasPassword"`
	AllowDownload  bool   `json:"allowDownload"`
	AllowPreview   bool   `json:"allowPreview"`
	AllowSubpath   bool   `json:"allowSubpath"`
	ShowSharerName bool   `json:"showSharerName"`
	SharerName     string `json:"sharerName"`
	ExpiresAt      int64  `json:"expiresAt"`
	MaxViews       int64  `json:"maxViews"`
	Views          int64  `json:"views"`
	MaxDeliveries  int64  `json:"maxDeliveries"`
	Deliveries     int64  `json:"deliveries"`
	MaxVisits      int64  `json:"maxVisits"`
	Visits         int64  `json:"visits"`
	Disabled       bool   `json:"disabled"`
	CreatedAt      int64  `json:"createdAt"`
	UpdatedAt      int64  `json:"updatedAt"`
}

// CreateShareOptions 是创建分享参数；服务端根据目标路径自动识别文件/目录类型。
type CreateShareOptions struct {
	AccessMode     string `json:"accessMode"`
	Password       string `json:"password,omitempty"`
	CustomMarkdown string `json:"customMarkdown,omitempty"`
	ExpiresAt      int64  `json:"expiresAt,omitempty"`
	MaxViews       int64  `json:"maxViews,omitempty"`
	MaxDeliveries  int64  `json:"maxDeliveries,omitempty"`
}

// UpdateShareOptions 只更新非 nil 字段。
type UpdateShareOptions struct {
	CustomMarkdown  *string `json:"customMarkdown,omitempty"`
	Path            *string `json:"path,omitempty"`
	AccessMode      *string `json:"accessMode,omitempty"`
	Password        *string `json:"password,omitempty"`
	ExpiresAt       *int64  `json:"expiresAt,omitempty"`
	MaxViews        *int64  `json:"maxViews,omitempty"`
	MaxDeliveries   *int64  `json:"maxDeliveries,omitempty"`
	Disabled        *bool   `json:"disabled,omitempty"`
	ExpectUpdatedAt int64   `json:"expectUpdatedAt,omitempty"`
}

type PickupCode struct {
	Code      string `json:"code"`
	ShareID   string `json:"shareId"`
	MaxUses   int    `json:"maxUses"`
	UsedCount int    `json:"usedCount"`
	ExpiresAt int64  `json:"expiresAt"`
	Disabled  bool   `json:"disabled"`
	CreatedBy int64  `json:"createdBy"`
	CreatedAt int64  `json:"createdAt"`
}

// CreateShare 创建分享；AccessMode 为空时按 public，kind 由目标节点类型自动推导。
func (c *Client) CreateShare(ctx context.Context, path string, opts CreateShareOptions) (Share, error) {
	if opts.AccessMode == "" {
		opts.AccessMode = "public"
	}
	payload := struct {
		Path string `json:"path"`
		CreateShareOptions
	}{Path: path, CreateShareOptions: opts}
	var data struct {
		Share Share `json:"share"`
	}
	err := c.do(ctx, http.MethodPost, "/api/share", payload, &data)
	return data.Share, err
}

func (c *Client) ListShares(ctx context.Context, limit, offset int) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/share?limit=%d&offset=%d", limit, offset), nil, &out)
	return out, err
}

func (c *Client) UpdateShare(ctx context.Context, id string, opts UpdateShareOptions) (Share, error) {
	var data struct {
		Share Share `json:"share"`
	}
	err := c.do(ctx, http.MethodPatch, "/api/share/"+url.PathEscape(id), opts, &data)
	return data.Share, err
}

func (c *Client) DeleteShare(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/share/"+url.PathEscape(id), nil, nil)
}

func (c *Client) ListShareAccesses(ctx context.Context, id string, limit int) (map[string]any, error) {
	query := url.Values{}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	endpoint := "/api/share/" + url.PathEscape(id) + "/accesses"
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	var out map[string]any
	err := c.do(ctx, http.MethodGet, endpoint, nil, &out)
	return out, err
}

func (c *Client) CreatePickup(ctx context.Context, shareID string, maxUses int) (PickupCode, error) {
	return c.CreatePickupWithTTL(ctx, shareID, int64(maxUses), 0)
}

// CreatePickupWithTTL 创建取件码；maxUses 或 ttlSec 为 0 时不发送对应字段，由服务端按默认值处理。
func (c *Client) CreatePickupWithTTL(ctx context.Context, shareID string, maxUses, ttlSec int64) (PickupCode, error) {
	body := map[string]any{}
	if maxUses > 0 {
		body["maxUses"] = maxUses
	}
	if ttlSec > 0 {
		body["ttlSec"] = ttlSec
	}
	var data struct {
		Pickup PickupCode `json:"pickup"`
	}
	err := c.do(ctx, http.MethodPost, "/api/share/"+url.PathEscape(shareID)+"/pickup", body, &data)
	return data.Pickup, err
}

func (c *Client) ListPickups(ctx context.Context, shareID string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodGet, "/api/share/"+url.PathEscape(shareID)+"/pickup", nil, &out)
	return out, err
}

func (c *Client) DeletePickup(ctx context.Context, code string) error {
	return c.do(ctx, http.MethodDelete, "/api/pickup/"+url.PathEscape(code), nil, nil)
}

func (c *Client) ResolveShare(ctx context.Context, shareID, password string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodPost, "/api/s/"+url.PathEscape(shareID)+"/resolve", map[string]any{
		"password": password,
	}, &out)
	return out, err
}

func (c *Client) ListShareNodes(ctx context.Context, shareID, relPath, password string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodPost, "/api/s/"+url.PathEscape(shareID)+"/list", map[string]any{
		"relPath": relPath, "password": password,
	}, &out)
	return out, err
}

func (c *Client) PrepareShareDownload(ctx context.Context, shareID, targetPath, relPath, password, clientPublicKey string, preview bool, preferMode string) (DeliveryPlan, error) {
	action := "download"
	if preview {
		action = "preview"
	}
	body := map[string]any{
		"targetPath":      targetPath,
		"relPath":         relPath,
		"password":        password,
		"clientPublicKey": clientPublicKey,
	}
	if mode := strings.TrimSpace(preferMode); mode != "" {
		body["preferMode"] = mode
	}
	var plan DeliveryPlan
	err := c.do(ctx, http.MethodPost, "/api/s/"+url.PathEscape(shareID)+"/"+action, body, &plan)
	return plan, err
}

func (c *Client) ResolvePickup(ctx context.Context, code string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodPost, "/api/p/"+url.PathEscape(code)+"/resolve", nil, &out)
	return out, err
}

func (c *Client) PreparePickupDownload(ctx context.Context, code, targetPath, relPath, clientPublicKey string, preview bool, preferMode string) (DeliveryPlan, error) {
	action := "download"
	if preview {
		action = "preview"
	}
	body := map[string]any{
		"targetPath":      targetPath,
		"relPath":         relPath,
		"clientPublicKey": clientPublicKey,
	}
	if mode := strings.TrimSpace(preferMode); mode != "" {
		body["preferMode"] = mode
	}
	var plan DeliveryPlan
	err := c.do(ctx, http.MethodPost, "/api/p/"+url.PathEscape(code)+"/"+action, body, &plan)
	return plan, err
}

func (c *Client) ShareURL(id string) string {
	return c.BaseURL + "/s/" + url.PathEscape(id)
}

type DirectLink struct {
	ID              string `json:"id"`
	OwnerID         int64  `json:"ownerId"`
	Checksum        string `json:"checksum"`
	SourcePath      string `json:"sourcePath"`
	SourceName      string `json:"sourceName"`
	MimeType        string `json:"mimeType"`
	Size            int64  `json:"size"`
	ExpiresAt       int64  `json:"expiresAt"`
	MaxHits         int64  `json:"maxHits"`
	Hits            int64  `json:"hits"`
	BytesServed     int64  `json:"bytesServed"`
	Disabled        bool   `json:"disabled"`
	TargetAvailable bool   `json:"targetAvailable"`
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt"`
}

type UpdateDirectLinkOptions struct {
	Path            *string `json:"path,omitempty"`
	ExpiresAt       *int64  `json:"expiresAt,omitempty"`
	MaxHits         *int64  `json:"maxHits,omitempty"`
	Disabled        *bool   `json:"disabled,omitempty"`
	ExpectUpdatedAt int64   `json:"expectUpdatedAt,omitempty"`
}

func (c *Client) CreateDirectLink(ctx context.Context, path string, expiresAt int64, maxHits int) (DirectLink, error) {
	var data struct {
		Link DirectLink `json:"link"`
	}
	err := c.do(ctx, http.MethodPost, "/api/direct-link", map[string]any{
		"path": path, "expiresAt": expiresAt, "maxHits": maxHits,
	}, &data)
	return data.Link, err
}

func (c *Client) ListDirectLinks(ctx context.Context, limit, offset int) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/direct-link?limit=%d&offset=%d", limit, offset), nil, &out)
	return out, err
}

func (c *Client) UpdateDirectLink(ctx context.Context, id string, opts UpdateDirectLinkOptions) (DirectLink, error) {
	var data struct {
		Link DirectLink `json:"link"`
	}
	err := c.do(ctx, http.MethodPatch, "/api/direct-link/"+url.PathEscape(id), opts, &data)
	return data.Link, err
}

func (c *Client) DeleteDirectLink(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/direct-link/"+url.PathEscape(id), nil, nil)
}

func (c *Client) DirectLinkTarget(ctx context.Context, id string) (string, error) {
	var data struct {
		Path string `json:"path"`
	}
	err := c.do(ctx, http.MethodGet, "/api/direct-link/"+url.PathEscape(id)+"/target", nil, &data)
	return data.Path, err
}

func (c *Client) ListNodeDirectLinks(ctx context.Context, checksums []string) (map[string]any, error) {
	query := url.Values{}
	query.Set("checksums", strings.Join(checksums, ","))
	var out map[string]any
	err := c.do(ctx, http.MethodGet, "/api/direct-link/nodes?"+query.Encode(), nil, &out)
	return out, err
}

func (c *Client) DirectLinkURL(id string) string {
	return c.BaseURL + "/d/" + url.PathEscape(id)
}

// ---------------------------------------------------------------- 云下载

// CloudDownloadTask 描述一条云下载任务及其最新状态。
type CloudDownloadTask struct {
	ID                string         `json:"id"`
	URL               string         `json:"url"`
	FinalURL          string         `json:"finalUrl"`
	ParentPath        string         `json:"parentPath"`
	FileName          string         `json:"fileName"`
	RequestedFileName string         `json:"requestedFileName"`
	ConflictAction    string         `json:"conflictAction"`
	State             string         `json:"state"`
	DownloadedBytes   int64          `json:"downloadedBytes"`
	TotalBytes        int64          `json:"totalBytes"`
	ContentType       string         `json:"contentType"`
	ErrorCode         string         `json:"errorCode"`
	Error             string         `json:"error"`
	Attempts          int            `json:"attempts"`
	ResultPath        string         `json:"resultPath"`
	Checksum          string         `json:"checksum"`
	CreatedAt         int64          `json:"createdAt"`
	StartedAt         int64          `json:"startedAt"`
	FinishedAt        int64          `json:"finishedAt"`
	UpdatedAt         int64          `json:"updatedAt"`
	Node              map[string]any `json:"node,omitempty"`
}

// CreateCloudDownloadOptions 是创建云下载任务的可选参数。
type CreateCloudDownloadOptions struct {
	ParentPath     string
	FileName       string
	ConflictAction string
}

// CloudDownloadListResult 是云下载任务列表响应。
type CloudDownloadListResult struct {
	Items []CloudDownloadTask `json:"items"`
	Total int64               `json:"total"`
}

// WaitCloudDownloadOptions 是等待云下载任务进入终态的轮询参数。
type WaitCloudDownloadOptions struct {
	PollInterval time.Duration
	Timeout      time.Duration
}

func (c *Client) CreateCloudDownload(ctx context.Context, targetURL string, opts CreateCloudDownloadOptions) (CloudDownloadTask, error) {
	parentPath := opts.ParentPath
	if parentPath == "" {
		parentPath = "/"
	}
	conflictAction := opts.ConflictAction
	if conflictAction == "" {
		conflictAction = "rename"
	}
	body := map[string]any{
		"url":            targetURL,
		"parentPath":     parentPath,
		"conflictAction": conflictAction,
	}
	if opts.FileName != "" {
		body["fileName"] = opts.FileName
	}
	var data struct {
		Task CloudDownloadTask `json:"task"`
	}
	err := c.do(ctx, http.MethodPost, "/api/cloud-download", body, &data)
	return data.Task, err
}

func (c *Client) ListCloudDownloads(ctx context.Context, status string, limit, offset int) (CloudDownloadListResult, error) {
	if status == "" {
		status = "all"
	}
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	query := url.Values{}
	query.Set("status", status)
	query.Set("limit", strconv.Itoa(limit))
	query.Set("offset", strconv.Itoa(offset))
	var out CloudDownloadListResult
	err := c.do(ctx, http.MethodGet, "/api/cloud-download?"+query.Encode(), nil, &out)
	return out, err
}

func (c *Client) GetCloudDownload(ctx context.Context, taskID string) (CloudDownloadTask, error) {
	var data struct {
		Task CloudDownloadTask `json:"task"`
	}
	err := c.do(ctx, http.MethodGet, "/api/cloud-download/"+url.PathEscape(taskID), nil, &data)
	return data.Task, err
}

func (c *Client) CancelCloudDownload(ctx context.Context, taskID string) (CloudDownloadTask, error) {
	var data struct {
		Task CloudDownloadTask `json:"task"`
	}
	err := c.do(ctx, http.MethodPost, "/api/cloud-download/"+url.PathEscape(taskID)+"/cancel", nil, &data)
	return data.Task, err
}

func (c *Client) RetryCloudDownload(ctx context.Context, taskID string) (CloudDownloadTask, error) {
	var data struct {
		Task CloudDownloadTask `json:"task"`
	}
	err := c.do(ctx, http.MethodPost, "/api/cloud-download/"+url.PathEscape(taskID)+"/retry", nil, &data)
	return data.Task, err
}

func (c *Client) DeleteCloudDownload(ctx context.Context, taskID string) error {
	return c.do(ctx, http.MethodDelete, "/api/cloud-download/"+url.PathEscape(taskID), nil, nil)
}

// WaitCloudDownload 轮询云下载任务直到进入终态（done / failed / canceled）并返回任务本身。
// failed / canceled 不视为错误，由调用方检查 State 与 ErrorCode/Error；仅请求失败、超时或 ctx 取消返回错误。
func (c *Client) WaitCloudDownload(ctx context.Context, taskID string, opts WaitCloudDownloadOptions) (CloudDownloadTask, error) {
	pollInterval := opts.PollInterval
	if pollInterval <= 0 {
		pollInterval = time.Second
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return CloudDownloadTask{}, err
		}
		task, err := c.GetCloudDownload(ctx, taskID)
		if err != nil {
			return CloudDownloadTask{}, err
		}
		switch task.State {
		case "done", "failed", "canceled":
			return task, nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return CloudDownloadTask{}, errors.New("等待云下载超时")
		}
		wait := pollInterval
		if remaining < wait {
			wait = remaining
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return CloudDownloadTask{}, ctx.Err()
		case <-timer.C:
		}
	}
}

// ---------------------------------------------------------------- 归档与公告

func (c *Client) ListArchive(ctx context.Context, limit, offset int) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/archive?limit=%d&offset=%d", limit, offset), nil, &out)
	return out, err
}

func (c *Client) RestoreArchive(ctx context.Context, batchID string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodPost, "/api/archive/"+url.PathEscape(batchID)+"/restore", nil, &out)
	return out, err
}

func (c *Client) ClearArchive(ctx context.Context, batchID string) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodPost, "/api/archive/"+url.PathEscape(batchID)+"/clear", nil, &out)
	return out, err
}

func (c *Client) ClearAllArchive(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodPost, "/api/archive/clear-all", nil, &out)
	return out, err
}

func (c *Client) ListAnnouncements(ctx context.Context, kinds []string) (map[string]any, error) {
	endpoint := "/api/announcements"
	if len(kinds) > 0 {
		query := url.Values{}
		query.Set("kinds", strings.Join(kinds, ","))
		endpoint += "?" + query.Encode()
	}
	var out map[string]any
	err := c.do(ctx, http.MethodGet, endpoint, nil, &out)
	return out, err
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "--version":
		version, err := SDKVersion(context.Background(), "")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(version)
		return
	case "--cloud-download":
		runCloudDownloadCLI(os.Args[2:])
		return
	case "--serve-direct":
		runDirectDeliveryServer(exampleAddr(os.Args[2:], "127.0.0.1:8082"))
		return
	case "--serve-relay":
		runRelayDeliveryServer(exampleAddr(os.Args[2:], "127.0.0.1:8081"))
		return
	}
	if strings.HasPrefix(os.Args[1], "-") {
		printUsage()
		os.Exit(2)
	}
	client, err := NewClient("", "")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	parent := "/"
	if len(os.Args) > 2 {
		parent = os.Args[2]
	}
	result, err := client.Upload(context.Background(), os.Args[1], parent, "", "")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	data, _ := json.MarshalIndent(result, "", "  ")
	fmt.Println(string(data))
}

func runCloudDownloadCLI(args []string) {
	var targetURL string
	parent := "/"
	fileName := ""
	conflict := "rename"
	pollInterval := time.Second

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--parent" && i+1 < len(args):
			i++
			parent = args[i]
		case strings.HasPrefix(arg, "--parent="):
			parent = strings.TrimPrefix(arg, "--parent=")
		case arg == "--name" && i+1 < len(args):
			i++
			fileName = args[i]
		case strings.HasPrefix(arg, "--name="):
			fileName = strings.TrimPrefix(arg, "--name=")
		case arg == "--conflict" && i+1 < len(args):
			i++
			conflict = args[i]
		case strings.HasPrefix(arg, "--conflict="):
			conflict = strings.TrimPrefix(arg, "--conflict=")
		case arg == "--poll" && i+1 < len(args):
			i++
			d, err := time.ParseDuration(args[i])
			if err != nil || d <= 0 {
				fmt.Fprintf(os.Stderr, "无效的 --poll 参数：%s（示例：1s、500ms）\n", args[i])
				os.Exit(2)
			}
			pollInterval = d
		case strings.HasPrefix(arg, "--poll="):
			raw := strings.TrimPrefix(arg, "--poll=")
			d, err := time.ParseDuration(raw)
			if err != nil || d <= 0 {
				fmt.Fprintf(os.Stderr, "无效的 --poll 参数：%s（示例：1s、500ms）\n", raw)
				os.Exit(2)
			}
			pollInterval = d
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(os.Stderr, "未知选项：%s\n", arg)
			printUsage()
			os.Exit(2)
		default:
			if targetURL == "" {
				targetURL = arg
			} else {
				printUsage()
				os.Exit(2)
			}
		}
	}
	if strings.TrimSpace(targetURL) == "" {
		printUsage()
		os.Exit(2)
	}
	client, err := NewClient("", "")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ctx := context.Background()
	created, err := client.CreateCloudDownload(ctx, targetURL, CreateCloudDownloadOptions{
		ParentPath:     parent,
		FileName:       fileName,
		ConflictAction: conflict,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	task, err := client.WaitCloudDownload(ctx, created.ID, WaitCloudDownloadOptions{
		PollInterval: pollInterval,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	data, _ := json.MarshalIndent(task, "", "  ")
	fmt.Println(string(data))
	if task.State != "done" {
		os.Exit(1)
	}
}
