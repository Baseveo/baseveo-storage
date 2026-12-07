package objects

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Bounds of the lifetime a caller asks for a signed URL, in seconds.
const (
	minimumSignedURLLifetime = 1
	maximumSignedURLLifetime = 7 * 24 * 60 * 60
)

// signingKeyInfo separates the signing key from every other use of the gateway secret: the key
// is derived from it, never the secret itself.
const signingKeyInfo = "baseveo-storage signed URL key v1"

// signedMessagePrefix names what a MAC covers, so a MAC made for anything else never verifies.
const signedMessagePrefix = "baseveo-storage signed URL v1"

// Reasons of a SignatureError.
const (
	ReasonMissingToken = "missing_token"
	ReasonInvalidToken = "invalid_token"
	ReasonTokenExpired = "token_expired"
)

// ErrInvalidSignature is a signed URL that cannot be used: absent, forged, altered or expired.
var ErrInvalidSignature = errors.New("invalid signature")

// SignatureError says why a signed URL was refused. It unwraps to ErrInvalidSignature.
type SignatureError struct {
	Reason  string
	Message string
}

func (signatureError *SignatureError) Error() string {
	return "invalid signature: " + signatureError.Message
}

func (signatureError *SignatureError) Unwrap() error {
	return ErrInvalidSignature
}

// URLSigner signs and verifies the tokens of signed URLs. A token is the expiry, in Unix
// seconds, then an HMAC-SHA256 of the bucket, the object name and that expiry:
// "<expiry>.<mac in unpadded base64url>". Only storage holds the key, so only storage can
// make one.
type URLSigner struct {
	key []byte
	now func() time.Time
}

// NewURLSigner derives the signing key from secret, the service's gateway secret, with HKDF.
// now gives the current time.
func NewURLSigner(secret string, now func() time.Time) (*URLSigner, error) {
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, signingKeyInfo, sha256.Size)
	if err != nil {
		return nil, fmt.Errorf("derive signing key: %w", err)
	}
	return &URLSigner{key: key, now: now}, nil
}

// Sign returns a token for bucket/name that expires lifetime from now, and that expiry.
func (signer *URLSigner) Sign(bucket, name string, lifetime time.Duration) (string, time.Time) {
	expiresAt := signer.now().Add(lifetime).Truncate(time.Second)
	expiry := strconv.FormatInt(expiresAt.Unix(), 10)
	return expiry + "." + base64.RawURLEncoding.EncodeToString(signer.mac(bucket, name, expiry)), expiresAt.UTC()
}

// Verify checks that token was made by Sign for bucket/name and has not expired. The signature
// is checked before the expiry, so a forged token is never reported as merely expired.
func (signer *URLSigner) Verify(bucket, name, token string) error {
	if token == "" {
		return &SignatureError{Reason: ReasonMissingToken, Message: "the token query parameter is required"}
	}
	invalid := &SignatureError{Reason: ReasonInvalidToken, Message: "the token does not match this file"}
	expiry, encodedMAC, found := strings.Cut(token, ".")
	if !found {
		return invalid
	}
	presented, err := base64.RawURLEncoding.DecodeString(encodedMAC)
	if err != nil || !hmac.Equal(presented, signer.mac(bucket, name, expiry)) {
		return invalid
	}
	expiresAt, err := strconv.ParseInt(expiry, 10, 64)
	if err != nil {
		return invalid
	}
	if !signer.now().Before(time.Unix(expiresAt, 0)) {
		return &SignatureError{Reason: ReasonTokenExpired, Message: "the signed URL has expired: ask for a new one"}
	}
	return nil
}

// mac covers the bucket, the name and the expiry, separated by NUL bytes: a bucket ID and an
// object name never hold one, so no two inputs give the same message.
func (signer *URLSigner) mac(bucket, name, expiry string) []byte {
	hash := hmac.New(sha256.New, signer.key)
	hash.Write([]byte(signedMessagePrefix + "\x00" + bucket + "\x00" + name + "\x00" + expiry))
	return hash.Sum(nil)
}
