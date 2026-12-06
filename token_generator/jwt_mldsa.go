package token_generator

import (
	"crypto"
	"crypto/mldsa"
	"crypto/rand"
	"errors"

	"github.com/golang-jwt/jwt/v5"
)

var ErrMLDSAVerification = errors.New("ml-dsa: verification error")

// SigningMethodMLDSA signs JWTs with ML-DSA (FIPS 204), the post-quantum signature
// scheme, as registered for JOSE by RFC 9964: alg "ML-DSA-44", "ML-DSA-65" or
// "ML-DSA-87", the message is signed directly (no pre-hash) with an empty context.
//
// golang-jwt has no ML-DSA support, so this package registers these methods with
// jwt.RegisterSigningMethod; jwt.GetSigningMethod("ML-DSA-65") works after import.
//
// Sign expects a *mldsa.PrivateKey (or any crypto.Signer whose public key is a
// *mldsa.PublicKey, e.g. a KMS/HSM signer); Verify expects a *mldsa.PublicKey.
type SigningMethodMLDSA struct {
	name   string
	params mldsa.Parameters
}

var (
	SigningMethodMLDSA44 *SigningMethodMLDSA
	SigningMethodMLDSA65 *SigningMethodMLDSA
	SigningMethodMLDSA87 *SigningMethodMLDSA
)

func init() {
	SigningMethodMLDSA44 = &SigningMethodMLDSA{name: "ML-DSA-44", params: mldsa.MLDSA44()}
	SigningMethodMLDSA65 = &SigningMethodMLDSA{name: "ML-DSA-65", params: mldsa.MLDSA65()}
	SigningMethodMLDSA87 = &SigningMethodMLDSA{name: "ML-DSA-87", params: mldsa.MLDSA87()}

	for _, method := range []*SigningMethodMLDSA{SigningMethodMLDSA44, SigningMethodMLDSA65, SigningMethodMLDSA87} {
		jwt.RegisterSigningMethod(method.Alg(), func() jwt.SigningMethod {
			return method
		})
	}
}

func (m *SigningMethodMLDSA) Alg() string {
	return m.name
}

// Verify checks sig over signingString. The key's parameter set must match the alg,
// so an ML-DSA-44 key can never verify a token whose header says ML-DSA-87.
func (m *SigningMethodMLDSA) Verify(signingString string, sig []byte, key any) error {
	publicKey, ok := key.(*mldsa.PublicKey)
	if !ok {
		return jwt.ErrInvalidKeyType
	}

	if publicKey == nil || publicKey.Parameters() != m.params {
		return jwt.ErrInvalidKey
	}

	if err := mldsa.Verify(publicKey, []byte(signingString), sig, nil); err != nil {
		return ErrMLDSAVerification
	}

	return nil
}

// Sign returns the (hedged, randomized) ML-DSA signature of signingString.
func (m *SigningMethodMLDSA) Sign(signingString string, key any) ([]byte, error) {
	if privateKey, ok := key.(*mldsa.PrivateKey); ok && privateKey == nil {
		return nil, jwt.ErrInvalidKey
	}

	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, jwt.ErrInvalidKeyType
	}

	publicKey, ok := signer.Public().(*mldsa.PublicKey)
	if !ok {
		return nil, jwt.ErrInvalidKeyType
	}

	if publicKey.Parameters() != m.params {
		return nil, jwt.ErrInvalidKey
	}

	// nil opts: sign the message directly with an empty context, as RFC 9964 requires
	return signer.Sign(rand.Reader, []byte(signingString), nil)
}
