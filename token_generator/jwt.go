package token_generator

import (
	_ "crypto"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const accessToken = "access_token"
const refreshToken = "refresh_token"
const adminRole = "admin"

type BaseJwt struct {
	accessSecret  interface{}
	refreshSecret interface{}
	signingMethod jwt.SigningMethod
	mapClaims     *JwtMapClaims

	expiredAccess      int           // in days, default 1
	expiredAccessType  time.Duration // days, hour, minutes, seconds
	expiredRefresh     int           // in days, default 7
	expiredRefreshType time.Duration // days, hour, minutes, seconds

	origin string
	issuer string

	requestCtx *http.Request
	clientIP   string

	allowedRoles []string
	defaultRoles string
}

type JwtMapClaims struct {
	Uuid        string       `json:"uuid"`
	TokenData   TokenData    `json:"token_data"`
	UserDetails *UserDetails `json:"user_details"`
	HasuraClaim HasuraClaim  `json:"hasura_claim"`
	TwoFAModels TwoFAModels  `json:"two_fa_models"`
	jwt.RegisteredClaims
}

type TwoFAModels struct {
	TOTP         bool `json:"totp"`
	RecoveryCode bool `json:"recovery_code"`
	Email        bool `json:"email"`
}

type SignedToken struct {
	Uuid             string    `json:"uuid"`
	AccessToken      string    `json:"access_token"`
	RefreshToken     string    `json:"refresh_token"`
	AccessExpiredAt  time.Time `json:"access_expired_at"`
	RefreshExpiredAt time.Time `json:"refresh_expired_at"`
}

func NewJwt(accessSecret, refreshSecret, signedMethod string) *BaseJwt {
	base := newBaseJwt()
	base.accessSecret = []byte(accessSecret)
	base.refreshSecret = []byte(refreshSecret)
	base.signingMethod = jwt.GetSigningMethod(signedMethod)

	return base
}

// newBaseJwt returns a BaseJwt with default expiry, roles and env overrides but no
// secrets, so BaseJwk can reuse the claim building without the HMAC part.
func newBaseJwt() *BaseJwt {
	base := BaseJwt{
		expiredAccess:      1,
		expiredAccessType:  time.Hour * 24, // 24 hour or 1 day
		expiredRefresh:     7,
		expiredRefreshType: time.Hour * 24, // 24 hour or 1 day
		defaultRoles:       adminRole,
		allowedRoles:       []string{adminRole},
	}

	base.loadExpiredFromEnv()

	return &base
}

// loadExpiredFromEnv overrides the built-in expiry defaults with
// JWT_ACCESS_TOKEN_EXPIRED / JWT_ACCESS_TOKEN_EXPIRED_TYPE and
// JWT_REFRESH_TOKEN_EXPIRED / JWT_REFRESH_TOKEN_EXPIRED_TYPE (type: days, hours, minutes, seconds).
// Anything missing or invalid keeps the built-in default, and so does the whole
// override if access would outlive refresh. SetExpired still wins when called.
func (base *BaseJwt) loadExpiredFromEnv() {
	expiredAccess, accessType := base.expiredAccess, base.expiredAccessType
	expiredRefresh, refreshType := base.expiredRefresh, base.expiredRefreshType

	if value, err := strconv.Atoi(os.Getenv("JWT_ACCESS_TOKEN_EXPIRED")); err == nil && value > 0 {
		expiredAccess = value
	}
	if duration, ok := expiredTypeToDuration(os.Getenv("JWT_ACCESS_TOKEN_EXPIRED_TYPE")); ok {
		accessType = duration
	}
	if value, err := strconv.Atoi(os.Getenv("JWT_REFRESH_TOKEN_EXPIRED")); err == nil && value > 0 {
		expiredRefresh = value
	}
	if duration, ok := expiredTypeToDuration(os.Getenv("JWT_REFRESH_TOKEN_EXPIRED_TYPE")); ok {
		refreshType = duration
	}

	if time.Duration(expiredAccess)*accessType > time.Duration(expiredRefresh)*refreshType {
		return
	}

	base.expiredAccess, base.expiredAccessType = expiredAccess, accessType
	base.expiredRefresh, base.expiredRefreshType = expiredRefresh, refreshType
}

func expiredTypeToDuration(expiredType string) (time.Duration, bool) {
	switch strings.ToLower(strings.TrimSpace(expiredType)) {
	case "days", "day":
		return time.Hour * 24, true
	case "hours", "hour":
		return time.Hour, true
	case "minutes", "minute":
		return time.Minute, true
	case "seconds", "second":
		return time.Second, true
	}

	return 0, false
}

func (base *BaseJwt) SetCtx(ctx *http.Request) *BaseJwt {
	base.requestCtx = ctx
	return base
}

func (base *BaseJwt) SetOrigin(origin string) *BaseJwt {
	base.origin = origin
	return base
}

func (base *BaseJwt) SetIssuer(issuer string) *BaseJwt {
	base.issuer = issuer
	return base
}

func (base *BaseJwt) SetRoles(allowedRoles []string, defaultRoles string) *BaseJwt {
	for _, allowedRole := range allowedRoles {
		base.allowedRoles = append(base.allowedRoles, allowedRole)
	}

	if defaultRoles != "" {
		base.defaultRoles = defaultRoles
	}

	return base
}

func (base *BaseJwt) SetClientIP(clientIP string) *BaseJwt {
	base.clientIP = clientIP
	return base
}

func (base *BaseJwt) SetClaim(userDetails UserDetails) (*BaseJwt, error) {
	timeDate := time.Now()

	encryptUserDetails, err := EncryptUserDetails(userDetails)
	if err != nil {
		return nil, err
	}

	claim := JwtMapClaims{
		TokenData: TokenData{
			Origin:      base.origin,
			UserDetails: encryptUserDetails,
			AppData:     base.getAppData(),
		},
		HasuraClaim: HasuraClaim{
			AllowedRoles: base.allowedRoles,
			DefaultRole:  base.defaultRoles,
		},
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(timeDate),
			ExpiresAt: jwt.NewNumericDate(timeDate.AddDate(0, 0, 1)), // default 1 day
			Issuer:    base.issuer,
		},
		TwoFAModels: userDetails.TwoFAModels,
	}

	base.mapClaims = &claim
	return base, nil
}

func (base *BaseJwt) SetClaimApp(appData AppData) *BaseJwt {
	claim := JwtMapClaims{
		TokenData: TokenData{
			Authorized: true,
			AppData:    &appData,
		},
		RegisteredClaims: jwt.RegisteredClaims{},
	}

	base.mapClaims = &claim
	return base
}

func (base *BaseJwt) SignClaims() (signedToken *SignedToken, err error) {
	accessUuid := uuid.New().String()
	accessSignedToken, accessExpired, err := base.signClaims(accessToken, accessUuid)
	if err != nil {
		return nil, err
	}

	refreshSignedToken, refreshExpired, err := base.signClaims(refreshToken, accessUuid)
	if err != nil {
		return nil, err
	}

	token := &SignedToken{
		Uuid:             accessUuid,
		AccessToken:      accessSignedToken,
		AccessExpiredAt:  accessExpired,
		RefreshToken:     refreshSignedToken,
		RefreshExpiredAt: refreshExpired,
	}

	return token, nil
}

func (base *BaseJwt) ParseToken(typeClaims, jwtToken string) (*JwtMapClaims, error) {
	token, err := jwt.ParseWithClaims(jwtToken, &JwtMapClaims{}, func(token *jwt.Token) (interface{}, error) {
		secret := base.getSecret(typeClaims)
		return secret, nil
	})

	if err != nil {
		return nil, err
	}

	if claims, ok := token.Claims.(*JwtMapClaims); ok && token.Valid {
		if err := decryptClaimsUserDetails(claims); err != nil {
			return nil, err
		}

		return claims, nil
	}

	return nil, err
}

func decryptClaimsUserDetails(claims *JwtMapClaims) error {
	if claims.TokenData.UserDetails == "" {
		return nil
	}

	userDetails, err := DecryptUserDetails(claims.TokenData.UserDetails)
	if err != nil {
		return err
	}

	claims.UserDetails = &userDetails
	return nil
}

func (base *BaseJwt) SetExpired(expiredAccess int, accessType time.Duration, expiredRefresh int, refreshType time.Duration) (*BaseJwt, error) {
	// no expired on JWT token is a bad practice
	if expiredAccess <= 0 { // if set 0, then default is 1
		expiredAccess = base.expiredAccess
	}

	if expiredRefresh == 0 { // if set 0, then default is 7
		expiredRefresh = base.expiredRefresh
	}

	if time.Duration(expiredAccess)*accessType > time.Duration(expiredRefresh)*refreshType {
		return nil, fmt.Errorf("refresh expired should be more or equal than access expired")
	}

	base.expiredAccess = expiredAccess
	base.expiredAccessType = accessType
	base.expiredRefresh = expiredRefresh
	base.expiredRefreshType = refreshType
	return base, nil
}

func (base *BaseJwt) getAppData() *AppData {
	var appData AppData
	if base.requestCtx != nil {
		requestCtx := base.requestCtx
		appData.UserAgent = requestCtx.UserAgent()
		appData.IPList = append(appData.IPList, base.clientIP)
	}

	appData.AppName = base.origin
	return &appData
}

func (base *BaseJwt) getSecret(typeClaims string) interface{} {
	var secret interface{}
	switch typeClaims {
	case accessToken:
		secret = base.accessSecret
	case refreshToken:
		secret = base.refreshSecret
	}

	return secret
}

/*
*
All JWT uuid, must be signed with ACCESS UUID from JWT UUID
so that we can made only one refresh token for many device,
but still have one access token
*/
func (base *BaseJwt) signClaims(typeClaims string, accessUuid string) (signedToken string, expiredAt time.Time, err error) {
	expiredDate := base.getExpiredDate(typeClaims)

	mapClaims := base.mapClaims
	mapClaims.Uuid = accessUuid
	mapClaims.RegisteredClaims.ExpiresAt = jwt.NewNumericDate(expiredDate)

	token := jwt.NewWithClaims(base.signingMethod, mapClaims)
	signedToken, err = token.SignedString(base.getSecret(typeClaims))

	return signedToken, expiredDate, err
}

func (base *BaseJwt) getExpiredDate(typeClaims string) time.Time {
	timeDate := time.Now()

	var expiredTime time.Time
	switch typeClaims {
	case accessToken:
		expiredTimeType := base.expiredAccessType
		expiredTime = timeDate.Add(time.Duration(base.expiredAccess) * expiredTimeType)
	case refreshToken:
		expiredTimeType := base.expiredRefreshType
		expiredTime = timeDate.Add(time.Duration(base.expiredRefresh) * expiredTimeType)
	}

	return expiredTime
}
