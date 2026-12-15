// Package nativemsg implements Chrome/Edge native-messaging framing: each
// message is a little-endian uint32 byte length followed by that many bytes of
// UTF-8 JSON, on stdin/stdout. The browser launches the host, writes requests,
// and closes stdin (EOF) when the port is closed.
package nativemsg

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
)

// MaxToExtension is the browser's limit on a single message from the host to
// the extension (1 MiB). Larger results must be trimmed by the caller.
const MaxToExtension = 1 << 20

// ErrTooLarge is returned by Write when the message exceeds MaxToExtension.
var ErrTooLarge = errors.New("nativemsg: message exceeds 1 MiB")

// Read decodes one framed message into v. It returns io.EOF when the port is
// closed (the normal way to end the host loop).
func Read(r io.Reader, v any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err // io.EOF / io.ErrUnexpectedEOF at close
	}
	n := binary.LittleEndian.Uint32(hdr[:])
	if n == 0 || n > 64<<20 { // the browser caps requests well below this
		return errors.New("nativemsg: bad message length")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	return json.Unmarshal(buf, v)
}

// Write encodes v as one framed message. It returns ErrTooLarge (without
// writing anything) if the JSON would exceed the browser's 1 MiB limit, so the
// caller can send a small error in its place instead of killing the port.
func Write(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > MaxToExtension {
		return ErrTooLarge
	}
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], uint32(len(b)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}
