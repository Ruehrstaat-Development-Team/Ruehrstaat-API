package authtest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/go-webauthn/webauthn/webauthn"
)

// PasskeyRPID is the relying party of the website Setup configures (FRONTEND_URL).
const (
	PasskeyRPID   = "app.example"
	passkeyOrigin = "https://app.example"
)

// Passkey is a software authenticator holding one ES256 passkey, for passkey ceremonies in tests.
type Passkey struct {
	ID         []byte
	UserHandle []byte
	key        *ecdsa.PrivateKey
}

// NewPasskey creates a passkey that signs in with userHandle.
func NewPasskey(t *testing.T, userHandle []byte) *Passkey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		t.Fatal(err)
	}
	return &Passkey{ID: id, UserHandle: userHandle, key: key}
}

// Credential is the passkey as the server stored it after a user-verified registration.
func (p *Passkey) Credential(signCount uint32) webauthn.Credential {
	return webauthn.Credential{
		ID:              p.ID,
		PublicKey:       p.coseKey(),
		AttestationType: "none",
		Flags:           webauthn.CredentialFlags{UserPresent: true, UserVerified: true},
		Authenticator:   webauthn.Authenticator{SignCount: signCount},
	}
}

// Register answers a registration challenge with a "none" attestation: the request body the
// website sends to finish adding a passkey.
func (p *Passkey) Register(t *testing.T, challenge []byte, userVerified bool) string {
	t.Helper()
	authData := p.authenticatorData(0x41, userVerified, 0) // user present, attested credential data
	authData = append(authData, make([]byte, 16)...)       // AAGUID
	authData = binary.BigEndian.AppendUint16(authData, uint16(len(p.ID)))
	authData = append(authData, p.ID...)
	authData = append(authData, p.coseKey()...)

	// CBOR {"fmt": "none", "attStmt": {}, "authData": authData}
	attestation := []byte{0xa3, 0x63, 'f', 'm', 't', 0x64, 'n', 'o', 'n', 'e', 0x67, 'a', 't', 't', 'S', 't', 'm', 't', 0xa0, 0x68, 'a', 'u', 't', 'h', 'D', 'a', 't', 'a', 0x58, byte(len(authData))}
	attestation = append(attestation, authData...)
	return p.body(t, map[string]string{
		"clientDataJSON":    encode(clientData(t, "webauthn.create", challenge)),
		"attestationObject": encode(attestation),
	})
}

// SignIn answers a sign-in challenge with the given signature counter: the request body the
// website sends to finish a passkey login.
func (p *Passkey) SignIn(t *testing.T, challenge []byte, signCount uint32, userVerified bool) string {
	t.Helper()
	authData := p.authenticatorData(0x01, userVerified, signCount)
	data := clientData(t, "webauthn.get", challenge)
	dataHash := sha256.Sum256(data)
	digest := sha256.Sum256(append(append([]byte{}, authData...), dataHash[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, p.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return p.body(t, map[string]string{
		"authenticatorData": encode(authData),
		"clientDataJSON":    encode(data),
		"signature":         encode(signature),
		"userHandle":        encode(p.UserHandle),
	})
}

func (p *Passkey) authenticatorData(flags byte, userVerified bool, signCount uint32) []byte {
	if userVerified {
		flags |= 0x04
	}
	rpIDHash := sha256.Sum256([]byte(PasskeyRPID))
	return binary.BigEndian.AppendUint32(append(rpIDHash[:], flags), signCount)
}

// coseKey is the public key as a COSE EC2 key: kty 2, alg -7 (ES256), crv 1 (P-256), x, y.
func (p *Passkey) coseKey() []byte {
	key := []byte{0xa5, 0x01, 0x02, 0x03, 0x26, 0x20, 0x01, 0x21, 0x58, 0x20}
	key = append(key, p.key.X.FillBytes(make([]byte, 32))...)
	key = append(key, 0x22, 0x58, 0x20)
	return append(key, p.key.Y.FillBytes(make([]byte, 32))...)
}

func (p *Passkey) body(t *testing.T, response map[string]string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"id": encode(p.ID), "rawId": encode(p.ID), "type": "public-key", "response": response})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func clientData(t *testing.T, ceremony string, challenge []byte) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]string{"type": ceremony, "challenge": encode(challenge), "origin": passkeyOrigin})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func encode(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}
