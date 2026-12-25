package windows

import (
	"context"
	"crypto/md5" // OMA-DM 1.2 section 5.3
	"crypto/subtle"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
)

// A short database lease serializes enrollment and session transitions across
// replicas without holding a database transaction across calls into app.
func (c *channel) acquire(ctx context.Context, id string) (context.Context, func(), bool) {
	const bucket = "windows.leases"
	key := app.HashSecret(id)
	now := time.Now()
	value := []byte(fmt.Sprintf("%020d%s", now.Add(time.Minute).UnixMilli(), app.NewSecret(12)))
	n, err := c.a.Store.Exec(ctx, `INSERT INTO kv (bucket,key,value) VALUES (?,?,?)
 ON CONFLICT (bucket,key) DO UPDATE SET value = excluded.value WHERE kv.value < ?`, bucket, key, value, []byte(fmt.Sprintf("%020d", now.UnixMilli())))
	if err != nil || n != 1 {
		return ctx, nil, false
	}
	request, cancel := context.WithDeadline(ctx, now.Add(45*time.Second))
	return request, func() {
		cancel()
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		_, _ = c.a.Store.Exec(cleanup, "DELETE FROM kv WHERE bucket=? AND key=? AND value=?", bucket, key, value)
	}, true
}

type identity struct {
	Verifier []byte
	Poll     int
	Sealed   []byte
}

type challenge struct {
	SessionID, Nonce string
	Expires          int64
}

func (ch challenge) current(id string) bool {
	return ch.SessionID == id && ch.Nonce != "" && ch.Expires > time.Now().Unix()
}

func (ch challenge) accepts(m message, key []byte) bool {
	cred := m.Cred
	if !ch.current(m.SessionID) || cred == nil || cred.Format != "b64" || cred.Type != "syncml:auth-md5" {
		return false
	}
	digest := md5.Sum([]byte(b64.EncodeToString(key) + ":" + ch.Nonce))
	return subtle.ConstantTimeCompare([]byte(b64.EncodeToString(digest[:])), []byte(strings.TrimSpace(cred.Data))) == 1
}

// All replay data (including any Wi-Fi profile in a cached response) is
// encrypted and deleted with the channel link.
type session struct {
	Active, Offered       challenge
	Last                  int
	RequestHash, Response string
	Pending               map[string]pending
	Installed             map[string]owner
	LastInventory         int64
	Refresh               []string
	HasInventory          bool
	Inventory             map[string]string
	Attempted             map[string]bool
}
type pending struct {
	Kind, URI, CommandID, CommandType string
	Policy                            owner
	Children                          []string
	Msg                               int
	Code                              int
	Results                           []item
}

type message struct {
	XMLName   xml.Name `xml:"SyncML"`
	SessionID string   `xml:"SyncHdr>SessionID"`
	MsgID     int      `xml:"SyncHdr>MsgID"`
	Source    string   `xml:"SyncHdr>Source>LocURI"`
	Cred      *struct {
		Format string `xml:"Meta>Format"`
		Type   string `xml:"Meta>Type"`
		Data   string `xml:"Data"`
	} `xml:"SyncHdr>Cred"`
	Body struct {
		Ops []incoming `xml:",any"`
	} `xml:"SyncBody"`
}
type incoming struct {
	XMLName xml.Name
	ID      string `xml:"CmdID"`
	Ref     string `xml:"CmdRef"`
	MsgRef  int    `xml:"MsgRef"`
	Cmd     string `xml:"Cmd"`
	Data    string `xml:"Data"`
	Items   []item `xml:"Item"`
}
type item struct {
	URI  string `xml:"Source>LocURI" json:"uri"`
	Data string `xml:"Data" json:"data"`
	Type string `xml:"Meta>Type" json:"type,omitempty"`
}

type response struct {
	strings.Builder
	seq int
	msg int
}

func (b *response) id() string { b.seq++; return strconv.Itoa(b.seq) }
func (b *response) ack(ref, cmd string, code int, challenge string) {
	fmt.Fprintf(b, "<Status><CmdID>%s</CmdID><MsgRef>%d</MsgRef><CmdRef>%s</CmdRef><Cmd>%s</Cmd>%s<Data>%d</Data></Status>", b.id(), b.msg, escape(ref), escape(cmd), challenge, code)
}
func (b *response) finish() string { b.WriteString("<Final/></SyncBody></SyncML>"); return b.String() }

func (c *channel) management(w http.ResponseWriter, r *http.Request) {
	var m message
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil || !decode(raw, &m) || m.SessionID == "" || len(m.SessionID) > 128 || m.MsgID < 1 || m.Source == "" || len(m.Source) > 256 {
		http.Error(w, "invalid SyncML message", 400)
		return
	}
	ctx := r.Context()
	// Avoid creating any state for unknown sources.
	if _, err = c.a.Store.ChannelLink(ctx, ID, m.Source); err != nil {
		http.Error(w, "unknown enrollment", 401)
		return
	}
	ctx, release, ok := c.acquire(ctx, m.Source)
	if !ok {
		http.Error(w, "retry check-in", 503)
		return
	}
	defer release()
	link, err := c.a.Store.ChannelLink(ctx, ID, m.Source)
	if err != nil {
		http.Error(w, "unknown enrollment", 401)
		return
	}
	body, err := c.exchange(ctx, link, m, app.HashSecret(string(raw)))
	if err != nil {
		c.a.Log.Error("Windows check-in failed", "device", link.DeviceID, "err", err)
		http.Error(w, "retry check-in", 503)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.syncml.dm+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = io.WriteString(w, body)
}

func (c *channel) exchange(ctx context.Context, link *core.DeviceChannel, m message, hash string) (string, error) {
	var auth identity
	var s session
	if err := json.Unmarshal(link.State, &auth); err != nil {
		return "", err
	}
	key, err := c.a.Decrypt(auth.Verifier)
	if err != nil {
		return "", err
	}
	if len(auth.Sealed) > 0 {
		plain, err := c.a.Decrypt(auth.Sealed)
		if err != nil {
			return "", err
		}
		if err = json.Unmarshal(plain, &s); err != nil {
			return "", err
		}
	}
	cfg := c.status(ctx)
	b := &response{msg: m.MsgID}
	fmt.Fprintf(b, `<SyncML xmlns="SYNCML:SYNCML1.2"><SyncHdr><VerDTD>1.2</VerDTD><VerProto>DM/1.2</VerProto><SessionID>%s</SessionID><MsgID>%d</MsgID><Target><LocURI>%s</LocURI></Target><Source><LocURI>%s</LocURI></Source></SyncHdr><SyncBody>`, escape(m.SessionID), m.MsgID, escape(m.Source), escape(cfg.PublicURL+managementPath))
	// A bogus Source must not reset another PC's authenticated session.
	// Keep the outstanding challenge separate until the client proves it.
	// Status 200 tells Windows to continue sending Cred on every message.
	expires := time.Now().Add(5 * time.Minute).Unix()
	active := s.Active.accepts(m, key)
	if active && hash == s.RequestHash && s.Response != "" {
		return s.Response, nil
	}
	if s.Offered.accepts(m, key) {
		s.Active = s.Offered
		s.Offered = challenge{}
		s.Last = 0
	} else if !active || m.MsgID <= s.Last {
		code := 407
		if (s.Offered.current(m.SessionID) || s.Active.current(m.SessionID)) && m.Cred != nil {
			code = 401
		}
		if !s.Offered.current(m.SessionID) {
			s.Offered = challenge{m.SessionID, app.NewSecret(24), expires}
		}
		b.ack("0", "SyncHdr", code, `<Chal><Meta><Format xmlns="syncml:metinf">b64</Format><Type xmlns="syncml:metinf">syncml:auth-md5</Type><NextNonce xmlns="syncml:metinf">`+b64.EncodeToString([]byte(s.Offered.Nonce))+`</NextNonce></Meta></Chal>`)
		return b.finish(), c.save(ctx, link, &auth, &s)
	}
	c.a.Seen(ctx, link.DeviceID, ID)
	b.ack("0", "SyncHdr", 200, "")
	if s.Last == 0 {
		if err = c.begin(ctx, &s); err != nil {
			return "", err
		}
	}
	left, err := c.process(ctx, link, &s, &auth, b, m.Body.Ops)
	if err != nil {
		return "", err
	}
	if left {
		return b.finish(), nil
	}
	if err = c.work(ctx, link.DeviceID, &s, &auth, b, cfg); err != nil {
		return "", err
	}
	s.Last = m.MsgID
	s.Active.Expires = expires
	s.RequestHash = hash
	s.Response = b.finish()
	return s.Response, c.save(ctx, link, &auth, &s)
}

func (c *channel) save(ctx context.Context, link *core.DeviceChannel, auth *identity, s *session) error {
	plain, err := json.Marshal(s)
	if err != nil {
		return err
	}
	auth.Sealed = c.a.Encrypt(plain)
	state, _ := json.Marshal(auth)
	return c.a.Store.SetChannelState(ctx, ID, link.ExternalID, state)
}

func (c *channel) begin(ctx context.Context, s *session) error {
	// Never automatically repeat an Exec after an ambiguous network failure.
	for _, id := range s.Refresh {
		if err := c.a.FinishCommand(ctx, id, core.CmdFailed, nil, "Windows did not return inventory. Try another refresh."); err != nil {
			return err
		}
	}
	s.Refresh = nil
	s.HasInventory = false
	for _, p := range s.Pending {
		if p.CommandID != "" {
			if err := c.a.FinishCommand(ctx, p.CommandID, core.CmdFailed, nil, "Windows did not confirm this command before the session ended. Check the PC before retrying."); err != nil {
				return err
			}
		}
	}
	s.Pending = map[string]pending{}
	if s.Installed == nil {
		s.Installed = map[string]owner{}
	}
	s.Attempted = map[string]bool{}
	s.Inventory = map[string]string{}
	return nil
}

func (c *channel) process(ctx context.Context, link *core.DeviceChannel, s *session, auth *identity, b *response, ops []incoming) (bool, error) {
	for _, in := range ops {
		name := in.XMLName.Local
		switch name {
		case "Final", "Status", "Results":
			if name == "Final" {
				continue
			}
			if name == "Results" {
				b.ack(in.ID, name, 200, "")
			}
			p, ok := s.Pending[in.Ref]
			if !ok || in.MsgRef != p.Msg {
				continue
			}
			if name == "Status" {
				if in.Cmd != "" && in.Cmd != p.Kind {
					continue
				}
				code, err := strconv.Atoi(strings.TrimSpace(in.Data))
				if err != nil || code < 200 || code > 599 {
					continue
				}
				p.Code = code
			} else {
				// Inventory results can only populate the requested field.
				for _, v := range in.Items {
					if p.CommandID != "" || p.URI == v.URI {
						p.Results = append(p.Results, v)
					}
				}
			}
			s.Pending[in.Ref] = p
		case "Alert", "Replace":
			b.ack(in.ID, name, 200, "")
			for _, it := range in.Items {
				if name == "Alert" && in.Data == "1226" && strings.EqualFold(it.Type, "com.microsoft:mdm.unenrollment.userrequest") {
					return true, c.a.Unenrolled(ctx, ID, link.ExternalID)
				}
				if name == "Replace" && (it.URI == "./DevInfo/Man" || it.URI == "./DevInfo/Mod") {
					s.Inventory[it.URI] = it.Data
				}
			}
		default:
			b.ack(in.ID, name, 406, "")
		}
	}
	return c.complete(ctx, link, s, auth)
}

func success(p pending) bool {
	return p.Code >= 200 && p.Code < 300 || p.Kind == "Delete" && p.Code == 404
}

func (c *channel) complete(ctx context.Context, link *core.DeviceChannel, s *session, auth *identity) (bool, error) {
	// Resolve aggregate statuses before the children. A failed Atomic rolls
	// back even children that individually returned 200.
	waiting := map[string]bool{}
	for id, p := range s.Pending {
		if len(p.Children) == 0 {
			continue
		}
		if p.Code == 0 {
			for _, child := range p.Children {
				waiting[child] = true
			}
			continue
		}
		for _, child := range p.Children {
			v := s.Pending[child]
			if !success(p) {
				v.Code = p.Code
			}
			s.Pending[child] = v
		}
		delete(s.Pending, id)
	}
	for id, p := range s.Pending {
		if waiting[id] || p.Code == 0 || p.Kind == "Get" && success(p) && len(p.Results) == 0 {
			continue
		}
		if p.CommandID != "" {
			result := map[string]any{"status": p.Code, "items": p.Results}
			state, detail := core.CmdSucceeded, ""
			if !success(p) {
				state = core.CmdFailed
				detail = fmt.Sprintf("Windows returned SyncML status %d for %s.", p.Code, p.Kind)
			}
			if err := c.a.FinishCommand(ctx, p.CommandID, state, result, detail); err != nil {
				return false, err
			}
			if success(p) && p.CommandType == core.CmdUnenroll {
				return true, c.a.Unenrolled(ctx, ID, link.ExternalID)
			}
		}
		if p.Kind == "Get" && p.CommandID == "" && success(p) {
			s.HasInventory = true
			for _, it := range p.Results {
				s.Inventory[it.URI] = it.Data
			}
		}
		if p.URI == pollURI && p.Policy.ID == "" && success(p) {
			auth.Poll = p.Policy.Version
		}
		if p.Policy.ID != "" {
			if success(p) {
				if p.Kind == "Delete" {
					delete(s.Installed, p.URI)
				} else {
					s.Installed[p.URI] = p.Policy
				}
			} else {
				s.Attempted[p.Policy.ID] = true
				if err := c.policyError(ctx, link.DeviceID, p, fmt.Sprintf("Windows returned SyncML status %d for %s %s.", p.Code, p.Kind, p.URI)); err != nil {
					return false, err
				}
			}
		}
		delete(s.Pending, id)
	}
	if len(s.Inventory) > 0 {
		if err := c.inventory(ctx, link.DeviceID, s.Inventory); err != nil {
			return false, err
		}
	}
	if len(s.Pending) == 0 && s.Attempted["inventory"] && (s.Attempted["adapters"] || len(adapters(s.Inventory[networks])) == 0) {
		if s.HasInventory {
			s.LastInventory = time.Now().Unix()
		}
		for _, id := range s.Refresh {
			status, detail := core.CmdSucceeded, ""
			if !s.HasInventory {
				status, detail = core.CmdFailed, "Windows did not return any inventory."
			}
			if err := c.a.FinishCommand(ctx, id, status, map[string]int{"fields": len(s.Inventory)}, detail); err != nil {
				return false, err
			}
		}
		s.Refresh = nil
		s.Inventory = map[string]string{}
		s.HasInventory = false
	}
	return false, nil
}

const pollURI = "./Device/Vendor/MSFT/DMClient/Provider/" + provider + "/Poll/IntervalForRemainingScheduledRetries"

func (c *channel) work(ctx context.Context, device string, s *session, auth *identity, b *response, cfg status) error {
	if len(s.Pending) > 0 {
		// A raw Get or inventory response can span several client messages.
		// Record completed policies without reissuing pending work.
		return c.policies(ctx, device, s, nil)
	}
	if !s.Attempted["adapters"] && len(adapters(s.Inventory[networks])) > 0 {
		s.Attempted["adapters"] = true
		for _, mac := range adapters(s.Inventory[networks]) {
			for _, suffix := range []string{"/IPAddressV4", "/IPAddressV6"} {
				b.send(s, pending{Kind: "Get", URI: networks + "/" + mac + suffix}, "", "")
			}
		}
	}
	if !s.Attempted["commands"] {
		s.Attempted["commands"] = true
		commands, err := c.a.ClaimCommands(ctx, device, ID, 10)
		if err != nil {
			return err
		}
		for _, cmd := range commands {
			if err := sendCommand(s, b, cmd); err != nil {
				if err = c.a.FinishCommand(ctx, cmd.ID, core.CmdFailed, nil, err.Error()); err != nil {
					return err
				}
			}
		}
	}
	if !s.Attempted["inventory"] && time.Since(time.Unix(s.LastInventory, 0)) >= 6*time.Hour {
		sendInventory(s, b, "")
	}
	if cfg.PollMinutes > 0 && cfg.PollMinutes != auth.Poll && !s.Attempted["poll"] {
		s.Attempted["poll"] = true
		b.send(s, pending{Kind: "Replace", URI: pollURI, Policy: owner{Version: cfg.PollMinutes}}, "int", strconv.Itoa(cfg.PollMinutes))
	}
	return c.policies(ctx, device, s, b)
}

func (b *response) send(s *session, p pending, format, data string) string {
	id := b.id()
	fmt.Fprintf(b, "<%s><CmdID>%s</CmdID><Item><Target><LocURI>%s</LocURI></Target>", p.Kind, id, escape(p.URI))
	if format != "" {
		fmt.Fprintf(b, `<Meta><Format xmlns="syncml:metinf">%s</Format></Meta><Data>%s</Data>`, escape(format), escape(data))
	}
	fmt.Fprintf(b, "</Item></%s>", p.Kind)
	p.Msg = b.msg
	s.Pending[id] = p
	return id
}
