package gitstore

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// A proof that somebody can read a store: whoever asks makes a seed, and both
// sides calculate the same sum over the store with it. The seed says which
// places are read, so they're known only once it's there, and nothing about the
// store has to be told.
//
// The sum covers the ids of all objects: the packs' indexes, which list them, and
// the names of the single ones. So whoever knows most of a repository, but not
// one of its commits, can't calculate it. Besides these, it covers some places
// in every pack, one single object of each folder, and the list of the folders
// that this one borrows from.

const (
	rangeSize  = 4 << 10
	packRanges = 4
	// Of a pack it's a few places, so 64 MB for maxPacks. The indexes are read whole
	// up to maxIndex together, and of each further one it's more places. So a big
	// repository takes longer only by that.
	maxPacks       = 4096
	maxIndex       = 64 << 20
	indexRanges    = 2048 // while there are samples left, then fewIndexRanges
	samples        = 8192
	fewIndexRanges = 8
)

// Seed is a new one.
func Seed() ([]byte, error) {
	seed := make([]byte, 32)
	_, err := rand.Read(seed)
	return seed, err
}

// Answer is the sum over the objects in the folder path. When somebody works in
// there meanwhile, the next one is another.
func Answer(ctx context.Context, path string, seed []byte) ([]byte, error) {
	s := Store{Path: path}
	sum := hmac.New(sha256.New, seed)
	further, err := list(path)
	if err != nil {
		return nil, err
	}
	for _, other := range further {
		field(sum, other)
	}
	for _, name := range folders() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		field(sum, name)
		entries, err := s.entries(name)
		if err != nil {
			return nil, err
		}
		if name == "pack" {
			err = s.packs(ctx, sum, seed, entries)
		} else {
			err = s.single(sum, seed, name, entries)
		}
		if err != nil {
			return nil, err
		}
	}
	return sum.Sum(nil), nil
}

func (s Store) packs(ctx context.Context, sum hash.Hash, seed []byte, entries []fs.DirEntry) error {
	packs, index, left := 0, int64(maxIndex), samples
	for _, entry := range entries {
		name := entry.Name()
		isIndex := strings.HasSuffix(name, ".idx")
		if !isIndex && !strings.HasSuffix(name, ".pack") {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if packs++; packs > 2*maxPacks {
			return errors.New(s.Path + " has more than 4096 packs, which is too many to look through; git gc in that repository makes one of them")
		}
		err := s.read(filepath.Join("pack", name), func(file *os.File, size int64) error {
			field(sum, name)
			switch {
			case isIndex && size <= index:
				index -= size
				_, err := io.Copy(sum, io.LimitReader(file, size))
				return err
			case isIndex:
				count := max(min(indexRanges, left), fewIndexRanges)
				left -= count
				return ranges(sum, seed, name, file, size, count)
			}
			return ranges(sum, seed, name, file, size, packRanges)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// single adds the names of all objects in a folder, and a place in one of them.
func (s Store) single(sum hash.Hash, seed []byte, folder string, entries []fs.DirEntry) error {
	var chosen string
	var lowest uint64
	for _, entry := range entries {
		name := entry.Name()
		if len(name) != 38 && len(name) != 62 { // not an object: one being written
			continue
		}
		field(sum, name)
		if at := number(seed, folder+name, 0); chosen == "" || at < lowest {
			chosen, lowest = name, at
		}
	}
	if chosen == "" {
		return nil
	}
	return s.read(filepath.Join(folder, chosen), func(file *os.File, size int64) error {
		return ranges(sum, seed, folder+chosen, file, size, 1)
	})
}

func (s Store) read(name string, use func(file *os.File, size int64) error) error {
	path := filepath.Join(s.Path, name)
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return &LinkError{path}
	}
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s isn't a file", path)
	}
	return use(file, info.Size())
}

// ranges adds the file's size and count places in it, which the seed chooses.
func ranges(sum hash.Hash, seed []byte, name string, file io.ReaderAt, size int64, count int) error {
	_ = binary.Write(sum, binary.BigEndian, size)
	for i := range count {
		from := int64(0)
		if size > rangeSize {
			from = int64(number(seed, name, uint64(i)+1) % uint64(size-rangeSize+1))
		}
		if _, err := io.Copy(sum, io.NewSectionReader(file, from, rangeSize)); err != nil {
			return err
		}
		if size <= rangeSize {
			return nil // that was all of it
		}
	}
	return nil
}

// number is one that the seed gives to a name.
func number(seed []byte, name string, i uint64) uint64 {
	sum := hmac.New(sha256.New, seed)
	field(sum, name)
	_ = binary.Write(sum, binary.BigEndian, i)
	return binary.BigEndian.Uint64(sum.Sum(nil))
}

// field adds a text with its length, so that no two lists of them are alike.
func field(sum hash.Hash, text string) {
	_ = binary.Write(sum, binary.BigEndian, uint64(len(text)))
	_, _ = io.WriteString(sum, text)
}
