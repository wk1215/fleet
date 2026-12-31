package proto

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
)

// RelayConfig points a client or agent at a fleet-relay server. The relay is
// only a rendezvous/TCP relay: agent TLS, tokens and SSH stay end-to-end.
type RelayConfig struct {
	Addr        string `json:"addr"`
	Token       string `json:"token"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

const (
	RelayRegister = "register"
	RelayConnect  = "connect"
	RelayTarget   = "target"
	RelayOK       = "ok"
	RelayError    = "error"

	maxRelayFrame = 64 << 10
)

// RelayFrame is the length-prefixed control frame used by fleet-relay.
type RelayFrame struct {
	Type   string `json:"type"`
	Host   string `json:"host,omitempty"`
	Token  string `json:"token,omitempty"`
	Target string `json:"target,omitempty"`
	Error  string `json:"error,omitempty"`
}

func writeAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

// WriteRelayFrame writes one length-prefixed JSON frame.
func WriteRelayFrame(w io.Writer, f RelayFrame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if len(b) > maxRelayFrame {
		return errors.New("relay frame too large")
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(b)))
	if err := writeAll(w, hdr[:]); err != nil {
		return err
	}
	return writeAll(w, b)
}

// ReadRelayFrame reads one length-prefixed JSON frame.
func ReadRelayFrame(r io.Reader) (RelayFrame, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return RelayFrame{}, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > maxRelayFrame {
		return RelayFrame{}, errors.New("invalid relay frame size")
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return RelayFrame{}, err
	}
	var f RelayFrame
	if err := json.Unmarshal(b, &f); err != nil {
		return RelayFrame{}, err
	}
	return f, nil
}
