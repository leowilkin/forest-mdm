// Package apple implements profile-based device enrollment and Apple MDM.
package apple

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"forestmdm/internal/safeplist"
	"github.com/micromdm/nanomdm/mdm"
	"github.com/micromdm/nanomdm/service"
	"github.com/smallstep/pkcs7"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

const ID = "apple"

var denied = errors.New("device identity rejected")

type channel struct {
	service.NopService
	a      *app.App
	sender pushSender
}

func New() app.Channel { return &channel{sender: &apns{}} }

func (c *channel) Start(ctx context.Context, a *app.App) error {
	c.a = a
	go c.background(ctx)
	return nil
}

func (c *channel) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /mdm/apple/enroll/forest.mobileconfig", c.profile)
	mux.HandleFunc("GET /mdm/apple/scep", c.scep)
	mux.HandleFunc("POST /mdm/apple/scep", c.scep)
	mux.HandleFunc("PUT /mdm/apple/checkin", c.signed(true))
	mux.HandleFunc("PUT /mdm/apple/connect", c.signed(false))
	mux.HandleFunc("GET /mdm/apple/apps/{version}/{token}/manifest.plist", c.manifest)
}

// Split NanoMDM's VerifyMdmSignature at the detached content step so we
// can reject missing, malformed and untrusted identities before reading.
func signature(header string) (*pkcs7.PKCS7, *x509.Certificate) {
	der, err := base64.StdEncoding.DecodeString(header)
	if err != nil || len(der) == 0 {
		return nil, nil
	}
	sig, err := pkcs7.Parse(der)
	if err != nil {
		return nil, nil
	}
	return sig, sig.GetOnlySigner()
}

func (c *channel) signed(checkin bool) http.HandlerFunc {
	limit := int64(1 << 20)
	if !checkin {
		// InstalledApplicationList can include thousands of apps.
		limit = 16 << 20
	}
	return func(w http.ResponseWriter, r *http.Request) {
		sig, cert := signature(r.Header.Get("Mdm-Signature"))
		if cert == nil || cert.IsCA {
			http.Error(w, "Sign the request with the device identity.", 403)
			return
		}
		if r.ContentLength > limit {
			http.Error(w, "Request too large.", http.StatusRequestEntityTooLarge)
			return
		}
		ctx := r.Context()
		ca, _, err := c.authority(ctx)
		if err != nil {
			http.Error(w, "Device CA unavailable.", 503)
			return
		}
		roots := x509.NewCertPool()
		roots.AddCert(ca)
		if _, err = cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
			http.Error(w, "Use a current Forest device identity.", 403)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, "Request too large.", http.StatusRequestEntityTooLarge)
			} else {
				http.Error(w, "Invalid request.", 400)
			}
			return
		}
		sig.Content = body
		if sig.Verify() != nil {
			http.Error(w, "Sign the request with the device identity.", 403)
			return
		}
		var envelope struct{ UDID, UserID, UserShortName, EnrollmentUserID, MessageType string }
		if safeplist.Unmarshal(body, &envelope) != nil || envelope.UDID == "" || len(envelope.UDID) > 128 {
			http.Error(w, "Include the device identifier.", 400)
			return
		}
		var out []byte
		var wake bool
		err = c.a.Store.WithKVLock(ctx, "apple.device", envelope.UDID, func(ctx context.Context) error {
			// Any new policy work is delivered on this connection or after TokenUpdate.
			ctx = context.WithValue(ctx, inSession{}, true)
			req := mdm.NewRequestWithContext(ctx, cert)
			if envelope.UserID != "" || envelope.EnrollmentUserID != "" || envelope.UserShortName != "" {
				// Macs also open per-user connections. Never route device work or
				// replace the device's push credentials on a user connection.
				if _, _, err := c.active(req, envelope.UDID); err != nil {
					return err
				}
				if checkin && envelope.MessageType == "UserAuthenticate" {
					return service.NewHTTPStatusError(http.StatusGone, errors.New("only the device channel is managed"))
				}
				return nil
			}
			var err error
			if checkin {
				switch envelope.MessageType {
				case "Authenticate", "TokenUpdate", "CheckOut":
					out, err = service.CheckinRequest(c, req, body)
					wake = envelope.MessageType == "TokenUpdate"
				default:
					return denied
				}
			} else {
				out, err = service.CommandAndReportResultsRequest(c, req, body)
			}
			return err
		})
		if err != nil {
			var e *service.HTTPStatusError
			var problem *op.Error
			switch {
			case errors.Is(err, denied), errors.Is(err, store.ErrNotFound):
				http.Error(w, "Check device enrollment.", 403)
			case errors.As(err, &problem):
				http.Error(w, problem.Message, problem.Status)
			case errors.As(err, &e):
				http.Error(w, "Check the MDM message.", e.Status)
			default:
				http.Error(w, "Try checking in again.", 500)
			}
			return
		}
		if wake {
			c.wake(ctx, envelope.UDID)
		}
		if len(out) > 0 {
			w.Header().Set("Content-Type", "application/xml")
		}
		w.Write(out)
	}
}

type identity struct{ UDID, DeviceName, ProductName, ModelName, Model, OSVersion, SerialNumber string }

func (i identity) platform() core.Platform {
	name := strings.ToLower(i.ProductName + " " + i.ModelName + " " + i.Model)
	switch {
	case strings.Contains(name, "ipad"):
		return core.IPadOS
	case strings.Contains(name, "appletv") || strings.Contains(name, "apple tv"):
		return core.TVOS
	case strings.Contains(name, "mac"):
		return core.MacOS
	default:
		return core.IOS
	}
}
func first(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

type deviceState struct {
	Fingerprint             string
	LastResult              string
	Push                    mdm.Push
	UnlockToken             []byte
	Current                 *job
	Inventory               []string
	NextInventory, NextWake time.Time
	Profiles                map[string]profileState
	Apps                    map[string]appState
}

func (c *channel) encode(s *deviceState) (json.RawMessage, error) {
	b, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	return json.Marshal(c.a.Encrypt(b))
}

func (c *channel) decode(link *core.DeviceChannel) (*deviceState, error) {
	var b []byte
	if err := json.Unmarshal(link.State, &b); err != nil {
		return nil, err
	}
	data, err := c.a.Decrypt(b)
	if err != nil {
		return nil, err
	}
	var s deviceState
	err = json.Unmarshal(data, &s)
	return &s, err
}

func (c *channel) persist(ctx context.Context, udid string, s *deviceState) error {
	b, err := c.encode(s)
	if err != nil {
		return err
	}
	return c.a.Store.SetChannelState(ctx, ID, udid, b)
}

func (c *channel) active(r *mdm.Request, udid string) (*core.DeviceChannel, *deviceState, error) {
	l, err := c.a.Store.ChannelLink(r.Context(), ID, udid)
	if err != nil {
		return nil, nil, err
	}
	s, err := c.decode(l)
	if err != nil {
		return nil, nil, err
	}
	if s.Fingerprint != fingerprint(r.Certificate) {
		return nil, nil, denied
	}
	return l, s, nil
}

func (c *channel) Authenticate(r *mdm.Request, m *mdm.Authenticate) error {
	ctx := r.Context()
	push, topic, err := c.pushCert(ctx)
	if err != nil || !valid(push.Leaf) || m.Topic != topic {
		return denied
	}
	// A matching identity may repeat Authenticate. A new certificate must
	// wait for the old link to be removed, even with a valid token.
	_, _, current := c.active(r, m.UDID)
	if !errors.Is(current, store.ErrNotFound) && !errors.Is(current, denied) {
		return current
	}
	id := r.Certificate.Subject.CommonName
	return c.a.Store.WithKVLock(ctx, pendingBucket, id, func(ctx context.Context) error {
		p, _, err := c.pending(ctx, id)
		if err != nil {
			return err
		}
		if !bytes.Equal(p.Certificate, r.Certificate.Raw) || p.Auth != nil && p.Auth.UDID != m.UDID {
			return denied
		}
		if errors.Is(current, denied) {
			return op.Conflict("This device is already managed. Remove the old enrollment before installing a new profile.")
		}
		var auth identity
		if err = safeplist.Unmarshal(m.Raw, &auth); err != nil {
			return denied
		}
		// Limit simultaneous installations for this UDID across links.
		// Already enrolled identities take the path above without a quota.
		if err := c.reserveSlot(ctx, deviceIndex(m.UDID), id, 8); err != nil {
			if errors.Is(err, pendingFull) {
				return service.NewHTTPStatusError(http.StatusTooManyRequests, err)
			}
			return err
		}
		p.Auth = &auth
		return c.save(ctx, pendingBucket, id, p)
	})
}

func (c *channel) TokenUpdate(r *mdm.Request, m *mdm.TokenUpdate) error {
	ctx := r.Context()
	_, topic, err := c.pushCert(ctx)
	if err != nil || m.Topic != topic || len(m.Token) == 0 || m.PushMagic == "" || strings.ContainsAny(m.PushMagic, "\"\\\r\n") {
		return denied
	}
	_, s, err := c.active(r, m.UDID)
	if err == nil {
		s.Push = m.Push
		if len(m.UnlockToken) > 0 {
			s.UnlockToken = m.UnlockToken
		}
		return c.persist(ctx, m.UDID, s)
	}
	if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	id := r.Certificate.Subject.CommonName
	p, tok, err := c.pending(ctx, id)
	if err != nil {
		return err
	}
	i := p.Auth
	if i == nil || i.UDID != m.UDID || !bytes.Equal(p.Certificate, r.Certificate.Raw) {
		return denied
	}
	s = &deviceState{Fingerprint: fingerprint(r.Certificate), Push: m.Push, UnlockToken: m.UnlockToken, Profiles: map[string]profileState{}}
	s.refresh()
	state, err := c.encode(s)
	if err != nil {
		return err
	}
	enroll := func(ctx context.Context) error {
		_, err := c.a.Enroll(ctx, app.EnrollRequest{
			Channel: ID, ExternalID: i.UDID, Platform: i.platform(), Name: i.DeviceName,
			Serial: i.SerialNumber, HardwareUUID: i.UDID, Model: first(i.ModelName, i.ProductName, i.Model),
			Manufacturer: "Apple", OSVersion: i.OSVersion, Token: tok, State: state,
		})
		return err
	}
	// Different UDIDs can race for the same target with separate links.
	// Serialize the existence check as well as the unique channel insert.
	if tok.DeviceID != "" {
		err = c.a.Store.WithKVLock(ctx, "apple.target", tok.DeviceID, enroll)
	} else {
		err = enroll(ctx)
	}
	if err != nil {
		return err
	}
	return c.release(ctx, tok.ID, i.UDID, id)
}

func (c *channel) CheckOut(r *mdm.Request, m *mdm.CheckOut) error {
	ctx := r.Context()
	link, s, err := c.active(r, m.UDID)
	if err != nil {
		return err
	}
	// CheckOut may arrive instead of an acknowledgement for RemoveProfile.
	if j := s.Current; j != nil && j.CommandID != "" {
		if j.Type == core.CmdUnenroll {
			err = c.a.FinishCommand(ctx, j.CommandID, core.CmdSucceeded, nil, "")
		} else {
			err = c.a.FinishCommand(ctx, j.CommandID, core.CmdFailed, j.partialResult(), "Management ended before the device replied.")
		}
		if err != nil {
			return err
		}
	}
	return c.depart(ctx, link)
}

func (c *channel) depart(ctx context.Context, link *core.DeviceChannel) error {
	// A later, device-bound enrollment must never inherit queued work from
	// the previous identity, especially a lock or erase.
	const batchSize = 100
	for {
		commands, err := c.a.ClaimCommands(ctx, link.DeviceID, ID, batchSize)
		if err != nil {
			return err
		}
		for _, command := range commands {
			if err := c.a.FinishCommand(ctx, command.ID, core.CmdCanceled, nil, "Management ended before delivery."); err != nil {
				return err
			}
		}
		if len(commands) < batchSize {
			break
		}
	}
	return c.a.Unenrolled(ctx, ID, link.ExternalID)
}
