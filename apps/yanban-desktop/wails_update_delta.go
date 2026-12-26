package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

const deltaBlock = 4096

type deltaRun struct {
	at, size int
	copy     bool
}

// Publisher-side prototype. Return a delta only if smaller than the target.
func makeUpdateDelta(old, next []byte) ([]byte, error) {
	if len(old) == 0 || len(next) == 0 || int64(len(old)) > updateMaxBytes || int64(len(next)) > updateMaxBytes {
		return nil, errors.New("delta input out of range")
	}
	blocks := map[[32]byte]int{}
	for i := 0; i+deltaBlock <= len(old); i += deltaBlock {
		k := sha256.Sum256(old[i : i+deltaBlock])
		if _, ok := blocks[k]; !ok {
			blocks[k] = i
		}
	}
	var out bytes.Buffer
	out.WriteString("YBD1")
	for i := 0; i < len(next); {
		n := min(deltaBlock, len(next)-i)
		match := func(at, size int) (int, bool) {
			if size != deltaBlock {
				return 0, false
			}
			k := sha256.Sum256(next[at : at+size])
			off, ok := blocks[k]
			return off, ok && bytes.Equal(old[off:off+size], next[at:at+size])
		}
		where, copyBlock := match(i, n)
		run := deltaRun{where, n, copyBlock}
		for j := i + n; j < len(next); {
			m := min(deltaBlock, len(next)-j)
			o, isCopy := match(j, m)
			if isCopy != run.copy || (isCopy && o != run.at+run.size) {
				break
			}
			run.size += m
			j += m
		}
		if run.copy {
			out.WriteByte(1)
			_ = binary.Write(&out, binary.BigEndian, uint64(run.at))
			_ = binary.Write(&out, binary.BigEndian, uint32(run.size))
		} else {
			out.WriteByte(2)
			_ = binary.Write(&out, binary.BigEndian, uint32(run.size))
			out.Write(next[i : i+run.size])
		}
		if out.Len() >= len(next)-1 {
			return nil, errors.New("delta would not reduce download size")
		}
		i += run.size
	}
	out.WriteByte(0)
	return out.Bytes(), nil
}
func applyUpdateDelta(old io.ReaderAt, oldSize int64, delta io.Reader, out io.Writer, want int64) error {
	var magic [4]byte
	if _, e := io.ReadFull(delta, magic[:]); e != nil || string(magic[:]) != "YBD1" || want <= 0 || want > updateMaxBytes {
		return errors.New("invalid delta header")
	}
	written := int64(0)
	for {
		var tag [1]byte
		if _, e := io.ReadFull(delta, tag[:]); e != nil {
			return errors.New("incomplete delta")
		}
		if tag[0] == 0 {
			if written != want {
				return errors.New("wrong delta output size")
			}
			if _, e := io.ReadFull(delta, tag[:]); e != io.EOF {
				return errors.New("extra delta data")
			}
			return nil
		}
		var pos uint64
		if tag[0] == 1 {
			if binary.Read(delta, binary.BigEndian, &pos) != nil {
				return errors.New("invalid copy position")
			}
		}
		if tag[0] != 1 && tag[0] != 2 {
			return errors.New("unknown delta instruction")
		}
		var length uint32
		if binary.Read(delta, binary.BigEndian, &length) != nil || length == 0 || int64(length) > want-written {
			return errors.New("invalid delta length")
		}
		count := int64(length)
		var reader io.Reader = delta
		if tag[0] == 1 {
			if oldSize < count || pos > uint64(oldSize-count) {
				return errors.New("delta copy outside existing file")
			}
			reader = io.NewSectionReader(old, int64(pos), count)
		}
		if _, e := io.CopyN(out, reader, count); e != nil {
			return errors.New("incomplete delta output")
		}
		written += count
	}
}

// Never modifies the original application, even when verification fails.
func (s *updateStaging) patched(choice updateChoice, basePath string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if choice.Kind != "delta" || !validUpdateHash(choice.Base) || !validUpdateHash(choice.Fetch.SHA256) || !validUpdateHash(choice.Target.SHA256) || !filepath.IsAbs(s.dir) {
		return "", errors.New("invalid delta choice")
	}
	patchPath := filepath.Join(s.dir, choice.Fetch.SHA256+".verified")
	if _, e := plainStagedFile(patchPath); e != nil {
		return "", e
	}
	if _, e := plainStagedFile(basePath); e != nil {
		return "", e
	}
	patch, e := os.Open(patchPath)
	if e != nil {
		return "", e
	}
	defer patch.Close()
	if e = checkUpdateBlob(choice.Fetch, patch); e != nil {
		return "", e
	}
	if _, e = patch.Seek(0, io.SeekStart); e != nil {
		return "", e
	}
	old, e := os.Open(basePath)
	if e != nil {
		return "", e
	}
	defer old.Close()
	h := sha256.New()
	n, e := io.Copy(h, io.LimitReader(old, updateMaxBytes+1))
	if e != nil || n <= 0 || n > updateMaxBytes || hex.EncodeToString(h.Sum(nil)) != choice.Base {
		return "", errors.New("installed base did not match signed delta")
	}
	target := filepath.Join(s.dir, choice.Target.SHA256+".verified")
	if e = verifyStagedFile(choice.Target, target); e == nil {
		return target, nil
	} else if !errors.Is(e, os.ErrNotExist) {
		return "", e
	}
	f, e := os.CreateTemp(s.dir, ".delta-*")
	if e != nil {
		return "", e
	}
	defer os.Remove(f.Name())
	if e = applyUpdateDelta(old, n, patch, f, choice.Target.Bytes); e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return "", e
	}
	if e = verifyStagedFile(choice.Target, f.Name()); e != nil {
		return "", e
	}
	if e = os.Rename(f.Name(), target); e != nil {
		return "", e
	}
	return target, nil
}
