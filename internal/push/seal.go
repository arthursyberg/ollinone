package push

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const (
	// recordSize is the size every message names; each is one record.
	recordSize = 4096
	authSize   = 16
	saltSize   = 16
)

// contact is whom a push service may turn to about the Hub's messages.
// It names the project, never the household.
const contact = "https://github.com/arthursyberg/OllinOne"

var errKeys = errors.New("push: the browser's keys are not valid")

// browserKeys reads the keys of a browser's subscription.
func browserKeys(p256dh, auth string) (*ecdh.PublicKey, []byte, error) {
	decode := func(s string) ([]byte, error) {
		return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	}
	point, err := decode(p256dh)
	if err != nil {
		return nil, nil, errKeys
	}
	pub, err := ecdh.P256().NewPublicKey(point)
	if err != nil {
		return nil, nil, errKeys
	}
	secret, err := decode(auth)
	if err != nil || len(secret) != authSize {
		return nil, nil, errKeys
	}
	return pub, secret, nil
}

// sealFor encrypts message so that only the browser can read it.
func sealFor(browser *ecdh.PublicKey, auth, message []byte) ([]byte, error) {
	sender, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return seal(browser, auth, message, sender, salt)
}

// seal is Message Encryption for Web Push (RFC 8291) as one aes128gcm
// record (RFC 8188). sender and salt must be new for every message.
func seal(browser *ecdh.PublicKey, auth, message []byte, sender *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	shared, err := sender.ECDH(browser)
	if err != nil {
		return nil, err
	}
	from := sender.PublicKey().Bytes()
	ikm, err := hkdf.Key(sha256.New, shared, auth, "WebPush: info\x00"+string(browser.Bytes())+string(from), 32)
	if err != nil {
		return nil, err
	}
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	out := append([]byte{}, salt...)
	out = append(out, 0, 0, recordSize>>8, recordSize&0xff, byte(len(from)))
	out = append(out, from...)
	// 2 ends the last record.
	return gcm.Seal(out, nonce, append(append([]byte{}, message...), 2), nil), nil
}

// publicKey is the key's public half as browsers and push services read it.
func publicKey(key *ecdsa.PrivateKey) (string, error) {
	pub, err := key.PublicKey.ECDH()
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(pub.Bytes()), nil
}

// authorization proves to the push service at origin that a message comes
// from the Hub the browser subscribed to (VAPID, RFC 8292).
func authorization(key *ecdsa.PrivateKey, origin string) (string, error) {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: key}, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(map[string]any{"aud": origin, "exp": time.Now().Add(12 * time.Hour).Unix(), "sub": contact})
	if err != nil {
		return "", err
	}
	signed, err := signer.Sign(claims)
	if err != nil {
		return "", err
	}
	token, err := signed.CompactSerialize()
	if err != nil {
		return "", err
	}
	pub, err := publicKey(key)
	return "vapid t=" + token + ", k=" + pub, err
}
