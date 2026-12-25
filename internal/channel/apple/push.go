package apple

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/micromdm/nanomdm/mdm"
	"github.com/micromdm/nanomdm/push"
	"github.com/micromdm/nanomdm/push/buford"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/store"
)

type pushSender interface {
	Send(context.Context, tls.Certificate, mdm.Push) error
}
type apns struct {
	mu          sync.Mutex
	fingerprint string
	provider    push.PushProvider
}

// Keep an HTTP/2 connection pool per current certificate. The DB is read
// before every push, so renewal works across replicas without restarts.
func (a *apns) client(cert tls.Certificate, topic string) (push.PushProvider, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	id := fingerprint(cert.Leaf)
	if a.fingerprint != id {
		factory := buford.NewPushProviderFactory(buford.WithExpiration(24*time.Hour), buford.WithNewClient(func(pair *tls.Certificate) (*http.Client, error) {
			transport := &http.Transport{ForceAttemptHTTP2: true, IdleConnTimeout: 90 * time.Second, TLSClientConfig: &tls.Config{Certificates: []tls.Certificate{*pair}, MinVersion: tls.VersionTLS12}}
			return &http.Client{Transport: mdmTransport{transport, topic}, Timeout: 8 * time.Second}, nil
		}))
		provider, err := factory.NewPushProvider(&cert)
		if err != nil {
			return nil, err
		}
		a.provider, a.fingerprint = provider, id
	}
	return a.provider, nil
}

type mdmTransport struct {
	*http.Transport
	topic string
}

func (t mdmTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("apns-push-type", "mdm")
	r.Header.Set("apns-topic", t.topic)
	return t.Transport.RoundTrip(r)
}

func (a *apns) Send(ctx context.Context, cert tls.Certificate, p mdm.Push) error {
	provider, err := a.client(cert, p.Topic)
	if err != nil {
		return err
	}
	results, err := provider.Push(ctx, []*mdm.Push{&p})
	if err != nil || results[p.Token.String()] == nil || results[p.Token.String()].Err != nil {
		// Network errors can contain the device token in the request URL.
		return errors.New("Apple push failed. Check the certificate and APNs connectivity")
	}
	return nil
}

type inSession struct{}

func (c *channel) Notify(ctx context.Context, _ *core.Device, l *core.DeviceChannel) error {
	if ctx.Value(inSession{}) != nil {
		return nil
	}
	s, err := c.decode(l)
	if err != nil {
		return err
	}
	cert, topic, err := c.pushCert(ctx)
	if err != nil || !valid(cert.Leaf) || s.Push.Topic != topic {
		return errors.New("check Apple push certificate setup")
	}
	return c.sender.Send(ctx, cert, s.Push)
}

func (c *channel) wake(ctx context.Context, id string) {
	l, err := c.a.Store.ChannelLink(ctx, ID, id)
	if err == nil {
		err = c.Notify(ctx, nil, l)
	}
	if err != nil {
		c.a.Log.Warn("Apple push failed", "err", err)
	}
}

func (c *channel) background(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			// Staggered replica starts should not trigger a full scan on every
			// server. Let this lease expire. Per-device transitions are still
			// transactional if a slow scan outlives it.
			ok, err := c.a.Store.KVAcquire(ctx, "apple.jobs", "inventory", app.NewID(), 4*time.Minute)
			if ok && err == nil {
				err = c.sweep(ctx, now)
			}
			if err != nil {
				c.a.Log.Error("Apple inventory scheduling", "err", err)
			}
		}
	}
}

func (c *channel) sweep(ctx context.Context, now time.Time) error {
	if _, err := c.a.Store.Exec(ctx, "DELETE FROM kv WHERE (bucket = ? OR bucket LIKE ?) AND key < ?", pendingBucket, pendingBucket+".%", fmt.Sprintf("%d.", now.Unix()+1)); err != nil {
		return err
	}
	devices, _, err := c.a.Store.Devices(ctx, store.DeviceFilter{Channel: ID})
	if err != nil {
		return err
	}
	for _, d := range devices {
		for _, l := range d.Channels {
			if l.Channel != ID {
				continue
			}
			s, err := c.decode(&l)
			if err != nil {
				return err
			}
			if !s.due(now) {
				continue
			}
			wake := false
			err = c.a.Store.WithKVLock(ctx, "apple.device", l.ExternalID, func(ctx context.Context) error {
				link, err := c.a.Store.ChannelLink(ctx, ID, l.ExternalID)
				if err != nil {
					return err
				}
				state, err := c.decode(link)
				if err != nil || !state.due(now) {
					return err
				}
				if !state.NextInventory.After(now) && len(state.Inventory) == 0 {
					state.refresh()
				}
				state.NextWake = now.Add(30 * time.Minute)
				wake = true
				return c.persist(ctx, l.ExternalID, state)
			})
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					continue
				}
				return err
			}
			if wake {
				c.wake(ctx, l.ExternalID)
			}
		}
	}
	return nil
}

func (s *deviceState) due(now time.Time) bool {
	return !s.NextWake.After(now) && (s.Current != nil || len(s.Inventory) > 0 || !s.NextInventory.After(now) || s.appCheckDue(now))
}
