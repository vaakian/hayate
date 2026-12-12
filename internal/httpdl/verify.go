package httpdl

import (
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"os"
	"strings"
)

// ParseChecksum reads "sha256:hex", "md5:hex", … or a bare hex digest,
// whose length tells the algorithm.
func ParseChecksum(s string) (algo, sum string, err error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return "", "", nil
	}
	algo, sum, ok := strings.Cut(s, ":")
	if !ok {
		sum = s
		switch len(s) {
		case 32:
			algo = "md5"
		case 40:
			algo = "sha1"
		case 64:
			algo = "sha256"
		case 128:
			algo = "sha512"
		default:
			return "", "", fmt.Errorf("unknown checksum %q", s)
		}
	}
	if _, err := hex.DecodeString(sum); err != nil {
		return "", "", fmt.Errorf("checksum is not hex")
	}
	if newHash(algo) == nil {
		return "", "", fmt.Errorf("unknown algorithm %q", algo)
	}
	return algo, sum, nil
}

func newHash(algo string) hash.Hash {
	switch algo {
	case "md5":
		return md5.New()
	case "sha1":
		return sha1.New()
	case "sha256":
		return sha256.New()
	case "sha512":
		return sha512.New()
	}
	return nil
}

// verify hashes the file and compares it with the checksum.
func verify(path, checksum string) error {
	algo, want, err := ParseChecksum(checksum)
	if err != nil || algo == "" {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := newHash(algo)
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("%s checksum mismatch: got %s", algo, got)
	}
	return nil
}
