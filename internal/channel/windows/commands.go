package windows

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"forestmdm/internal/core"
	"forestmdm/internal/store"
)

func sendCommand(s *session, b *response, cmd *core.Command) error {
	p := pending{Kind: "Exec", CommandID: cmd.ID, CommandType: cmd.Type}
	var format, data string
	switch cmd.Type {
	case core.CmdRestart:
		p.URI = "./Device/Vendor/MSFT/Reboot/RebootNow"
	case core.CmdWipe:
		p.URI = "./Device/Vendor/MSFT/RemoteWipe/doWipe"
		format = "chr"
	case core.CmdUnenroll:
		p.URI = "./Device/Vendor/MSFT/DMClient/Provider/" + provider + "/Unenroll"
		format, data = "chr", provider
	case core.CmdRefresh:
		sendInventory(s, b, cmd.ID)
		return nil
	case core.CmdRaw:
		var raw struct {
			SyncML string `json:"syncml"`
		}
		if json.Unmarshal(cmd.Payload, &raw) != nil {
			return errRaw
		}
		id := b.id()
		kind, body, err := rawCommand(raw.SyncML, id)
		if err != nil {
			return err
		}
		p.Kind = kind
		p.Msg = b.msg
		s.Pending[id] = p
		b.WriteString(body)
		return nil
	default:
		return errors.New("choose a supported Windows command")
	}
	b.send(s, p, format, data)
	return nil
}

var errRaw = errors.New("supply one SyncML command as XML in the syncml field")

// Preserve arbitrary command-specific metadata and nested XML. Only replace
// the outer command ID so an administrator cannot collide with another job.
func rawCommand(input, id string) (string, string, error) {
	input = strings.TrimSpace(input)
	dec := xml.NewDecoder(strings.NewReader(input))
	first, err := dec.Token()
	start, ok := first.(xml.StartElement)
	if err != nil || !ok {
		return "", "", errRaw
	}
	kind := start.Name.Local
	switch kind {
	case "Add", "Replace", "Delete", "Exec", "Get", "Atomic", "Sequence", "Alert", "Copy":
	default:
		return "", "", errRaw
	}
	head := dec.InputOffset()
	var body strings.Builder
	body.WriteString(input[:head])
	body.WriteString("<CmdID>" + id + "</CmdID>")
	for {
		pos := dec.InputOffset()
		token, err := dec.Token()
		if err != nil {
			return "", "", errRaw
		}
		switch t := token.(type) {
		case xml.StartElement:
			if dec.Skip() != nil {
				return "", "", errRaw
			}
			if t.Name.Local != "CmdID" {
				body.WriteString(input[pos:dec.InputOffset()])
			}
		case xml.EndElement:
			if _, err := dec.Token(); err != io.EOF || pos == dec.InputOffset() {
				return "", "", errRaw
			}
			body.WriteString(input[pos:])
			return kind, body.String(), nil
		case xml.CharData:
			if strings.TrimSpace(string(t)) != "" {
				return "", "", errRaw
			}
		default:
			return "", "", errRaw
		}
	}
}

// An exact retry can be the first time the PC receives the response.
// Recheck the command even if the expiry sweep has not run yet.
func (c *channel) deliverable(ctx context.Context, device, id string) (bool, error) {
	cmd, err := c.a.Store.Command(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return cmd.Channel == ID && cmd.DeviceID == device && cmd.Status == core.CmdSent && (cmd.ExpiresAt.IsZero() || cmd.ExpiresAt.Time.After(time.Now())), nil
}

// CmdIDs can recur in later messages of this session.
func replyKey(msg int, ref string) string {
	return strconv.Itoa(msg) + "/" + ref
}

func (c *channel) retry(ctx context.Context, state *authenticated) (string, error) {
	s := &state.session
	device := state.link.DeviceID
	drop := map[string]bool{}
	cancelRefresh := len(s.Refresh) > 0
	for _, id := range s.Refresh {
		ok, err := c.deliverable(ctx, device, id)
		if err != nil {
			return "", err
		}
		if ok {
			cancelRefresh = false
			break
		}
	}
	for ref, p := range s.Pending {
		if p.Msg != s.Last {
			continue
		}
		if p.CommandID != "" {
			ok, err := c.deliverable(ctx, device, p.CommandID)
			if err != nil {
				return "", err
			}
			if ok {
				continue
			}
		} else if !cancelRefresh || p.Kind != "Get" {
			continue
		}
		drop[ref] = true
		// The original response may still reach the PC. Keep enough
		// state to report a late result without blocking subsequent work.
		if s.Withdrawn == nil {
			s.Withdrawn = map[string]pending{}
		}
		s.Withdrawn[replyKey(p.Msg, ref)] = p
		delete(s.Pending, ref)
	}
	if len(drop) == 0 {
		return s.Response, nil
	}
	filtered, err := omitCommands(s.Response, drop)
	if err != nil {
		return "", err
	}
	s.Response = filtered
	return filtered, c.save(ctx, state.link, &state.auth, s)
}

// Keep the byte representation and CmdIDs of every other operation,
// including nested raw XML. Only inspect direct children of SyncBody.
func omitCommands(body string, drop map[string]bool) (string, error) {
	d := xml.NewDecoder(strings.NewReader(body))
	var out strings.Builder
	var offset int64
	inBody := false
	for {
		pos := d.InputOffset()
		token, err := d.Token()
		if err != nil {
			return "", err
		}
		switch t := token.(type) {
		case xml.StartElement:
			if !inBody {
				inBody = t.Name.Local == "SyncBody"
				continue
			}
			var op struct {
				ID string `xml:"CmdID"`
			}
			if err := d.DecodeElement(&op, &t); err != nil {
				return "", err
			}
			if drop[op.ID] {
				out.WriteString(body[offset:pos])
				offset = d.InputOffset()
				delete(drop, op.ID)
			}
		case xml.EndElement:
			if inBody && t.Name.Local == "SyncBody" {
				if len(drop) != 0 {
					return "", errors.New("missing cached SyncML command")
				}
				out.WriteString(body[offset:])
				return out.String(), nil
			}
		}
	}
}
