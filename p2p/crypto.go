package p2p

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"runtime/debug"

	"golang.org/x/crypto/scrypt"
)

// maxFrame caps a single encrypted frame (files are limited well below this).
const maxFrame = 4 << 20

// box encrypts every TCP frame with AES-256-GCM using a key derived from the
// room passphrase. Peers with a different passphrase cannot decrypt our
// handshake and are dropped, so a room is also an access-control boundary.
type box struct {
	aead cipher.AEAD
	tag  string // public room identifier carried in discovery beacons
}

func newBox(room string) (*box, error) {
	key, err := scrypt.Key([]byte("lanchat-room:"+room), []byte("lanchat-v1"), 1<<15, 8, 1, 32)
	// scrypt deliberately needs 32 MB to slow down password guessing. It's
	// garbage now, so hand it back to the OS instead of carrying it around.
	debug.FreeOSMemory()
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	t := sha256.Sum256(append([]byte("lanchat-room-tag:"), key...))
	return &box{aead: aead, tag: hex.EncodeToString(t[:8])}, nil
}

func (b *box) seal(plain []byte) []byte {
	ns := b.aead.NonceSize()
	out := make([]byte, ns, ns+len(plain)+b.aead.Overhead())
	if _, err := rand.Read(out); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return b.aead.Seal(out, out[:ns], plain, nil)
}

func (b *box) open(data []byte) ([]byte, error) {
	ns := b.aead.NonceSize()
	if len(data) < ns+b.aead.Overhead() {
		return nil, errors.New("frame too short")
	}
	return b.aead.Open(nil, data[:ns], data[ns:], nil)
}

func writeFrame(w io.Writer, payload []byte) error {
	buf := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(buf, uint32(len(payload)))
	copy(buf[4:], payload)
	_, err := w.Write(buf)
	return err
}

func readFrame(r io.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > maxFrame {
		return nil, fmt.Errorf("frame too large (%d bytes)", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func randomID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
