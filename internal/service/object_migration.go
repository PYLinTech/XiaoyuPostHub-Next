package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"log"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

type ObjectMigrationStatus struct {
	Running  bool   `json:"running"`
	Finished bool   `json:"finished"`
	Moved    int    `json:"moved"`
	Failed   int    `json:"failed"`
	Error    string `json:"error,omitempty"`
}

func (s *Service) ObjectMigrationStatus() ObjectMigrationStatus {
	s.objectMigrationMu.Lock()
	defer s.objectMigrationMu.Unlock()
	return s.objectMigration
}

func (s *Service) StartObjectMigration(admin Principal) (ObjectMigrationStatus, error) {
	if err := admin.requirePerm(perm.AdminFiles); err != nil {
		return ObjectMigrationStatus{}, err
	}
	s.objectMigrationMu.Lock()
	defer s.objectMigrationMu.Unlock()
	if s.objectMigration.Running {
		return s.objectMigration, nil
	}
	if err := s.objectMigrationContext.Err(); err != nil {
		return ObjectMigrationStatus{}, err
	}
	s.objectMigration = ObjectMigrationStatus{Running: true}
	s.objectMigrationWG.Go(func() {
		s.runObjectMigration(s.objectMigrationContext)
	})
	return s.objectMigration, nil
}

func (s *Service) WaitObjectMigration() {
	s.objectMigrationWG.Wait()
}

func (s *Service) runObjectMigration(ctx context.Context) {
	defer func() {
		s.objectMigrationMu.Lock()
		s.objectMigration.Running = false
		s.objectMigration.Finished = true
		s.objectMigrationMu.Unlock()
	}()
	after := ""
	for ctx.Err() == nil {
		files, err := s.DB.ListDatedObjects(ctx, after, 50)
		if err != nil {
			s.objectMigrationMu.Lock()
			s.objectMigration.Error = err.Error()
			s.objectMigrationMu.Unlock()
			return
		}
		if len(files) == 0 {
			return
		}
		for _, file := range files {
			if ctx.Err() != nil {
				return
			}
			after = file.Checksum
			err := s.migrateDatedObject(ctx, file)
			s.objectMigrationMu.Lock()
			if err != nil {
				s.objectMigration.Failed++
				s.objectMigration.Error = err.Error()
				log.Printf("旧对象迁移失败 %s: %v", file.Checksum, err)
			} else {
				s.objectMigration.Moved++
			}
			s.objectMigrationMu.Unlock()
		}
	}
}

type hashingObjectReader struct {
	io.Reader
	io.Closer
}

func (s *Service) migrateDatedObject(ctx context.Context, file store.File) error {
	managed, err := s.Storage.Get(file.StorageID)
	if err != nil {
		return err
	}
	if managed.Config.Status != storage.StatusActive {
		return fmt.Errorf("存储池 %s 当前不可写", managed.Config.Name)
	}
	release, err := managed.AcquireUpload(ctx)
	if err != nil {
		return err
	}
	defer release()

	candidate, err := s.newObjectKey(file.Checksum)
	if err != nil {
		return err
	}
	var sourceHash hash.Hash
	key, err := s.putNewObject(ctx, managed, candidate, file.SizeWire, func() (io.ReadCloser, error) {
		source, err := openWholeObject(ctx, managed.Store, file.ObjectKey, file.SizeWire)
		if err != nil {
			return nil, err
		}
		sourceHash = sha256.New()
		return hashingObjectReader{Reader: io.TeeReader(source, sourceHash), Closer: source}, nil
	})
	if err != nil {
		return err
	}
	switched := false
	defer func() {
		if !switched {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			if err := managed.Store.Delete(cleanup, key); err != nil && !errors.Is(err, storage.ErrNotFound) {
				log.Printf("清理未切换的迁移副本 %s 失败: %v", key, err)
			}
		}
	}()

	destination, err := openWholeObject(ctx, managed.Store, key, file.SizeWire)
	if err != nil {
		return err
	}
	destinationHash := sha256.New()
	n, err := io.Copy(destinationHash, destination)
	_ = destination.Close()
	if err != nil {
		return err
	}
	if n != file.SizeWire || !bytes.Equal(sourceHash.Sum(nil), destinationHash.Sum(nil)) {
		return errors.New("新旧对象的密文校验不一致")
	}

	// Already issued direct URLs still address the old key.
	deleteAfter := time.Now()
	if managed.Config.CanPresign() {
		deleteAfter = deleteAfter.Add(time.Duration(managed.Config.Object.PresignTTLSeconds)*time.Second + time.Minute)
	}
	if err := s.DB.SwitchDatedObject(ctx, file, key, deleteAfter); err != nil {
		// A failed commit response may leave the outcome uncertain. Preserve the
		// destination unless the database still points at a different object.
		if !errors.Is(err, store.ErrConflict) {
			inspect, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			current, lookupErr := s.DB.GetFile(inspect, file.Checksum)
			cancel()
			switched = lookupErr != nil || current.ObjectKey == key
		}
		return err
	}
	switched = true
	if !deleteAfter.After(time.Now()) {
		s.cleanRetiredObject(ctx, store.RetiredObject{StorageID: file.StorageID, ObjectKey: file.ObjectKey})
	}
	return nil
}

func (s *Service) cleanRetiredObject(ctx context.Context, object store.RetiredObject) {
	managed, err := s.Storage.Get(object.StorageID)
	if err == nil && managed.Config.Status == storage.StatusDisabled {
		err = storage.ErrStorageDisabled
	}
	if err == nil {
		err = managed.Store.Delete(ctx, object.ObjectKey)
	}
	if err == nil || errors.Is(err, storage.ErrNotFound) {
		err = s.DB.RemoveRetiredObject(ctx, object)
	} else {
		_ = s.DB.DeferRetiredObject(ctx, object, time.Now().Add(5*time.Minute))
	}
	if err != nil {
		log.Printf("清理已迁移旧对象 %s 失败: %v", object.ObjectKey, err)
	}
}
