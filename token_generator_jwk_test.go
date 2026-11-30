package gohelper

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fari-99/go-helper/token_generator"
	"github.com/golang-jwt/jwt/v5"
)

func newActiveKey(t *testing.T, keys *token_generator.JwkKeySet, alg, appID string) *token_generator.JwkKey {
	t.Helper()

	key, err := token_generator.GenerateJwkKey(alg)
	if err != nil {
		t.Fatalf("generate %s key: %v", alg, err)
	}

	key.AppID = appID
	if err := keys.Add(key); err != nil {
		t.Fatalf("add key: %v", err)
	}
	if err := keys.SetActive(key.Kid); err != nil {
		t.Fatalf("set active: %v", err)
	}

	return key
}

func signJwk(t *testing.T, keys *token_generator.JwkKeySet, appID string) *token_generator.SignedToken {
	t.Helper()

	signer, err := token_generator.NewJwk(keys).
		SetIssuer("current_app_name").
		SetOrigin("app_name_ask_for_auth").
		SetAppID(appID).
		SetClaim(userDetails)
	if err != nil {
		t.Fatalf("set claim: %v", err)
	}

	tokens, err := signer.SignClaims()
	if err != nil {
		t.Fatalf("sign claims: %v", err)
	}

	return tokens
}

func TestJwkSignAndParse(t *testing.T) {
	for _, alg := range []string{"ES256", "EdDSA", "RS256"} {
		t.Run(alg, func(t *testing.T) {
			keys := token_generator.NewJwkKeySet()
			key := newActiveKey(t, keys, alg, "")
			tokens := signJwk(t, keys, "android")

			verifier := token_generator.NewJwk(keys).SetIssuer("current_app_name").SetAppID("android")

			access, err := verifier.ParseToken("access_token", tokens.AccessToken)
			if err != nil {
				t.Fatalf("parse access: %v", err)
			}
			refresh, err := verifier.ParseToken("refresh_token", tokens.RefreshToken)
			if err != nil {
				t.Fatalf("parse refresh: %v", err)
			}

			if access.Uuid != tokens.Uuid || refresh.Uuid != tokens.Uuid {
				t.Errorf("uuid mismatch: access=%q refresh=%q want %q", access.Uuid, refresh.Uuid, tokens.Uuid)
			}
			if access.TokenData.AppID != "android" {
				t.Errorf("app id = %q, want android", access.TokenData.AppID)
			}
			if access.UserDetails == nil || access.UserDetails.Email != userDetails.Email {
				t.Errorf("expected decrypted user details with email %q", userDetails.Email)
			}

			header, _, _ := jwt.NewParser().ParseUnverified(tokens.AccessToken, &jwt.RegisteredClaims{})
			if header.Header["kid"] != key.Kid || header.Header["typ"] != "at+jwt" {
				t.Errorf("unexpected header %v", header.Header)
			}
		})
	}
}

func TestJwkRejects(t *testing.T) {
	keys := token_generator.NewJwkKeySet()
	newActiveKey(t, keys, "ES256", "")
	tokens := signJwk(t, keys, "android")

	t.Run("refresh token used as access token", func(t *testing.T) {
		_, err := token_generator.NewJwk(keys).ParseToken("access_token", tokens.RefreshToken)
		if !errors.Is(err, token_generator.ErrJwkTokenType) {
			t.Fatalf("err = %v, want ErrJwkTokenType", err)
		}
	})

	t.Run("token of another app", func(t *testing.T) {
		_, err := token_generator.NewJwk(keys).SetAppID("web").ParseToken("access_token", tokens.AccessToken)
		if !errors.Is(err, token_generator.ErrJwkAppMismatch) {
			t.Fatalf("err = %v, want ErrJwkAppMismatch", err)
		}
	})

	t.Run("wrong issuer", func(t *testing.T) {
		_, err := token_generator.NewJwk(keys).SetIssuer("someone_else").ParseToken("access_token", tokens.AccessToken)
		if !errors.Is(err, jwt.ErrTokenInvalidIssuer) {
			t.Fatalf("err = %v, want ErrTokenInvalidIssuer", err)
		}
	})

	t.Run("signed by a key not in the set", func(t *testing.T) {
		other := token_generator.NewJwkKeySet()
		newActiveKey(t, other, "ES256", "")
		foreign := signJwk(t, other, "android")

		_, err := token_generator.NewJwk(keys).ParseToken("access_token", foreign.AccessToken)
		if !errors.Is(err, token_generator.ErrJwkKeyNotFound) {
			t.Fatalf("err = %v, want ErrJwkKeyNotFound", err)
		}
	})

	t.Run("HS256 signed with the public key (alg confusion)", func(t *testing.T) {
		header, _, _ := jwt.NewParser().ParseUnverified(tokens.AccessToken, &jwt.RegisteredClaims{})
		kid := header.Header["kid"].(string)
		key, _ := keys.Get(kid)
		public, _ := key.MarshalPublic()

		forged := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		})
		forged.Header["kid"] = kid
		forged.Header["typ"] = "at+jwt"
		forgedToken, _ := forged.SignedString(public)

		if _, err := token_generator.NewJwk(keys).ParseToken("access_token", forgedToken); err == nil {
			t.Fatal("expected forged HS256 token to be rejected")
		}
	})

	t.Run("expired", func(t *testing.T) {
		signer, _ := token_generator.NewJwk(keys).SetClaim(userDetails)
		signer, _ = signer.SetExpired(1, time.Nanosecond, 1, time.Nanosecond)
		expired, err := signer.SignClaims()
		if err != nil {
			t.Fatalf("sign: %v", err)
		}

		time.Sleep(time.Millisecond)
		_, err = token_generator.NewJwk(keys).ParseToken("access_token", expired.AccessToken)
		if !errors.Is(err, jwt.ErrTokenExpired) {
			t.Fatalf("err = %v, want ErrTokenExpired", err)
		}
	})
}

func TestJwkRotation(t *testing.T) {
	keys := token_generator.NewJwkKeySet()
	oldKey := newActiveKey(t, keys, "ES256", "")
	oldTokens := signJwk(t, keys, "")

	newActiveKey(t, keys, "ES256", "")
	newTokens := signJwk(t, keys, "")

	verifier := token_generator.NewJwk(keys)
	if _, err := verifier.ParseToken("access_token", oldTokens.AccessToken); err != nil {
		t.Fatalf("old token should still verify during rotation: %v", err)
	}

	keys.Remove(oldKey.Kid)
	if _, err := verifier.ParseToken("access_token", oldTokens.AccessToken); !errors.Is(err, token_generator.ErrJwkKeyNotFound) {
		t.Fatalf("old token after removal: err = %v, want ErrJwkKeyNotFound", err)
	}
	if _, err := verifier.ParseToken("access_token", newTokens.AccessToken); err != nil {
		t.Fatalf("new token should verify: %v", err)
	}
}

func TestJwkPerAppKeyRevocation(t *testing.T) {
	keys := token_generator.NewJwkKeySet()
	newActiveKey(t, keys, "ES256", "")                      // default, used by web
	androidKey := newActiveKey(t, keys, "ES256", "android") // android's own key

	androidTokens := signJwk(t, keys, "android")
	webTokens := signJwk(t, keys, "web")

	header, _, _ := jwt.NewParser().ParseUnverified(androidTokens.AccessToken, &jwt.RegisteredClaims{})
	if header.Header["kid"] != androidKey.Kid {
		t.Fatalf("android token should be signed by the android key")
	}

	// android leaked: drop its key, web keeps working
	keys.Remove(androidKey.Kid)

	verifier := token_generator.NewJwk(keys)
	if _, err := verifier.ParseToken("access_token", androidTokens.AccessToken); err == nil {
		t.Fatal("android token should be revoked")
	}
	if _, err := verifier.ParseToken("access_token", webTokens.AccessToken); err != nil {
		t.Fatalf("web token should still verify: %v", err)
	}
}

func TestJwkKeyMarshalling(t *testing.T) {
	key, err := token_generator.GenerateJwkKey("ES256")
	if err != nil {
		t.Fatal(err)
	}

	private, err := key.MarshalPrivate()
	if err != nil {
		t.Fatal(err)
	}

	parsed, err := token_generator.ParseJwkKey(private)
	if err != nil {
		t.Fatalf("parse private jwk: %v", err)
	}
	if parsed.Kid != key.Kid || parsed.Private == nil {
		t.Fatalf("round trip lost kid or private part")
	}

	keys := token_generator.NewJwkKeySet()
	if err := keys.Add(parsed); err != nil {
		t.Fatal(err)
	}
	if err := keys.SetActive(parsed.Kid); err != nil {
		t.Fatal(err)
	}

	jwks, err := keys.PublicJWKS()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(jwks), parsed.Kid) || strings.Contains(string(jwks), `"d"`) {
		t.Fatalf("public jwks should contain the kid and no private part: %s", jwks)
	}

	public, _ := key.MarshalPublic()
	verifyOnly, err := token_generator.ParseJwkKey(public)
	if err != nil {
		t.Fatalf("parse public jwk: %v", err)
	}
	if verifyOnly.Private != nil {
		t.Fatal("public jwk should parse without a private part")
	}
	if err := keys.Add(&token_generator.JwkKey{Kid: "x", Alg: "HS256", Public: verifyOnly.Public}); !errors.Is(err, token_generator.ErrJwkUnsupportedAlg) {
		t.Fatalf("HS256 should be refused, got %v", err)
	}
}
