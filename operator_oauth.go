package main

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

var (
	errInvalidToken = errors.New("invalid access token")
	errWrongOwner   = errors.New("unexpected subject")
	errWrongScope   = errors.New("insufficient scope")
	errNoKeys       = errors.New("signing keys unavailable")
)

type accessVerifier struct {
	oauthConfig
	resource         string
	fetch            func() (map[string]*rsa.PublicKey, error)
	mu               sync.Mutex
	fetched, attempt time.Time
	keys             map[string]*rsa.PublicKey
}

// Use the configured issuer only. A colocated issuer can expose the public
// keys on a trusted Unix socket so the admin process needs no TCP access.
func newAccessVerifier(cfg oauthConfig, resource string) *accessVerifier {
	transport := &http.Transport{DisableKeepAlives: true}
	address := cfg.Issuer + "/.well-known/jwks.json"
	if cfg.Socket != "" {
		address = "http://" + strings.TrimPrefix(address, "https://")
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", cfg.Socket)
		}
	}
	client := &http.Client{Transport: transport, Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	v := &accessVerifier{oauthConfig: cfg, resource: resource}
	v.fetch = func() (map[string]*rsa.PublicKey, error) {
		res, err := client.Get(address)
		if err != nil {
			return nil, errNoKeys
		}
		defer res.Body.Close()
		const max = 64 << 10
		data, err := io.ReadAll(io.LimitReader(res.Body, max+1))
		var set jose.JSONWebKeySet
		if res.StatusCode != 200 || err != nil || len(data) > max || json.Unmarshal(data, &set) != nil {
			return nil, errNoKeys
		}
		keys := make(map[string]*rsa.PublicKey)
		for _, k := range set.Keys {
			if k.Use != "sig" || k.Algorithm != "RS256" {
				continue
			}
			key, ok := k.Key.(*rsa.PublicKey)
			if !ok || !k.Valid() || key.N.BitLen() < 2048 || k.KeyID == "" || keys[k.KeyID] != nil {
				return nil, errNoKeys
			}
			keys[k.KeyID] = key
		}
		if len(keys) == 0 {
			return nil, errNoKeys
		}
		return keys, nil
	}
	return v
}

func (v *accessVerifier) key(id string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	fresh := time.Since(v.fetched) < 5*time.Minute
	if k := v.keys[id]; fresh && k != nil {
		return k, nil
	}
	if time.Since(v.attempt) >= 15*time.Second {
		v.attempt = time.Now()
		keys, err := v.fetch()
		if err != nil {
			return nil, errNoKeys
		}
		v.keys = keys
		v.fetched = time.Now()
	} else if !fresh {
		return nil, errNoKeys
	}
	key := v.keys[id]
	if key == nil {
		return nil, errInvalidToken
	}
	return key, nil
}

func (v *accessVerifier) verify(raw string) error {
	if len(raw) == 0 || len(raw) > 16<<10 || strings.ContainsAny(raw, " \t\r\n,") {
		return errInvalidToken
	}
	signed, err := jwt.ParseSigned(raw, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil || len(signed.Headers) != 1 {
		return errInvalidToken
	}
	header := signed.Headers[0]
	typ, _ := header.ExtraHeaders[jose.HeaderType].(string)
	if header.KeyID == "" || len(header.KeyID) > 256 || header.JSONWebKey != nil ||
		!(strings.EqualFold(typ, "at+jwt") || strings.EqualFold(typ, "application/at+jwt")) {
		return errInvalidToken
	}
	key, err := v.key(header.KeyID)
	if err != nil {
		return err
	}
	var claims jwt.Claims
	var grant struct {
		Scope    string `json:"scope"`
		ClientID string `json:"client_id"`
	}
	if signed.Claims(key, &claims, &grant) != nil {
		return errInvalidToken
	}
	now := time.Now()
	want := jwt.Expected{Issuer: v.Issuer, AnyAudience: jwt.Audience{v.resource}, Time: now}
	if claims.ValidateWithLeeway(want, 0) != nil || claims.Expiry == nil || !now.Before(claims.Expiry.Time()) ||
		claims.IssuedAt == nil || claims.ID == "" || claims.Subject == "" || grant.ClientID == "" {
		return errInvalidToken
	}
	if claims.Subject != v.Subject {
		return errWrongOwner
	}
	if !slices.Contains(strings.Split(grant.Scope, " "), adminScope) {
		return errWrongScope
	}
	return nil
}
