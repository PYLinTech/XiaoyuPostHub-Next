package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
)

func setupCloudDownloadTestEnv(t *testing.T) (*DB, string, User, User, StorageBackendRecord) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "cdl.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := EnsureBuiltinGroups(ctx, db.W()); err != nil {
		t.Fatalf("EnsureBuiltinGroups: %v", err)
	}
	sb, err := CreateStorageBackend(ctx, db, StorageBackendRecord{
		Name:                "cdl-local",
		Driver:              storage.DriverLocal,
		Status:              storage.StatusActive,
		IsDefault:           true,
		UploadChunkBytes:    8 << 20,
		UploadConcurrency:   4,
		DownloadConcurrency: 8,
		DeliveryPolicy:      storage.DeliveryProxyPreferred,
		ConfigEncJSON:       `{}`,
	})
	if err != nil {
		t.Fatalf("CreateStorageBackend: %v", err)
	}
	u1, err := db.CreateUser(ctx, User{
		Account:      "alice",
		DisplayName:  "Alice",
		PasswordHash: "hash1",
		GroupName:    "normal",
		Status:       UserEnabled,
	})
	if err != nil {
		t.Fatalf("CreateUser u1: %v", err)
	}
	u2, err := db.CreateUser(ctx, User{
		Account:      "bob",
		DisplayName:  "Bob",
		PasswordHash: "hash2",
		GroupName:    "normal",
		Status:       UserEnabled,
	})
	if err != nil {
		t.Fatalf("CreateUser u2: %v", err)
	}
	return db, dbPath, u1, u2, sb
}

func seedTestFile(t *testing.T, db *DB, storageID, checksum string, sizePlain int64, status FileStatus, userID int64) {
	t.Helper()
	ctx := context.Background()
	if _, _, err := db.UpsertFileForIngest(ctx, File{
		Checksum:       checksum,
		StorageID:      storageID,
		ObjectKey:      "obj/" + checksum,
		SizePlain:      sizePlain,
		SizeWire:       sizePlain + 64,
		EncAlgo:        "XPH1",
		EncChunkLog2:   20,
		EncNoncePrefix: 1,
		EncSalt:        []byte{1, 2, 3},
		DEKEnvelope:    []byte{4, 5, 6},
		KEKKeyID:       1,
		Status:         status,
		CreatedBy:      userID,
	}); err != nil {
		t.Fatalf("UpsertFileForIngest(%s): %v", checksum, err)
	}
}

// 1. 表存在与旧库升级自动重建
func TestCloudDownloadTableExistsAndRebuildsOnReopen(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "upgrade.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open 1: %v", err)
	}
	if err := EnsureBuiltinGroups(ctx, db.W()); err != nil {
		t.Fatalf("EnsureBuiltinGroups: %v", err)
	}
	u, err := db.CreateUser(ctx, User{
		Account: "u1", PasswordHash: "h", GroupName: "normal", Status: UserEnabled,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	// 新库可直接插入
	created, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		UserID:           u.ID,
		SourceURL:        "https://example.com/a.zip",
		TargetParentPath: "/downloads",
	}, 10, 50)
	if err != nil {
		t.Fatalf("CreateCloudDownloadTask on fresh db: %v", err)
	}
	if created.ID == "" || created.State != CloudDownloadStateQueued || created.TotalBytes != -1 {
		t.Fatalf("unexpected created task: %+v", created)
	}

	// 模拟旧库无 cloud_download_tasks 表
	if _, err := db.W().ExecContext(ctx, `DROP TABLE cloud_download_tasks`); err != nil {
		t.Fatalf("DROP TABLE: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// 重新 Open 应自动重建表与索引
	db2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open 2: %v", err)
	}
	defer db2.Close()

	recreated, err := db2.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		UserID:           u.ID,
		SourceURL:        "https://example.com/b.zip",
		TargetParentPath: "/downloads",
	}, 10, 50)
	if err != nil {
		t.Fatalf("CreateCloudDownloadTask after reopen: %v", err)
	}
	got, err := db2.GetCloudDownloadTaskByID(ctx, recreated.ID)
	if err != nil || got.SourceURL != "https://example.com/b.zip" {
		t.Fatalf("GetCloudDownloadTaskByID after reopen: got=%+v err=%v", got, err)
	}
}

// 2 & 13. Create + Get + List 过滤/分页/total/空切片 + 多用户隔离
func TestCloudDownloadCRUDListFilterAndUserIsolation(t *testing.T) {
	ctx := context.Background()
	db, _, u1, u2, sb := setupCloudDownloadTestEnv(t)
	seedTestFile(t, db, sb.ID, "cs-done", 512, FileNormal, u1.ID)

	// 空列表返回非 nil 空切片
	empty, total, err := db.ListCloudDownloadTasksByUser(ctx, u1.ID, "", "", 0, 0)
	if err != nil {
		t.Fatalf("List empty: %v", err)
	}
	if empty == nil || len(empty) != 0 || total != 0 {
		t.Fatalf("expected non-nil empty slice and total=0, got %#v total=%d", empty, total)
	}

	// Get 不存在返回 ErrNotFound
	if _, err := db.GetCloudDownloadTaskByID(ctx, "cdl_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// 为 u1 创建 5 条不同状态的任务（指定 created_at 验证倒序排序）
	tQueued, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		ID: "cdl_1", UserID: u1.ID, SourceURL: "https://example.com/1", TargetParentPath: "/", CreatedAt: 1001, UpdatedAt: 1001,
	}, 10, 50)
	if err != nil {
		t.Fatal(err)
	}
	tDownloading, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		ID: "cdl_2", UserID: u1.ID, SourceURL: "https://example.com/2", TargetParentPath: "/", CreatedAt: 1002, UpdatedAt: 1002,
	}, 10, 50)
	if err != nil {
		t.Fatal(err)
	}
	tDone, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		ID: "cdl_3", UserID: u1.ID, SourceURL: "https://example.com/3", TargetParentPath: "/", CreatedAt: 1003, UpdatedAt: 1003,
	}, 10, 50)
	if err != nil {
		t.Fatal(err)
	}
	tFailed, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		ID: "cdl_4", UserID: u1.ID, SourceURL: "https://example.com/4", TargetParentPath: "/", CreatedAt: 1004, UpdatedAt: 1004,
	}, 10, 50)
	if err != nil {
		t.Fatal(err)
	}
	tCanceled, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		ID: "cdl_5", UserID: u1.ID, SourceURL: "https://example.com/5", TargetParentPath: "/", CreatedAt: 1005, UpdatedAt: 1005,
	}, 10, 50)
	if err != nil {
		t.Fatal(err)
	}

	// 为 u2 创建 1 条任务以验证隔离
	tOther, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		ID: "cdl_other", UserID: u2.ID, SourceURL: "https://example.com/u2", TargetParentPath: "/", CreatedAt: 1006, UpdatedAt: 1006,
	}, 10, 50)
	if err != nil {
		t.Fatal(err)
	}

	// 将 tQueued 留在 queued；先 cancel tCanceled，再推进其余任务
	if _, err := db.CancelCloudDownloadTask(ctx, tCanceled.ID, 2005); err != nil {
		t.Fatal(err)
	}
	// 直接把 tQueued 往后移？不，我们按 FIFO 领取：cdl_1 -> keep? 先把 cdl_2..cdl_4 用精确状态转换：
	// Claim 1: cdl_1, 我们让 cdl_1 保持 queued？改成先按时间顺序把 cdl_1/2/3/4 依次 claim，再让 cdl_1 等通过 retry 变 queued，或直接用较小 created_at
	c1, err := db.ClaimNextCloudDownloadTask(ctx, 10) // cdl_1
	if err != nil || c1.ID != tQueued.ID {
		t.Fatalf("claim 1: got=%+v err=%v", c1, err)
	}
	c2, err := db.ClaimNextCloudDownloadTask(ctx, 10) // cdl_2
	if err != nil || c2.ID != tDownloading.ID {
		t.Fatalf("claim 2: got=%+v err=%v", c2, err)
	}
	c3, err := db.ClaimNextCloudDownloadTask(ctx, 10) // cdl_3
	if err != nil || c3.ID != tDone.ID {
		t.Fatalf("claim 3: got=%+v err=%v", c3, err)
	}
	c4, err := db.ClaimNextCloudDownloadTask(ctx, 10) // cdl_4
	if err != nil || c4.ID != tFailed.ID {
		t.Fatalf("claim 4: got=%+v err=%v", c4, err)
	}

	// cdl_1 -> cancel then retry -> queued
	if _, err := db.CancelCloudDownloadTask(ctx, c1.ID, 2001); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RetryCloudDownloadTask(ctx, c1.ID, 10, 50, 2002); err != nil {
		t.Fatal(err)
	}
	// cdl_2 -> stays downloading
	// cdl_3 -> saving -> done
	if err := db.MarkCloudDownloadSaving(ctx, c3.ID, c3.Attempts, "3.bin", "application/octet-stream", 512, 2003); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CompleteCloudDownloadAndPutNode(ctx, c3.ID, c3.Attempts, u1.ID, "/3.bin", "cs-done", 512, false, 7, 2004); err != nil {
		t.Fatal(err)
	}
	// cdl_4 -> failed
	if err := db.FailCloudDownloadTask(ctx, c4.ID, c4.Attempts, "net_err", "timeout", 2004); err != nil {
		t.Fatal(err)
	}

	// all / "" 过滤 + 排序 (created_at DESC, id DESC)
	allItems, allTotal, err := db.ListCloudDownloadTasksByUser(ctx, u1.ID, "all", "", 500, 0) // limit clamp to 200
	if err != nil || allTotal != 5 || len(allItems) != 5 {
		t.Fatalf("list all: total=%d len=%d err=%v", allTotal, len(allItems), err)
	}
	wantOrder := []string{"cdl_5", "cdl_4", "cdl_3", "cdl_2", "cdl_1"}
	for i, wid := range wantOrder {
		if allItems[i].ID != wid {
			t.Fatalf("order[%d] want %s got %s", i, wid, allItems[i].ID)
		}
	}

	// 分页
	page1, pTotal1, err := db.ListCloudDownloadTasksByUser(ctx, u1.ID, "", "", 2, 0)
	if err != nil || pTotal1 != 5 || len(page1) != 2 || page1[0].ID != "cdl_5" || page1[1].ID != "cdl_4" {
		t.Fatalf("page1: total=%d items=%+v err=%v", pTotal1, page1, err)
	}
	page2, pTotal2, err := db.ListCloudDownloadTasksByUser(ctx, u1.ID, "", "", 2, 2)
	if err != nil || pTotal2 != 5 || len(page2) != 2 || page2[0].ID != "cdl_3" || page2[1].ID != "cdl_2" {
		t.Fatalf("page2: total=%d items=%+v err=%v", pTotal2, page2, err)
	}

	// active 过滤: cdl_2 (downloading), cdl_1 (queued)
	activeItems, activeTotal, err := db.ListCloudDownloadTasksByUser(ctx, u1.ID, "active", "", 50, 0)
	if err != nil || activeTotal != 2 || len(activeItems) != 2 {
		t.Fatalf("list active: total=%d len=%d err=%v", activeTotal, len(activeItems), err)
	}

	// finished 过滤: cdl_5 (canceled), cdl_4 (failed), cdl_3 (done)
	finItems, finTotal, err := db.ListCloudDownloadTasksByUser(ctx, u1.ID, "finished", "", 50, 0)
	if err != nil || finTotal != 3 || len(finItems) != 3 {
		t.Fatalf("list finished: total=%d len=%d err=%v", finTotal, len(finItems), err)
	}

	// exact state 过滤: done / failed / bogus (不静默返回全部)
	doneItems, doneTotal, err := db.ListCloudDownloadTasksByUser(ctx, u1.ID, CloudDownloadStateDone, "", 50, 0)
	if err != nil || doneTotal != 1 || len(doneItems) != 1 || doneItems[0].ID != "cdl_3" {
		t.Fatalf("list done: total=%d items=%+v err=%v", doneTotal, doneItems, err)
	}
	failedItems, failedTotal, err := db.ListCloudDownloadTasksByUser(ctx, u1.ID, CloudDownloadStateFailed, "", 50, 0)
	if err != nil || failedTotal != 1 || len(failedItems) != 1 || failedItems[0].ID != "cdl_4" {
		t.Fatalf("list failed: total=%d items=%+v err=%v", failedTotal, failedItems, err)
	}
	bogusItems, bogusTotal, err := db.ListCloudDownloadTasksByUser(ctx, u1.ID, "nonexistent_state", "", 50, 0)
	if err != nil || bogusTotal != 0 || len(bogusItems) != 0 || bogusItems == nil {
		t.Fatalf("list bogus: total=%d items=%#v err=%v", bogusTotal, bogusItems, err)
	}

	// 用户隔离：u2 仅看到自己的任务；Get 返回正确的 UserID
	u2Items, u2Total, err := db.ListCloudDownloadTasksByUser(ctx, u2.ID, "all", "", 50, 0)
	if err != nil || u2Total != 1 || len(u2Items) != 1 || u2Items[0].ID != tOther.ID || u2Items[0].UserID != u2.ID {
		t.Fatalf("u2 isolation: total=%d items=%+v err=%v", u2Total, u2Items, err)
	}
	gotOther, err := db.GetCloudDownloadTaskByID(ctx, tOther.ID)
	if err != nil || gotOther.UserID != u2.ID {
		t.Fatalf("Get other task: got=%+v err=%v", gotOther, err)
	}
}

// 3. per-user active 上限、global active 上限与并发 Create 防超卖
func TestCloudDownloadCreateLimitsAndConcurrency(t *testing.T) {
	ctx := context.Background()
	db, _, u1, u2, _ := setupCloudDownloadTestEnv(t)

	// 并发测试 per-user active limit = 3（20 个 goroutine 同时创建）
	const workers = 20
	const perUserLimit = 3
	var okCount, tooManyCount, otherErrCount atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		idx := i
		go func() {
			defer wg.Done()
			<-start
			_, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
				UserID:           u1.ID,
				SourceURL:        fmt.Sprintf("https://example.com/u1/%d", idx),
				TargetParentPath: "/",
			}, perUserLimit, 100)
			switch {
			case err == nil:
				okCount.Add(1)
			case errors.Is(err, ErrTooManyTasks):
				tooManyCount.Add(1)
			default:
				otherErrCount.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()

	if okCount.Load() != perUserLimit || tooManyCount.Load() != workers-perUserLimit || otherErrCount.Load() != 0 {
		t.Fatalf("per-user concurrency: ok=%d tooMany=%d otherErr=%d", okCount.Load(), tooManyCount.Load(), otherErrCount.Load())
	}

	// 并发测试 global active limit = 5（当前已有 3 个 u1 活跃任务，u2 并发创建 15 个，只能成功 2 个）
	const globalLimit = 5
	const u2Workers = 15
	okCount.Store(0)
	tooManyCount.Store(0)
	otherErrCount.Store(0)
	start2 := make(chan struct{})
	wg.Add(u2Workers)
	for i := 0; i < u2Workers; i++ {
		idx := i
		go func() {
			defer wg.Done()
			<-start2
			_, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
				UserID:           u2.ID,
				SourceURL:        fmt.Sprintf("https://example.com/u2/%d", idx),
				TargetParentPath: "/",
			}, 10, globalLimit)
			switch {
			case err == nil:
				okCount.Add(1)
			case errors.Is(err, ErrTooManyTasks):
				tooManyCount.Add(1)
			default:
				otherErrCount.Add(1)
			}
		}()
	}
	close(start2)
	wg.Wait()

	if okCount.Load() != 2 || tooManyCount.Load() != u2Workers-2 || otherErrCount.Load() != 0 {
		t.Fatalf("global concurrency: ok=%d tooMany=%d otherErr=%d", okCount.Load(), tooManyCount.Load(), otherErrCount.Load())
	}
}

// 4. Claim FIFO 顺序、per-user running 上限与并发 Claim 原子性
func TestCloudDownloadClaimFIFOAndPerUserRunningLimit(t *testing.T) {
	ctx := context.Background()
	db, _, u1, u2, _ := setupCloudDownloadTestEnv(t)

	// 无任务时返回 ErrNotFound
	if _, err := db.ClaimNextCloudDownloadTask(ctx, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty claim expected ErrNotFound, got %v", err)
	}

	// 创建顺序：u1(a, ts=100), u1(b, ts=101), u2(c, ts=102), u1(d, ts=103)
	for _, spec := range []struct {
		id  string
		uid int64
		ts  int64
	}{
		{"cdl_a", u1.ID, 100},
		{"cdl_b", u1.ID, 101},
		{"cdl_c", u2.ID, 102},
		{"cdl_d", u1.ID, 103},
	} {
		if _, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
			ID: spec.id, UserID: spec.uid, SourceURL: "https://example.com/" + spec.id,
			TargetParentPath: "/", CreatedAt: spec.ts, UpdatedAt: spec.ts,
		}, 10, 50); err != nil {
			t.Fatal(err)
		}
	}

	// limit=1: 第 1 次应领取 u1 的 cdl_a
	first, err := db.ClaimNextCloudDownloadTask(ctx, 1)
	if err != nil || first.ID != "cdl_a" || first.State != CloudDownloadStateDownloading || first.Attempts != 1 || first.StartedAt == 0 {
		t.Fatalf("claim 1: got=%+v err=%v", first, err)
	}

	// limit=1: u1 已有 1 个 running，应跳过 cdl_b 而领取 u2 的 cdl_c
	second, err := db.ClaimNextCloudDownloadTask(ctx, 1)
	if err != nil || second.ID != "cdl_c" || second.Attempts != 1 {
		t.Fatalf("claim 2: got=%+v err=%v", second, err)
	}

	// 即使将 cdl_a 推进到 saving，仍计入 u1 的 running 数，limit=1 下无可领任务
	if err := db.MarkCloudDownloadSaving(ctx, first.ID, first.Attempts, "a.bin", "application/octet-stream", 10, 200); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ClaimNextCloudDownloadTask(ctx, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("claim 3 with limit=1 expected ErrNotFound, got %v", err)
	}

	// 并发 Claim 验证：将 limit 放开为 10，10 个 goroutine 抢剩余 2 条任务 (cdl_b, cdl_d)，每条只能被领一次
	var mu sync.Mutex
	claimed := make(map[string]int)
	var notFoundCount atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(10)
	for i := 0; i < 10; i++ {
		go func() {
			defer wg.Done()
			<-start
			task, err := db.ClaimNextCloudDownloadTask(ctx, 10)
			if errors.Is(err, ErrNotFound) {
				notFoundCount.Add(1)
				return
			}
			if err != nil {
				t.Errorf("concurrent claim err: %v", err)
				return
			}
			mu.Lock()
			claimed[task.ID]++
			mu.Unlock()
		}()
	}
	close(start)
	wg.Wait()

	if len(claimed) != 2 || claimed["cdl_b"] != 1 || claimed["cdl_d"] != 1 || notFoundCount.Load() != 8 {
		t.Fatalf("concurrent claim mismatch: claimed=%v notFound=%d", claimed, notFoundCount.Load())
	}
}

// 5. 过期 attempts 的 worker 调用返回 ErrConflict 且不修改记录
func TestCloudDownloadStaleAttemptsRejected(t *testing.T) {
	ctx := context.Background()
	db, _, u1, _, _ := setupCloudDownloadTestEnv(t)

	task, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		UserID: u1.ID, SourceURL: "https://example.com/stale", TargetParentPath: "/",
	}, 10, 50)
	if err != nil {
		t.Fatal(err)
	}

	// attempt 1 -> fail -> retry -> attempt 2
	c1, err := db.ClaimNextCloudDownloadTask(ctx, 2)
	if err != nil || c1.Attempts != 1 {
		t.Fatalf("claim 1: %+v err=%v", c1, err)
	}
	if err := db.FailCloudDownloadTask(ctx, task.ID, 1, "e1", "m1", 1100); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RetryCloudDownloadTask(ctx, task.ID, 10, 50, 1101); err != nil {
		t.Fatal(err)
	}
	c2, err := db.ClaimNextCloudDownloadTask(ctx, 2)
	if err != nil || c2.Attempts != 2 {
		t.Fatalf("claim 2: %+v err=%v", c2, err)
	}

	// 合法 attempt=2 先写入正常元数据与进度
	if err := db.UpdateCloudDownloadMeta(ctx, task.ID, 2, "https://cdn.example.com/file.bin", "file.bin", "application/octet-stream", 1024, 1200); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateCloudDownloadProgress(ctx, task.ID, 2, 256, 1201); err != nil {
		t.Fatal(err)
	}

	// 过期 attempt=1 调用各写接口都必须返回 ErrConflict
	if err := db.UpdateCloudDownloadMeta(ctx, task.ID, 1, "https://bad", "bad.bin", "text/plain", 999, 1300); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale UpdateMeta expected ErrConflict, got %v", err)
	}
	if err := db.UpdateCloudDownloadProgress(ctx, task.ID, 1, 999, 1301); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale UpdateProgress expected ErrConflict, got %v", err)
	}
	if err := db.MarkCloudDownloadSaving(ctx, task.ID, 1, "bad.bin", "text/plain", 999, 1302); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale MarkSaving expected ErrConflict, got %v", err)
	}
	if err := db.FailCloudDownloadTask(ctx, task.ID, 1, "stale", "stale err", 1303); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale Fail expected ErrConflict, got %v", err)
	}

	// 断言记录未被过期 worker 污染
	got, err := db.GetCloudDownloadTaskByID(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != CloudDownloadStateDownloading || got.Attempts != 2 ||
		got.FinalURL != "https://cdn.example.com/file.bin" || got.ResolvedName != "file.bin" ||
		got.ContentType != "application/octet-stream" || got.TotalBytes != 1024 ||
		got.DownloadedBytes != 256 || got.ErrorCode != "" || got.UpdatedAt != 1201 {
		t.Fatalf("task mutated by stale attempts: %+v", got)
	}
}

// 6. 取消与完成竞态（双向 + 并发）
func TestCloudDownloadCancelVsCompleteRace(t *testing.T) {
	ctx := context.Background()
	db, _, u1, _, sb := setupCloudDownloadTestEnv(t)
	seedTestFile(t, db, sb.ID, "cs-race-1", 100, FileNormal, u1.ID)
	seedTestFile(t, db, sb.ID, "cs-race-2", 200, FileNormal, u1.ID)
	seedTestFile(t, db, sb.ID, "cs-race-3", 300, FileNormal, u1.ID)

	// 场景 A: saving -> Cancel -> Complete 返回 ErrConflict，无节点、ref_count 不增
	t1, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		UserID: u1.ID, SourceURL: "https://example.com/r1", TargetParentPath: "/r",
	}, 10, 50)
	if err != nil {
		t.Fatal(err)
	}
	c1, err := db.ClaimNextCloudDownloadTask(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.MarkCloudDownloadSaving(ctx, t1.ID, c1.Attempts, "r1.txt", "text/plain", 100, 1000); err != nil {
		t.Fatal(err)
	}
	canceled, err := db.CancelCloudDownloadTask(ctx, t1.ID, 1001)
	if err != nil || canceled.State != CloudDownloadStateCanceled || canceled.FinishedAt != 1001 {
		t.Fatalf("cancel saving: got=%+v err=%v", canceled, err)
	}
	if _, err := db.CompleteCloudDownloadAndPutNode(ctx, t1.ID, c1.Attempts, u1.ID, "/r/r1.txt", "cs-race-1", 100, false, 7, 1002); !errors.Is(err, ErrConflict) {
		t.Fatalf("complete after cancel expected ErrConflict, got %v", err)
	}
	if _, err := db.GetNode(ctx, u1.ID, "/r/r1.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected no user_node after canceled complete, got %v", err)
	}
	if f1, err := db.GetFile(ctx, "cs-race-1"); err != nil || f1.RefCount != 0 {
		t.Fatalf("expected ref_count=0, got %+v err=%v", f1, err)
	}

	// 场景 B: saving -> Complete -> Cancel 返回 ErrConflict，节点和 done 状态保留
	t2, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		UserID: u1.ID, SourceURL: "https://example.com/r2", TargetParentPath: "/r",
	}, 10, 50)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := db.ClaimNextCloudDownloadTask(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.MarkCloudDownloadSaving(ctx, t2.ID, c2.Attempts, "r2.txt", "text/plain", 200, 1010); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CompleteCloudDownloadAndPutNode(ctx, t2.ID, c2.Attempts, u1.ID, "/r/r2.txt", "cs-race-2", 200, false, 7, 1011); err != nil {
		t.Fatalf("complete t2: %v", err)
	}
	if _, err := db.CancelCloudDownloadTask(ctx, t2.ID, 1012); !errors.Is(err, ErrConflict) {
		t.Fatalf("cancel after complete expected ErrConflict, got %v", err)
	}
	gotT2, err := db.GetCloudDownloadTaskByID(ctx, t2.ID)
	if err != nil || gotT2.State != CloudDownloadStateDone || gotT2.ResultPath != "/r/r2.txt" {
		t.Fatalf("t2 after rejected cancel: %+v err=%v", gotT2, err)
	}
	if node, err := db.GetNode(ctx, u1.ID, "/r/r2.txt"); err != nil || node.FileChecksum != "cs-race-2" {
		t.Fatalf("node r2 missing: %+v err=%v", node, err)
	}

	// 场景 C: 并发 Cancel vs Complete，必须二选一且状态与节点/ref_count 完全一致
	t3, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		UserID: u1.ID, SourceURL: "https://example.com/r3", TargetParentPath: "/r",
	}, 10, 50)
	if err != nil {
		t.Fatal(err)
	}
	c3, err := db.ClaimNextCloudDownloadTask(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.MarkCloudDownloadSaving(ctx, t3.ID, c3.Attempts, "r3.txt", "text/plain", 300, 1020); err != nil {
		t.Fatal(err)
	}
	var cancelErr, completeErr error
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, cancelErr = db.CancelCloudDownloadTask(ctx, t3.ID, 1021)
	}()
	go func() {
		defer wg.Done()
		<-start
		_, completeErr = db.CompleteCloudDownloadAndPutNode(ctx, t3.ID, c3.Attempts, u1.ID, "/r/r3.txt", "cs-race-3", 300, false, 7, 1021)
	}()
	close(start)
	wg.Wait()

	if (cancelErr == nil) == (completeErr == nil) {
		t.Fatalf("exactly one of cancel/complete must succeed: cancelErr=%v completeErr=%v", cancelErr, completeErr)
	}
	gotT3, err := db.GetCloudDownloadTaskByID(ctx, t3.ID)
	if err != nil {
		t.Fatal(err)
	}
	f3, err := db.GetFile(ctx, "cs-race-3")
	if err != nil {
		t.Fatal(err)
	}
	_, nodeErr := db.GetNode(ctx, u1.ID, "/r/r3.txt")
	if completeErr == nil {
		if !errors.Is(cancelErr, ErrConflict) || gotT3.State != CloudDownloadStateDone || nodeErr != nil || f3.RefCount != 1 {
			t.Fatalf("complete-win invariant broken: cancelErr=%v task=%+v nodeErr=%v file=%+v", cancelErr, gotT3, nodeErr, f3)
		}
	} else {
		if !errors.Is(completeErr, ErrConflict) || gotT3.State != CloudDownloadStateCanceled || !errors.Is(nodeErr, ErrNotFound) || f3.RefCount != 0 {
			t.Fatalf("cancel-win invariant broken: completeErr=%v task=%+v nodeErr=%v file=%+v", completeErr, gotT3, nodeErr, f3)
		}
	}
}

// 7. Complete 成功、overwrite=true 扣减旧引用、overwrite=false 冲突回滚、FileArchive 复活、userID 不匹配
func TestCloudDownloadCompletePutNodeAndOverwriteSemantics(t *testing.T) {
	ctx := context.Background()
	db, _, u1, u2, sb := setupCloudDownloadTestEnv(t)
	seedTestFile(t, db, sb.ID, "cs-v1", 128, FileArchive, u1.ID)
	seedTestFile(t, db, sb.ID, "cs-v2", 256, FileNormal, u1.ID)

	// 1) 成功落节点，同时将 FileArchive 复活为 FileNormal 且补全空 resolved_name 与未知 total_bytes
	t1, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		UserID: u1.ID, SourceURL: "https://example.com/doc", TargetParentPath: "/docs",
	}, 10, 50)
	if err != nil {
		t.Fatal(err)
	}
	c1, err := db.ClaimNextCloudDownloadTask(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.MarkCloudDownloadSaving(ctx, t1.ID, c1.Attempts, "", "text/plain", -1, 2000); err != nil {
		t.Fatal(err)
	}

	// userID 不匹配应返回 ErrConflict
	if _, err := db.CompleteCloudDownloadAndPutNode(ctx, t1.ID, c1.Attempts, u2.ID, "/docs/a.txt", "cs-v1", 128, false, 7, 2001); !errors.Is(err, ErrConflict) {
		t.Fatalf("wrong userID expected ErrConflict, got %v", err)
	}
	// 不存在的任务返回 ErrNotFound
	if _, err := db.CompleteCloudDownloadAndPutNode(ctx, "cdl_nope", 1, u1.ID, "/docs/a.txt", "cs-v1", 128, false, 7, 2001); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing task expected ErrNotFound, got %v", err)
	}

	node1, err := db.CompleteCloudDownloadAndPutNode(ctx, t1.ID, c1.Attempts, u1.ID, "/docs/a.txt", "cs-v1", 128, false, 7, 2001)
	if err != nil {
		t.Fatalf("complete t1: %v", err)
	}
	if node1.LogicalPath != "/docs/a.txt" || node1.FileChecksum != "cs-v1" || node1.SizePlain != 128 || node1.Mtime != 2001 {
		t.Fatalf("unexpected node1: %+v", node1)
	}
	f1, err := db.GetFile(ctx, "cs-v1")
	if err != nil || f1.RefCount != 1 || f1.Status != FileNormal || f1.ArchivePurgeAt != 0 {
		t.Fatalf("expected cs-v1 ref_count=1 and FileNormal, got %+v err=%v", f1, err)
	}
	gotT1, err := db.GetCloudDownloadTaskByID(ctx, t1.ID)
	if err != nil || gotT1.State != CloudDownloadStateDone || gotT1.ResultPath != "/docs/a.txt" ||
		gotT1.FileChecksum != "cs-v1" || gotT1.ResolvedName != "a.txt" ||
		gotT1.DownloadedBytes != 128 || gotT1.TotalBytes != 128 || gotT1.FinishedAt != 2001 {
		t.Fatalf("unexpected completed task1: %+v err=%v", gotT1, err)
	}

	// 2) overwrite=false 冲突：事务回滚，任务仍 saving，cs-v2 ref_count 仍为 0，原节点不变
	t2, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		UserID: u1.ID, SourceURL: "https://example.com/doc2", TargetParentPath: "/docs",
	}, 10, 50)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := db.ClaimNextCloudDownloadTask(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.MarkCloudDownloadSaving(ctx, t2.ID, c2.Attempts, "a.txt", "text/plain", 256, 2010); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CompleteCloudDownloadAndPutNode(ctx, t2.ID, c2.Attempts, u1.ID, "/docs/a.txt", "cs-v2", 256, false, 7, 2011); !errors.Is(err, ErrConflict) {
		t.Fatalf("overwrite=false existing expected ErrConflict, got %v", err)
	}
	gotT2Mid, err := db.GetCloudDownloadTaskByID(ctx, t2.ID)
	if err != nil || gotT2Mid.State != CloudDownloadStateSaving {
		t.Fatalf("task2 should remain saving after rollback, got %+v err=%v", gotT2Mid, err)
	}
	if f2Mid, err := db.GetFile(ctx, "cs-v2"); err != nil || f2Mid.RefCount != 0 {
		t.Fatalf("cs-v2 ref_count must stay 0, got %+v err=%v", f2Mid, err)
	}

	// 3) 目标为目录节点时，即使 overwrite=true 也返回 ErrConflict
	if _, err := db.CompleteCloudDownloadAndPutNode(ctx, t2.ID, c2.Attempts, u1.ID, "/docs", "cs-v2", 256, true, 7, 2012); !errors.Is(err, ErrConflict) {
		t.Fatalf("overwrite folder expected ErrConflict, got %v", err)
	}

	// 4) overwrite=true 覆盖已有文件节点：cs-v1 ref_count 减为 0 并进入 FileArchive，cs-v2 ref_count 变为 1
	node2, err := db.CompleteCloudDownloadAndPutNode(ctx, t2.ID, c2.Attempts, u1.ID, "/docs/a.txt", "cs-v2", 256, true, 7, 2013)
	if err != nil {
		t.Fatalf("overwrite=true complete: %v", err)
	}
	if node2.FileChecksum != "cs-v2" || node2.SizePlain != 256 {
		t.Fatalf("unexpected overwritten node2: %+v", node2)
	}
	f1After, err := db.GetFile(ctx, "cs-v1")
	if err != nil || f1After.RefCount != 0 || f1After.Status != FileArchive {
		t.Fatalf("expected old cs-v1 ref_count=0 & FileArchive, got %+v err=%v", f1After, err)
	}
	f2After, err := db.GetFile(ctx, "cs-v2")
	if err != nil || f2After.RefCount != 1 || f2After.Status != FileNormal {
		t.Fatalf("expected new cs-v2 ref_count=1 & FileNormal, got %+v err=%v", f2After, err)
	}
	gotT2Done, err := db.GetCloudDownloadTaskByID(ctx, t2.ID)
	if err != nil || gotT2Done.State != CloudDownloadStateDone || gotT2Done.FileChecksum != "cs-v2" {
		t.Fatalf("unexpected task2 done: %+v err=%v", gotT2Done, err)
	}
}

// 8. Fail 不覆盖 canceled/done
func TestCloudDownloadFailDoesNotOverrideCanceledOrDone(t *testing.T) {
	ctx := context.Background()
	db, _, u1, _, sb := setupCloudDownloadTestEnv(t)
	seedTestFile(t, db, sb.ID, "cs-f1", 64, FileNormal, u1.ID)

	t1, _ := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		UserID: u1.ID, SourceURL: "https://example.com/f1", TargetParentPath: "/",
	}, 10, 50)
	c1, _ := db.ClaimNextCloudDownloadTask(ctx, 10)
	if _, err := db.CancelCloudDownloadTask(ctx, t1.ID, 3000); err != nil {
		t.Fatal(err)
	}
	if err := db.FailCloudDownloadTask(ctx, t1.ID, c1.Attempts, "http_500", "boom", 3001); !errors.Is(err, ErrConflict) {
		t.Fatalf("fail after cancel expected ErrConflict, got %v", err)
	}
	got1, err := db.GetCloudDownloadTaskByID(ctx, t1.ID)
	if err != nil || got1.State != CloudDownloadStateCanceled || got1.ErrorCode != "" {
		t.Fatalf("canceled task overwritten: %+v err=%v", got1, err)
	}

	t2, _ := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		UserID: u1.ID, SourceURL: "https://example.com/f2", TargetParentPath: "/",
	}, 10, 50)
	c2, _ := db.ClaimNextCloudDownloadTask(ctx, 10)
	if err := db.MarkCloudDownloadSaving(ctx, t2.ID, c2.Attempts, "f2.bin", "application/octet-stream", 64, 3010); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CompleteCloudDownloadAndPutNode(ctx, t2.ID, c2.Attempts, u1.ID, "/f2.bin", "cs-f1", 64, false, 7, 3011); err != nil {
		t.Fatal(err)
	}
	if err := db.FailCloudDownloadTask(ctx, t2.ID, c2.Attempts, "late", "late err", 3012); !errors.Is(err, ErrConflict) {
		t.Fatalf("fail after done expected ErrConflict, got %v", err)
	}
	got2, err := db.GetCloudDownloadTaskByID(ctx, t2.ID)
	if err != nil || got2.State != CloudDownloadStateDone {
		t.Fatalf("done task overwritten: %+v err=%v", got2, err)
	}
}

// 9. Retry 状态校验、字段重置、attempts 保留与 active 上限约束
func TestCloudDownloadRetrySemanticsAndLimits(t *testing.T) {
	ctx := context.Background()
	db, _, u1, _, sb := setupCloudDownloadTestEnv(t)
	seedTestFile(t, db, sb.ID, "cs-retry-done", 50, FileNormal, u1.ID)

	// 不存在返回 ErrNotFound
	if _, err := db.RetryCloudDownloadTask(ctx, "cdl_missing", 10, 50, 4000); !errors.Is(err, ErrNotFound) {
		t.Fatalf("retry missing expected ErrNotFound, got %v", err)
	}

	// 创建一条任务，处于 queued 时不可 Retry
	t1, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		UserID: u1.ID, SourceURL: "https://example.com/rt1", TargetParentPath: "/",
	}, 10, 50)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.RetryCloudDownloadTask(ctx, t1.ID, 10, 50, 4001); !errors.Is(err, ErrConflict) {
		t.Fatalf("retry queued expected ErrConflict, got %v", err)
	}

	// Claim -> UpdateMeta/Progress -> downloading 时不可 Retry
	c1, err := db.ClaimNextCloudDownloadTask(ctx, 10)
	if err != nil || c1.Attempts != 1 {
		t.Fatalf("claim 1: %+v err=%v", c1, err)
	}
	if err := db.UpdateCloudDownloadMeta(ctx, t1.ID, 1, "https://cdn.example.com/rt1", "rt1.bin", "application/octet-stream", 500, 4002); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateCloudDownloadProgress(ctx, t1.ID, 1, 123, 4003); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RetryCloudDownloadTask(ctx, t1.ID, 10, 50, 4004); !errors.Is(err, ErrConflict) {
		t.Fatalf("retry downloading expected ErrConflict, got %v", err)
	}

	// Fail -> 受 active 上限约束
	if err := db.FailCloudDownloadTask(ctx, t1.ID, 1, "timeout", "read timeout", 4005); err != nil {
		t.Fatal(err)
	}
	// 占满 per-user limit=1
	blocker, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
		UserID: u1.ID, SourceURL: "https://example.com/blocker", TargetParentPath: "/",
	}, 10, 50)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.RetryCloudDownloadTask(ctx, t1.ID, 1, 50, 4006); !errors.Is(err, ErrTooManyTasks) {
		t.Fatalf("retry over per-user limit expected ErrTooManyTasks, got %v", err)
	}
	if _, err := db.RetryCloudDownloadTask(ctx, t1.ID, 10, 1, 4006); !errors.Is(err, ErrTooManyTasks) {
		t.Fatalf("retry over global limit expected ErrTooManyTasks, got %v", err)
	}

	// 取消 blocker 后，Retry 成功并重置字段，attempts 保持 1
	if _, err := db.CancelCloudDownloadTask(ctx, blocker.ID, 4007); err != nil {
		t.Fatal(err)
	}
	retried, err := db.RetryCloudDownloadTask(ctx, t1.ID, 1, 1, 4008)
	if err != nil {
		t.Fatalf("retry failed task: %v", err)
	}
	if retried.State != CloudDownloadStateQueued || retried.Attempts != 1 ||
		retried.ErrorCode != "" || retried.ErrorMessage != "" ||
		retried.DownloadedBytes != 0 || retried.TotalBytes != -1 ||
		retried.ResolvedName != "" || retried.ResultPath != "" || retried.FileChecksum != "" ||
		retried.StartedAt != 0 || retried.FinishedAt != 0 || retried.UpdatedAt != 4008 {
		t.Fatalf("retried fields mismatch: %+v", retried)
	}

	// 再次 Claim 后 attempts 递增到 2，完成为 done 后不可 Retry
	c2, err := db.ClaimNextCloudDownloadTask(ctx, 10)
	if err != nil || c2.ID != t1.ID || c2.Attempts != 2 {
		t.Fatalf("claim after retry: %+v err=%v", c2, err)
	}
	if err := db.MarkCloudDownloadSaving(ctx, t1.ID, 2, "rt1.bin", "application/octet-stream", 50, 4009); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CompleteCloudDownloadAndPutNode(ctx, t1.ID, 2, u1.ID, "/rt1.bin", "cs-retry-done", 50, false, 7, 4010); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RetryCloudDownloadTask(ctx, t1.ID, 10, 50, 4011); !errors.Is(err, ErrConflict) {
		t.Fatalf("retry done expected ErrConflict, got %v", err)
	}

	// canceled 状态的 blocker 可 Retry
	retriedCanceled, err := db.RetryCloudDownloadTask(ctx, blocker.ID, 10, 50, 4012)
	if err != nil || retriedCanceled.State != CloudDownloadStateQueued || retriedCanceled.FinishedAt != 0 {
		t.Fatalf("retry canceled task: %+v err=%v", retriedCanceled, err)
	}
}

// 10. DeleteFinished 仅终态可删
func TestCloudDownloadDeleteFinished(t *testing.T) {
	ctx := context.Background()
	db, _, u1, _, sb := setupCloudDownloadTestEnv(t)
	seedTestFile(t, db, sb.ID, "cs-del", 32, FileNormal, u1.ID)

	if err := db.DeleteFinishedCloudDownloadTask(ctx, "cdl_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing expected ErrNotFound, got %v", err)
	}

	tQueued, _ := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{UserID: u1.ID, SourceURL: "https://example.com/d1", TargetParentPath: "/"}, 10, 50)
	if err := db.DeleteFinishedCloudDownloadTask(ctx, tQueued.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete queued expected ErrConflict, got %v", err)
	}

	c1, _ := db.ClaimNextCloudDownloadTask(ctx, 10)
	if err := db.DeleteFinishedCloudDownloadTask(ctx, c1.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete downloading expected ErrConflict, got %v", err)
	}

	if err := db.MarkCloudDownloadSaving(ctx, c1.ID, c1.Attempts, "d1.bin", "application/octet-stream", 32, 5000); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteFinishedCloudDownloadTask(ctx, c1.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete saving expected ErrConflict, got %v", err)
	}

	// 完成为 done 后可删
	if _, err := db.CompleteCloudDownloadAndPutNode(ctx, c1.ID, c1.Attempts, u1.ID, "/d1.bin", "cs-del", 32, false, 7, 5001); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteFinishedCloudDownloadTask(ctx, c1.ID); err != nil {
		t.Fatalf("delete done: %v", err)
	}
	if _, err := db.GetCloudDownloadTaskByID(ctx, c1.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}

	// canceled & failed 都可删
	tCancel, _ := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{UserID: u1.ID, SourceURL: "https://example.com/d2", TargetParentPath: "/"}, 10, 50)
	if _, err := db.CancelCloudDownloadTask(ctx, tCancel.ID, 5002); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteFinishedCloudDownloadTask(ctx, tCancel.ID); err != nil {
		t.Fatalf("delete canceled: %v", err)
	}

	tFail, _ := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{UserID: u1.ID, SourceURL: "https://example.com/d3", TargetParentPath: "/"}, 10, 50)
	cf, _ := db.ClaimNextCloudDownloadTask(ctx, 10)
	if err := db.FailCloudDownloadTask(ctx, tFail.ID, cf.Attempts, "err", "msg", 5003); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteFinishedCloudDownloadTask(ctx, tFail.ID); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
}

// 11. ResetStuckCloudDownloadTasks
func TestCloudDownloadResetStuckTasks(t *testing.T) {
	ctx := context.Background()
	db, _, u1, _, _ := setupCloudDownloadTestEnv(t)

	tDown, _ := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{ID: "cdl_down", UserID: u1.ID, SourceURL: "https://example.com/1", TargetParentPath: "/", CreatedAt: 100}, 10, 50)
	tSave, _ := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{ID: "cdl_save", UserID: u1.ID, SourceURL: "https://example.com/2", TargetParentPath: "/", CreatedAt: 101}, 10, 50)
	tQueue, _ := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{ID: "cdl_queue", UserID: u1.ID, SourceURL: "https://example.com/3", TargetParentPath: "/", CreatedAt: 102}, 10, 50)

	cDown, _ := db.ClaimNextCloudDownloadTask(ctx, 10)
	_ = db.UpdateCloudDownloadMeta(ctx, cDown.ID, cDown.Attempts, "https://cdn/1", "one.bin", "application/octet-stream", 100, 150)

	cSave, _ := db.ClaimNextCloudDownloadTask(ctx, 10)
	_ = db.MarkCloudDownloadSaving(ctx, cSave.ID, cSave.Attempts, "two.bin", "application/octet-stream", 200, 151)

	affected, err := db.ResetStuckCloudDownloadTasks(ctx, 6000)
	if err != nil || affected != 2 {
		t.Fatalf("ResetStuck affected=%d err=%v", affected, err)
	}

	for _, id := range []string{tDown.ID, tSave.ID} {
		got, err := db.GetCloudDownloadTaskByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != CloudDownloadStateFailed || got.ErrorCode != "interrupted" ||
			got.ErrorMessage != "服务重启，任务已中断" ||
			got.ResolvedName != "" || got.ResultPath != "" || got.FileChecksum != "" ||
			got.FinishedAt != 6000 || got.UpdatedAt != 6000 {
			t.Fatalf("reset stuck mismatch for %s: %+v", id, got)
		}
	}

	gotQueue, err := db.GetCloudDownloadTaskByID(ctx, tQueue.ID)
	if err != nil || gotQueue.State != CloudDownloadStateQueued || gotQueue.ErrorCode != "" || gotQueue.FinishedAt != 0 {
		t.Fatalf("queued task should stay intact: %+v err=%v", gotQueue, err)
	}
}

// 12. PurgeFinishedCloudDownloadTasks
func TestCloudDownloadPurgeFinishedTasks(t *testing.T) {
	ctx := context.Background()
	db, _, u1, _, sb := setupCloudDownloadTestEnv(t)
	seedTestFile(t, db, sb.ID, "cs-p1", 10, FileNormal, u1.ID)
	seedTestFile(t, db, sb.ID, "cs-p2", 10, FileNormal, u1.ID)

	// 旧 done (finished_at=1000) -> 应清理
	tOldDone, _ := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{ID: "cdl_p1", UserID: u1.ID, SourceURL: "https://example.com/1", TargetParentPath: "/", CreatedAt: 100}, 10, 50)
	c1, _ := db.ClaimNextCloudDownloadTask(ctx, 10)
	_ = db.MarkCloudDownloadSaving(ctx, tOldDone.ID, c1.Attempts, "p1.bin", "application/octet-stream", 10, 999)
	_, err := db.CompleteCloudDownloadAndPutNode(ctx, tOldDone.ID, c1.Attempts, u1.ID, "/p1.bin", "cs-p1", 10, false, 7, 1000)
	if err != nil {
		t.Fatal(err)
	}

	// 旧 canceled (finished_at=1500) -> 应清理
	tOldCancel, _ := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{ID: "cdl_p2", UserID: u1.ID, SourceURL: "https://example.com/2", TargetParentPath: "/", CreatedAt: 101}, 10, 50)
	_, _ = db.CancelCloudDownloadTask(ctx, tOldCancel.ID, 1500)

	// 边界/新 failed (finished_at=2000，不满足 < 2000) -> 保留
	tBoundaryFail, _ := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{ID: "cdl_p3", UserID: u1.ID, SourceURL: "https://example.com/3", TargetParentPath: "/", CreatedAt: 102}, 10, 50)
	c3, _ := db.ClaimNextCloudDownloadTask(ctx, 10)
	_ = db.FailCloudDownloadTask(ctx, tBoundaryFail.ID, c3.Attempts, "e", "m", 2000)

	// 新 done (finished_at=2500) -> 保留
	tNewDone, _ := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{ID: "cdl_p4", UserID: u1.ID, SourceURL: "https://example.com/4", TargetParentPath: "/", CreatedAt: 103}, 10, 50)
	c4, _ := db.ClaimNextCloudDownloadTask(ctx, 10)
	_ = db.MarkCloudDownloadSaving(ctx, tNewDone.ID, c4.Attempts, "p2.bin", "application/octet-stream", 10, 2499)
	_, err = db.CompleteCloudDownloadAndPutNode(ctx, tNewDone.ID, c4.Attempts, u1.ID, "/p2.bin", "cs-p2", 10, false, 7, 2500)
	if err != nil {
		t.Fatal(err)
	}

	// 活跃任务 (finished_at=0) -> 保留
	tActive, _ := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{ID: "cdl_p5", UserID: u1.ID, SourceURL: "https://example.com/5", TargetParentPath: "/", CreatedAt: 104}, 10, 50)

	purged, err := db.PurgeFinishedCloudDownloadTasks(ctx, 2000)
	if err != nil || purged != 2 {
		t.Fatalf("PurgeFinished purged=%d err=%v", purged, err)
	}

	for _, goneID := range []string{tOldDone.ID, tOldCancel.ID} {
		if _, err := db.GetCloudDownloadTaskByID(ctx, goneID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected %s purged, got err=%v", goneID, err)
		}
	}
	for _, keptID := range []string{tBoundaryFail.ID, tNewDone.ID, tActive.ID} {
		if _, err := db.GetCloudDownloadTaskByID(ctx, keptID); err != nil {
			t.Fatalf("expected %s kept, got err=%v", keptID, err)
		}
	}
}

// 14. ListCloudDownloadTasksByUser 工作区过滤与分页/total
func TestCloudDownloadListWorkspaceRootFilter(t *testing.T) {
	ctx := context.Background()
	db, _, u1, _, _ := setupCloudDownloadTestEnv(t)

	specs := []struct {
		id     string
		parent string
		ts     int64
	}{
		{"cdl_ws_root", "/ws", 1001},
		{"cdl_ws_a", "/ws/a", 1002},
		{"cdl_ws_ab", "/ws/a/b", 1003},
		{"cdl_ws2", "/ws2", 1004},
		{"cdl_wsx", "/wsx", 1005},
		{"cdl_other", "/other", 1006},
		{"cdl_root", "/", 1007},
	}
	for _, sp := range specs {
		if _, err := db.CreateCloudDownloadTask(ctx, CloudDownloadTask{
			ID:               sp.id,
			UserID:           u1.ID,
			SourceURL:        "https://example.com/" + sp.id,
			TargetParentPath: sp.parent,
			CreatedAt:        sp.ts,
			UpdatedAt:        sp.ts,
		}, 20, 50); err != nil {
			t.Fatalf("create %s: %v", sp.id, err)
		}
	}

	// "" 和 "/" 不过滤，返回全部 7 条
	for _, ws := range []string{"", "/"} {
		items, total, err := db.ListCloudDownloadTasksByUser(ctx, u1.ID, "all", ws, 50, 0)
		if err != nil || total != 7 || len(items) != 7 {
			t.Fatalf("workspace=%q: total=%d len=%d err=%v", ws, total, len(items), err)
		}
	}

	// "/ws" 仅包含 /ws、/ws/a、/ws/a/b，排除 /ws2、/wsx、/other、/
	wsItems, wsTotal, err := db.ListCloudDownloadTasksByUser(ctx, u1.ID, "all", "/ws", 50, 0)
	if err != nil || wsTotal != 3 || len(wsItems) != 3 {
		t.Fatalf("workspace=/ws: total=%d len=%d items=%+v err=%v", wsTotal, len(wsItems), wsItems, err)
	}
	wantIDs := []string{"cdl_ws_ab", "cdl_ws_a", "cdl_ws_root"}
	for i, want := range wantIDs {
		if wsItems[i].ID != want {
			t.Fatalf("wsItems[%d] want %s got %s", i, want, wsItems[i].ID)
		}
	}

	// 分页 + total 一致性
	p1, p1Total, err := db.ListCloudDownloadTasksByUser(ctx, u1.ID, "all", "/ws", 2, 0)
	if err != nil || p1Total != 3 || len(p1) != 2 || p1[0].ID != "cdl_ws_ab" || p1[1].ID != "cdl_ws_a" {
		t.Fatalf("ws page1: total=%d items=%+v err=%v", p1Total, p1, err)
	}
	p2, p2Total, err := db.ListCloudDownloadTasksByUser(ctx, u1.ID, "all", "/ws", 2, 2)
	if err != nil || p2Total != 3 || len(p2) != 1 || p2[0].ID != "cdl_ws_root" {
		t.Fatalf("ws page2: total=%d items=%+v err=%v", p2Total, p2, err)
	}

	// 与状态过滤叠加：将 cdl_ws_a 取消，验证 active=2、finished=1
	if _, err := db.CancelCloudDownloadTask(ctx, "cdl_ws_a", 2000); err != nil {
		t.Fatal(err)
	}
	actItems, actTotal, err := db.ListCloudDownloadTasksByUser(ctx, u1.ID, "active", "/ws", 50, 0)
	if err != nil || actTotal != 2 || len(actItems) != 2 || actItems[0].ID != "cdl_ws_ab" || actItems[1].ID != "cdl_ws_root" {
		t.Fatalf("ws active: total=%d items=%+v err=%v", actTotal, actItems, err)
	}
	finItems, finTotal, err := db.ListCloudDownloadTasksByUser(ctx, u1.ID, "finished", "/ws", 50, 0)
	if err != nil || finTotal != 1 || len(finItems) != 1 || finItems[0].ID != "cdl_ws_a" {
		t.Fatalf("ws finished: total=%d items=%+v err=%v", finTotal, finItems, err)
	}
}
