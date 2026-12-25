package windows

import (
	"context"
	"crypto/hmac"
	"crypto/md5" // OMA-DM 1.2 security, section 5.3
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/store"
)

// Each replica loads the same random challenge key at boot. The instance
// key seals it. No request, including the first challenge, has to create it.
func (c *channel) Start(ctx context.Context, a *app.App) error {
	c.a = a
	const bucket = "windows.auth"
	const name = "challenge"
	raw, err := a.Store.KVGet(ctx, bucket, name)
	if errors.Is(err, store.ErrNotFound) {
		var key [32]byte
		rand.Read(key[:])
		if _, err = a.Store.Exec(ctx, "INSERT INTO kv (bucket,key,value) VALUES (?,?,?) ON CONFLICT (bucket,key) DO NOTHING", bucket, name, a.Encrypt(key[:])); err != nil {
			return err
		}
		raw, err = a.Store.KVGet(ctx, bucket, name)
	}
	if err != nil {
		return err
	}
	c.challengeKey, err = a.Decrypt(raw)
	return err
}

type challenge struct {
	SessionID, Nonce string
	Expires          int64
}

// OMA-DM sends only the digest, not a copy of the server's nonce. Use
// minute buckets so any replica can reconstruct the candidate nonces.
// XML cannot contain NUL, so the two variable-length fields are unambiguous.
func (c *channel) nonce(m message, minute int64) string {
	mac := hmac.New(sha256.New, c.challengeKey)
	fmt.Fprintf(mac, "%s\x00%s\x00%d", m.Source, m.SessionID, minute)
	return b64.EncodeToString(mac.Sum(nil)[:24])
}

func (c *channel) challengeResponse(m message, base string) string {
	b := newResponse(m, base)
	// A first package can carry cached bootstrap credentials. Request
	// the current digest with 407. A bad answer on a later package gets
	// 401. Neither outcome depends on whether the source is enrolled.
	code := 407
	if m.MsgID > 1 && m.Cred != nil {
		code = 401
	}
	nonce := c.nonce(m, time.Now().Unix()/60)
	b.ack("0", "SyncHdr", code, `<Chal><Meta><Format xmlns="syncml:metinf">b64</Format><Type xmlns="syncml:metinf">syncml:auth-md5</Type><NextNonce xmlns="syncml:metinf">`+b64.EncodeToString([]byte(nonce))+`</NextNonce></Meta></Chal>`)
	return b.finish()
}

type authenticated struct {
	link    *core.DeviceChannel
	auth    identity
	session session
	fresh   bool
}

// Only read here. Recheck under the transaction lock before dispatching
// anything, since a concurrent session or unenrollment can change the link.
func (c *channel) authenticate(ctx context.Context, m message) (*authenticated, error) {
	cred := m.Cred
	if cred == nil || cred.Format != "b64" || cred.Type != "syncml:auth-md5" {
		return nil, nil
	}
	received, err := b64.DecodeString(strings.TrimSpace(cred.Data))
	if err != nil || len(received) != md5.Size {
		return nil, nil
	}
	link, err := c.a.Store.ChannelLink(ctx, ID, m.Source)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	// Do the same digest comparisons for unknown IDs using a dummy verifier.
	key := c.challengeKey[:md5.Size]
	state := &authenticated{link: link}
	s := &state.session
	if link != nil {
		if err = json.Unmarshal(link.State, &state.auth); err != nil {
			return nil, err
		}
		key, err = c.a.Decrypt(state.auth.Verifier)
		if err != nil {
			return nil, err
		}
		if len(state.auth.Sealed) > 0 {
			plain, err := c.a.Decrypt(state.auth.Sealed)
			if err != nil {
				return nil, err
			}
			if err = json.Unmarshal(plain, s); err != nil {
				return nil, err
			}
		}
	}
	prefix := b64.EncodeToString(key) + ":"
	matches := func(nonce string) bool {
		digest := md5.Sum([]byte(prefix + nonce))
		return subtle.ConstantTimeCompare(received, digest[:]) == 1
	}
	now := time.Now().Unix()
	minute := now / 60
	active := matches(s.Active.Nonce) && s.Active.SessionID == m.SessionID && s.Active.Expires > now
	// Accept the current and four preceding buckets plus one ahead to
	// tolerate minor clock skew. Record only successfully consumed nonces,
	// preventing old credentials from reopening a superseded session.
	var fresh string
	for slot := minute - 4; slot <= minute+1; slot++ {
		nonce := c.nonce(m, slot)
		if matches(nonce) && s.Used[nonce] == 0 {
			fresh = nonce
		}
	}
	if link == nil {
		return nil, nil
	}
	if active {
		return state, nil
	}
	if fresh == "" {
		return nil, nil
	}
	if s.Used == nil {
		s.Used = map[string]int64{}
	}
	for nonce, until := range s.Used {
		if until < minute {
			delete(s.Used, nonce)
		}
	}
	s.Used[fresh] = minute + 6
	s.Active = challenge{SessionID: m.SessionID, Nonce: fresh}
	state.fresh = true
	return state, nil
}
