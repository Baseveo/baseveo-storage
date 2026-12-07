package objects

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
)

// signingLabel keeps the key of signed URLs apart from any other use of the service's secret.
const signingLabel = "baseveo-storage signed URL v1"

// signer signs and checks the tokens of signed download URLs.
type signer struct {
	key []byte
}

func newSigner(secret []byte) signer {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(signingLabel))
	return signer{key: mac.Sum(nil)}
}

// signedClaims are what a download token vouches for: these exact contents, until Expires.
type signedClaims struct {
	Bucket  string `json:"b"`
	Name    string `json:"n"`
	FileID  string `json:"f"`
	Expires int64  `json:"e"`
}

// sign returns a token for the contents fileID of location, valid until expires.
func (signer signer) sign(location Location, fileID string, expires time.Time) string {
	// Marshalling a struct of strings and an integer cannot fail.
	payload, _ := json.Marshal(signedClaims{Bucket: location.Bucket, Name: location.Name, FileID: fileID, Expires: expires.Unix()})
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	return encoded + "." + base64.RawURLEncoding.EncodeToString(signer.mac(encoded))
}

// verify returns the file ID token vouches for at location, or ErrInvalidSignature.
func (signer signer) verify(token string, location Location, now time.Time) (string, error) {
	encoded, signature, found := strings.Cut(token, ".")
	if !found {
		return "", ErrInvalidSignature
	}
	presented, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || !hmac.Equal(presented, signer.mac(encoded)) {
		return "", ErrInvalidSignature
	}
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", ErrInvalidSignature
	}
	var claims signedClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", ErrInvalidSignature
	}
	if claims.Bucket != location.Bucket || claims.Name != location.Name || !now.Before(time.Unix(claims.Expires, 0)) {
		return "", ErrInvalidSignature
	}
	return claims.FileID, nil
}

func (signer signer) mac(encoded string) []byte {
	mac := hmac.New(sha256.New, signer.key)
	mac.Write([]byte(encoded))
	return mac.Sum(nil)
}
