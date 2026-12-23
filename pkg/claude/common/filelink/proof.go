package filelink

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

const (
	// MaxPaths is how many distinct files one message may link.
	MaxPaths = 10
	// MaxLinks is how many times in all one message may link them.
	MaxLinks = 20
	// NonceBytes is the size of the daemon's one-time challenge.
	NonceBytes = 32

	blockBytes = 64 << 10
	// A file up to wholeBytes is read whole, a larger one in sampleBlocks
	// blocks: the first, the last, and ones the nonce picks.
	wholeBytes   = 4 << 20
	sampleBlocks = wholeBytes / blockBytes
)

// ErrNotLinkable is a path that is no regular file with content. An empty file
// is refused because a proof of it reads nothing: files under /proc report
// size 0 whatever they hold.
var ErrNotLinkable = errors.New("not a regular file with content")

// Proof is a sender's answer for one path of its message.
type Proof struct {
	// Path is where the sender found the file, its symlinks resolved. The
	// daemon follows none itself: it can see directories the sender cannot, and
	// a path that leads through one to a file the sender watches would tell the
	// sender whether that directory is there.
	Path string `json:"path"`
	MAC  string `json:"mac"`
}

// Open opens path as the sender, for its proof.
func Open(path string) (*os.File, os.FileInfo, error) {
	// Never blocks on a pipe.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	return Check(f)
}

// Check returns an opened file and its state when it can be linked, and closes
// it otherwise.
func Check(f *os.File) (*os.File, os.FileInfo, error) {
	info, err := f.Stat()
	if err == nil && (!info.Mode().IsRegular() || info.Size() <= 0) {
		err = ErrNotLinkable
	}
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

// Answer proves the file at path, as a sender names it, by the nonce.
func Answer(nonce []byte, path string) (Proof, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return Proof{}, err
	}
	if !Clean(resolved) {
		return Proof{}, ErrNotLinkable
	}
	f, info, err := Open(resolved)
	if err != nil {
		return Proof{}, err
	}
	defer func() { _ = f.Close() }()
	mac, err := Prove(nonce, resolved, f, info.Size())
	return Proof{Path: resolved, MAC: mac}, err
}

// Prove is the answer to the challenge nonce for the file at path, whose
// content is f and whose size is size: an HMAC over the path, the size and the
// content (all of a small file, a sample of a large one).
//
// Both sides work out the sample from the nonce and the size each found for
// itself. So the daemon never sends an offset or a size, and its challenge says
// nothing about a file the sender cannot read.
func Prove(nonce []byte, path string, f io.ReaderAt, size int64) (string, error) {
	if len(nonce) != NonceBytes || size <= 0 {
		return "", ErrNotLinkable
	}
	mac := hmac.New(sha256.New, nonce)
	fmt.Fprintf(mac, "tclaude-file-link-v1\x00%d\x00%s\x00%d\x00", len(path), path, size)
	buf := make([]byte, blockBytes)
	for i := range blockCount(size) {
		offset := blockOffset(nonce, size, i)
		n := min(int64(blockBytes), size-offset)
		if read, err := f.ReadAt(buf[:n], offset); int64(read) != n {
			if err == nil || errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return "", err
		}
		_, _ = mac.Write(buf[:n])
	}
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func blockCount(size int64) int64 {
	return min((size+blockBytes-1)/blockBytes, sampleBlocks)
}

func blockOffset(nonce []byte, size, i int64) int64 {
	if size <= wholeBytes || i == 0 {
		return i * blockBytes
	}
	if i == sampleBlocks-1 {
		return size - blockBytes
	}
	var in [24]byte
	copy(in[:8], "offset\x00\x00")
	binary.BigEndian.PutUint64(in[8:], uint64(size))
	binary.BigEndian.PutUint64(in[16:], uint64(i))
	mac := hmac.New(sha256.New, nonce)
	_, _ = mac.Write(in[:])
	pick := binary.BigEndian.Uint64(mac.Sum(nil))
	return int64(pick % uint64(size-blockBytes+1))
}
