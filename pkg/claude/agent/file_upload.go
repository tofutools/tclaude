package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
)

// FileUpload is a multipart request that reads its files while it is sent, so that they are
// never whole in memory. It can be opened again, for a retry.
type FileUpload struct {
	ContentType string
	Size        int64
	parts       []uploadPart
}

// uploadPart is what goes before a file, and the file, "" for none.
type uploadPart struct {
	head []byte
	path string
	size int64
}

// errUploadTooLarge: the files are more than the limit together.
var errUploadTooLarge = errors.New("the files are too large")

// newFileUpload prepares an upload of files behind a first part, the field of that name.
func newFileUpload(field string, first []byte, files []string, limit int64) (*FileUpload, error) {
	u, buf := &FileUpload{}, &bytes.Buffer{}
	w := multipart.NewWriter(buf)
	u.ContentType = w.FormDataContentType()
	if err := w.WriteField(field, string(first)); err != nil {
		return nil, err
	}
	total, seen := int64(0), map[string]int{}
	add := func(path string, size int64) {
		u.parts = append(u.parts, uploadPart{head: bytes.Clone(buf.Bytes()), path: path, size: size})
		u.Size += int64(buf.Len()) + size
		buf.Reset()
	}
	for _, path := range files {
		// Opened, and not only looked at: a file that cannot be read is told before anything is sent.
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		info, err := f.Stat()
		_ = f.Close()
		if err != nil {
			return nil, err
		} else if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s: not a regular file", path)
		}
		if total += info.Size(); total > limit {
			return nil, errUploadTooLarge
		}
		name := uniqueZipName(safeZipComponent(filepath.Base(filepath.Clean(path))), seen)
		header := textproto.MIMEHeader{}
		header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "files", "filename": name}))
		header.Set("Content-Type", contentTypeForName(name))
		if _, err := w.CreatePart(header); err != nil {
			return nil, err
		}
		add(path, info.Size())
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	add("", 0)
	return u, nil
}

// Open reads the request from its start.
func (u *FileUpload) Open() (io.ReadCloser, error) { return &uploadReader{parts: u.parts}, nil }

type uploadReader struct {
	parts []uploadPart
	head  int // of the first part's head, how much is read
	file  *os.File
	left  int64
}

func (r *uploadReader) Read(p []byte) (int, error) {
	for len(r.parts) > 0 {
		part := r.parts[0]
		if r.head < len(part.head) {
			n := copy(p, part.head[r.head:])
			r.head += n
			return n, nil
		}
		if part.path != "" && r.file == nil {
			f, err := os.Open(part.path)
			if err != nil {
				return 0, err
			}
			r.file, r.left = f, part.size
		}
		if r.left > 0 {
			n, err := r.file.Read(p[:min(int64(len(p)), r.left)])
			r.left -= int64(n)
			if errors.Is(err, io.EOF) {
				if err = nil; r.left > 0 {
					err = fmt.Errorf("%s became shorter while it was sent", part.path)
				}
			}
			if n > 0 || err != nil {
				return n, err
			}
			continue
		}
		_ = r.Close()
		r.parts, r.head = r.parts[1:], 0
	}
	return 0, io.EOF
}

func (r *uploadReader) Close() error {
	if r.file == nil {
		return nil
	}
	err := r.file.Close()
	r.file = nil
	return err
}

// DaemonPostUpload sends an upload and decodes the JSON answer into out, unless nil.
func DaemonPostUpload(path string, u *FileUpload, out any, opts agentwire.DaemonOpts) error {
	return DaemonPostUploadImpl(path, u, out, opts)
}

// DaemonPostUploadImpl is the seam for DaemonPostUpload, as DaemonPostRawWithOptionsImpl is.
var DaemonPostUploadImpl = daemonPostUpload

func daemonPostUpload(path string, u *FileUpload, out any, opts agentwire.DaemonOpts) error {
	req, err := http.NewRequest(http.MethodPost, "http://_"+path, nil)
	if err != nil {
		return err
	}
	if req.Body, err = u.Open(); err != nil {
		return err
	}
	req.GetBody, req.ContentLength = u.Open, u.Size
	raw, _, err := sendRawPost(req, u.ContentType, nil, opts)
	if err != nil {
		return err
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}
