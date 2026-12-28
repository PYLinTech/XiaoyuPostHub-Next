package storage

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

type EmptyFolderStore interface {
	ListEmptyFolders(ctx context.Context, limit int) ([]string, error)
	RemoveEmptyFolder(ctx context.Context, folder string) (bool, error)
}

func validCleanupFolder(folder string) bool {
	if folder == "." || !fs.ValidPath(folder) || strings.Contains(folder, "\\") {
		return false
	}
	for index, segment := range strings.Split(folder, "/") {
		if strings.HasPrefix(segment, ".") || index == 0 && (segment == "_uploads" || segment == "_probe") {
			return false
		}
	}
	return true
}

func (s *LocalStore) ListEmptyFolders(ctx context.Context, limit int) ([]string, error) {
	root, err := os.OpenRoot(s.cfg.RootDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	var folders []string
	var scan func(string) (bool, error)
	scan = func(folder string) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		entries, err := fs.ReadDir(root.FS(), folder)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		empty := true
		for _, entry := range entries {
			if len(folders) == limit {
				return false, nil
			}
			child := path.Join(folder, entry.Name())
			if !entry.IsDir() || !validCleanupFolder(child) {
				empty = false
				continue
			}
			childEmpty, err := scan(child)
			if err != nil {
				return false, err
			}
			empty = empty && childEmpty
		}
		if empty && folder != "." && folder != "objects" && len(folders) < limit {
			folders = append(folders, folder)
		}
		return empty, nil
	}
	_, err = scan(".")
	return folders, err
}

func (s *LocalStore) RemoveEmptyFolder(ctx context.Context, folder string) (bool, error) {
	if !validCleanupFolder(folder) || folder == "objects" {
		return false, ErrInvalidObjectKey
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	root, err := os.Open(s.cfg.RootDir)
	if err != nil {
		return false, err
	}
	defer root.Close()

	segments := strings.Split(folder, "/")
	parent := int(root.Fd())
	defer func() {
		if parent != int(root.Fd()) {
			_ = unix.Close(parent)
		}
	}()
	// Open each ancestor as a directory without following symlinks.
	for _, segment := range segments[:len(segments)-1] {
		next, err := unix.Openat(parent, segment, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if parent != int(root.Fd()) {
			_ = unix.Close(parent)
		}
		parent = next
	}
	// AT_REMOVEDIR atomically rejects regular files and directories that gained children.
	err = unix.Unlinkat(parent, segments[len(segments)-1], unix.AT_REMOVEDIR)
	if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ENOTEMPTY) || errors.Is(err, unix.EEXIST) {
		return false, nil
	}
	return err == nil, err
}

type cosFolderEntry struct {
	Key  string `xml:"Key"`
	Size *int64 `xml:"Size"`
}

func (e cosFolderEntry) isMarker() bool {
	return e.Size != nil && *e.Size == 0 && strings.HasSuffix(e.Key, "/")
}

type cosFolderPage struct {
	Entries      []cosFolderEntry `xml:"Contents"`
	Truncated    bool             `xml:"IsTruncated"`
	NextMarker   string           `xml:"NextMarker"`
	EncodingType string           `xml:"EncodingType"`
}

func (s *COSStore) folderPage(ctx context.Context, prefix, marker string, limit int) (cosFolderPage, error) {
	params := url.Values{"prefix": {prefix}, "max-keys": {strconv.Itoa(limit)}, "encoding-type": {"url"}}
	if marker != "" {
		params.Set("marker", marker)
	}
	bucketPath := strings.TrimRight(s.serverBaseURL.Path, "/") + "/"
	res, err := s.doSigned(ctx, http.MethodGet, bucketPath, params, nil, 0, nil)
	if err != nil {
		return cosFolderPage{}, err
	}
	defer drainAndClose(res.Body)
	if res.StatusCode != http.StatusOK {
		return cosFolderPage{}, cosHTTPError("list_empty_folders", res)
	}
	var page cosFolderPage
	if err := xml.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&page); err != nil {
		return page, err
	}
	if page.EncodingType == "url" {
		for i := range page.Entries {
			page.Entries[i].Key, err = url.PathUnescape(page.Entries[i].Key)
			if err != nil {
				return page, err
			}
		}
		page.NextMarker, err = url.PathUnescape(page.NextMarker)
	}
	return page, err
}

func (s *COSStore) folderPrefix() string {
	if s.cfg.Prefix == "" {
		return ""
	}
	return s.cfg.Prefix + "/"
}

func (s *COSStore) ListEmptyFolders(ctx context.Context, limit int) ([]string, error) {
	type pendingFolder struct {
		key      string
		occupied bool
	}
	var stack []pendingFolder
	var folders []string
	prefix := s.folderPrefix()
	flush := func(nextKey string) {
		for len(stack) > 0 && !strings.HasPrefix(nextKey, stack[len(stack)-1].key) {
			last := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if last.occupied {
				if len(stack) > 0 {
					stack[len(stack)-1].occupied = true
				}
			} else if len(folders) < limit {
				folder := strings.TrimSuffix(strings.TrimPrefix(last.key, prefix), "/")
				if folder != "objects" {
					folders = append(folders, folder)
				}
			}
		}
	}

	marker := ""
	for len(folders) < limit {
		page, err := s.folderPage(ctx, prefix, marker, 1000)
		if err != nil {
			return nil, err
		}
		for _, entry := range page.Entries {
			if !strings.HasPrefix(entry.Key, prefix) || entry.Key == prefix {
				continue
			}
			flush(entry.Key)
			if len(folders) == limit {
				return folders, nil
			}
			folder := strings.TrimSuffix(strings.TrimPrefix(entry.Key, prefix), "/")
			if entry.isMarker() && validCleanupFolder(folder) {
				stack = append(stack, pendingFolder{key: entry.Key})
			} else if len(stack) > 0 {
				stack[len(stack)-1].occupied = true
			}
		}
		if !page.Truncated {
			flush("")
			return folders, nil
		}
		next := page.NextMarker
		if next == "" && len(page.Entries) > 0 {
			next = page.Entries[len(page.Entries)-1].Key
		}
		if next <= marker {
			return nil, fmt.Errorf("COS 对象列表未返回有效的下一页标记")
		}
		marker = next
	}
	return folders, nil
}

func (s *COSStore) RemoveEmptyFolder(ctx context.Context, folder string) (bool, error) {
	if !validCleanupFolder(folder) || folder == "objects" {
		return false, ErrInvalidObjectKey
	}
	key := s.folderPrefix() + folder + "/"
	page, err := s.folderPage(ctx, key, "", 2)
	if err != nil {
		return false, err
	}
	if page.Truncated || len(page.Entries) != 1 || page.Entries[0].Key != key || !page.Entries[0].isMarker() {
		return false, nil
	}
	// Delete only the exact directory marker. Objects below this prefix are untouched.
	uriPath := strings.TrimRight(s.serverBaseURL.Path, "/") + "/" + key
	res, err := s.doSigned(ctx, http.MethodDelete, uriPath, nil, nil, 0, nil)
	if err != nil {
		return false, err
	}
	defer drainAndClose(res.Body)
	if res.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return false, cosHTTPError("remove_empty_folder", res)
	}
	return true, nil
}
