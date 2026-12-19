package identity

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
)

// An in-process authenticator with a fresh ES256 key exercises both ceremonies.
func TestPasskey(t *testing.T) {
	f := setup(t)
	c := f.login("admin")
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	cbor := func(x any) []byte {
		b, err := webauthncbor.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	client := func(w *httptest.ResponseRecorder, kind string) []byte {
		var options struct{ PublicKey struct{ Challenge string } }
		if err := json.Unmarshal(w.Body.Bytes(), &options); err != nil || options.PublicKey.Challenge == "" {
			t.Fatal("missing challenge")
		}
		return []byte(encode(object{"type": "webauthn." + kind, "challenge": options.PublicKey.Challenge, "origin": f.origin}))
	}
	rp := sha256.Sum256([]byte("localhost"))
	id := []byte(random())
	pub := cbor(map[int]any{1: 2, 3: -7, -1: 1, -2: key.X.FillBytes(make([]byte, 32)), -3: key.Y.FillBytes(make([]byte, 32))})
	auth := append(rp[:], 0x45, 0, 0, 0, 0)
	auth = append(auth, make([]byte, 16)...)
	auth = append(auth, 0, byte(len(id)))
	auth = append(auth, id...)
	auth = append(auth, pub...)
	att := cbor(object{"fmt": "none", "attStmt": object{}, "authData": auth})
	w := f.post("account/register", object{"current": password}, 200, c)
	cred := object{"id": b64(id), "rawId": b64(id), "type": "public-key", "response": object{"clientDataJSON": b64(client(w, "create")), "attestationObject": b64(att)}}
	f.post("account/save-key", object{"credential": cred}, 200, c, w.Result().Cookies()[0])
	w = f.post("account/challenge", object{"user": "admin"}, 200)
	data := client(w, "get")
	hash := sha256.Sum256(data)
	auth = append(rp[:], 0x05, 0, 0, 0, 1)
	payload := sha256.Sum256(append(auth, hash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, key, payload[:])
	if err != nil {
		t.Fatal(err)
	}
	cred["response"] = object{"clientDataJSON": b64(data), "authenticatorData": b64(auth), "signature": b64(sig)}
	cookie := w.Result().Cookies()[0]
	login := f.post("account/login-key", object{"credential": cred}, 200, cookie)
	f.post("account/list", object{}, 200, login.Result().Cookies()[0])
	f.post("account/login-key", object{"credential": cred}, 400, cookie)
	f.post("account/remove-key", object{"id": b64(id)}, 200, c)
	f.post("account/challenge", object{"user": "admin"}, 400)
}
