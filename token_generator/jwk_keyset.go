package token_generator

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"

	"github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
)

var (
	ErrJwkKeyNotFound     = errors.New("jwk: key not found")
	ErrJwkNoSigningKey    = errors.New("jwk: no active signing key")
	ErrJwkUnsupportedAlg  = errors.New("jwk: unsupported alg, only asymmetric algs are allowed")
	ErrJwkKeyAlgMismatch  = errors.New("jwk: key type does not match alg")
	ErrJwkMissingPrivate  = errors.New("jwk: key has no private part")
	ErrJwkWeakKey         = errors.New("jwk: rsa key must be at least 2048 bits")
	ErrJwkTokenType       = errors.New("jwk: wrong token type")
	ErrJwkAppMismatch     = errors.New("jwk: token was not issued to this app")
	ErrJwkClaimsNotSet    = errors.New("jwk: claims not set, call SetClaim or SetClaimApp first")
	ErrJwkUnknownTokenTyp = errors.New("jwk: typeClaims must be access_token or refresh_token")
)

// supportedJwkAlgs is asymmetric only on purpose: HS* would need the verifier to hold the
// signing secret, which is what JWK is meant to avoid.
var supportedJwkAlgs = map[string]bool{
	"ES256": true, "ES384": true, "ES512": true,
	"EdDSA": true,
	"RS256": true, "RS384": true, "RS512": true,
	"PS256": true, "PS384": true, "PS512": true,
	"ML-DSA-44": true, "ML-DSA-65": true, "ML-DSA-87": true, // post-quantum, see jwt_mldsa.go
}

var mldsaParams = map[string]mldsa.Parameters{
	"ML-DSA-44": mldsa.MLDSA44(),
	"ML-DSA-65": mldsa.MLDSA65(),
	"ML-DSA-87": mldsa.MLDSA87(),
}

// JwkKey is one asymmetric key in a JwkKeySet.
//
// Private is nil for a verify-only key, for example the public key of another backend.
// AppID is optional: when set, the key only signs and verifies tokens of that app, so
// removing the key revokes every token of that app without touching the others.
type JwkKey struct {
	Kid     string
	Alg     string
	AppID   string
	Private crypto.Signer
	Public  crypto.PublicKey
}

// GenerateJwkKey creates a new key pair for alg (ES256 recommended, or EdDSA; for
// post-quantum, ML-DSA-65, or ML-DSA-44/87). The kid is the RFC 7638 thumbprint of
// the public key.
//
// ML-DSA tokens are big (an ML-DSA-65 signature alone is ~4.4 KB base64), so check
// they still fit in your headers/cookies, and every verifier must understand ML-DSA
// (alg per RFC 9964, key type "AKP" in the JWKS).
func GenerateJwkKey(alg string) (*JwkKey, error) {
	var private crypto.Signer
	var err error

	switch alg {
	case "ES256":
		private, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "ES384":
		private, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	case "ES512":
		private, err = ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	case "EdDSA":
		_, private, err = ed25519.GenerateKey(rand.Reader)
	case "RS256", "RS384", "RS512", "PS256", "PS384", "PS512":
		private, err = rsa.GenerateKey(rand.Reader, 3072)
	case "ML-DSA-44", "ML-DSA-65", "ML-DSA-87":
		private, err = mldsa.GenerateKey(mldsaParams[alg])
	default:
		return nil, ErrJwkUnsupportedAlg
	}

	if err != nil {
		return nil, err
	}

	key := &JwkKey{Alg: alg, Private: private, Public: private.Public()}
	if key.Kid, err = key.thumbprint(); err != nil {
		return nil, err
	}

	return key, key.validate()
}

// ParseJwkKey reads one JWK (JSON), private or public. "alg" is required. When "kid" is
// missing, the RFC 7638 thumbprint is used.
func ParseJwkKey(data []byte) (*JwkKey, error) {
	var jwk jose.JSONWebKey
	if err := jwk.UnmarshalJSON(data); err != nil {
		return nil, fmt.Errorf("jwk: %w", err)
	}

	key := &JwkKey{Kid: jwk.KeyID, Alg: jwk.Algorithm}
	if jwk.IsPublic() {
		key.Public = jwk.Key
	} else {
		signer, ok := jwk.Key.(crypto.Signer)
		if !ok {
			return nil, ErrJwkUnsupportedAlg
		}
		key.Private = signer
		key.Public = signer.Public()
	}

	if err := key.validate(); err != nil {
		return nil, err
	}

	if key.Kid == "" {
		kid, err := key.thumbprint()
		if err != nil {
			return nil, err
		}
		key.Kid = kid
	}

	return key, nil
}

// MarshalPrivate returns the private JWK JSON. Store it encrypted (DB or secret manager),
// never in a client app.
func (k *JwkKey) MarshalPrivate() ([]byte, error) {
	if k.Private == nil {
		return nil, ErrJwkMissingPrivate
	}

	return k.jose(k.Private).MarshalJSON()
}

// MarshalPublic returns the public JWK JSON, safe to share.
func (k *JwkKey) MarshalPublic() ([]byte, error) {
	return k.jose(k.Public).MarshalJSON()
}

func (k *JwkKey) jose(material any) *jose.JSONWebKey {
	return &jose.JSONWebKey{Key: material, KeyID: k.Kid, Algorithm: k.Alg, Use: "sig"}
}

func (k *JwkKey) thumbprint() (string, error) {
	sum, err := k.jose(k.Public).Thumbprint(crypto.SHA256)
	if err != nil {
		return "", err
	}

	return base64.RawURLEncoding.EncodeToString(sum), nil
}

func (k *JwkKey) validate() error {
	if !supportedJwkAlgs[k.Alg] {
		return ErrJwkUnsupportedAlg
	}

	if k.Public == nil {
		return ErrJwkKeyAlgMismatch
	}

	switch public := k.Public.(type) {
	case *ecdsa.PublicKey:
		curves := map[string]elliptic.Curve{"ES256": elliptic.P256(), "ES384": elliptic.P384(), "ES512": elliptic.P521()}
		if curve, ok := curves[k.Alg]; !ok || public.Curve != curve {
			return ErrJwkKeyAlgMismatch
		}
	case ed25519.PublicKey:
		if k.Alg != "EdDSA" {
			return ErrJwkKeyAlgMismatch
		}
	case *rsa.PublicKey:
		if k.Alg[0] != 'R' && k.Alg[0] != 'P' {
			return ErrJwkKeyAlgMismatch
		}
		if public.N.BitLen() < 2048 {
			return ErrJwkWeakKey
		}
	case *mldsa.PublicKey:
		if params, ok := mldsaParams[k.Alg]; !ok || public == nil || public.Parameters() != params {
			return ErrJwkKeyAlgMismatch
		}
	default:
		return ErrJwkKeyAlgMismatch
	}

	return nil
}

// JwkKeySet holds the keys by kid and picks the signing key. It is safe for concurrent
// use, so the middleware can verify while keys are being rotated.
type JwkKeySet struct {
	mu        sync.RWMutex
	keys      map[string]JwkKey
	active    string            // default signing kid
	activeApp map[string]string // appID -> signing kid
}

func NewJwkKeySet() *JwkKeySet {
	return &JwkKeySet{keys: map[string]JwkKey{}, activeApp: map[string]string{}}
}

// Add validates and stores the key, replacing any key with the same kid.
// It does not make the key active; call SetActive for that.
func (ks *JwkKeySet) Add(key *JwkKey) error {
	if key == nil || key.Kid == "" {
		return errors.New("jwk: key and kid are required")
	}

	if err := key.validate(); err != nil {
		return err
	}

	ks.mu.Lock()
	defer ks.mu.Unlock()

	ks.keys[key.Kid] = *key
	return nil
}

// SetActive makes kid the signing key: for its app when the key has an AppID, otherwise
// the default for every app without its own key.
//
// To rotate: Add the new key, SetActive it, and Remove the old one only after the
// longest-lived token it signed (the refresh token) has expired.
func (ks *JwkKeySet) SetActive(kid string) error {
	ks.mu.Lock()
	defer ks.mu.Unlock()

	key, ok := ks.keys[kid]
	if !ok {
		return ErrJwkKeyNotFound
	}

	if key.Private == nil {
		return ErrJwkMissingPrivate
	}

	if key.AppID != "" {
		ks.activeApp[key.AppID] = kid
	} else {
		ks.active = kid
	}

	return nil
}

// Remove deletes the key. Every token it signed stops verifying immediately.
func (ks *JwkKeySet) Remove(kid string) {
	ks.mu.Lock()
	defer ks.mu.Unlock()

	delete(ks.keys, kid)

	if ks.active == kid {
		ks.active = ""
	}

	for appID, activeKid := range ks.activeApp {
		if activeKid == kid {
			delete(ks.activeApp, appID)
		}
	}
}

func (ks *JwkKeySet) Get(kid string) (JwkKey, bool) {
	ks.mu.RLock()
	defer ks.mu.RUnlock()

	key, ok := ks.keys[kid]
	return key, ok
}

// Algs lists the algs of the stored keys, used to restrict which algs the parser accepts.
func (ks *JwkKeySet) Algs() []string {
	ks.mu.RLock()
	defer ks.mu.RUnlock()

	seen := map[string]bool{}
	algs := []string{}
	for _, key := range ks.keys {
		if !seen[key.Alg] {
			seen[key.Alg] = true
			algs = append(algs, key.Alg)
		}
	}

	sort.Strings(algs)
	return algs
}

// Keyfunc is a jwt.Keyfunc that resolves the verify key from the token's kid header.
func (ks *JwkKeySet) Keyfunc(token *jwt.Token) (any, error) {
	kid, _ := token.Header["kid"].(string)

	key, ok := ks.Get(kid)
	if !ok {
		return nil, ErrJwkKeyNotFound
	}

	if token.Method == nil || token.Method.Alg() != key.Alg {
		return nil, ErrJwkKeyAlgMismatch
	}

	return key.Public, nil
}

// PublicJWKS returns every key's public part as a JWK Set, for example to serve at
// /.well-known/jwks.json so other backends can verify tokens without any secret.
func (ks *JwkKeySet) PublicJWKS() ([]byte, error) {
	ks.mu.RLock()
	defer ks.mu.RUnlock()

	kids := make([]string, 0, len(ks.keys))
	for kid := range ks.keys {
		kids = append(kids, kid)
	}
	sort.Strings(kids)

	set := jose.JSONWebKeySet{Keys: make([]jose.JSONWebKey, 0, len(kids))}
	for _, kid := range kids {
		key := ks.keys[kid]
		set.Keys = append(set.Keys, *key.jose(key.Public))
	}

	return json.Marshal(set)
}

func (ks *JwkKeySet) signingKey(appID string) (JwkKey, error) {
	ks.mu.RLock()
	defer ks.mu.RUnlock()

	kid := ks.active
	if appKid, ok := ks.activeApp[appID]; ok && appID != "" {
		kid = appKid
	}

	key, ok := ks.keys[kid]
	if kid == "" || !ok {
		return JwkKey{}, ErrJwkNoSigningKey
	}

	return key, nil
}
