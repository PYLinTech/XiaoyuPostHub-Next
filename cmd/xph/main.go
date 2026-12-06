package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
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
	if raw, err := os.ReadFile(path); err == nil {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) >= 16 {
			return trimmed, nil
		}
		return nil, errors.New("master.key 长度不能少于 16 字节")
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, key, 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

func main() {
	var (
		dataDir    = flag.String("data", envOr("XPH_DATA_DIR", "./data"), "数据目录（SQLite、master.key、临时文件）")
		httpAddr   = flag.String("listen", envOr("XPH_LISTEN", ":8080"), "HTTP 监听地址")
		smtpAddr   = flag.String("smtp-listen", envOr("XPH_SMTP_LISTEN", ":25"), "入站 SMTP 监听地址（空串禁用）")
		mailHost   = flag.String("mail-host", envOr("XPH_MAIL_HOST", "xiaoyuposthub"), "SMTP EHLO 主机名")
	)
	flag.Parse()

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
	ctx := context.Background()
	svc, err := service.NewService(ctx, db, st, box, service.Options{
		TempDir: filepath.Join(*dataDir, "tmp"),
	})
	if err != nil {
		log.Fatalf("初始化服务层失败: %v", err)
	}

	smtpSup := smtpd.NewSupervisor(smtpd.Config{
		Receiver: svc,
		Hostname: *mailHost,
		TempDir:  filepath.Join(*dataDir, "smtp-tmp"),
	})
	svc.SMTP = smtpSup
	if err := svc.ReconcileSMTP(ctx, *smtpAddr); err != nil {
		log.Printf("[WARN] 入站 SMTP 监听 (%s) 暂未就绪: %v（后台将定期重试）", *smtpAddr, err)
	}

	st.OnChange(func(cctx context.Context, _ []settings.Key) {
		if err := svc.ReconcileSMTP(cctx, *smtpAddr); err != nil {
			log.Printf("[WARN] SMTP 热对账失败: %v", err)
		}
	})

	srv := &http.Server{
		Addr:              *httpAddr,
		Handler:           httpapi.New(svc, webui.Handler()),
		ReadHeaderTimeout: 15 * time.Second,
	}

	stopCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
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

	go func() {
		log.Printf("XiaoyuPostHub v2 HTTP listening on %s (data=%s)", *httpAddr, *dataDir)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("HTTP 服务异常退出: %v", err)
		}
	}()

	<-stopCtx.Done()
	log.Println("正在优雅关闭服务...")
	shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutCtx)
	_ = smtpSup.Close(shutCtx)
}
