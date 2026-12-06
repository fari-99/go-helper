# go-helper
collection of functions to help my project

```sh
go get github.com/fari-99/go-helper
```

Most packages are configured through environment variables (see
[Environment variables](#environment-variables)). Importing the root package, or
`storages` (which imports it), also loads a `.env` file from the working directory
through `godotenv/autoload`.

## Packages

| Package | Import path | What it does |
|---|---|---|
| [root](#root-package-gohelper) | `github.com/fari-99/go-helper` | Slice/time/random/password helpers, FTP/SFTP upload, Redis login sessions |
| [activity_logs](#activity_logs) | `.../activity_logs` (package `activitylog`) | Audit logs for gorm create/update/delete, as JSON lines |
| [crypts](#crypts) | `.../crypts` | AES-GCM data encryption, file encryption, RSA encrypt/sign |
| [payment_gateways](#payment_gateways) | `.../payment_gateways` | Invoices through Xendit, iPay88 and Flip |
| [rabbitmq](#rabbitmq) | `.../rabbitmq` | Publisher and consumer with auto reconnect and retry |
| [storages](#storages) | `.../storages` | Multipart file upload to local disk, S3 or GCS, plus presigned URLs |
| [wsstorage](#wsstorage) | `.../wsstorage` | Streaming upload of an `io.Reader` to local disk, S3 or GCS |
| [token_generator](#token_generator) | `.../token_generator` | Access/refresh tokens with JWT (HMAC) or JWK (asymmetric keys) |
| [ws_auth](#ws_auth) | `.../ws_auth` | Short-lived, encrypted, Redis-backed tokens for WebSocket uploads |

---

## Root package (`gohelper`)

```go
import gohelper "github.com/fari-99/go-helper"
```

### Utilities

```go
found, idx, _ := gohelper.InArray([]string{"a", "b"}, "b") // true, 1

// for a slice of structs, pass a predicate
found, idx, _ = gohelper.InArrayComplex(items, func(v any) bool { return v.(Item).ID == 3 })

t, err := gohelper.AddTime(time.Now(), 2, "weeks") // seconds, minutes, hours, days, weeks, months, years

s := gohelper.GenerateRandString(32, "alphanum") // alphanum, alpha, number; uses crypto/rand
```

### Passwords

```go
hash, err := gohelper.GeneratePassword(gohelper.Passwords{
	Email: "a@b.com", Username: "andi", Password: input,
}, 15)
// verify later with bcrypt.CompareHashAndPassword([]byte(*hash), []byte(input))
```

`GeneratePassword` rejects weak passwords (zxcvbn score of 2 or lower, with the email
and username counted as known words) and requires a bcrypt cost of at least 15.

### FTP / SFTP upload

```go
err := gohelper.BaseHelperFtp(false).
	SetCredential(gohelper.FtpCredential{
		FtpHost: "files.example.com", FtpPort: "22",
		SshUser: "user", SshPassword: "pass", // or SshKeyFile: "/path/key.pem"
	}).
	SetFtpFile("/upload", "report.csv").
	SendFile("/tmp/report.csv") // a path, *os.File or *bytes.Buffer
```

The protocol depends on the port:

- `21` and `990` use plain FTP with `FtpUser` / `FtpPassword`. FTPS (TLS) is not supported.
- `22` uses SFTP.
- Any other port uses SFTP when an SSH user and password are set, and FTP otherwise.

SFTP does not verify the server's host key. `BaseHelperFtp(true)` ignores the given
credentials and target, and uses the `FTP_TEST_*` variables instead.

### Redis login sessions

These functions track a user's logged-in devices in Redis. Each session is keyed by the
token `uuid`, and a sorted set per username holds the uuids, scored by expiry time.

| Function | Purpose |
|---|---|
| `SetupLoginSession(ctx, rdb, username, data)` | Store a new session. Fails when the user already has `TOTAL_LOGIN_SESSION` active sessions |
| `RemoveRedisSession(ctx, rdb, username, uuid)` | Log out one session |
| `DeleteAllSession(ctx, rdb, username, currentUuid)` | Log out every session except the current one |
| `CheckToken(ctx, rdb, username, uuid)` | Whether the access and refresh sessions still exist |
| `GetAllSessions`, `GetCurrentUser`, `GetCurrentUserRefresh` | Read the stored session details |
| `SetFamily`, `CheckFamily` | Refresh token rotation: detect a refresh token used twice and revoke the session created from it |

For WebSocket upload tokens, use [`ws_auth`](#ws_auth) instead.

---

## activity_logs

```go
import activitylog "github.com/fari-99/go-helper/activity_logs"
```

Writes an audit entry for every data change. Register the gorm callbacks once and
every `Create`, `Update` and `Delete` is logged:

```go
if err := activitylog.RegisterCallbacks(db); err != nil { ... }

db.Set(activitylog.CurrentUserIDKey, userID).Create(&user)  // actor = userID
db.Set(activitylog.CurrentUserCtxKey, ctx).Save(&user)      // system flow, actor = 0
```

Without either key, the actor is `0` and a warning is logged. You can also log by hand:

```go
activitylog.LogActivity(actorID, activitylog.ActionUpdate, "users", user.ID,
	map[string]any{"email": oldEmail},
	map[string]any{"email": newEmail})
```

Behavior:

- Updates and deletes capture the old row before the change, inside the same transaction.
- Operations on a WHERE condition or a slice are logged as `BULK_CREATE`, `BULK_UPDATE`
  or `BULK_DELETE`. These record the executed SQL, with its arguments redacted, instead
  of a row ID.
- Keys containing `password`, `salt`, `token`, `secret`, `otp`, `pin`, `credential` or
  `private_key` are removed, including nested ones (`RemoveSensitive`).
- Logging never returns an error and recovers from panics, so it can't break the
  database operation.

Each entry is one JSON line, written with the standard `log` package:

```json
{"log_name":"UPDATE","data":{"created_at":"…","updated_at":"…","payload":{"timestamp":"…","actor_user_id":7,"action":"UPDATE","entity":"users","entity_id":3,"old_data":{…},"new_data":{…}}}}
```

`log` writes to stderr with a date prefix by default. For clean JSON lines on stdout
(for example for Fluentd), call `log.SetOutput(os.Stdout)` and `log.SetFlags(0)`.

---

## crypts

```go
import "github.com/fari-99/go-helper/crypts"

enc := crypts.NewEncryptionBase().SetPassphrase(passphrase)
```

| Method | Algorithm | Notes |
|---|---|---|
| `Encrypt(data)` / `Decrypt(data)` | AES-256-GCM, key = SHA-256(passphrase) | Output is base64url unless `SetEncodeBase64(false)` |
| `EncryptFile(in, out)` / `DecryptFile(in, out)` | AES-256-CTR + HMAC-SHA256 | Streams the file. `DecryptFile` writes the output before it checks the HMAC, so delete the output if it returns an error |
| `GenerateRSAKey(bits)` | RSA, PKCS#1, base64url | Default 2048 bits |
| `EncryptRSA(msg)` / `DecryptRSA(msg)` | RSA-OAEP SHA-256 | The passphrase is used as the OAEP label. Keys come from `SetRsaPublicKey` / `SetRsaPrivateKey` or env |
| `SignData(msg)` / `VerifyData(msg, sig)` | RSA-PSS SHA-256 | Keys come from `SetSignPrivateKey` / `SetSignPublicKey` or env |

```go
ciphertext, err := enc.Encrypt([]byte("hello"))
plaintext, err := enc.Decrypt(ciphertext)

keys, _ := enc.GenerateRSAKey(3072)
signature, _ := enc.SetSignPrivateKey(keys.PrivateKey).SignData("message")
ok, _ := enc.SetSignPublicKey(keys.PublicKey).VerifyData("message", []byte(signature))
```

`SetUseRandomness(false, key)` makes the nonce fixed. Use it only in tests: reusing a
GCM nonce with the same key breaks the encryption.

---

## payment_gateways

```go
import (
	pg "github.com/fari-99/go-helper/payment_gateways"
	"github.com/fari-99/go-helper/payment_gateways/models"
)

invoice, err := pg.CreateInvoice(models.Transactions{
	TransactionUuid:  trxUuid,
	PaymentGatewayID: pg.XenditID, // XenditID, Ipay88ID, FlipID
	// ... items, users, addresses, payment methods
})

details, err := pg.GetDetails(pg.XenditID, invoice.Identifier)
```

`CreateInvoice` returns a gateway-neutral `models.Invoices` with the invoice number,
total, expiry, redirect URL and the raw gateway response.

| Gateway | Required on `Transactions` | Callback check | Notes |
|---|---|---|---|
| Xendit | `TransactionUsers`, `TransactionBillingAddress` | `xendit_helpers.NewXenditHelpers(uuid).CheckCallbackToken(token)` | Uses virtual accounts when no payment method is given. Adds a 5000 admin fee |
| iPay88 | `TransactionUsers`, `TransactionBillingAddress`, `TransactionShippingAddress` | — | Set `IPAY88_TEST=true` for sandbox. Adds a 5000 admin fee. `GetDetails` is not implemented (panics) |
| Flip | `TransactionUsers` | `flip_helpers.NewAcceptPayments(nil).ConfirmCallback(token)` | The customer picks the payment method on Flip's page |

`GetPaymentGateways()` lists the gateways. `GetPaymentGatewayMethod(id)` lists the
payment methods of one gateway. The Xendit and Flip constructors panic when their
required env vars are missing, so a misconfigured deploy fails on the first call.

---

## rabbitmq

```go
import "github.com/fari-99/go-helper/rabbitmq"
```

`NewBaseQueue` connects to `RABBIT_*` and retries every 5 seconds until it succeeds.
An empty exchange or queue name falls back to `DEFAULT_EXCHANGE` / `DEFAULT_QUEUE_NAME`.

Publisher:

```go
queue := rabbitmq.NewBaseQueue("", "orders").AddPublisher(nil, nil) // nil = defaults
err := queue.Publish(`{"event_type":"order-created","date":"2026-11-29T10:00:00Z","data":{"id":1}}`)
errs := queue.BatchPublish(messages)
```

Messages are published to the exchange with the queue name as the routing key.

Consumer on a queue:

```go
queue := rabbitmq.NewBaseQueue("", "orders").
	SetupQueue(&rabbitmq.QueueDeclareConfig{Durable: true}, nil).
	AddConsumer(false)

queue.Consume(func(msg rabbitmq.ConsumerHandlerData) {
	// msg.EventType, msg.Date, msg.Data
})
queue.WaitForSignalAndShutdown() // blocks until SIGINT/SIGTERM, then drains and closes
```

Consumer bound to an exchange:

```go
queue := rabbitmq.NewBaseQueue("events", "orders-service").
	SetupQueue(&rabbitmq.QueueDeclareConfig{Durable: true}, nil).
	SetupQueueBind(&rabbitmq.QueueBindConfig{RoutingKey: ""}).
	SetupExchange(&rabbitmq.ExchangeDeclareConfig{Kind: amqp.ExchangeFanout, Durable: true}).
	AddConsumerExchange(false)
```

Behavior:

- The message body is decoded into `ConsumerHandlerData` (`event_type`, `date`, `data`).
- The connection reconnects by itself when it drops. A publisher gives up after 3 attempts.
- With `AutoAck: false` (the default), a message is acked after the handler returns.
- If the handler panics, the message is republished with an `x-retry` header, up to 3
  times. After that it is rejected, which sends it to the dead letter exchange when the
  queue has one. `SetCustomRetry` replaces this behavior.

---

## storages

```go
import "github.com/fari-99/go-helper/storages"
```

Uploads a `multipart.FileHeader` to local disk (default), S3 or GCS. Files are stored
at `<base path>/<file type>/YYYY/MM/DD/<md5 name><ext>`.

```go
storage := storages.NewStorageBase(fileHeader, "avatars").SetContext(ctx)
storage.SetAwsS3(nil)     // nil = read S3_* env; or pass &storages.S3Setup{...}
// storage.SetGoogleGCS(nil) // nil = read GCS_* env

result, err := storage.UploadFiles() // Type, Path, Filename, Mime, OriginalFilename

file, err := storage.GetFiles(result.Type, result.Path, result.Filename)
url, err := storage.PreSignGetFiles(result.Type, result.Path, result.Filename) // S3/GCS, 15 minutes
form, err := storage.PresignUploadFiles(storages.PresignUploadConfig{...})     // S3 POST form
```

- The MIME type is detected from the file content.
- PNG, GIF and JPEG images are re-encoded as JPEG at quality 80. File types listed in
  `storage.NonScaledTypes` (comma separated, for example `"banners,products"`) use quality 100.
- Audio and video files without magic bytes are typed by their extension.
- `SetGoogleGCS` sets `GOOGLE_APPLICATION_CREDENTIALS` for the whole process.
- `AvailableImageSize(w, h)` and `GetImageDimensions("500x500")` check an allowed list of
  image sizes.

For large files or WebSocket streams, use [`wsstorage`](#wsstorage). It doesn't buffer
the file and doesn't re-encode images.

---

## wsstorage

```go
import "github.com/fari-99/go-helper/wsstorage"

result, err := wsstorage.Upload(ctx, wsstorage.ConfigFromEnv(), "videos", "clip.mp4", body, 500<<20)
```

Streams an `io.Reader` to the backend chosen by `STORAGE_DRIVER` (`local`, `s3` or
`gcs`), without loading it into memory or a temp file.

- Paths and file names follow the `storages` layout, so `storages.GetFiles` can read the
  files back.
- A body larger than `maxBytes` returns `ErrFileTooLarge`, and nothing is stored. Use
  `maxBytes <= 0` for no limit.
- An empty body returns `ErrEmptyFile`. A file type that isn't a safe path segment
  (`[A-Za-z0-9_-]{1,64}`) returns `ErrInvalidType`. Check it first with `ValidFileType`.
- The MIME type is detected from the first bytes, never taken from the client. Content is
  stored as is.
- `Result.Size` is the number of bytes stored.

---

## token_generator

Issues and verifies access/refresh token pairs. Both tokens of a pair share one `uuid`,
and the user details inside the token are encrypted.

Two signers are available, with the same builder API:

| | `NewJwt` | `NewJwk` |
|---|---|---|
| Signing | HMAC (`HS256`/`HS512`), one shared secret | Asymmetric (`ES256` recommended, `EdDSA`, `RS*`, `PS*`, post-quantum `ML-DSA-44/65/87`) |
| Who can verify | Only whoever holds the secret, so that party can also sign | Anyone with the public key (JWKS), and they can't sign |
| Key rotation | Change the secret, which invalidates every token | Several keys live side by side, chosen by the `kid` header |
| Client app tracking | — | `app_id` claim, checked against `X-APP-KEY` |
| Revoking one app | — | Remove that app's key |

Use `NewJwk` for anything new, especially when several client apps (Android, iOS, web,
other backends) talk to the same backend.

### Environment

| Variable | Used by | Description |
|---|---|---|
| `USER_DETAILS_PASSPHRASE` | both | Passphrase that encrypts the user details inside the token |
| `JWT_ACCESS_TOKEN_EXPIRED` / `JWT_ACCESS_TOKEN_EXPIRED_TYPE` | both | Access token lifetime, default `1` `days` |
| `JWT_REFRESH_TOKEN_EXPIRED` / `JWT_REFRESH_TOKEN_EXPIRED_TYPE` | both | Refresh token lifetime, default `7` `days` |

`*_TYPE` is one of `days`, `hours`, `minutes` or `seconds`. If a value is invalid, or the
access token would outlive the refresh token, the defaults are used. A call to
`SetExpired` overrides all of these.

### JWT (HMAC)

```go
signer, err := token_generator.NewJwt(accessSecret, refreshSecret, "HS512").
	SetIssuer("my-backend").
	SetOrigin("web").
	SetClaim(userDetails)
tokens, err := signer.SignClaims()

claims, err := token_generator.NewJwt(accessSecret, refreshSecret, "HS512").
	ParseToken("access_token", tokens.AccessToken)
```

Use secrets of at least 43 characters (256 bit).

### JWK (asymmetric keys)

#### 1. Create a key (once, or on each rotation)

```go
key, err := token_generator.GenerateJwkKey("ES256") // kid = RFC 7638 thumbprint
privateJSON, err := key.MarshalPrivate()            // store this encrypted, e.g. with crypts
```

Private keys stay on the backend that issues tokens. Never put them in a client app.

#### 2. Load the key set at startup

```go
keys := token_generator.NewJwkKeySet()

key, err := token_generator.ParseJwkKey(privateJSON)
err = keys.Add(key)
err = keys.SetActive(key.Kid) // signing key
```

`JwkKeySet` is safe for concurrent use, so keys can be added or removed while requests
are being verified.

#### 3. Issue tokens

```go
signer, err := token_generator.NewJwk(keys).
	SetIssuer("my-backend").
	SetAppID(app.ID). // the app resolved from X-APP-KEY
	SetCtx(r).
	SetClientIP(clientIP).
	SetClaim(userDetails)
tokens, err := signer.SignClaims()
```

#### 4. Verify in the middleware

```go
app := apps.Lookup(r.Header.Get("X-APP-KEY")) // your table; reject unknown or disabled apps

claims, err := token_generator.NewJwk(keys).
	SetIssuer("my-backend").
	SetAppID(app.ID).
	ParseToken("access_token", bearerToken)
```

`ParseToken` checks:

- the signature, with the key named by the token's `kid`
- that the alg is one of the key set's algs, so a token signed with `none` or `HS256` (alg confusion) is rejected
- `exp` (required) and `iss` (when `SetIssuer` is called)
- the token type (`typ`: `at+jwt` / `rt+jwt`), so a refresh token is not accepted as an access token
- `app_id` against `SetAppID`, and against the key's `AppID` when the key is bound to one app

| Error | Meaning |
|---|---|
| `ErrJwkKeyNotFound` | Unknown or removed `kid` |
| `ErrJwkTokenType` | Refresh token used as access token, or the reverse |
| `ErrJwkAppMismatch` | Token issued to another app |
| `ErrJwkNoSigningKey` | `SetActive` was never called, or the active key was removed |
| `jwt.ErrTokenExpired`, `jwt.ErrTokenInvalidIssuer`, … | Standard `golang-jwt` errors |

#### Rotating keys

1. `Add` the new key, then `SetActive` it. New tokens are signed with the new key.
2. Keep the old key in the set. Its tokens still verify.
3. `Remove` the old key once its longest-lived token (the refresh token) has expired.

#### Per-app keys

A key can be bound to one client app. That app's tokens are signed with its own key,
and every other app keeps using the default key:

```go
androidKey, _ := token_generator.GenerateJwkKey("ES256")
androidKey.AppID = "android"
keys.Add(androidKey)
keys.SetActive(androidKey.Kid) // becomes active for "android" only
```

If the Android app leaks, `keys.Remove(androidKey.Kid)` revokes every Android token at
once and leaves the other apps alone. Without per-app keys, you can do the same by
disabling the app in your `X-APP-KEY` lookup.

#### Sharing the public keys

```go
jwks, err := keys.PublicJWKS() // serve at /.well-known/jwks.json
```

Other backends can verify your tokens with these keys. A JWKS contains no private key
material.

#### Post-quantum keys (ML-DSA)

RSA, ECDSA (`ES*`) and EdDSA could be broken by a large quantum computer. ML-DSA
(FIPS 204) is the NIST post-quantum signature scheme, and `NewJwk` supports it with the
JOSE names from RFC 9964:

| Alg | Security level | Public key | Signature |
|---|---|---|---|
| `ML-DSA-44` | NIST category 2 | 1312 bytes | 2420 bytes |
| `ML-DSA-65` | NIST category 3 (recommended) | 1952 bytes | 3309 bytes |
| `ML-DSA-87` | NIST category 5 | 2592 bytes | 4627 bytes |

It needs Go 1.27 or later (`crypto/mldsa`). Nothing else changes: issuing, verifying,
rotating, per-app keys and the JWKS all work as above.

**Create the key pair** with a small one-off program. Put it in the service that imports
go-helper and issues the tokens, not in go-helper itself, for example
`cmd/tasks/genkey/main.go` in that service:

```go
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/fari-99/go-helper/token_generator"
)

func main() {
	key, err := token_generator.GenerateJwkKey("ML-DSA-65")
	if err != nil {
		log.Fatal(err)
	}

	private, err := key.MarshalPrivate() // the private JWK, keep it secret
	if err != nil {
		log.Fatal(err)
	}

	public, err := key.MarshalPublic() // the public JWK, safe to share
	if err != nil {
		log.Fatal(err)
	}

	if err := os.WriteFile("mldsa_private.jwk.json", private, 0o600); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("mldsa_public.jwk.json", public, 0o644); err != nil {
		log.Fatal(err)
	}

	fmt.Println("kid:", key.Kid)
}
```

```sh
go run ./cmd/tasks/genkey   # from the service's root
```

The files are JWKs with key type `AKP` (RFC 9964). The private one holds the 32-byte seed
in `priv`; the public one only has `pub`:

```json
{"use":"sig","kty":"AKP","kid":"Xq3…","alg":"ML-DSA-65","pub":"q1Vh…","priv":"3Jf9…"}
```

Store the private JWK the same way as any other private key (secret manager, or encrypted
with `crypts`), and delete the local file once it is stored. Then load it at startup
exactly as in step 2:

```go
key, err := token_generator.ParseJwkKey(privateJSON) // alg and kid come from the JWK
err = keys.Add(key)
err = keys.SetActive(key.Kid)
```

A backend that only verifies loads `mldsa_public.jwk.json` (or your
`/.well-known/jwks.json`) with `ParseJwkKey` and `Add`, without `SetActive`.

**Moving from `ES256` to ML-DSA** is a normal rotation: `Add` and `SetActive` the ML-DSA
key, keep the old key until its refresh tokens expire, then `Remove` it.

Things to check before switching:

- **Token size.** An `ML-DSA-65` token is about 5 KB, against about 1 KB with `ES256`.
  Check your header and cookie limits (a single cookie is limited to 4 KB, and many
  proxies cap headers at 8 KB).
- **Every verifier must support ML-DSA.** A backend on another JWT library may not
  understand `alg: ML-DSA-65` or key type `AKP` in the JWKS yet. Golang-jwt doesn't
  support it on its own; this package registers the signing methods
  (`token_generator.SigningMethodMLDSA44/65/87`), so importing `token_generator` is enough.
- **HMAC (`NewJwt`) doesn't need this.** Quantum attacks don't break `HS256`/`HS512` the
  way they break RSA and elliptic curves; a secret of 256 bits or more stays safe.

#### A note on `X-APP-KEY`

For Android, iOS and web, `X-APP-KEY` identifies the app. It is not a secret: anything
shipped inside an APK, IPA or JS bundle can be extracted. Use it for app status, rate
limits and attribution. Only backend-to-backend clients can keep a real credential, so
only they should get one.

---

## ws_auth

```go
import "github.com/fari-99/go-helper/ws_auth"

auth := ws_auth.NewService(redisClient, ws_auth.ConfigFromEnv()) // panics on missing secrets
```

Short-lived token pairs for WebSocket uploads. The tokens are HMAC JWTs, encrypted with
AES-GCM before they reach the client, and each one is valid only while its Redis
record exists.

```go
pair, err := auth.Issue(ctx, r, user) // new session family

session, expiresAt, err := auth.Authenticate(ctx, pair.AccessToken)

pair, session, err = auth.Renew(ctx, r, pair.RefreshToken)
// ErrTokenReused: this refresh token was already used, so the whole family is revoked

alive := auth.SessionAlive(ctx, session.FamilyID) // check periodically on an open socket

ok, err := auth.AllowTokenRequest(ctx, "user:"+user.ID) // per-minute limit for issue/renew

release, ok, err := auth.AcquireUpload(ctx, user.ID) // concurrent upload cap per user
if ok {
	defer release()
}
```

- Each renewal replaces the token pair. Using a refresh token a second time revokes the
  whole session family.
- `WS_TOKEN_ENCRYPTION_KEY_PREVIOUS` is still accepted for decryption, so the encryption
  key can be rotated without logging users out.
- The upload counter has a TTL, so a crashed process can't lock a user out.

---

## Environment variables

| Variable | Package | Description |
|---|---|---|
| `USER_DETAILS_PASSPHRASE` | token_generator | Encrypts the user details inside tokens |
| `JWT_ACCESS_TOKEN_EXPIRED`, `JWT_ACCESS_TOKEN_EXPIRED_TYPE` | token_generator | Access token lifetime (default `1` `days`) |
| `JWT_REFRESH_TOKEN_EXPIRED`, `JWT_REFRESH_TOKEN_EXPIRED_TYPE` | token_generator | Refresh token lifetime (default `7` `days`) |
| `WS_JWT_ACCESS_SECRET`, `WS_JWT_REFRESH_SECRET` | ws_auth | HMAC secrets (required) |
| `JWT_HMAC_HASH` | ws_auth | Signing method, for example `HS512` |
| `WS_TOKEN_ENCRYPTION_KEY` | ws_auth | Encrypts tokens sent to the client (required) |
| `WS_TOKEN_ENCRYPTION_KEY_PREVIOUS` | ws_auth | Previous key, accepted for decryption only |
| `WS_ACCESS_TOKEN_TTL_MINUTES` | ws_auth | Default `5` |
| `WS_REFRESH_TOKEN_TTL_MINUTES` | ws_auth | Default `30` |
| `WS_RENEW_GRACE_SECONDS` | ws_auth | Default `30` |
| `WS_UPLOAD_MAX_CONCURRENT` | ws_auth | Concurrent uploads per user, default `3` |
| `WS_UPLOAD_COUNTER_TTL_MINUTES` | ws_auth | Default `120` |
| `WS_TOKEN_RATE_LIMIT_PER_MIN` | ws_auth | Default `10` |
| `TOTAL_LOGIN_SESSION` | root (sessions) | Maximum active sessions per user |
| `FTP_TEST_HOST`, `FTP_PORT`, `FTP_TEST_USERNAME`, `FTP_TEST_PASSWORD`, `FTP_AUTH_FILE_LOCATION`, `FTP_TEST_AUTH_FILE`, `FTP_TEST_LOCATION`, `FTP_LOCAL_TEST` | root (ftp) | Used only by `BaseHelperFtp(true)` |
| `PUBLIC_KEY_RSA_ENCRYPT`, `PRIVATE_KEY_RSA_ENCRYPT` | crypts | Default RSA encryption keys (base64url PKCS#1) |
| `PUBLIC_KEY_SIGN_ENCRYPT`, `PRIVATE_KEY_SIGN_ENCRYPT` | crypts | Default RSA signing keys (base64url PKCS#1) |
| `LOCAL_STORAGE_PATH` | storages, wsstorage | Base folder for local storage |
| `S3_STORAGE_PATH`, `S3_BUCKET`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`, `S3_REGION` | storages, wsstorage | S3 settings |
| `GCS_LOCATION`, `GCS_BUCKET_NAME`, `GCS_CREDENTIAL_PATH` | storages, wsstorage | GCS settings |
| `GCS_PROJECT_ID`, `GCS_REGION`, `GCS_TIMEOUT` | storages | GCS settings |
| `STORAGE_DRIVER` | wsstorage | `local` (default), `s3` or `gcs` |
| `RABBIT_USER`, `RABBIT_PASSWORD`, `RABBIT_HOST`, `RABBIT_PORT` | rabbitmq | Broker connection |
| `DEFAULT_QUEUE_NAME`, `DEFAULT_EXCHANGE`, `DEFAULT_EXCHANGE_TYPE` | rabbitmq | Used when a name or kind is left empty |
| `APP_NAME` | rabbitmq | `AppId` of published messages |
| `CURRENCY_DEFAULT` | payment_gateways | Default `IDR` |
| `DOMAIN_URL_CUSTOMER` | payment_gateways | Base URL of the success and failed pages |
| `DOMAIN_URL_API` | payment_gateways | Base URL of the iPay88 backend callback |
| `XENDIT_SECRET_KEY`, `XENDIT_VERIFICATION_TOKEN` | payment_gateways | Xendit credentials (required) |
| `XENDIT_REMINDER_UNIT`, `XENDIT_REMINDER_TIME` | payment_gateways | Invoice reminder (required) |
| `IPAY88_MERCHANT_CODE`, `IPAY88_MERCHANT_KEY` | payment_gateways | iPay88 credentials |
| `IPAY88_TEST` | payment_gateways | `true` for the sandbox |
| `FLIP_SECRET_TOKEN`, `FLIP_VALIDATION_TOKEN` | payment_gateways | Flip credentials (required) |
| `FLIP_ENVIRONMENT` | payment_gateways | `prod`, anything else means `dev` |

## Testing

```sh
go test ./...
```

Dependencies are vendored (`vendor/`). After changing `go.mod`, run `go mod vendor`.
The payment gateway tests call the real sandbox APIs. They contain placeholder
credentials and fail until you put your own sandbox credentials in them.
