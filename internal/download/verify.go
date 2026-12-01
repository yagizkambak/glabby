package download

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"strings"
)

// ErrChecksum means the SHA-256 of the body differs from the listed one.
var ErrChecksum = errors.New("checksum mismatch")

// sum hashes the bytes while they are written; a zero sum checks nothing.
type sum struct {
	want string
	h    hash.Hash
}

// newSum returns a sum for want, 64 hex characters in any case; "" skips the check.
func newSum(want string) sum {
	if want == "" {
		return sum{}
	}
	return sum{want: want, h: sha256.New()}
}

// tee returns a writer that writes to w and hashes what was written.
func (s sum) tee(w io.Writer) io.Writer {
	if s.h == nil {
		return w
	}
	return io.MultiWriter(w, s.h)
}

// check is ErrChecksum when the hashed bytes do not match.
func (s sum) check() error {
	if s.h == nil || strings.EqualFold(hex.EncodeToString(s.h.Sum(nil)), s.want) {
		return nil
	}
	return ErrChecksum
}
