// Package files is per-project object storage on an S3-compatible server
// (RustFS in dev; docs/architecture/files.md). Every key lives under
// projects/{project_id}/; a folder is a zero-byte marker "<path>/".
package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// ErrNotFound: no such file or folder.
var ErrNotFound = errors.New("not found")

// CleanPath validates a client-supplied relative path (trust boundary: the
// result is joined under the project's prefix, so it must not escape it).
// A trailing "/" is dropped; nothing else is rewritten.
func CleanPath(p string) (string, error) {
	p = strings.TrimSuffix(p, "/")
	if len(p) == 0 || len(p) > 512 {
		return "", errors.New("path must be 1-512 bytes")
	}
	if !utf8.ValidString(p) {
		return "", errors.New("path must be UTF-8")
	}
	for _, seg := range strings.Split(p, "/") {
		switch {
		case seg == "" || seg == "." || seg == "..":
			return "", errors.New("path segments can't be empty, . or ..")
		case len(seg) > 255:
			return "", errors.New("each path segment must be at most 255 bytes")
		case strings.ContainsFunc(seg, func(r rune) bool { return r == '\\' || unicode.IsControl(r) }):
			return "", errors.New("path can't contain backslashes or control characters")
		}
	}
	return p, nil
}

type Entry struct {
	Name     string     `json:"name"`
	Path     string     `json:"path"`
	Size     int64      `json:"size,omitempty"`
	Modified *time.Time `json:"modified,omitempty"`
}

type Store struct {
	c      *minio.Client
	bucket string
}

// New connects to endpoint (e.g. http://rustfs:9000) and creates the bucket
// if it is missing.
func New(ctx context.Context, endpoint, access, secret, bucket string) (*Store, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("S3_ENDPOINT must be http(s)://host[:port], got %q", endpoint)
	}
	c, err := minio.New(u.Host, &minio.Options{
		Creds:        credentials.NewStaticV4(access, secret, ""),
		Secure:       u.Scheme == "https",
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		return nil, err
	}
	ok, err := c.BucketExists(ctx, bucket)
	if err == nil && !ok {
		err = c.MakeBucket(ctx, bucket, minio.MakeBucketOptions{})
	}
	if err != nil {
		return nil, fmt.Errorf("bucket %s: %w", bucket, err)
	}
	return &Store{c: c, bucket: bucket}, nil
}

func base(project string) string { return "projects/" + project + "/" }

// List returns the folders and files directly inside dir ("" = top level),
// each sorted by name (S3 lists keys in order).
func (s *Store) List(ctx context.Context, project, dir string) (folders, files []Entry, err error) {
	root := base(project)
	prefix := root
	if dir != "" {
		prefix += dir + "/"
	}
	folders, files = []Entry{}, []Entry{}
	for o := range s.c.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: prefix}) {
		if o.Err != nil {
			return nil, nil, o.Err
		}
		if o.Key == prefix { // this folder's own marker
			continue
		}
		rel := strings.TrimPrefix(o.Key, root)
		if strings.HasSuffix(o.Key, "/") {
			rel = strings.TrimSuffix(rel, "/")
			folders = append(folders, Entry{Name: rel[strings.LastIndex(rel, "/")+1:], Path: rel})
			continue
		}
		m := o.LastModified
		files = append(files, Entry{Name: rel[strings.LastIndex(rel, "/")+1:], Path: rel, Size: o.Size, Modified: &m})
	}
	return folders, files, nil
}

// exists reports whether the exact key is stored.
func (s *Store) exists(ctx context.Context, key string) (bool, error) {
	_, err := s.c.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	if minio.ToErrorResponse(err).Code == "NoSuchKey" {
		return false, nil
	}
	return err == nil, err
}

// FileExists reports whether a file is stored at path.
func (s *Store) FileExists(ctx context.Context, project, path string) (bool, error) {
	return s.exists(ctx, base(project)+path)
}

// MakeFolder writes the folder marker; false when it already existed.
func (s *Store) MakeFolder(ctx context.Context, project, path string) (bool, error) {
	key := base(project) + path + "/"
	if ok, err := s.exists(ctx, key); ok || err != nil {
		return false, err
	}
	_, err := s.c.PutObject(ctx, s.bucket, key, strings.NewReader(""), 0, minio.PutObjectOptions{})
	return err == nil, err
}

// Put stores a file. size -1 = unknown (streamed in 16 MiB parts: without a
// part size, minio-go would buffer parts sized for a 5 TiB object).
func (s *Store) Put(ctx context.Context, project, path string, r io.Reader, size int64, contentType string) error {
	_, err := s.c.PutObject(ctx, s.bucket, base(project)+path, r, size, minio.PutObjectOptions{ContentType: contentType, PartSize: 16 << 20})
	return err
}

// Open returns the file's content (seekable, for Range requests), its size
// and when it last changed.
func (s *Store) Open(ctx context.Context, project, path string) (*minio.Object, int64, time.Time, error) {
	key := base(project) + path
	info, err := s.c.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	if minio.ToErrorResponse(err).Code == "NoSuchKey" {
		return nil, 0, time.Time{}, ErrNotFound
	}
	if err != nil {
		return nil, 0, time.Time{}, err
	}
	o, err := s.c.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	return o, info.Size, info.LastModified, err
}

// Stat returns a file's size, or ErrNotFound.
func (s *Store) Stat(ctx context.Context, project, path string) (int64, error) {
	info, err := s.c.StatObject(ctx, s.bucket, base(project)+path, minio.StatObjectOptions{})
	if minio.ToErrorResponse(err).Code == "NoSuchKey" {
		return 0, ErrNotFound
	}
	return info.Size, err
}

// ErrNotEmpty: a folder still holds files or folders.
var ErrNotEmpty = errors.New("folder is not empty")

// Delete removes the file at path, or the folder at path when it is empty.
// It returns the deleted file's size (0 for a folder).
func (s *Store) Delete(ctx context.Context, project, path string) (int64, error) {
	key := base(project) + path
	info, err := s.c.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	switch {
	case err == nil:
		return info.Size, s.c.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{})
	case minio.ToErrorResponse(err).Code != "NoSuchKey":
		return 0, err
	}
	// Not a file: a folder, which may exist only through its contents.
	found := false
	lctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for o := range s.c.ListObjects(lctx, s.bucket, minio.ListObjectsOptions{Prefix: key + "/", Recursive: true}) {
		if o.Err != nil {
			return 0, o.Err
		}
		if o.Key != key+"/" {
			return 0, ErrNotEmpty
		}
		found = true
	}
	if !found {
		return 0, ErrNotFound
	}
	return 0, s.c.RemoveObject(ctx, s.bucket, key+"/", minio.RemoveObjectOptions{})
}

// MaxTree caps the keys one move or recursive delete touches, so a request
// stays bounded.
// ponytail: one request, sequential copies; a background job if folders grow
// past this.
const MaxTree = 10000

var (
	ErrTooMany = fmt.Errorf("more than %d files", MaxTree)
	ErrExists  = errors.New("target exists")
	ErrInto    = errors.New("a folder can't move into itself")
	ErrTooLong = errors.New("the new path would be longer than 512 bytes")
)

// Tree returns what sits at path: the file itself (rels = [""]), else every
// key under the folder as suffixes after path ("/x", "/sub/", "/" for the
// folder's own marker). files counts the non-marker keys. A file wins over a
// folder of the same name, as in Delete.
func (s *Store) Tree(ctx context.Context, project, path string) (rels []string, files int, err error) {
	key := base(project) + path
	if ok, err := s.exists(ctx, key); err != nil || ok {
		return []string{""}, 1, err
	}
	lctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for o := range s.c.ListObjects(lctx, s.bucket, minio.ListObjectsOptions{Prefix: key + "/", Recursive: true}) {
		if o.Err != nil {
			return nil, 0, o.Err
		}
		if len(rels) == MaxTree {
			return nil, 0, ErrTooMany
		}
		rel := strings.TrimPrefix(o.Key, key)
		rels = append(rels, rel)
		if !strings.HasSuffix(rel, "/") {
			files++
		}
	}
	if len(rels) == 0 {
		return nil, 0, ErrNotFound
	}
	return rels, files, nil
}

// taken reports whether anything is stored at path or under it.
func (s *Store) taken(ctx context.Context, project, path string) (bool, error) {
	_, _, err := s.Tree(ctx, project, path)
	switch {
	case errors.Is(err, ErrNotFound):
		return false, nil
	case errors.Is(err, ErrTooMany):
		return true, nil
	}
	return err == nil, err
}

// Move copies the file or folder at from to to (server-side), runs commit,
// and only then removes the sources: a failed commit removes the copies, a
// failed cleanup leaves duplicates (logged by the caller), never a loss
// (files.md ADR-F1). It returns how many files moved.
// ponytail: check-then-copy, so a concurrent upload to `to` can be
// overwritten; conditional copies if that ever matters.
func (s *Store) Move(ctx context.Context, project, from, to string, commit func(files int) error) (int, error) {
	if to == from || strings.HasPrefix(to, from+"/") {
		return 0, ErrInto
	}
	rels, n, err := s.Tree(ctx, project, from)
	if err != nil {
		return 0, err
	}
	for _, rel := range rels {
		if len(to)+len(strings.TrimSuffix(rel, "/")) > 512 {
			return 0, ErrTooLong
		}
	}
	if taken, err := s.taken(ctx, project, to); err != nil || taken {
		if err == nil {
			err = ErrExists
		}
		return 0, err
	}
	src, dst := base(project)+from, base(project)+to
	var copied []string
	undo := func() {
		if rerr := s.remove(context.WithoutCancel(ctx), copied); rerr != nil {
			slog.Error("move: copies not removed", "project", project, "to", to, "err", rerr)
		}
	}
	for _, rel := range rels {
		_, err := s.c.CopyObject(ctx,
			minio.CopyDestOptions{Bucket: s.bucket, Object: dst + rel},
			minio.CopySrcOptions{Bucket: s.bucket, Object: src + rel})
		if err != nil {
			undo()
			return 0, err
		}
		copied = append(copied, dst+rel)
	}
	if err := commit(n); err != nil {
		undo()
		return 0, err
	}
	old := make([]string, len(rels))
	for i, rel := range rels {
		old[i] = src + rel
	}
	if err := s.remove(context.WithoutCancel(ctx), old); err != nil {
		slog.Error("move: sources left as duplicates", "project", project, "from", from, "err", err)
	}
	return n, nil
}

// DeleteTree removes the file or folder at path with everything under it and
// returns how many files went.
func (s *Store) DeleteTree(ctx context.Context, project, path string) (int, error) {
	rels, n, err := s.Tree(ctx, project, path)
	if err != nil {
		return 0, err
	}
	keys := make([]string, len(rels))
	for i, rel := range rels {
		keys[i] = base(project) + path + rel
	}
	return n, s.remove(ctx, keys)
}

func (s *Store) remove(ctx context.Context, keys []string) error {
	objs := make(chan minio.ObjectInfo, len(keys))
	for _, k := range keys {
		objs <- minio.ObjectInfo{Key: k}
	}
	close(objs)
	var errs []error
	for e := range s.c.RemoveObjects(ctx, s.bucket, objs, minio.RemoveObjectsOptions{}) {
		errs = append(errs, e.Err)
	}
	return errors.Join(errs...)
}

// RemoveProject deletes everything the project stored.
func (s *Store) RemoveProject(ctx context.Context, project string) error {
	objs := s.c.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: base(project), Recursive: true})
	var errs []error
	for e := range s.c.RemoveObjects(ctx, s.bucket, objs, minio.RemoveObjectsOptions{}) {
		errs = append(errs, e.Err)
	}
	return errors.Join(errs...)
}
