package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
)

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func main() {
	var (
		srcDB      = flag.String("src-db", "", "v1 SQLite 数据库路径")
		srcKey     = flag.String("src-master-key", "", "v1 master.key 路径")
		upstream   = flag.String("upstream-dir", "", "v1 密文备份根目录（包含 pan_object_name 相对路径）")
		dstDir     = flag.String("dst-dir", "", "v2 输出数据目录（写入新 xph.db 与 master.key）")
		force      = flag.Bool("force", false, "覆盖已存在的目标 xph.db")
		copyMode   = flag.String("copy-mode", "upload", "对象处理方式: upload | verify-only | hardlink")
		verifyDec  = flag.Bool("verify-decrypt", true, "逐个校验证明 XPHCRPT1 头、DEK 信封及第 0 块可解密")
		workers    = flag.Int("workers", 4, "对象并发处理协程数")
		reportJSON = flag.String("report-json", "", "输出结构化 JSON 核对报告路径（可选）")

		storageID   = flag.String("storage-id", "stg_default_main", "目标初始存储池 ID")
		storageName = flag.String("storage-name", "主存储池", "目标初始存储池名称")
		driver      = flag.String("driver", "local", "目标存储驱动: local | cos")
		quotaBytes  = flag.Int64("quota-bytes", 0, "存储池容量上限字节数（0 为不限）")
		maxFileB    = flag.Int64("max-file-bytes", 0, "单文件上限字节数（0 为不限）")
		chunkBytes  = flag.Int64("chunk-bytes", storage.DefaultUploadChunkBytes, "分片大小字节数")
		upConc      = flag.Int("upload-concurrency", storage.DefaultUploadConcurrency, "上传并发数")
		dnConc      = flag.Int("download-concurrency", storage.DefaultDownloadConcurrency, "下载并发数")
		delPolicy   = flag.String("delivery-policy", string(storage.DeliveryProxyPreferred), "交付策略: proxy_preferred | direct_preferred | proxy_decrypt_only")

		localRoot   = flag.String("local-root", "", "local 驱动根目录（默认 <dst-dir>/objects）")
		localAtomic = flag.Bool("local-atomic", true, "local 驱动是否启用原子写")

		cosSID     = flag.String("cos-secret-id", envOr("COS_SECRET_ID", ""), "COS SecretId")
		cosSKey    = flag.String("cos-secret-key", envOr("COS_SECRET_KEY", ""), "COS SecretKey")
		cosBucket  = flag.String("cos-bucket", "", "COS Bucket")
		cosRegion  = flag.String("cos-region", "ap-shanghai", "COS Region")
		cosPrefix  = flag.String("cos-prefix", "", "COS 对象前缀（可选）")
		cosInt     = flag.String("cos-endpoint-internal", "", "COS 内网端点")
		cosPub     = flag.String("cos-endpoint-public", "", "COS 公网端点")
		cosFetch   = flag.String("cos-fetch-mode", "internal", "COS 服务端取回模式: internal | public")
		cosDirect  = flag.Bool("cos-direct-download", false, "COS 是否允许前端预签名直连下载")
	)
	flag.Parse()

	if *srcDB == "" || *srcKey == "" || *upstream == "" || *dstDir == "" {
		flag.Usage()
		log.Fatal("必须提供 --src-db, --src-master-key, --upstream-dir, --dst-dir")
	}

	stCfg := storage.BackendConfig{
		ID:                  *storageID,
		Name:                *storageName,
		Driver:              storage.Driver(*driver),
		Status:              storage.StatusActive,
		IsDefault:           true,
		Priority:            10,
		QuotaBytes:          *quotaBytes,
		MaxFileBytes:        *maxFileB,
		UploadChunkBytes:    *chunkBytes,
		UploadConcurrency:   *upConc,
		DownloadConcurrency: *dnConc,
		DeliveryPolicy:      storage.DeliveryPolicy(*delPolicy),
	}
	if stCfg.Driver == storage.DriverLocal {
		root := *localRoot
		if root == "" {
			root = *dstDir + "/objects"
		}
		stCfg.Local = &storage.LocalConfig{RootDir: root, AtomicWrite: *localAtomic}
	} else if stCfg.Driver == storage.DriverCOS {
		stCfg.COS = &storage.COSConfig{
			SecretID:              *cosSID,
			SecretKey:             *cosSKey,
			Bucket:                *cosBucket,
			Region:                *cosRegion,
			Prefix:                *cosPrefix,
			EndpointInternal:      *cosInt,
			EndpointPublic:        *cosPub,
			ServerFetchMode:       storage.ServerFetchMode(*cosFetch),
			DirectDownloadEnabled: *cosDirect,
		}
	}

	rep, err := RunMigration(context.Background(), Config{
		SrcDBPath:        *srcDB,
		SrcMasterKeyPath: *srcKey,
		UpstreamDir:      *upstream,
		DstDir:           *dstDir,
		Force:            *force,
		CopyMode:         CopyMode(*copyMode),
		VerifyDecrypt:    *verifyDec,
		Workers:          *workers,
		Storage:          stCfg,
	})
	if err != nil {
		log.Fatalf("迁移失败: %v", err)
	}

	fmt.Printf(`
=== XiaoyuPostHub v1 -> v2 迁移核对报告 ===
目标存储池       : %s (%s, copyMode=%s)
用户组 / 用户    : %d / %d
API Keys         : %d (已跳过不可逆邀请码 %d 条)
文件对象         : %d 条活跃/归档 (跳过已清理 %d 条)
明文 / 密文字节  : %d B / %d B
目录树节点       : %d 条 (归档批次 %d 条)
分享 / 取件 / 直链: %d / %d / %d
邮件 (域/地址/信): %d / %d / %d
公告条数         : %d
对象校验统计     : 上传=%d 复用/跳过=%d 解密校验=%d 缺失=%d 字节偏差=%d
库内存储统计     : 对象数=%d 密文字节=%d B
数据库健康检查   : integrity_check=%s foreign_key_errors=%d
耗时             : %d ms
============================================
`,
		rep.StorageID, rep.StorageDriver, rep.CopyMode,
		rep.Groups, rep.Users,
		rep.APIKeys, rep.InvitesSkipped,
		rep.FilesMigrated, rep.FilesSkippedGone,
		rep.PlainBytesTotal, rep.WireBytesTotal,
		rep.UserNodes, rep.ArchiveBatches,
		rep.Shares, rep.PickupCodes, rep.DirectLinks,
		rep.MailDomains, rep.MailAddresses, rep.MailMessages,
		rep.Announcements,
		rep.ObjectsUploaded, rep.ObjectsSkipped, rep.ObjectsVerified, rep.ObjectsMissing, rep.ByteMismatches,
		rep.StoreUsageCount, rep.StoreUsageBytes,
		rep.DBIntegrity, rep.ForeignKeyErrors,
		rep.DurationMS,
	)

	if *reportJSON != "" {
		raw, _ := json.MarshalIndent(rep, "", "  ")
		if err := os.WriteFile(*reportJSON, raw, 0o600); err != nil {
			log.Fatalf("写出 JSON 报告失败: %v", err)
		}
	}
}
