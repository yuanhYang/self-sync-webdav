package dav

import (
	"context"
	"io"
	"io/fs"
	"os"
	"strings"

	"golang.org/x/net/webdav"

	"self-sync-webdav/backend/internal/storage"
)

// accountFS presents a DAV home containing just the Zotero collection.
type accountFS struct {
	owner string
	store *storage.Store
}

func (a accountFS) Mkdir(ctx context.Context, name string, _ os.FileMode) error {
	if strings.TrimSuffix(name, "/") != "/zotero" {
		return fs.ErrPermission
	}
	return a.store.MakeCollection(ctx, a.owner)
}

func (a accountFS) OpenFile(_ context.Context, name string, flags int, _ os.FileMode) (webdav.File, error) {
	if flags != os.O_RDONLY {
		return nil, fs.ErrPermission
	}
	switch strings.TrimSuffix(name, "/") {
	case "":
		file, info, err := a.store.OpenDAVHome(a.owner)
		if err != nil {
			return nil, err
		}
		return &homeDirectory{File: file, child: info}, nil
	case "/zotero":
		return a.store.OpenCollection(a.owner)
	default:
		file, ok := strings.CutPrefix(name, "/zotero/")
		if !ok || !storage.ValidName(file) {
			return nil, fs.ErrNotExist
		}
		return a.store.OpenAttachment(a.owner, file)
	}
}

func (a accountFS) RemoveAll(ctx context.Context, name string) error {
	file, ok := strings.CutPrefix(name, "/zotero/")
	if !ok || !storage.ValidName(file) {
		return fs.ErrPermission
	}
	return a.store.Delete(ctx, a.owner, file)
}

func (a accountFS) Rename(context.Context, string, string) error { return fs.ErrPermission }

func (a accountFS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	file, err := a.OpenFile(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.Stat()
}

type homeDirectory struct {
	*os.File
	child fs.FileInfo
}

func (h *homeDirectory) Readdir(count int) ([]os.FileInfo, error) {
	if h.child != nil {
		child := h.child
		h.child = nil
		return []os.FileInfo{child}, nil
	}
	if count > 0 {
		return nil, io.EOF
	}
	return nil, nil
}
