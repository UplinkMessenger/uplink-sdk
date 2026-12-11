package uplink

import (
	"bytes"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
)

// The cryptography every part of Uplink stands on, byte for byte as the app does it (lib/net/crypto.dart) and as the
// Rust core does (core/src/crypto.rs): P-256 key pairs, the name an install is known by, ECDSA signatures as 64 raw
// bytes, keys made from keys with HMAC-SHA256, and sealing with AES-256-GCM.

// What every sealed packet is bound to (GCM's additional data).
var aad = []byte("ghost-net-v1")

// ErrBadKey is answered for bytes or hex that are not a key.
var ErrBadKey = errors.New("uplink: not a key")

// Keys is an install's key pair on P-256: who it is to everyone it talks to.
type Keys struct {
	priv   *ecdsa.PrivateKey
	public [33]byte
}

// GenerateKeys makes a new key pair.
func GenerateKeys() (*Keys, error) {
	p, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return keysOf(p)
}

// KeysFromScalar answers the pair whose private half is these 32 bytes.
func KeysFromScalar(scalar []byte) (*Keys, error) {
	p, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), scalar)
	if err != nil {
		return nil, ErrBadKey
	}
	return keysOf(p)
}

// KeysFromHex answers the pair whose private half is these 64 hex digits.
func KeysFromHex(scalar string) (*Keys, error) {
	b, err := hex.DecodeString(scalar)
	if err != nil {
		return nil, ErrBadKey
	}
	return KeysFromScalar(b)
}

func keysOf(p *ecdsa.PrivateKey) (*Keys, error) {
	raw, err := p.PublicKey.Bytes() // 04, x, y
	if err != nil {
		return nil, ErrBadKey
	}
	k := &Keys{priv: p}
	k.public[0] = 2 | raw[64]&1
	copy(k.public[1:], raw[1:33])
	return k, nil
}

// Scalar answers the private half's 32 bytes: keep them somewhere safe.
func (k *Keys) Scalar() []byte {
	b, _ := k.priv.Bytes()
	return b
}

// ScalarHex answers the private half as 64 hex digits.
func (k *Keys) ScalarHex() string { return hex.EncodeToString(k.Scalar()) }

// Public answers the public half: 33 bytes, compressed (02 or 03, then x).
func (k *Keys) Public() []byte { return bytes.Clone(k.public[:]) }

// PublicHex answers the public half as 66 hex digits.
func (k *Keys) PublicHex() string { return hex.EncodeToString(k.public[:]) }

// ID answers the name the others know this install by ([IDOf]).
func (k *Keys) ID() string { return IDOf(k.public[:]) }

func (k *Keys) String() string { return "Keys(" + k.ID() + ")" }

// Sign answers a signature over message (hashed with SHA-256): r then s, 64 bytes. Deterministic (RFC 6979), so the
// same as the app's and the other libraries'.
func (k *Keys) Sign(message []byte) []byte {
	h := sha256.Sum256(message)
	der, err := k.priv.Sign(nil, h[:], crypto.SHA256)
	if err != nil {
		panic(fmt.Sprintf("uplink: signing: %v", err))
	}
	var sig struct{ R, S *big.Int }
	if _, err := asn1.Unmarshal(der, &sig); err != nil {
		panic(fmt.Sprintf("uplink: signing: %v", err))
	}
	out := make([]byte, 64)
	sig.R.FillBytes(out[:32])
	sig.S.FillBytes(out[32:])
	return out
}

// Agree answers plain ECDH: the 32-byte x of this pair's private half times theirs (33 bytes, compressed).
func (k *Keys) Agree(theirs []byte) ([]byte, error) {
	x, y := elliptic.UnmarshalCompressed(elliptic.P256(), theirs)
	if x == nil {
		return nil, ErrBadKey
	}
	raw := make([]byte, 65)
	raw[0] = 4
	x.FillBytes(raw[1:33])
	y.FillBytes(raw[33:])
	pub, err := ecdh.P256().NewPublicKey(raw)
	if err != nil {
		return nil, ErrBadKey
	}
	priv, err := k.priv.ECDH()
	if err != nil {
		return nil, ErrBadKey
	}
	return priv.ECDH(pub)
}

// Verify answers whether signature (64 bytes, r then s) is the holder of publicKey's (33 bytes) over message.
func Verify(publicKey, message, signature []byte) bool {
	if len(publicKey) != 33 || len(signature) != 64 {
		return false
	}
	x, y := elliptic.UnmarshalCompressed(elliptic.P256(), publicKey)
	if x == nil {
		return false
	}
	pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}
	h := sha256.Sum256(message)
	r := new(big.Int).SetBytes(signature[:32])
	s := new(big.Int).SetBytes(signature[32:])
	return ecdsa.Verify(pub, h[:], r, s)
}

// SHA256 answers the SHA-256 of data.
func SHA256(data []byte) []byte {
	h := sha256.Sum256(data)
	return h[:]
}

// HMAC answers the HMAC-SHA256 of data under key.
func HMAC(key, data []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(data)
	return m.Sum(nil)
}

// IDOf answers the name an install is known by: the first 16 bytes of the SHA-256 of its public key, as 32 lowercase
// hex digits.
func IDOf(publicKey []byte) string { return hex.EncodeToString(SHA256(publicKey)[:16]) }

// HKDF is HKDF-SHA256 (RFC 5869) for one 32-byte key.
func HKDF(salt, ikm, info []byte) []byte {
	return HMAC(HMAC(salt, ikm), append(bytes.Clone(info), 1))
}

// Derive makes a key for one purpose from another: HMAC-SHA256 under key of "ghost-net <label>" and a byte 1. The
// same words on both ends give the same key, and none gives away another.
func Derive(key []byte, label string) []byte {
	return HMAC(key, append([]byte("ghost-net "+label), 1))
}

// RandomBytes answers n random bytes from the system.
func RandomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// Seal answers clear sealed with key (32 bytes): twelve random bytes, then AES-256-GCM's output and its 16-byte tag.
// [ErrBadKey] where the key is not 32 bytes.
func Seal(key, clear []byte) ([]byte, error) { return SealWithNonce(key, RandomBytes(12), clear) }

// SealWithNonce is [Seal] with a nonce of the caller's: for test vectors only. Never use one nonce twice under a key.
func SealWithNonce(key, nonce, clear []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, ErrBadKey
	}
	if len(nonce) != 12 {
		return nil, errors.New("uplink: a nonce is 12 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrBadKey
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return g.Seal(bytes.Clone(nonce), nonce, clear, aad), nil
}

// Open answers what was sealed, or nil when sealed was changed, cut short or made under another key.
func Open(key, sealed []byte) []byte {
	if len(sealed) < 12+16 || len(key) != 32 {
		return nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil
	}
	out, err := g.Open(nil, sealed[:12], sealed[12:], aad)
	if err != nil {
		return nil
	}
	if out == nil {
		out = []byte{}
	}
	return out
}

// ConversationKey answers the key two installs both arrive at, as the app makes it: ECDH, then HKDF-SHA256 salted
// with both public keys, the lower first, with info "ghost-messaging e2e v1".
func ConversationKey(mine *Keys, theirs []byte) ([]byte, error) {
	shared, err := mine.Agree(theirs)
	if err != nil {
		return nil, err
	}
	a := mine.public[:]
	var salt []byte
	if bytes.Compare(a, theirs) <= 0 {
		salt = append(bytes.Clone(a), theirs...)
	} else {
		salt = append(bytes.Clone(theirs), a...)
	}
	return HKDF(salt, shared, []byte("ghost-messaging e2e v1")), nil
}
