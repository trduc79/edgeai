package profile

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// packageMagic is the first bytes of every .edgeprofile file.
const packageMagic = "EDGEAIPKG\x00"

// Header is the unencrypted, non-personal manifest at the start of a package.
type Header struct {
	Format      int            `json:"format"`
	TemplateID  string         `json:"templateId"`
	Cipher      string         `json:"cipher"`
	KDF         string         `json:"kdf,omitempty"`
	KDFParams   map[string]any `json:"kdfParams,omitempty"`
	KeyID       string         `json:"keyId,omitempty"`
	Chunk       int            `json:"chunk"`
	NoncePrefix string         `json:"noncePrefix"`
	Created     string         `json:"created,omitempty"`
	Tool        string         `json:"tool,omitempty"`
	Signer      string         `json:"signer,omitempty"`
	Signature   string         `json:"signature,omitempty"`
}

// signable is the header with the signature fields blanked.
func (h Header) signable() ([]byte, error) {
	h.Signature = ""
	h.Signer = ""
	return CanonicalJSON(h)
}

// PackOptions chooses how a package is protected.
type PackOptions struct {
	Key        *Key
	Passphrase []byte
	SignKey    ed25519.PrivateKey
	Created    time.Time
	Tool       string
}

// Pack writes a template as one .edgeprofile package. With no key it refuses
// anything but a base-only template.
func Pack(templateDir, outPath string, o PackOptions) (Header, error) {
	var hdr Header
	t, err := ReadTemplate(templateDir)
	if err != nil {
		return hdr, err
	}
	created, err := time.Parse(time.RFC3339, t.Created)
	if err != nil {
		return hdr, fmt.Errorf("template.json created: %w", err)
	}
	if o.Created.IsZero() {
		o.Created = created
	}
	// The package must carry exactly the template that was checked: same
	// content id, intact checksums, and a clean lint.
	if err := checkTemplate(templateDir, t, created); err != nil {
		return hdr, err
	}
	prefix, err := NewNoncePrefix()
	if err != nil {
		return hdr, err
	}
	hdr = Header{
		Format:      1,
		TemplateID:  t.TemplateID,
		Chunk:       ChunkSize,
		NoncePrefix: EncodePrefix(prefix),
		Created:     o.Created.Format(time.RFC3339),
		Tool:        o.Tool,
	}
	var key *Key
	switch {
	case o.Key != nil:
		key = o.Key
		hdr.Cipher, hdr.KDF, hdr.KeyID = CipherAEAD, KDFRaw, o.Key.Label
	case len(o.Passphrase) > 0:
		salt := make([]byte, 16)
		if _, err := rand.Read(salt); err != nil {
			return hdr, err
		}
		k, err := PassphraseKey(o.Passphrase, salt, PBKDF2Iters)
		if err != nil {
			return hdr, err
		}
		key = &k
		hdr.Cipher, hdr.KDF, hdr.KeyID = CipherAEAD, KDFPBKDF2, k.Label
		hdr.KDFParams = map[string]any{"salt": base64.StdEncoding.EncodeToString(salt), "iter": PBKDF2Iters}
	default:
		for _, l := range t.Layers {
			if l != LayerBase {
				return hdr, fmt.Errorf("an unencrypted package may hold only the base layer (this template has %s)", l)
			}
		}
		hdr.Cipher = CipherNone
	}
	if o.SignKey != nil {
		pub := o.SignKey.Public().(ed25519.PublicKey)
		sum := sha256.Sum256(pub)
		hdr.Signer = "ed25519:" + hex.EncodeToString(sum[:8])
		b, err := hdr.signable()
		if err != nil {
			return hdr, err
		}
		hdr.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(o.SignKey, b))
	}
	hb, err := CanonicalJSON(hdr)
	if err != nil {
		return hdr, err
	}
	tarBytes, err := canonicalTar(templateDir, o.Created, nil)
	if err != nil {
		return hdr, err
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write(tarBytes); err != nil {
		return hdr, err
	}
	if err := zw.Close(); err != nil {
		return hdr, err
	}
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return hdr, err
	}
	defer f.Close()
	if _, err := f.Write([]byte(packageMagic)); err != nil {
		return hdr, err
	}
	if err := binary.Write(f, binary.LittleEndian, uint16(1)); err != nil {
		return hdr, err
	}
	if err := binary.Write(f, binary.LittleEndian, uint32(len(hb))); err != nil {
		return hdr, err
	}
	if _, err := f.Write(hb); err != nil {
		return hdr, err
	}
	if key != nil {
		err = SealStream(f, bytes.NewReader(gz.Bytes()), *key, prefix, hb)
	} else {
		_, err = f.Write(gz.Bytes())
	}
	return hdr, err
}

// checkTemplate verifies a template folder: its content id matches
// template.json, its checksums hold and it passes the lint gate.
func checkTemplate(dir string, t Template, created time.Time) error {
	id, err := ContentID(dir, created)
	if err != nil {
		return err
	}
	if id != t.TemplateID {
		return fmt.Errorf("template changed after it was built (content %s, template.json %s); build it again", id, t.TemplateID)
	}
	if err := VerifyChecksums(dir); err != nil {
		return err
	}
	findings, err := Lint(dir, LintOptions{Layers: t.Layers})
	if err != nil {
		return err
	}
	if len(findings) > 0 {
		var b strings.Builder
		b.WriteString("template fails the lint gate:")
		for _, f := range findings {
			b.WriteString("\n  " + f.String())
		}
		return errors.New(b.String())
	}
	return nil
}

// LoadSignKey reads an Ed25519 private key: PKCS#8 PEM, 64 raw bytes, or
// base64 of a 64-byte key or a 32-byte seed.
func LoadSignKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if block, _ := pem.Decode(b); block != nil {
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		ed, ok := k.(ed25519.PrivateKey)
		if !ok {
			return nil, errors.New("PEM key is not Ed25519")
		}
		return ed, nil
	}
	if len(b) == ed25519.PrivateKeySize {
		return ed25519.PrivateKey(b), nil
	}
	if raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b))); err == nil {
		switch len(raw) {
		case ed25519.PrivateKeySize:
			return ed25519.PrivateKey(raw), nil
		case ed25519.SeedSize:
			return ed25519.NewKeyFromSeed(raw), nil
		}
	}
	return nil, errors.New("sign key must be PKCS#8 PEM, 64 raw bytes, or base64 of a 64-byte key or 32-byte seed")
}

// UnpackOptions chooses how a package is opened and how hostile input is bounded.
type UnpackOptions struct {
	Key        *Key
	Passphrase []byte
	VerifyKey  ed25519.PublicKey
	Replace    bool
	MaxFiles   int
	MaxBytes   int64
}

func kdfSaltAndIter(h Header) ([]byte, int, error) {
	s, _ := h.KDFParams["salt"].(string)
	salt, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(salt) < 8 {
		return nil, 0, errors.New("package has no valid PBKDF2 salt")
	}
	var iter int
	switch v := h.KDFParams["iter"].(type) {
	case float64:
		iter = int(v)
	case json.Number:
		n, _ := v.Int64()
		iter = int(n)
	case int:
		iter = v
	}
	if iter < 100000 {
		return nil, 0, fmt.Errorf("package asks for too few PBKDF2 iterations: %d", iter)
	}
	return salt, iter, nil
}

// Unpack verifies and extracts a package into dest. Nothing is written outside
// a staging folder until every check has passed.
func Unpack(pkgPath, dest string, o UnpackOptions) (Template, error) {
	var t Template
	if o.MaxFiles <= 0 {
		o.MaxFiles = 100000
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = 8 << 30
	}
	f, err := os.Open(pkgPath)
	if err != nil {
		return t, err
	}
	defer f.Close()
	br := bufio.NewReader(f)
	magic := make([]byte, len(packageMagic))
	if _, err := io.ReadFull(br, magic); err != nil {
		return t, err
	}
	if string(magic) != packageMagic {
		return t, errors.New("not an edgeprofile package")
	}
	var ver uint16
	if err := binary.Read(br, binary.LittleEndian, &ver); err != nil {
		return t, err
	}
	if ver != 1 {
		return t, fmt.Errorf("unsupported package version %d", ver)
	}
	var hlen uint32
	if err := binary.Read(br, binary.LittleEndian, &hlen); err != nil {
		return t, err
	}
	if hlen == 0 || hlen > 1<<20 {
		return t, fmt.Errorf("bad header length %d", hlen)
	}
	hb := make([]byte, hlen)
	if _, err := io.ReadFull(br, hb); err != nil {
		return t, err
	}
	var hdr Header
	if err := json.Unmarshal(hb, &hdr); err != nil {
		return t, fmt.Errorf("header: %w", err)
	}
	if hdr.Format != 1 {
		return t, fmt.Errorf("unsupported header format %d", hdr.Format)
	}
	if hdr.Chunk != ChunkSize {
		return t, fmt.Errorf("unsupported chunk size %d", hdr.Chunk)
	}
	prefix, err := DecodePrefix(hdr.NoncePrefix)
	if err != nil {
		return t, err
	}
	if o.VerifyKey != nil && hdr.Signature == "" {
		return t, errors.New("package is not signed, but a verify key was given")
	}
	if hdr.Signature != "" && o.VerifyKey != nil {
		sig, err := base64.StdEncoding.DecodeString(hdr.Signature)
		if err != nil {
			return t, fmt.Errorf("signature: %w", err)
		}
		b, err := hdr.signable()
		if err != nil {
			return t, err
		}
		if !ed25519.Verify(o.VerifyKey, b, sig) {
			return t, errors.New("package signature does not verify")
		}
	}
	var key *Key
	switch hdr.Cipher {
	case CipherNone:
		if hdr.KDF != "" {
			return t, errors.New("unencrypted package has a KDF")
		}
	case CipherAEAD:
		switch hdr.KDF {
		case KDFRaw:
			if o.Key == nil {
				return t, errors.New("this package is encrypted: a key is required (--key-file or --key-env)")
			}
			key = o.Key
		case KDFPBKDF2:
			if len(o.Passphrase) == 0 {
				return t, errors.New("this package needs a passphrase (--passphrase-env)")
			}
			salt, iter, err := kdfSaltAndIter(hdr)
			if err != nil {
				return t, err
			}
			k, err := PassphraseKey(o.Passphrase, salt, iter)
			if err != nil {
				return t, err
			}
			key = &k
		default:
			return t, fmt.Errorf("unsupported KDF %q", hdr.KDF)
		}
	default:
		return t, fmt.Errorf("unsupported cipher %q", hdr.Cipher)
	}

	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return t, err
	}
	staging, err := os.MkdirTemp(parent, ".edgeai-unpack-")
	if err != nil {
		return t, err
	}
	defer os.RemoveAll(staging)

	var body io.Reader = br
	if hdr.Cipher == CipherAEAD {
		pr, pw := io.Pipe()
		defer pr.Close() // on an early return, unblocks and ends the decrypting goroutine
		go func() { pw.CloseWithError(OpenStream(pw, br, *key, prefix, hb)) }()
		body = pr
	}
	gz, err := gzip.NewReader(body)
	if err != nil {
		return t, decryptErr(err)
	}
	if err := extractTar(gz, staging, o.MaxFiles, o.MaxBytes); err != nil {
		gz.Close()
		return t, decryptErr(err)
	}
	// The tar reader stops at the end-of-archive marker. Read the rest so the
	// gzip checksum and, for an encrypted package, the last chunk's tag (which
	// catches truncation and trailing data) are verified too.
	if _, err := io.Copy(io.Discard, gz); err != nil {
		gz.Close()
		return t, decryptErr(err)
	}
	if err := gz.Close(); err != nil {
		return t, err
	}
	if _, err := io.Copy(io.Discard, body); err != nil {
		return t, decryptErr(err)
	}
	t, err = ReadTemplate(staging)
	if err != nil {
		return t, err
	}
	created, err := time.Parse(time.RFC3339, t.Created)
	if err != nil {
		return t, fmt.Errorf("template.json created: %w", err)
	}
	id, err := ContentID(staging, created)
	if err != nil {
		return t, err
	}
	if id != hdr.TemplateID {
		return t, fmt.Errorf("template id mismatch: package says %s, content is %s", hdr.TemplateID, id)
	}
	if t.TemplateID != id {
		return t, fmt.Errorf("template.json id %s does not match content %s", t.TemplateID, id)
	}
	if err := VerifyChecksums(staging); err != nil {
		return t, err
	}
	// Lint again on this side: a package from elsewhere is checked, not trusted.
	if err := checkTemplate(staging, t, created); err != nil {
		return t, err
	}
	if _, err := os.Stat(dest); err == nil {
		if !o.Replace {
			return t, fmt.Errorf("%s already exists (use --replace)", dest)
		}
		if err := os.RemoveAll(dest); err != nil {
			return t, err
		}
	}
	return t, os.Rename(staging, dest)
}

// decryptErr turns the low-level error of a bad stream into one message.
func decryptErr(err error) error {
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "corrupt or the key is wrong") || strings.Contains(err.Error(), "truncated") ||
		strings.Contains(err.Error(), "trailing data") {
		return err
	}
	return fmt.Errorf("package body: %w", err)
}

// extractTar reads a tar into dest, refusing anything that could write outside
// it or blow it up.
func extractTar(r io.Reader, dest string, maxFiles int, maxBytes int64) error {
	tr := tar.NewReader(r)
	files := 0
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(strings.ReplaceAll(hdr.Name, "\\", "/"))
		if name == "." {
			continue
		}
		if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return fmt.Errorf("unsafe member path %q", hdr.Name)
		}
		if strings.Contains(name, ":") {
			return fmt.Errorf("unsafe member path %q (drive or stream)", hdr.Name)
		}
		if len(name) > 4096 {
			return fmt.Errorf("member path too long (%d bytes)", len(name))
		}
		target := filepath.Join(dest, filepath.FromSlash(name))
		rel, err := filepath.Rel(dest, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("unsafe member path %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if hdr.Size < 0 {
				return fmt.Errorf("member %q has a negative size", hdr.Name)
			}
			files++
			total += hdr.Size
			if files > maxFiles {
				return errors.New("package has too many members")
			}
			if hdr.Size > maxBytes || total > maxBytes {
				return errors.New("package is too large")
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			_, cerr := io.CopyN(out, tr, hdr.Size)
			closeErr := out.Close()
			if cerr != nil {
				return cerr
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			return fmt.Errorf("refusing non-regular member %q", hdr.Name)
		}
	}
}
