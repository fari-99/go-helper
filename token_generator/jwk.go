package token_generator

import (
	"net/http"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// typ header per token, so a refresh token can't be used as an access token even though
// both are signed by the same key (RFC 9068 uses at+jwt for access tokens).
var jwkTokenTypes = map[string]string{
	accessToken:  "at+jwt",
	refreshToken: "rt+jwt",
}

// BaseJwk signs and verifies tokens with the asymmetric keys of a JwkKeySet. It has the
// same builder API as BaseJwt and reuses its claims, roles and expiry (including the
// JWT_*_EXPIRED env overrides), but:
//   - each token carries the signing key's kid, so keys can be rotated and other
//     backends can verify with the public JWKS only;
//   - each token carries TokenData.AppID (SetAppID), so you know which client app a
//     leaked token belongs to, and ParseToken can reject tokens of another app.
type BaseJwk struct {
	keys  *JwkKeySet
	base  *BaseJwt
	appID string
}

func NewJwk(keys *JwkKeySet) *BaseJwk {
	return &BaseJwk{keys: keys, base: newBaseJwt()}
}

// SetAppID sets the client app. When signing, it goes into TokenData.AppID and picks
// the app's own key if it has one. When parsing, tokens of another app are rejected,
// so pass the app resolved from X-APP-KEY here in the middleware.
func (j *BaseJwk) SetAppID(appID string) *BaseJwk {
	j.appID = appID
	return j
}

func (j *BaseJwk) SetCtx(ctx *http.Request) *BaseJwk {
	j.base.SetCtx(ctx)
	return j
}

func (j *BaseJwk) SetOrigin(origin string) *BaseJwk {
	j.base.SetOrigin(origin)
	return j
}

// SetIssuer sets iss when signing, and is enforced when parsing.
func (j *BaseJwk) SetIssuer(issuer string) *BaseJwk {
	j.base.SetIssuer(issuer)
	return j
}

func (j *BaseJwk) SetRoles(allowedRoles []string, defaultRoles string) *BaseJwk {
	j.base.SetRoles(allowedRoles, defaultRoles)
	return j
}

func (j *BaseJwk) SetClientIP(clientIP string) *BaseJwk {
	j.base.SetClientIP(clientIP)
	return j
}

func (j *BaseJwk) SetExpired(expiredAccess int, accessType time.Duration, expiredRefresh int, refreshType time.Duration) (*BaseJwk, error) {
	if _, err := j.base.SetExpired(expiredAccess, accessType, expiredRefresh, refreshType); err != nil {
		return nil, err
	}

	return j, nil
}

func (j *BaseJwk) SetClaim(userDetails UserDetails) (*BaseJwk, error) {
	if _, err := j.base.SetClaim(userDetails); err != nil {
		return nil, err
	}

	return j, nil
}

func (j *BaseJwk) SetClaimApp(appData AppData) *BaseJwk {
	j.base.SetClaimApp(appData)
	return j
}

// SignClaims signs the access and refresh token with the same key, sharing one uuid.
func (j *BaseJwk) SignClaims() (*SignedToken, error) {
	if j.base.mapClaims == nil {
		return nil, ErrJwkClaimsNotSet
	}

	// resolve once so a rotation in between can't split the pair across two keys
	key, err := j.keys.signingKey(j.appID)
	if err != nil {
		return nil, err
	}

	accessUuid := uuid.New().String()
	accessSigned, accessExpired, err := j.signClaims(key, accessToken, accessUuid)
	if err != nil {
		return nil, err
	}

	refreshSigned, refreshExpired, err := j.signClaims(key, refreshToken, accessUuid)
	if err != nil {
		return nil, err
	}

	return &SignedToken{
		Uuid:             accessUuid,
		AccessToken:      accessSigned,
		AccessExpiredAt:  accessExpired,
		RefreshToken:     refreshSigned,
		RefreshExpiredAt: refreshExpired,
	}, nil
}

// ParseToken verifies the token with the key named by its kid and checks, on top of the
// signature and expiry: the token type, the issuer (when SetIssuer was called), the app
// the key is bound to, and the app set with SetAppID.
func (j *BaseJwk) ParseToken(typeClaims, jwtToken string) (*JwtMapClaims, error) {
	expectedTyp, ok := jwkTokenTypes[typeClaims]
	if !ok {
		return nil, ErrJwkUnknownTokenTyp
	}

	options := []jwt.ParserOption{
		jwt.WithValidMethods(j.keys.Algs()),
		jwt.WithExpirationRequired(),
	}
	if j.base.issuer != "" {
		options = append(options, jwt.WithIssuer(j.base.issuer))
	}

	claims := &JwtMapClaims{}
	token, err := jwt.ParseWithClaims(jwtToken, claims, j.keys.Keyfunc, options...)
	if err != nil {
		return nil, err
	}

	if typ, _ := token.Header["typ"].(string); typ != expectedTyp {
		return nil, ErrJwkTokenType
	}

	kid, _ := token.Header["kid"].(string)
	key, ok := j.keys.Get(kid)
	if !ok { // removed between verify and now
		return nil, ErrJwkKeyNotFound
	}

	if key.AppID != "" && claims.TokenData.AppID != key.AppID {
		return nil, ErrJwkAppMismatch
	}

	if j.appID != "" && claims.TokenData.AppID != j.appID {
		return nil, ErrJwkAppMismatch
	}

	if err := decryptClaimsUserDetails(claims); err != nil {
		return nil, err
	}

	return claims, nil
}

func (j *BaseJwk) signClaims(key JwkKey, typeClaims, accessUuid string) (string, time.Time, error) {
	expiredDate := j.base.getExpiredDate(typeClaims)

	// copy so the access and refresh token don't share one mutated claims value
	claims := *j.base.mapClaims
	claims.Uuid = accessUuid
	claims.ExpiresAt = jwt.NewNumericDate(expiredDate)
	if claims.IssuedAt == nil {
		claims.IssuedAt = jwt.NewNumericDate(time.Now())
	}
	if claims.Issuer == "" {
		claims.Issuer = j.base.issuer
	}
	if j.appID != "" {
		claims.TokenData.AppID = j.appID
	}

	token := jwt.NewWithClaims(jwt.GetSigningMethod(key.Alg), &claims)
	token.Header["kid"] = key.Kid
	token.Header["typ"] = jwkTokenTypes[typeClaims]

	signed, err := token.SignedString(key.Private)
	return signed, expiredDate, err
}
