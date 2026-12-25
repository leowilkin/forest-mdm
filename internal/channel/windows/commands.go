package windows

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"strings"

	"forestmdm/internal/core"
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
