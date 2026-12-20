package profile

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Package crypto constants. The envelope is described in PLAN.md §6.1.
const (
	ChunkSize      = 64 * 1024
	NoncePrefixLen = 7
	CipherAEAD     = "aes-256-gcm-stream"
	CipherNone     = "none"
	KDFRaw         = "raw"
	KDFPBKDF2      = "pbkdf2-sha256"
	PBKDF2Iters    = 600000
)

// Key is a 32-byte package key. Its bytes are never printed.
type Key struct {
	Bytes [32]byte
	Label string
}

func (k Key) String() string { return "key:" + k.Label }

func keyFromBytes(b []byte, label string) (Key, error) {
	if len(b) != 32 {
		return Key{}, fmt.Errorf("key must be 32 bytes, got %d", len(b))
	}
	var k Key
	copy(k.Bytes[:], b)
	sum := sha256.Sum256(b)
	k.Label = label + "-" + hex.EncodeToString(sum[:4])
	return k, nil
}

// LoadKeyFile reads a raw 32-byte key, or 32 bytes base64/hex encoded. On
// Unix-like systems a key file readable by group or others is refused.
func LoadKeyFile(path string) (Key, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Key{}, err
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return Key{}, fmt.Errorf("%s is readable by group or others (mode %o); chmod 600 it", path, info.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return Key{}, err
	}
	return ParseKey(b, strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
}

// ParseKey accepts raw 32 bytes, base64 or hex.
func ParseKey(b []byte, label string) (Key, error) {
	s := strings.TrimSpace(string(b))
	if len(b) == 32 && !isPrintable(b) {
		return keyFromBytes(b, label)
	}
	if raw, err := base64.StdEncoding.DecodeString(s); err == nil && len(raw) == 32 {
		return keyFromBytes(raw, label)
	}
	if raw, err := hex.DecodeString(s); err == nil && len(raw) == 32 {
		return keyFromBytes(raw, label)
	}
	return Key{}, errors.New("key is not 32 raw bytes, 32 bytes of base64, or 64 hex characters")
}

func isPrintable(b []byte) bool {
	for _, c := range b {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

// LoadKeyEnv reads a base64 key from an environment variable.
func LoadKeyEnv(name string) (Key, error) {
	v := os.Getenv(name)
	if v == "" {
		return Key{}, fmt.Errorf("environment variable %s is empty", name)
	}
	return ParseKey([]byte(v), name)
}

// PBKDF2 is PBKDF2-HMAC-SHA256 (stdlib crypto/pbkdf2 needs Go 1.24).
func PBKDF2(password, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha256.New, password)
	hashLen := prf.Size()
	n := (keyLen + hashLen - 1) / hashLen
	out := make([]byte, 0, n*hashLen)
	var buf [4]byte
	for block := 1; block <= n; block++ {
		prf.Reset()
		prf.Write(salt)
		binary.BigEndian.PutUint32(buf[:], uint32(block))
		prf.Write(buf[:])
		u := prf.Sum(nil)
		t := append([]byte(nil), u...)
		for i := 1; i < iter; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}

// PassphraseKey derives a key from a passphrase and the header's KDF params.
func PassphraseKey(passphrase, salt []byte, iter int) (Key, error) {
	if len(passphrase) == 0 {
		return Key{}, errors.New("empty passphrase")
	}
	if iter < 100000 {
		return Key{}, fmt.Errorf("PBKDF2 iterations too low: %d", iter)
	}
	return keyFromBytes(PBKDF2(passphrase, salt, iter, 32), "passphrase")
}

func newAEAD(k Key) (cipher.AEAD, error) {
	block, err := aes.NewCipher(k.Bytes[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func makeNonce(prefix []byte, counter uint32, last bool) []byte {
	n := make([]byte, 12)
	copy(n, prefix)
	binary.BigEndian.PutUint32(n[7:11], counter)
	if last {
		n[11] = 1
	}
	return n
}

// SealStream encrypts src with chunked AES-256-GCM (STREAM construction). The
// nonce is prefix ‖ counter ‖ last-flag; aad is applied to chunk 0 only.
func SealStream(dst io.Writer, src io.Reader, k Key, prefix, aad []byte) error {
	if len(prefix) != NoncePrefixLen {
		return fmt.Errorf("nonce prefix must be %d bytes", NoncePrefixLen)
	}
	aead, err := newAEAD(k)
	if err != nil {
		return err
	}
	br := bufio.NewReaderSize(src, ChunkSize)
	buf := make([]byte, ChunkSize)
	for counter := uint32(0); ; counter++ {
		n, rerr := io.ReadFull(br, buf)
		last := false
		switch rerr {
		case nil:
			if _, perr := br.Peek(1); perr == io.EOF {
				last = true
			}
		case io.EOF, io.ErrUnexpectedEOF:
			last = true
		default:
			return rerr
		}
		var ad []byte
		if counter == 0 {
			ad = aad
		}
		sealed := aead.Seal(nil, makeNonce(prefix, counter, last), buf[:n], ad)
		if _, err := dst.Write(sealed); err != nil {
			return err
		}
		if last {
			return nil
		}
	}
}

// OpenStream decrypts a SealStream body, rejecting tampering, truncation and
// trailing data.
func OpenStream(dst io.Writer, src io.Reader, k Key, prefix, aad []byte) error {
	if len(prefix) != NoncePrefixLen {
		return fmt.Errorf("nonce prefix must be %d bytes", NoncePrefixLen)
	}
	aead, err := newAEAD(k)
	if err != nil {
		return err
	}
	br := bufio.NewReaderSize(src, ChunkSize+aead.Overhead())
	buf := make([]byte, ChunkSize+aead.Overhead())
	for counter := uint32(0); ; counter++ {
		n, rerr := io.ReadFull(br, buf)
		last := false
		switch rerr {
		case nil:
			if _, perr := br.Peek(1); perr == io.EOF {
				last = true
			}
		case io.EOF, io.ErrUnexpectedEOF:
			last = true
		default:
			return rerr
		}
		if n < aead.Overhead() {
			return errors.New("package body is truncated")
		}
		var ad []byte
		if counter == 0 {
			ad = aad
		}
		plain, err := aead.Open(nil, makeNonce(prefix, counter, last), buf[:n], ad)
		if err != nil {
			return errors.New("package is corrupt or the key is wrong")
		}
		if _, err := dst.Write(plain); err != nil {
			return err
		}
		if last {
			if _, err := br.Peek(1); err == nil {
				return errors.New("package has trailing data")
			}
			return nil
		}
	}
}

// NewNoncePrefix returns a random 7-byte prefix.
func NewNoncePrefix() ([]byte, error) {
	p := make([]byte, NoncePrefixLen)
	_, err := rand.Read(p)
	return p, err
}

// EncodePrefix is the header form of a nonce prefix.
func EncodePrefix(p []byte) string { return base64.StdEncoding.EncodeToString(p) }

// DecodePrefix parses the header form.
func DecodePrefix(s string) ([]byte, error) {
	p, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	if len(p) != NoncePrefixLen {
		return nil, fmt.Errorf("nonce prefix must be %d bytes", NoncePrefixLen)
	}
	return p, nil
}
