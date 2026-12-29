package exness

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The synthetic test vector of the documentation of Exness (the public test
// key of RFC 8032, Test 1): never a credential.
const (
	vectorHexKey = "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60" +
		"d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a"
	vectorPEM = "-----BEGIN PRIVATE KEY-----\n" +
		"MC4CAQAwBQYDK2VwBCIEIJ1hsZ3v/VpguoRK9JLsLMREScVpezJpGXA7rAMcrn9g\n" +
		"-----END PRIVATE KEY-----\n"
	vectorAPIKey    = "exnsk-synthetic-example"
	vectorTimestamp = int64(1773656070123)
	vectorPath      = "/v1/trading/access-point?account_id=123456"
	vectorData      = "eyJhcGlfa2V5IjoiZXhuc2stc3ludGhldGljLWV4YW1wbGUiLCJpZGVtcG90ZW5jeV9rZXkiOiIiLCJ0aW1lc3RhbXAiOjE3NzM2NTYwNzAxMjMsInNpZ25fdmVyc2lvbiI6MSwibWV0aG9kIjoiR0VUIiwicGF0aCI6Ii92MS90cmFkaW5nL2FjY2Vzcy1wb2ludD9hY2NvdW50X2lkPTEyMzQ1NiIsImJvZHlfaGFzaCI6IjQ3REVRcGo4SEJTYS1fVEltVy01SkNldVFlUmttNU5NcEpXWkczaFN1RlUifQ"
	vectorSign      = "l-H_Acia8YoTjKFMg-3fon3NOEX8TalNVA7c01DQ9dHb7pVBJC4y06qC-DbpETzh1KToiOprqEV6uzN3t69ICQ"
)

// The vector of the documentation, signed with the key in both of its
// formats: the same headers, byte for byte.
func TestSigner_DocumentationVector(t *testing.T) {
	for name, key := range map[string]string{"hex": vectorHexKey, "pem": vectorPEM} {
		t.Run(name, func(t *testing.T) {
			signer, err := NewSigner(vectorAPIKey, key)
			require.NoError(t, err)
			headers, err := signer.Sign("GET", vectorPath, nil, "", vectorTimestamp)
			require.NoError(t, err)
			assert.Equal(t, map[string]string{
				HeaderAPIKey:         vectorAPIKey,
				HeaderIdempotencyKey: "",
				HeaderTimestamp:      "1773656070123",
				HeaderSignVersion:    "1",
				HeaderData:           vectorData,
				HeaderSign:           vectorSign,
			}, headers)
		})
	}
}

// A mutating request signs its idempotency key and the hash of its exact
// body; a query with & is signed as sent, the signature verifying.
func TestSigner_MutatingAndQuery(t *testing.T) {
	signer, err := NewSigner(vectorAPIKey, vectorHexKey)
	require.NoError(t, err)
	body := []byte(`{"instrument":"XAUUSD","side":"buy","volume":"0.01"}`)
	headers, err := signer.Sign("post", "/v1/trading/accounts/1/positions", body, "xt-7-abc12", 1)
	require.NoError(t, err)
	data, err := base64.RawURLEncoding.DecodeString(headers[HeaderData])
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(data, &payload))
	assert.Equal(t, "POST", payload["method"])
	assert.Equal(t, "xt-7-abc12", payload["idempotency_key"])
	assert.Equal(t, "xt-7-abc12", headers[HeaderIdempotencyKey])
	assert.NotEqual(t, "47DEQpj8HBSa-_TImW-5JCeuQeRkm5NMpJWZG3hSuFU", payload["body_hash"])
	sign, err := base64.RawURLEncoding.DecodeString(headers[HeaderSign])
	require.NoError(t, err)
	assert.True(t, ed25519.Verify(signer.PublicKey(), data, sign))

	query := "/v1/history/accounts/1/deals?from=2026-11-16T10%3A30%3A00Z&to=2026-11-16T11%3A30%3A00Z"
	headers, err = signer.Sign("GET", query, nil, "", 1)
	require.NoError(t, err)
	data, _ = base64.RawURLEncoding.DecodeString(headers[HeaderData])
	assert.Contains(t, string(data), `"path":"`+query+`"`, "the query signed exactly as sent")
	assert.NotContains(t, string(data), `\u0026`)
}

// The rules of the keys: a GET never signs an idempotency key, a mutating
// request always does, in the format of the API.
func TestSigner_IdempotencyRules(t *testing.T) {
	signer, err := NewSigner(vectorAPIKey, vectorHexKey)
	require.NoError(t, err)
	_, err = signer.Sign("GET", "/v1/x", nil, "abcde", 1)
	require.ErrorIs(t, err, ErrInvalidIdempotencyKey)
	_, err = signer.Sign("POST", "/v1/x", nil, "", 1)
	require.ErrorIs(t, err, ErrInvalidIdempotencyKey)
	_, err = signer.Sign("DELETE", "/v1/x", nil, "abc", 1)
	require.ErrorIs(t, err, ErrInvalidIdempotencyKey, "under 5 characters")
	_, err = signer.Sign("DELETE", "/v1/x", nil, "has space", 1)
	require.ErrorIs(t, err, ErrInvalidIdempotencyKey)
	_, err = signer.Sign("DELETE", "/v1/x", nil, strings.Repeat("a", 129), 1)
	require.ErrorIs(t, err, ErrInvalidIdempotencyKey)
	_, err = signer.Sign("PATCH", "/v1/x", nil, "ok.key_1-~", 1)
	require.NoError(t, err)
}

// The keys refused: a public half not matching its seed, a raw 32-byte key, a
// PEM of another algorithm, an encrypted or garbage text; the API key without
// its prefix. No error shows the key.
func TestParsePrivateKey_Refusals(t *testing.T) {
	mismatch := vectorHexKey[:64] + strings.Repeat("0", 64)
	_, err := ParsePrivateKey(mismatch)
	require.ErrorIs(t, err, ErrInvalidKey)
	assert.NotContains(t, err.Error(), vectorHexKey[:64])

	_, err = ParsePrivateKey(vectorHexKey[:64])
	require.ErrorIs(t, err, ErrInvalidKey, "a raw 32-byte seed")

	_, err = ParsePrivateKey("-----BEGIN EC PRIVATE KEY-----\nAAAA\n-----END EC PRIVATE KEY-----")
	require.ErrorIs(t, err, ErrInvalidKey)

	_, err = ParsePrivateKey("not a key")
	require.ErrorIs(t, err, ErrInvalidKey)

	_, err = NewSigner("synthetic-example", vectorHexKey)
	require.ErrorIs(t, err, ErrInvalidAPIKey)
	_, err = NewSigner("exnsk-", vectorHexKey)
	require.ErrorIs(t, err, ErrInvalidAPIKey)
}

// A key generated as the documentation says (openssl genpkey -algorithm
// ED25519): PKCS#8 PEM, accepted, with spaces around; the signer never shows
// the key in its text.
func TestParsePrivateKey_GeneratedPEM(t *testing.T) {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(private)
	require.NoError(t, err)
	text := "\n  " + string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})) + "\n"
	key, err := ParsePrivateKey(text)
	require.NoError(t, err)
	assert.Equal(t, private, key)

	signer, err := NewSigner(vectorAPIKey, vectorHexKey)
	require.NoError(t, err)
	assert.NotContains(t, signer.String(), vectorHexKey[:16])
	assert.Equal(t, vectorHexKey[64:], hex.EncodeToString(signer.PublicKey()))
}
