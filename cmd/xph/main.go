package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/httpapi"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/secretbox"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/smtpd"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/webui"
)

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func loadOrCreateMasterKey(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err == nil {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) >= 16 {
			return trimmed, nil
		}
		return nil, errors.New("master.key 长度不能少于 16 字节")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	// 十六进制编码为纯 ASCII，避免首尾随机出现空白字节时在重启 TrimSpace 后长度变化。
	encoded := []byte(hex.EncodeToString(key) + "\n")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if _, werr := f.Write(encoded); werr != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, werr
	}
	if cerr := f.Close(); cerr != nil {
		_ = os.Remove(path)
		return nil, cerr
	}
	return bytes.TrimSpace(encoded), nil
}

func main() {
	var (
		dataDir  = flag.String("data", envOr("XPH_DATA_DIR", "./data"), "数据目录（SQLite、master.key、临时文件）")
		httpAddr = flag.String("listen", envOr("XPH_LISTEN", ":8080"), "HTTP 监听地址")
		smtpAddr = flag.String("smtp-listen", envOr("XPH_SMTP_LISTEN", ":25"), "入站 SMTP 监听地址（空串禁用）")
		mailHost = flag.String("mail-host", envOr("XPH_MAIL_HOST", "xiaoyuposthub"), "SMTP EHLO 主机名")
		smtpCert = flag.String("smtp-cert", envOr("XPH_SMTP_CERT", ""), "SMTP STARTTLS PEM 证书路径")
		smtpKey  = flag.String("smtp-key", envOr("XPH_SMTP_KEY", ""), "SMTP STARTTLS PEM 私钥路径")
	)
	flag.Parse()

	if (*smtpCert == "") != (*smtpKey == "") {
		log.Fatalf("smtp-cert 与 smtp-key 必须同时配置或同时留空")
	}

	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		log.Fatalf("创建数据目录失败: %v", err)
	}

	masterKey, err := loadOrCreateMasterKey(filepath.Join(*dataDir, "master.key"))
	if err != nil {
		log.Fatalf("加载 master.key 失败: %v", err)
	}
	box, err := secretbox.New(masterKey)
	if err != nil {
		log.Fatalf("初始化 secretbox 失败: %v", err)
	}

	db, err := store.Open(filepath.Join(*dataDir, "xph.db"))
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	defer db.Close()

	st := settings.NewStore(db, box)
	stopCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ctx := stopCtx
	smtpTempDir := filepath.Join(*dataDir, "smtp-tmp")
	svc, err := service.NewService(ctx, db, st, box, service.Options{
		TempDir:     filepath.Join(*dataDir, "tmp"),
		SMTPTempDir: smtpTempDir,
	})
	if err != nil {
		log.Fatalf("初始化服务层失败: %v", err)
	}
	if setupTok := svc.SetupToken(ctx); setupTok != "" {
		log.Printf("================================================================")
		log.Printf("系统尚未初始化，请访问 Web 初始化页面并填写以下随机验证码：")
		log.Printf("    SETUP TOKEN: %s", setupTok)
		log.Printf("================================================================")
	}

	var smtpTLS *tls.Config
	if *smtpCert != "" && *smtpKey != "" {
		_, smtpTLS, err = smtpd.NewCertReloader(*smtpCert, *smtpKey)
		if err != nil {
			log.Fatalf("初始化 SMTP STARTTLS 证书失败: %v", err)
		}
	}

	smtpSup := smtpd.NewSupervisor(smtpd.Config{
		Receiver:  svc,
		Hostname:  *mailHost,
		TempDir:   smtpTempDir,
		TLSConfig: smtpTLS,
		OnEvent: func(ev smtpd.Event) {
			svc.HandleSMTPEvent(ctx, ev)
		},
	})
	svc.SMTP = smtpSup
	if err := svc.ReconcileSMTP(ctx, *smtpAddr); err != nil {
		log.Printf("[WARN] 入站 SMTP 监听 (%s) 暂未就绪: %v（后台将定期重试）", *smtpAddr, err)
	} else if *smtpAddr != "" {
		log.Printf("XiaoyuPostHub v2 SMTP listening on %s (host=%s, starttls=%v)", *smtpAddr, *mailHost, smtpTLS != nil)
	}

	st.OnChange(func(cctx context.Context, keys []settings.Key) {
		for _, k := range keys {
			switch k {
			case settings.KeyMailReceiveEnabled, settings.KeySiteSystemMode, settings.KeyMailMaxMessageBytes:
				if err := svc.ReconcileSMTP(cctx, *smtpAddr); err != nil {
					log.Printf("[WARN] SMTP 热对账失败: %v", err)
				}
				return
			}
		}
	})

	srv := &http.Server{
		Addr:              *httpAddr,
		Handler:           httpapi.New(svc, webui.Handler()),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	var wg sync.WaitGroup
	waitSync := svc.StartUploadCacheSyncer(stopCtx)
	wg.Add(1)
	go func() {
		defer wg.Done()
		waitSync()
	}()
	waitCloud := svc.StartCloudDownloadWorker(stopCtx)
	wg.Add(1)
	go func() {
		defer wg.Done()
		waitCloud()
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-stopCtx.Done():
				return
			case <-ticker.C:
				svc.RunMaintenanceTick(stopCtx)
				if err := svc.ReconcileSMTP(stopCtx, *smtpAddr); err != nil {
					log.Printf("[WARN] SMTP 对账重试失败: %v", err)
				}
			}
		}
	}()

	errCh := make(chan error, 1)
	go func() {
		log.Printf("XiaoyuPostHub v2 HTTP listening on %s (data=%s)", *httpAddr, *dataDir)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	var serveErr error
	select {
	case <-stopCtx.Done():
	case serveErr = <-errCh:
		stop()
	}

	log.Println("正在优雅关闭服务...")
	shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutCtx)
	svc.WaitObjectMigration()
	wg.Wait()
	_ = smtpSup.Close(shutCtx)
	if serveErr != nil {
		log.Fatalf("HTTP 服务异常退出: %v", serveErr)
	}
}
