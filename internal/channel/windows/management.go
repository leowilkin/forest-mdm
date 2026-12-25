package windows

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
)

type identity struct {
	Verifier []byte
	Poll     int
	Sealed   []byte
}

// All replay data (including any Wi-Fi profile in a cached response) is
// encrypted and deleted with the channel link.
type session struct {
	Active                challenge
	Used                  map[string]int64
	Last                  int
	RequestHash, Response string
	Pending               map[string]pending
	Withdrawn             map[string]pending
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
	XMLName   xml.Name `xml:"SyncHdr"`
	SessionID string   `xml:"SessionID"`
	MsgID     int      `xml:"MsgID"`
	Source    string   `xml:"Source>LocURI"`
	Cred      *struct {
		Format string `xml:"Meta>Format"`
		Type   string `xml:"Meta>Type"`
		Data   string `xml:"Data"`
	} `xml:"Cred"`
}
type packet struct {
	XMLName xml.Name   `xml:"SyncML"`
	Headers []struct{} `xml:"SyncHdr"`
	Bodies  []struct {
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

// The digest lives in SyncHdr, so even a challenge requires a bounded
// prefix. Only authenticated devices may send the larger SyncBody.
const (
	maxHeader = 16 << 10
	maxSyncML = 1 << 20
)

func readHeader(r io.Reader, m *message) bool {
	d := xml.NewDecoder(r)
	for {
		tok, err := d.Token()
		if err != nil {
			return false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			return t.Name.Local == "SyncML" && d.Decode(m) == nil
		case xml.CharData:
			if len(bytes.TrimSpace(bytes.TrimPrefix(t, []byte{0xef, 0xbb, 0xbf}))) > 0 {
				return false
			}
		}
	}
}

func (c *channel) management(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength > maxSyncML {
		http.Error(w, "SyncML message exceeds 1 MiB", http.StatusRequestEntityTooLarge)
		return
	}
	// Retain the exact bytes, including decoder read-ahead, for the
	// request hash. Do not wait for a body chunk before challenging.
	reader := http.MaxBytesReader(w, r.Body, maxSyncML)
	var raw bytes.Buffer
	prefix := &io.LimitedReader{R: io.TeeReader(reader, &raw), N: maxHeader}
	var m message
	valid := readHeader(prefix, &m)
	if !valid && prefix.N == 0 {
		http.Error(w, "SyncML header exceeds 16 KiB", http.StatusRequestEntityTooLarge)
		return
	}
	if !valid || m.SessionID == "" || len(m.SessionID) > 128 || m.MsgID < 1 || m.Source == "" || len(m.Source) > 256 {
		http.Error(w, "invalid SyncML message", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	state, err := c.authenticate(ctx, m)
	var body string
	if err == nil && state != nil {
		_, readErr := raw.ReadFrom(reader)
		var tooLarge *http.MaxBytesError
		if errors.As(readErr, &tooLarge) {
			http.Error(w, "SyncML message exceeds 1 MiB", http.StatusRequestEntityTooLarge)
			return
		}
		var data packet
		if readErr != nil || !decode(raw.Bytes(), &data) || len(data.Headers) != 1 || len(data.Bodies) != 1 {
			http.Error(w, "invalid SyncML body", 400)
			return
		}
		hash := app.HashSecret(raw.String())
		// All nested store calls, including ClaimCommands and SetChannelState,
		// join this transaction. Return no work until commit succeeds.
		err = c.a.Store.WithKVLock(ctx, "windows.device", m.Source, func(ctx context.Context) error {
			current, err := c.authenticate(ctx, m)
			if err != nil || current == nil {
				return err
			}
			body, err = c.exchange(ctx, current, m, data.Bodies[0].Ops, hash)
			return err
		})
	}
	if err != nil {
		c.a.Log.Error("Windows check-in failed", "err", err)
		http.Error(w, "retry check-in", 503)
		return
	}
	if body == "" {
		body = c.challengeResponse(m, c.a.PublicURL(ctx))
	}
	w.Header().Set("Content-Type", "application/vnd.syncml.dm+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = io.WriteString(w, body)
}

func newResponse(m message, base string) *response {
	b := &response{msg: m.MsgID}
	fmt.Fprintf(b, `<SyncML xmlns="SYNCML:SYNCML1.2"><SyncHdr><VerDTD>1.2</VerDTD><VerProto>DM/1.2</VerProto><SessionID>%s</SessionID><MsgID>%d</MsgID><Target><LocURI>%s</LocURI></Target><Source><LocURI>%s</LocURI></Source></SyncHdr><SyncBody>`, escape(m.SessionID), m.MsgID, escape(m.Source), escape(base+managementPath))

	return b
}

func (c *channel) exchange(ctx context.Context, state *authenticated, m message, ops []incoming, hash string) (string, error) {
	link, auth, s := state.link, &state.auth, &state.session
	if state.fresh {
		if err := c.begin(ctx, link.DeviceID, s); err != nil {
			return "", err
		}
	} else if hash == s.RequestHash && s.Response != "" {
		return c.retry(ctx, state)
	} else if m.MsgID <= s.Last {
		return "", nil
	}
	cfg := c.status(ctx)
	b := newResponse(m, cfg.PublicURL)
	c.a.Seen(ctx, link.DeviceID, ID)
	// Status 200 asks for credentials on each subsequent message.
	b.ack("0", "SyncHdr", 200, "")
	left, err := c.process(ctx, link, s, auth, b, ops)
	if err != nil {
		return "", err
	}
	if left {
		return b.finish(), nil
	}
	if err = c.work(ctx, link.DeviceID, s, auth, b, cfg); err != nil {
		return "", err
	}
	s.Last = m.MsgID
	s.Active.Expires = time.Now().Add(5 * time.Minute).Unix()
	s.RequestHash = hash
	s.Response = b.finish()
	return s.Response, c.save(ctx, link, auth, s)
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

func (c *channel) begin(ctx context.Context, device string, s *session) error {
	// Never automatically repeat an Exec after an ambiguous network failure.
	for _, id := range s.Refresh {
		if ok, err := c.deliverable(ctx, device, id); err != nil {
			return err
		} else if !ok {
			continue
		}
		if err := c.a.FinishCommand(ctx, id, core.CmdFailed, nil, "Windows did not return inventory. Try another refresh."); err != nil {
			return err
		}
	}
	s.Refresh = nil
	s.HasInventory = false
	for _, p := range s.Pending {
		if p.CommandID != "" {
			if ok, err := c.deliverable(ctx, device, p.CommandID); err != nil {
				return err
			} else if !ok {
				continue
			}
			if err := c.a.FinishCommand(ctx, p.CommandID, core.CmdFailed, nil, "Windows did not confirm this command before the session ended. Check the PC before retrying."); err != nil {
				return err
			}
		}
	}
	s.Pending = map[string]pending{}
	s.Withdrawn = nil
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
			ref := in.Ref
			entries := s.Pending
			p, ok := entries[ref]
			if !ok || in.MsgRef != p.Msg {
				ref = replyKey(in.MsgRef, in.Ref)
				entries = s.Withdrawn
				p, ok = entries[ref]
			}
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
			entries[ref] = p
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

func answered(p pending) bool {
	return p.Code != 0 && (p.Kind != "Get" || !success(p) || len(p.Results) > 0)
}

func (c *channel) complete(ctx context.Context, link *core.DeviceChannel, s *session, auth *identity) (bool, error) {
	// A Get can return status and results in separate messages. Only
	// completed late replies join normal processing, under distinct keys.
	for ref, p := range s.Withdrawn {
		if answered(p) {
			s.Pending[ref] = p
			delete(s.Withdrawn, ref)
		}
	}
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
		if waiting[id] || !answered(p) {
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
		// An omitted refresh is not evidence that the PC failed it.
		// Wait for actual inventory answers or the next session.
		for _, p := range s.Withdrawn {
			if p.CommandID == "" && p.Kind == "Get" {
				return false, nil
			}
		}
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
			if ok, err := c.deliverable(ctx, device, cmd.ID); err != nil {
				return err
			} else if !ok {
				continue
			}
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
