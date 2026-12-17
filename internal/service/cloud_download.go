package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/safenet"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/vpath"
)

const (
	cloudDownloadWorkers          = 4
	cloudDownloadPerUserRunning   = 2
	cloudDownloadPerUserActive    = 5
	cloudDownloadGlobalActive     = 100
	cloudDownloadMaxBytes         = int64(2 << 30) // 2 GiB
	cloudDownloadIdleTimeout      = 60 * time.Second
	cloudDownloadTotalTimeout     = 30 * time.Minute
	cloudDownloadProgressInterval = 500 * time.Millisecond
	cloudDownloadProgressStep     = int64(1 << 20)
	cloudDownloadRetention        = 7 * 24 * time.Hour
	cloudDownloadPollInterval     = 10 * time.Second
	cloudDownloadMaxURLLen        = 2048
)

type CreateCloudDownloadRequest struct {
	URL            string `json:"url"`
	ParentPath     string `json:"parentPath"`
	FileName       string `json:"fileName"`
	ConflictAction string `json:"conflictAction"`
}

type CloudDownloadTaskView struct {
	ID                string          `json:"id"`
	URL               string          `json:"url"`
	FinalURL          string          `json:"finalUrl"`
	ParentPath        string          `json:"parentPath"`
	FileName          string          `json:"fileName"`
	RequestedFileName string          `json:"requestedFileName"`
	ConflictAction    string          `json:"conflictAction"`
	State             string          `json:"state"`
	DownloadedBytes   int64           `json:"downloadedBytes"`
	TotalBytes        int64           `json:"totalBytes"`
	ContentType       string          `json:"contentType"`
	ErrorCode         string          `json:"errorCode"`
	Error             string          `json:"error"`
	Attempts          int             `json:"attempts"`
	ResultPath        string          `json:"resultPath"`
	Checksum          string          `json:"checksum"`
	CreatedAt         int64           `json:"createdAt"`
	StartedAt         int64           `json:"startedAt"`
	FinishedAt        int64           `json:"finishedAt"`
	UpdatedAt         int64           `json:"updatedAt"`
	Node              *store.UserNode `json:"node,omitempty"`
}

var cloudDownloadContentTypeExts = map[string]string{
	"image/jpeg":       ".jpg",
	"image/png":        ".png",
	"image/gif":        ".gif",
	"image/webp":       ".webp",
	"application/pdf":  ".pdf",
	"text/plain":       ".txt",
	"application/json": ".json",
	"application/zip":  ".zip",
	"video/mp4":        ".mp4",
	"audio/mpeg":       ".mp3",
}

func (s *Service) notifyCloudDownloadWorker() {
	if s.cloudWake == nil {
		return
	}
	select {
	case s.cloudWake <- struct{}{}:
	default:
	}
}

func (s *Service) cancelCloudTask(id string) {
	s.cloudCancelsMu.Lock()
	fn := s.cloudCancels[id]
	delete(s.cloudCancels, id)
	if fn != nil {
		fn()
	}
	s.cloudCancelsMu.Unlock()
}

func (s *Service) cloudDownloadView(ctx context.Context, p Principal, t store.CloudDownloadTask, includeNode bool) CloudDownloadTaskView {
	fileName := t.ResolvedName
	if fileName == "" {
		fileName = t.RequestedName
	}
	resultPath := ""
	if t.ResultPath != "" {
		resultPath = p.RelativeWorkspacePath(t.ResultPath)
	}
	view := CloudDownloadTaskView{
		ID:                t.ID,
		URL:               safenet.RedactURL(t.SourceURL),
		FinalURL:          t.FinalURL,
		ParentPath:        p.RelativeWorkspacePath(t.TargetParentPath),
		FileName:          fileName,
		RequestedFileName: t.RequestedName,
		ConflictAction:    t.ConflictAction,
		State:             t.State,
		DownloadedBytes:   t.DownloadedBytes,
		TotalBytes:        t.TotalBytes,
		ContentType:       t.ContentType,
		ErrorCode:         t.ErrorCode,
		Error:             t.ErrorMessage,
		Attempts:          t.Attempts,
		ResultPath:        resultPath,
		Checksum:          t.FileChecksum,
		CreatedAt:         t.CreatedAt,
		StartedAt:         t.StartedAt,
		FinishedAt:        t.FinishedAt,
		UpdatedAt:         t.UpdatedAt,
	}
	if includeNode && t.State == store.CloudDownloadStateDone && t.ResultPath != "" {
		if node, err := s.DB.GetNode(ctx, t.UserID, t.ResultPath); err == nil {
			mapped := p.mapNodeForCaller(node)
			view.Node = &mapped
		}
	}
	return view
}

func (s *Service) getOwnedCloudDownloadTask(ctx context.Context, p Principal, id string) (store.CloudDownloadTask, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return store.CloudDownloadTask{}, ErrNotFound
	}
	t, err := s.DB.GetCloudDownloadTaskByID(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.CloudDownloadTask{}, ErrNotFound
		}
		return store.CloudDownloadTask{}, err
	}
	if t.UserID != p.User.ID {
		return store.CloudDownloadTask{}, ErrNotFound
	}
	if p.hasScopedWorkspace() && p.allowsAbsolutePath(t.TargetParentPath) != nil {
		return store.CloudDownloadTask{}, ErrNotFound
	}
	return t, nil
}

// CreateCloudDownload 校验参数并创建一条排队中的云下载任务。
func (s *Service) CreateCloudDownload(ctx context.Context, p Principal, req CreateCloudDownloadRequest) (CloudDownloadTaskView, error) {
	if p.IsGuest {
		return CloudDownloadTaskView{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.Upload); err != nil {
		return CloudDownloadTaskView{}, err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return CloudDownloadTaskView{}, err
	}

	rawURL := strings.TrimSpace(req.URL)
	if rawURL == "" || len(rawURL) > cloudDownloadMaxURLLen {
		return CloudDownloadTaskView{}, fmt.Errorf("%w: 下载链接格式无效，仅支持 http/https 地址", ErrBadRequest)
	}
	u, err := safenet.ValidateURL(rawURL)
	if err != nil {
		switch {
		case errors.Is(err, safenet.ErrBlockedHost), errors.Is(err, safenet.ErrBlockedIP):
			return CloudDownloadTaskView{}, fmt.Errorf("%w: 下载链接指向不被允许的网络地址", ErrBadRequest)
		case errors.Is(err, safenet.ErrInvalidURL):
			return CloudDownloadTaskView{}, fmt.Errorf("%w: 下载链接格式无效，仅支持 http/https 地址", ErrBadRequest)
		default:
			return CloudDownloadTaskView{}, fmt.Errorf("%w: 下载链接格式无效，仅支持 http/https 地址", ErrBadRequest)
		}
	}

	conflictAction := strings.TrimSpace(req.ConflictAction)
	if conflictAction == "" {
		conflictAction = "rename"
	}
	switch conflictAction {
	case "rename", "overwrite", "skip":
	default:
		return CloudDownloadTaskView{}, fmt.Errorf("%w: 冲突策略仅支持 rename、overwrite 或 skip", ErrBadRequest)
	}

	requestedName := ""
	if trimmedName := strings.TrimSpace(req.FileName); trimmedName != "" {
		validated, verr := vpath.ValidateName(trimmedName)
		if verr != nil {
			return CloudDownloadTaskView{}, fmt.Errorf("%w: 文件名不合法", ErrBadRequest)
		}
		requestedName = validated
	}

	parentPath := strings.TrimSpace(req.ParentPath)
	if parentPath == "" {
		parentPath = vpath.Root
	}
	parent, err := p.resolveWorkspacePath(parentPath)
	if err != nil {
		return CloudDownloadTaskView{}, err
	}
	if err := p.allowsAbsolutePath(parent); err != nil {
		return CloudDownloadTaskView{}, err
	}

	created, err := s.DB.CreateCloudDownloadTask(ctx, store.CloudDownloadTask{
		UserID:           p.User.ID,
		SourceURL:        u.String(),
		TargetParentPath: parent,
		RequestedName:    requestedName,
		ConflictAction:   conflictAction,
		State:            store.CloudDownloadStateQueued,
		TotalBytes:       -1,
	}, cloudDownloadPerUserActive, cloudDownloadGlobalActive)
	if err != nil {
		if errors.Is(err, store.ErrTooManyTasks) {
			return CloudDownloadTaskView{}, fmt.Errorf("%w: 云下载任务数量已达上限，请稍后再试", ErrTooManyRequests)
		}
		if errors.Is(err, store.ErrConflict) {
			return CloudDownloadTaskView{}, ErrConflict
		}
		return CloudDownloadTaskView{}, err
	}

	s.notifyCloudDownloadWorker()
	return s.cloudDownloadView(ctx, p, created, false), nil
}

// ListCloudDownloads 按状态与工作区隔离分页列出当前用户的云下载任务。
func (s *Service) ListCloudDownloads(ctx context.Context, p Principal, status string, limit, offset int) ([]CloudDownloadTaskView, int64, error) {
	if p.IsGuest {
		return nil, 0, ErrUnauthorized
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return nil, 0, err
	}

	status = strings.TrimSpace(status)
	if status == "" {
		status = "all"
	}
	switch status {
	case "all", "active", "finished",
		store.CloudDownloadStateQueued,
		store.CloudDownloadStateDownloading,
		store.CloudDownloadStateSaving,
		store.CloudDownloadStateDone,
		store.CloudDownloadStateFailed,
		store.CloudDownloadStateCanceled:
	default:
		return nil, 0, fmt.Errorf("%w: 任务状态筛选不合法", ErrBadRequest)
	}

	if limit <= 0 {
		limit = 50
	} else if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}

	workspaceRoot := ""
	if p.hasScopedWorkspace() {
		workspaceRoot = p.Workspace
	}
	tasks, total, err := s.DB.ListCloudDownloadTasksByUser(ctx, p.User.ID, status, workspaceRoot, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	views := make([]CloudDownloadTaskView, 0, len(tasks))
	for _, t := range tasks {
		views = append(views, s.cloudDownloadView(ctx, p, t, false))
	}
	return views, total, nil
}

// GetCloudDownload 获取单条云下载任务详情（已完成时附带对应文件节点）。
func (s *Service) GetCloudDownload(ctx context.Context, p Principal, id string) (CloudDownloadTaskView, error) {
	if p.IsGuest {
		return CloudDownloadTaskView{}, ErrUnauthorized
	}
	if err := p.requireScope(auth.ScopeFSRead); err != nil {
		return CloudDownloadTaskView{}, err
	}
	t, err := s.getOwnedCloudDownloadTask(ctx, p, id)
	if err != nil {
		return CloudDownloadTaskView{}, err
	}
	return s.cloudDownloadView(ctx, p, t, true), nil
}

// CancelCloudDownload 取消当前用户的一条活跃云下载任务并中断后台执行。
func (s *Service) CancelCloudDownload(ctx context.Context, p Principal, id string) (CloudDownloadTaskView, error) {
	if p.IsGuest {
		return CloudDownloadTaskView{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.Upload); err != nil {
		return CloudDownloadTaskView{}, err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return CloudDownloadTaskView{}, err
	}
	t, err := s.getOwnedCloudDownloadTask(ctx, p, id)
	if err != nil {
		return CloudDownloadTaskView{}, err
	}
	canceled, err := s.DB.CancelCloudDownloadTask(ctx, t.ID, time.Now().Unix())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return CloudDownloadTaskView{}, ErrNotFound
		}
		if errors.Is(err, store.ErrConflict) {
			return CloudDownloadTaskView{}, ErrConflict
		}
		return CloudDownloadTaskView{}, err
	}
	s.cancelCloudTask(t.ID)
	return s.cloudDownloadView(ctx, p, canceled, true), nil
}

// RetryCloudDownload 将失败或已取消的云下载任务重新入队。
func (s *Service) RetryCloudDownload(ctx context.Context, p Principal, id string) (CloudDownloadTaskView, error) {
	if p.IsGuest {
		return CloudDownloadTaskView{}, ErrUnauthorized
	}
	if err := p.requirePerm(perm.Upload); err != nil {
		return CloudDownloadTaskView{}, err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return CloudDownloadTaskView{}, err
	}
	t, err := s.getOwnedCloudDownloadTask(ctx, p, id)
	if err != nil {
		return CloudDownloadTaskView{}, err
	}
	retried, err := s.DB.RetryCloudDownloadTask(ctx, t.ID, cloudDownloadPerUserActive, cloudDownloadGlobalActive, time.Now().Unix())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return CloudDownloadTaskView{}, ErrNotFound
		}
		if errors.Is(err, store.ErrTooManyTasks) {
			return CloudDownloadTaskView{}, fmt.Errorf("%w: 云下载任务数量已达上限，请稍后再试", ErrTooManyRequests)
		}
		if errors.Is(err, store.ErrConflict) {
			return CloudDownloadTaskView{}, ErrConflict
		}
		return CloudDownloadTaskView{}, err
	}
	s.notifyCloudDownloadWorker()
	return s.cloudDownloadView(ctx, p, retried, true), nil
}

// DeleteCloudDownload 删除终态云下载任务记录（不影响已落盘的用户文件）。
func (s *Service) DeleteCloudDownload(ctx context.Context, p Principal, id string) error {
	if p.IsGuest {
		return ErrUnauthorized
	}
	if err := p.requirePerm(perm.Upload); err != nil {
		return err
	}
	if err := p.requireScope(auth.ScopeFSWrite); err != nil {
		return err
	}
	t, err := s.getOwnedCloudDownloadTask(ctx, p, id)
	if err != nil {
		return err
	}
	if err := s.DB.DeleteFinishedCloudDownloadTask(ctx, t.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		if errors.Is(err, store.ErrConflict) {
			return fmt.Errorf("%w: 仅可删除已完成、失败或已取消的任务记录", ErrConflict)
		}
		return err
	}
	return nil
}

// StartCloudDownloadWorker 启动后台异步云下载 worker 池，并返回等待全部 worker 退出的函数。
func (s *Service) StartCloudDownloadWorker(ctx context.Context) func() {
	now := time.Now().Unix()
	if _, err := s.DB.ResetStuckCloudDownloadTasks(ctx, now); err != nil {
		log.Printf("[WARN] 重置卡住的云下载任务失败")
	}
	s.cleanupStaleCloudDownloadTempFiles(now - 3600)

	var wg sync.WaitGroup
	for i := 0; i < cloudDownloadWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.runCloudDownloadWorker(ctx)
		}()
	}
	s.notifyCloudDownloadWorker()
	return wg.Wait
}

func (s *Service) runCloudDownloadWorker(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		task, err := s.DB.ClaimNextCloudDownloadTask(ctx, cloudDownloadPerUserRunning)
		if err == nil {
			// 唤醒其他可能空闲的 worker 以便并发领取后续排队任务。
			s.notifyCloudDownloadWorker()
			s.executeCloudDownloadTask(ctx, task)
			continue
		}
		if !errors.Is(err, store.ErrNotFound) {
			log.Printf("[WARN] 领取云下载任务失败")
			timer := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		timer := time.NewTimer(cloudDownloadPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.cloudWake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (s *Service) executeCloudDownloadTask(parentCtx context.Context, task store.CloudDownloadTask) {
	startTime := time.Now()
	taskCtx, cancel := context.WithTimeout(parentCtx, cloudDownloadTotalTimeout)

	var externallyCanceled atomic.Bool
	unregistered := false
	wrappedCancel := func() {
		externallyCanceled.Store(true)
		cancel()
	}

	s.cloudCancelsMu.Lock()
	if s.cloudCancels == nil {
		s.cloudCancels = make(map[string]context.CancelFunc)
	}
	s.cloudCancels[task.ID] = wrappedCancel
	s.cloudCancelsMu.Unlock()

	unregisterCancel := func() {
		s.cloudCancelsMu.Lock()
		if !externallyCanceled.Load() && !unregistered {
			delete(s.cloudCancels, task.ID)
			unregistered = true
		}
		s.cloudCancelsMu.Unlock()
	}
	defer func() {
		unregisterCancel()
		cancel()
	}()

	checkCtx, checkCancel := context.WithTimeout(context.Background(), 5*time.Second)
	curTask, checkErr := s.DB.GetCloudDownloadTaskByID(checkCtx, task.ID)
	checkCancel()
	if checkErr == nil {
		if curTask.State != store.CloudDownloadStateDownloading || curTask.Attempts != task.Attempts || curTask.UserID != task.UserID {
			return
		}
	} else if errors.Is(checkErr, store.ErrNotFound) {
		return
	}

	failTask := func(code, msg string, downloadedBytes int64) {
		unregisterCancel()
		bgCtx, bgCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer bgCancel()
		err := s.DB.FailCloudDownloadTask(bgCtx, task.ID, task.Attempts, code, msg, time.Now().Unix())
		if errors.Is(err, store.ErrConflict) {
			return
		}
		log.Printf("[WARN] 云下载任务失败 task=%s user=%d url=%s code=%s bytes=%d",
			task.ID, task.UserID, redactForLog(task.SourceURL), code, downloadedBytes)
	}

	handleContextEnd := func(downloadedBytes int64) bool {
		if err := taskCtx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				failTask("timeout", "下载超时", downloadedBytes)
			} else {
				failTask("interrupted", "任务已中断或已取消", downloadedBytes)
			}
			return true
		}
		return false
	}

	// 1. 加载用户、用户组与配额并校验上传权限
	u, err := s.DB.GetUserByID(taskCtx, task.UserID)
	if err != nil || u.Status != store.UserEnabled {
		if handleContextEnd(0) {
			return
		}
		failTask("user_disabled", "用户不存在或已被禁用", 0)
		return
	}
	g, err := s.DB.GetUserGroup(taskCtx, u.GroupName)
	if err != nil {
		if handleContextEnd(0) {
			return
		}
		failTask("internal_error", "云下载失败，请稍后重试", 0)
		return
	}
	q, err := s.DB.GetGroupQuotas(taskCtx, g.Name)
	if err != nil {
		if handleContextEnd(0) {
			return
		}
		failTask("internal_error", "云下载失败，请稍后重试", 0)
		return
	}
	p := Principal{User: u, Group: g, Quotas: q}
	if !perm.Has(g.Permissions, perm.Upload) {
		failTask("permission_denied", "当前用户组无权使用云下载", 0)
		return
	}

	// 2. 计算大小上限
	rt := s.Settings.Runtime(taskCtx)
	maxBytes := cloudDownloadMaxBytes
	if rt.Upload.MaxFileBytes != nil && *rt.Upload.MaxFileBytes > 0 && *rt.Upload.MaxFileBytes < maxBytes {
		maxBytes = *rt.Upload.MaxFileBytes
	}

	// 3. 安全发起 HTTP 请求
	fetcher := s.CloudDownloadFetcher
	if fetcher == nil {
		fetcher = safenet.NewSafeClient(safenet.Config{})
	}
	resp, err := fetcher.Fetch(taskCtx, task.SourceURL)
	if err != nil {
		if handleContextEnd(0) {
			return
		}
		code, msg := classifyCloudDownloadError(err)
		failTask(code, msg, 0)
		return
	}
	if resp == nil || resp.Body == nil {
		failTask("network_error", "无法连接下载地址或连接中断", 0)
		return
	}
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()
	if resp.StatusCode != http.StatusOK {
		failTask("upstream_http_error", fmt.Sprintf("上游服务器返回 HTTP %d", resp.StatusCode), 0)
		return
	}

	// 4. 基于 Content-Length 提前拒绝
	if resp.ContentLength > maxBytes {
		failTask("size_limit_exceeded", "文件超过云下载大小上限", 0)
		return
	}
	if resp.ContentLength >= 0 {
		if err := s.checkUserStorageQuota(taskCtx, p, resp.ContentLength); err != nil {
			if handleContextEnd(0) {
				return
			}
			if errors.Is(err, ErrQuotaExceeded) {
				failTask("quota_exceeded", "存储空间配额不足", 0)
				return
			}
			failTask("internal_error", "云下载失败，请稍后重试", 0)
			return
		}
	}

	// 5-6. 解析最终 URL、Content-Type 与目标文件名
	finalRawURL := task.SourceURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalRawURL = resp.Request.URL.String()
	}
	finalURL := safenet.RedactURL(finalRawURL)
	if finalURL == "" {
		finalURL = safenet.RedactURL(task.SourceURL)
	}
	contentType := normalizeCloudContentType(resp.Header.Get("Content-Type"))
	resolvedName := resolveCloudDownloadName(task.RequestedName, resp.Header.Get("Content-Disposition"), finalRawURL, contentType)

	totalBytes := resp.ContentLength
	if totalBytes < 0 {
		totalBytes = -1
	}

	// 7. 持久化响应元数据
	if err := s.DB.UpdateCloudDownloadMeta(taskCtx, task.ID, task.Attempts, finalURL, resolvedName, contentType, totalBytes, time.Now().Unix()); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return
		}
		if handleContextEnd(0) {
			return
		}
		failTask("internal_error", "云下载失败，请稍后重试", 0)
		return
	}

	// 8. 创建临时文件
	if err := os.MkdirAll(s.TempDir, 0o700); err != nil {
		failTask("internal_error", "保存下载文件失败", 0)
		return
	}
	tmpFile, err := os.CreateTemp(s.TempDir, "cdl-"+task.ID+"-*")
	if err != nil {
		failTask("internal_error", "保存下载文件失败", 0)
		return
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}()

	// 9. 流式下载到临时文件并计算 SHA-256
	var idleFired atomic.Bool
	idleTimer := time.AfterFunc(cloudDownloadIdleTimeout, func() {
		idleFired.Store(true)
		_ = resp.Body.Close()
	})
	defer idleTimer.Stop()

	stopAfter := context.AfterFunc(taskCtx, func() {
		_ = resp.Body.Close()
	})
	defer stopAfter()

	limited := io.LimitReader(resp.Body, maxBytes+1)
	hasher := sha256.New()
	writer := io.MultiWriter(tmpFile, hasher)
	buf := make([]byte, 32<<10)

	var totalWritten int64
	var lastReportedBytes int64
	lastReportTime := time.Now()

	for {
		if handleContextEnd(totalWritten) {
			return
		}
		n, rerr := limited.Read(buf)
		if n > 0 {
			idleTimer.Reset(cloudDownloadIdleTimeout)
			if totalWritten+int64(n) > maxBytes {
				failTask("size_limit_exceeded", "文件超过云下载大小上限", totalWritten)
				return
			}
			if _, werr := writer.Write(buf[:n]); werr != nil {
				failTask("internal_error", "保存下载文件失败", totalWritten)
				return
			}
			totalWritten += int64(n)
			now := time.Now()
			if totalWritten-lastReportedBytes >= cloudDownloadProgressStep || now.Sub(lastReportTime) >= cloudDownloadProgressInterval {
				if perr := s.DB.UpdateCloudDownloadProgress(taskCtx, task.ID, task.Attempts, totalWritten, now.Unix()); errors.Is(perr, store.ErrConflict) {
					return
				}
				lastReportedBytes = totalWritten
				lastReportTime = now
			}
		}
		if rerr == io.EOF {
			if !idleTimer.Stop() && idleFired.Load() && (resp.ContentLength < 0 || totalWritten != resp.ContentLength) {
				failTask("timeout", "下载超时", totalWritten)
				return
			}
			break
		}
		if rerr != nil {
			if idleFired.Load() || errors.Is(rerr, context.DeadlineExceeded) {
				failTask("timeout", "下载超时", totalWritten)
				return
			}
			if handleContextEnd(totalWritten) {
				return
			}
			if errors.Is(rerr, context.Canceled) {
				failTask("interrupted", "任务已中断或已取消", totalWritten)
				return
			}
			failTask("network_error", "无法连接下载地址或连接中断", totalWritten)
			return
		}
	}

	if handleContextEnd(totalWritten) {
		return
	}
	if resp.ContentLength >= 0 && totalWritten != resp.ContentLength {
		failTask("network_error", "下载中断或数据不完整", totalWritten)
		return
	}

	// 10. 实际字节数已知后再次校验配额
	if err := s.checkUserStorageQuota(taskCtx, p, totalWritten); err != nil {
		if handleContextEnd(totalWritten) {
			return
		}
		if errors.Is(err, ErrQuotaExceeded) {
			failTask("quota_exceeded", "存储空间配额不足", totalWritten)
			return
		}
		failTask("internal_error", "云下载失败，请稍后重试", totalWritten)
		return
	}

	// 11. 目标路径解析与冲突处理
	target, overwrite, err := s.resolveUniqueTargetPath(taskCtx, p.User.ID, task.TargetParentPath, resolvedName, task.ConflictAction)
	if err != nil {
		if handleContextEnd(totalWritten) {
			return
		}
		if errors.Is(err, ErrConflict) {
			failTask("conflict", "目标目录已存在同名文件", totalWritten)
			return
		}
		failTask("internal_error", "云下载失败，请稍后重试", totalWritten)
		return
	}
	finalName := vpath.Base(target)

	// 12. 推进至 saving 状态
	if err := s.DB.MarkCloudDownloadSaving(taskCtx, task.ID, task.Attempts, finalName, contentType, totalWritten, time.Now().Unix()); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return
		}
		if handleContextEnd(totalWritten) {
			return
		}
		failTask("internal_error", "云下载失败，请稍后重试", totalWritten)
		return
	}

	// 13. 复用加密入库主链路
	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		failTask("internal_error", "保存下载文件失败", totalWritten)
		return
	}
	checksum := hex.EncodeToString(hasher.Sum(nil))
	f, err := s.ingestEncryptedBlob(taskCtx, p.User.ID, p.Group.DefaultStorageID, checksum, totalWritten, tmpFile)
	if err != nil {
		if handleContextEnd(totalWritten) {
			return
		}
		switch {
		case errors.Is(err, ErrQuotaExceeded):
			failTask("quota_exceeded", "存储空间配额不足", totalWritten)
		case errors.Is(err, ErrNoStorage):
			failTask("storage_unavailable", "系统暂无可用存储池", totalWritten)
		case errors.Is(err, ErrDisabled):
			failTask("file_disabled", "该文件已被系统禁用", totalWritten)
		default:
			failTask("internal_error", "保存下载文件失败", totalWritten)
		}
		return
	}

	// 14. 原子完成任务并写入用户文件节点
	if _, err := s.DB.CompleteCloudDownloadAndPutNode(
		taskCtx, task.ID, task.Attempts, p.User.ID, target, f.Checksum, f.SizePlain, overwrite, rt.Archive.SystemPurgeDays, time.Now().Unix(),
	); err != nil {
		bgCtx, bgCancel := context.WithTimeout(context.Background(), 15*time.Second)
		s.cleanupUnreferencedFile(bgCtx, f.Checksum)
		bgCancel()
		if handleContextEnd(totalWritten) {
			return
		}
		if errors.Is(err, store.ErrConflict) {
			checkCtx, checkCancel := context.WithTimeout(context.Background(), 5*time.Second)
			cur, gerr := s.DB.GetCloudDownloadTaskByID(checkCtx, task.ID)
			checkCancel()
			if gerr == nil && (cur.State == store.CloudDownloadStateCanceled || cur.Attempts != task.Attempts) {
				return
			}
			failTask("conflict", "目标目录已存在同名文件", totalWritten)
			return
		}
		failTask("internal_error", "保存下载文件失败", totalWritten)
		return
	}

	// 15. 成功摘要日志
	log.Printf("[INFO] 云下载完成 task=%s user=%d url=%s bytes=%d durationMs=%d",
		task.ID, task.UserID, redactForLog(task.SourceURL), totalWritten, time.Since(startTime).Milliseconds())
}

func (s *Service) cleanupStaleCloudDownloadTempFiles(cutoffUnix int64) {
	if s.TempDir == "" {
		return
	}
	cutoff := time.Unix(cutoffUnix, 0)
	entries, err := os.ReadDir(s.TempDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasPrefix(ent.Name(), "cdl-") {
			continue
		}
		info, ierr := ent.Info()
		if ierr != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(s.TempDir, ent.Name()))
	}
}

func redactForLog(raw string) string {
	r := safenet.RedactURL(raw)
	if r == "" {
		return "-"
	}
	return r
}

func normalizeCloudContentType(raw string) string {
	mediaType := ""
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		if parsed, _, err := mime.ParseMediaType(trimmed); err == nil {
			mediaType = strings.ToLower(strings.TrimSpace(parsed))
		}
	}
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	if len(mediaType) > 200 {
		mediaType = truncateUTF8Bytes(mediaType, 200)
	}
	return mediaType
}

func resolveCloudDownloadName(requestedName, contentDisposition, finalURL, contentType string) string {
	if req := strings.TrimSpace(requestedName); req != "" {
		if valid, err := vpath.ValidateName(req); err == nil {
			return valid
		}
		if cleaned := sanitizeCloudFileName(req); cleaned != "" {
			return cleaned
		}
	}

	if cd := strings.TrimSpace(contentDisposition); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			if fn := sanitizeCloudFileName(params["filename"]); fn != "" {
				return fn
			}
		}
	}

	if u, err := url.Parse(strings.TrimSpace(finalURL)); err == nil && u.Path != "" && !strings.HasSuffix(u.Path, "/") {
		seg := path.Base(u.Path)
		if seg != "" && seg != "/" && seg != "." && seg != ".." {
			if unescaped, uerr := url.PathUnescape(seg); uerr == nil {
				seg = unescaped
			}
			if fn := sanitizeCloudFileName(seg); fn != "" {
				return fn
			}
		}
	}

	mediaType := normalizeCloudContentType(contentType)
	ext, ok := cloudDownloadContentTypeExts[mediaType]
	if !ok {
		ext = ".bin"
	}
	if fallback := sanitizeCloudFileName("download" + ext); fallback != "" {
		return fallback
	}
	return "download.bin"
}

func sanitizeCloudFileName(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.LastIndexAny(s, `/\`); idx >= 0 {
		s = s[idx+1:]
	}

	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == utf8.RuneError || r < 0x20 || r == 0x7f {
			continue
		}
		if unicode.IsSpace(r) && r != ' ' {
			continue
		}
		b.WriteRune(r)
	}
	s = strings.TrimSpace(b.String())
	s = strings.TrimRight(s, ". ")
	s = strings.TrimSpace(s)
	if s == "" || s == "." || s == ".." {
		return ""
	}

	if len(s) >= 5 && strings.EqualFold(s[:5], "__xph") {
		s = "file_" + s
	}

	if len(s) > vpath.MaxNameBytes {
		s = truncateFileNamePreservingExt(s, vpath.MaxNameBytes)
		s = strings.TrimRight(s, " .")
		s = strings.TrimSpace(s)
		if s == "" || s == "." || s == ".." {
			return ""
		}
	}

	validated, err := vpath.ValidateName(s)
	if err != nil {
		return ""
	}
	return validated
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 0 {
		return ""
	}
	cut := 0
	for idx, r := range s {
		rLen := utf8.RuneLen(r)
		if idx+rLen > maxBytes {
			break
		}
		cut = idx + rLen
	}
	return s[:cut]
}

func truncateFileNamePreservingExt(name string, maxBytes int) string {
	if len(name) <= maxBytes {
		return name
	}
	ext := path.Ext(name)
	if ext != "" && ext != name && len(ext) < maxBytes {
		base := strings.TrimSuffix(name, ext)
		avail := maxBytes - len(ext)
		truncBase := strings.TrimRight(truncateUTF8Bytes(base, avail), " .")
		if truncBase != "" {
			return truncBase + ext
		}
	}
	return truncateUTF8Bytes(name, maxBytes)
}

func classifyCloudDownloadError(err error) (code, message string) {
	switch {
	case errors.Is(err, safenet.ErrProtocolDowngrade):
		return "protocol_downgrade", "重定向不允许从 https 降级到 http"
	case errors.Is(err, safenet.ErrTooManyRedirects):
		return "too_many_redirects", "重定向次数过多"
	case errors.Is(err, safenet.ErrBlockedHost), errors.Is(err, safenet.ErrBlockedIP), errors.Is(err, safenet.ErrInvalidRedirect):
		return "ssrf_blocked", "下载链接指向不被允许的网络地址"
	case errors.Is(err, safenet.ErrInvalidURL):
		return "invalid_url", "下载链接格式无效"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout", "下载超时"
	case errors.Is(err, context.Canceled):
		return "interrupted", "任务已中断或已取消"
	default:
		return "network_error", "无法连接下载地址或连接中断"
	}
}
