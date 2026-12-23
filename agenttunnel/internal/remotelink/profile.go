// Package remotelink is the desktop's connection to a daemon on another machine.
// The link dials a relay (outbound only), attaches as a paired client, and
// serves that daemon on loopback the way a local one is served: /ws, /prefs and
// /attachments. The window talks to it as it talks to any daemon. The wire
// contract is docs/relay-protocol.md.
package remotelink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/coder/websocket"

	relaywire "github.com/agenttunnel/agenttunnel-go/pkg/relay"
)

// profileFile is the saved pairing, in the desktop's state dir.
const profileFile = "remote.json"

// Profile is what pairing leaves on this computer. Token is a secret: the file
// is 0600 and the token is never logged or handed to the page.
type Profile struct {
	RelayURL string `json:"relayUrl"`
	Token    string `json:"token"`
	ClientID string `json:"clientId"`
	Instance string `json:"instance"`
	// Name is the daemon's label at the relay.
	Name string `json:"name"`
}

// Load reads the saved profile. The error is os.ErrNotExist when this computer
// is not paired.
func Load(stateDir string) (Profile, error) {
	var p Profile
	data, err := os.ReadFile(filepath.Join(stateDir, profileFile))
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return p, fmt.Errorf("%s: %w", profileFile, err)
	}
	if p.RelayURL == "" || p.Token == "" {
		return p, fmt.Errorf("%s: incomplete profile", profileFile)
	}
	return p, nil
}

// Save writes the profile atomically with owner-only permissions. CreateTemp
// makes the file 0600, so the token is never readable by others.
func Save(stateDir string, p Profile) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(stateDir, ".remote-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(stateDir, profileFile))
}

// Remove forgets the saved profile. A missing file is not an error.
func Remove(stateDir string) error {
	if err := os.Remove(filepath.Join(stateDir, profileFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Pair redeems a one-time code at the relay. device is the label the daemon's
// owner sees in its device list. The code travels in a frame, never in the URL.
func Pair(ctx context.Context, relayURL, code, device string) (Profile, error) {
	base, err := relaywire.ValidateURL(relayURL)
	if err != nil {
		return Profile{}, err
	}
	norm := relaywire.NormalizeCode(code)
	if norm == "" {
		return Profile{}, errors.New("a pairing code is 10 letters and digits, like ABCDE-12345")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*handshakeTimeout)
	defer cancel()
	ws, err := dial(ctx, base)
	if err != nil {
		return Profile{}, err
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, encode(relaywire.Pair{T: "pair", Code: norm, Name: device})); err != nil {
		return Profile{}, fmt.Errorf("pair: %w", err)
	}
	ack, _, err := readAck(ctx, ws)
	if err != nil {
		return Profile{}, fmt.Errorf("pair: %w", err)
	}
	switch {
	case ack.Error == relaywire.ErrBadCode:
		return Profile{}, errors.New("that code did not work; codes last five minutes and work once, so get a new one with `agenttunnel pair`")
	case ack.Error == relaywire.ErrRateLimited:
		return Profile{}, errors.New("too many tries; wait a minute, then try again")
	case !ack.OK || ack.Token == "":
		return Profile{}, fmt.Errorf("the relay refused the pairing: %s", ack.Error)
	}
	return Profile{RelayURL: base, Token: ack.Token, ClientID: ack.ClientID, Instance: ack.Instance, Name: ack.InstanceName}, nil
}

// handshakeTimeout bounds a dial, and each wait for the relay's answer.
const handshakeTimeout = 10 * time.Second

func dial(ctx context.Context, base string) (*websocket.Conn, error) {
	dctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	ws, _, err := websocket.Dial(dctx, base+"/v1/client", nil)
	if err != nil {
		return nil, fmt.Errorf("reach the relay at %s: %w", base, err)
	}
	ws.SetReadLimit(relaywire.MaxFrameBytes)
	return ws, nil
}

// readAck reads up to the relay's next ack. Daemon presence can change while an
// attach is being answered, and that status frame may arrive first; it is the
// newer fact, so it is returned beside the ack ("" when none came).
func readAck(ctx context.Context, ws *websocket.Conn) (relaywire.Ack, string, error) {
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	presence := ""
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return relaywire.Ack{}, "", err
		}
		var ack relaywire.Ack
		if json.Unmarshal(data, &ack) != nil {
			continue
		}
		switch ack.T {
		case "ack":
			return ack, presence, nil
		case "status":
			if ack.Daemon != "" {
				presence = ack.Daemon
			}
		}
	}
}

// encode marshals a frame. Every type passed here is marshalable.
func encode(v any) []byte {
	data, _ := json.Marshal(v)
	return data
}
