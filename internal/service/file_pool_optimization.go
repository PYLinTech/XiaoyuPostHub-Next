package service

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
)

const emptyFolderBatchSize = 100
const migrationPageSize = 50

type PendingObjectMigration struct {
	Checksum    string `json:"checksum"`
	ObjectKey   string `json:"objectKey"`
	StorageName string `json:"storageName"`
	SizeWire    int64  `json:"sizeWire"`
}

func (s *Service) ListPendingObjectMigrations(ctx context.Context, after string) ([]PendingObjectMigration, string, error) {
	files, err := s.DB.ListDatedObjects(ctx, after, migrationPageSize+1)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(files) > migrationPageSize {
		files = files[:migrationPageSize]
		next = files[len(files)-1].Checksum
	}
	names := make(map[string]string)
	for _, cfg := range s.Storage.List() {
		names[cfg.ID] = cfg.Name
	}
	items := make([]PendingObjectMigration, 0, len(files))
	for _, file := range files {
		name := names[file.StorageID]
		if name == "" {
			name = file.StorageID
		}
		items = append(items, PendingObjectMigration{
			Checksum: file.Checksum, ObjectKey: file.ObjectKey, StorageName: name, SizeWire: file.SizeWire,
		})
	}
	return items, next, nil
}

type EmptyFolderTarget struct {
	StorageID string `json:"storageId"`
	Path      string `json:"path"`
}

type PendingEmptyFolder struct {
	EmptyFolderTarget
	StorageName string `json:"storageName"`
}

type EmptyFolderPlan struct {
	Items  []PendingEmptyFolder `json:"items"`
	More   bool                 `json:"more"`
	Errors []string             `json:"errors"`
}

func (s *Service) ListEmptyFolders(ctx context.Context) EmptyFolderPlan {
	plan := EmptyFolderPlan{Items: []PendingEmptyFolder{}}
	for _, cfg := range s.Storage.List() {
		if cfg.Status == storage.StatusDisabled {
			continue
		}
		managed, err := s.Storage.Get(cfg.ID)
		if err != nil {
			plan.Errors = append(plan.Errors, fmt.Sprintf("%s：%v", cfg.Name, err))
			continue
		}
		cleaner, ok := managed.Store.(storage.EmptyFolderStore)
		if !ok {
			continue
		}
		remaining := emptyFolderBatchSize - len(plan.Items)
		folders, err := cleaner.ListEmptyFolders(ctx, remaining+1)
		if err != nil {
			plan.Errors = append(plan.Errors, fmt.Sprintf("%s：%v", cfg.Name, err))
			continue
		}
		if len(folders) > remaining {
			folders = folders[:remaining]
			plan.More = true
		}
		for _, folder := range folders {
			plan.Items = append(plan.Items, PendingEmptyFolder{
				EmptyFolderTarget: EmptyFolderTarget{StorageID: cfg.ID, Path: folder}, StorageName: cfg.Name,
			})
		}
		if plan.More {
			break
		}
	}
	return plan
}

type EmptyFolderCleanupResult struct {
	Removed int      `json:"removed"`
	Skipped int      `json:"skipped"`
	Errors  []string `json:"errors"`
}

func (s *Service) CleanEmptyFolders(ctx context.Context, admin Principal, items []EmptyFolderTarget) (EmptyFolderCleanupResult, error) {
	var result EmptyFolderCleanupResult
	if err := admin.requirePerm(perm.AdminFiles); err != nil {
		return result, err
	}
	if len(items) == 0 || len(items) > emptyFolderBatchSize {
		return result, fmt.Errorf("%w: 每批可清理 1 到 %d 个目录", ErrBadRequest, emptyFolderBatchSize)
	}

	// Parents may only become empty after their listed descendants are removed.
	slices.SortStableFunc(items, func(a, b EmptyFolderTarget) int {
		return strings.Count(b.Path, "/") - strings.Count(a.Path, "/")
	})
	seen := make(map[EmptyFolderTarget]bool, len(items))
	for _, item := range items {
		if seen[item] {
			continue
		}
		seen[item] = true
		if err := ctx.Err(); err != nil {
			result.Errors = append(result.Errors, "清理已中断，可重新扫描后继续")
			break
		}
		managed, err := s.Storage.Get(item.StorageID)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("%s：%v", item.Path, err))
			continue
		}
		cleaner, ok := managed.Store.(storage.EmptyFolderStore)
		if !ok {
			result.Errors = append(result.Errors, fmt.Sprintf("%s：存储池不支持清理空目录", managed.Config.Name))
			continue
		}
		removed, err := cleaner.RemoveEmptyFolder(ctx, item.Path)
		switch {
		case err != nil:
			result.Errors = append(result.Errors, fmt.Sprintf("%s / %s：%v", managed.Config.Name, item.Path, err))
		case removed:
			result.Removed++
		default:
			result.Skipped++
		}
	}
	return result, nil
}
