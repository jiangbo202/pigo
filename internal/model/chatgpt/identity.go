package chatgpt

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"strings"
	"time"
)

type audience []string

func (a *audience) UnmarshalJSON(data []byte) error {
	var single string
	if json.Unmarshal(data, &single) == nil {
		*a = audience{single}
		return nil
	}
	return json.Unmarshal(data, (*[]string)(a))
}

type identity struct {
	Issuer          string   `json:"iss"`
	Audience        audience `json:"aud"`
	AuthorizedParty string   `json:"azp"`
	Subject         string   `json:"sub"`
	Email           string   `json:"email"`
	Nonce           string   `json:"nonce"`
	Expires         int64    `json:"exp"`
}

func (c *Client) verifyIdentity(ctx context.Context, token, clientID, nonce string) (identity, error) {
	invalid := errors.New("ChatGPT returned an unverifiable identity")
	decode := base64.RawURLEncoding.DecodeString
	parts := strings.Split(token, ".")
	if len(parts) != 3 || len(token) > 32<<10 {
		return identity{}, invalid
	}
	var header struct {
		Algorithm string `json:"alg"`
		KeyID     string `json:"kid"`
	}
	var claims identity
	h, hErr := decode(parts[0])
	p, pErr := decode(parts[1])
	sig, sErr := decode(parts[2])
	if hErr != nil || pErr != nil || sErr != nil || json.Unmarshal(h, &header) != nil ||
		header.Algorithm != "RS256" || header.KeyID == "" || json.Unmarshal(p, &claims) != nil ||
		claims.Issuer != issuer || !slices.Contains(claims.Audience, clientID) ||
		((len(claims.Audience) > 1 || claims.AuthorizedParty != "") && claims.AuthorizedParty != clientID) ||
		claims.Subject == "" || claims.Nonce != nonce || claims.Expires <= time.Now().Unix() {
		return identity{}, invalid
	}
	var jwks struct {
		Keys []struct {
			Type string `json:"kty"`
			ID   string `json:"kid"`
			N    string `json:"n"`
			E    string `json:"e"`
		} `json:"keys"`
	}
	if err := c.request(ctx, c.authURL+"/.well-known/jwks.json", "", nil, &jwks); err != nil {
		return identity{}, err
	}
	hash := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	for _, key := range jwks.Keys {
		if key.ID != header.KeyID || key.Type != "RSA" {
			continue
		}
		n, nErr := decode(key.N)
		e, eErr := decode(key.E)
		if nErr != nil || eErr != nil || len(n) < 256 || len(n) > 1024 || len(e) == 0 || len(e) > 4 {
			continue
		}
		pub := rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		if rsa.VerifyPKCS1v15(&pub, crypto.SHA256, hash[:], sig) == nil {
			return claims, nil
		}
	}
	return identity{}, invalid
}
