package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/prefs"
)

// AttachmentChunkBytes is how much of an image one attachment RPC carries. A
// relay frame holds 4 MiB and the daemon's relay queue is shared by every
// client, so 1 MiB (1.4 MiB as base64) leaves room for the rest.
const AttachmentChunkBytes = 1 << 20

// The resource RPCs are /prefs and /attachments for a client that reaches this
// daemon through a relay, which carries JSON-RPC and no HTTP. A client with HTTP
// uses the routes: they stream, and these do not.

// AttachmentPut is one attachment.put chunk. Chunks go in order, each sent
// after the previous reply, and the chunk that completes Size stores the image.
// Offset 0 starts over, so a connection holds at most one unfinished upload.
type AttachmentPut struct {
	ThreadID contracts.ThreadID `json:"threadId"`
	Name     string             `json:"name"`
	Size     int                `json:"size"`
	Offset   int                `json:"offset"`
	Data     []byte             `json:"data"`
}

// AttachmentPutResult carries the stored image's meta on the last chunk only.
type AttachmentPutResult struct {
	Received int                 `json:"received"`
	Ref      *contracts.ImageRef `json:"ref,omitempty"`
}

// AttachmentGet asks for the chunk of a stored image that starts at Offset.
type AttachmentGet struct {
	ThreadID contracts.ThreadID `json:"threadId"`
	ID       string             `json:"id"`
	Offset   int64              `json:"offset"`
}

// AttachmentGetResult is one chunk. Ref.Size says when the last one is in.
type AttachmentGetResult struct {
	Ref  contracts.ImageRef `json:"ref"`
	Data []byte             `json:"data"`
}

// PrefsSet merges Changes into the saved preferences; null deletes a key.
type PrefsSet struct {
	Changes map[string]*string `json:"changes"`
}

// upload is an attachment.put in progress.
type upload struct {
	threadID contracts.ThreadID
	name     string
	size     int
	data     []byte
}

// statusError is a refusal with the HTTP status the routes answer it with. The
// RPCs send the same number as the JSON-RPC code, so a bridge can restore it.
type statusError struct {
	status int
	err    error
}

func (e statusError) Error() string { return e.err.Error() }
func (e statusError) Unwrap() error { return e.err }

func refuse(status int, format string, args ...any) error {
	return statusError{status: status, err: fmt.Errorf(format, args...)}
}

// statusOf is the HTTP status for err: its own when it carries one, else 500.
func statusOf(err error) int {
	var se statusError
	if errors.As(err, &se) {
		return se.status
	}
	return http.StatusInternalServerError
}

// isResourceMethod names the RPCs served here instead of by the dispatcher,
// because the preference store and upload state belong to the server.
func isResourceMethod(method string) bool {
	switch method {
	case "prefs.get", "prefs.set", "attachment.put", "attachment.get":
		return true
	}
	return false
}

// handleResource serves one resource RPC for c.
func (c *conn) handleResource(ctx context.Context, req Request) (any, error) {
	s := c.srv
	switch req.Method {
	case "prefs.get":
		if s.prefs == nil {
			return nil, refuse(http.StatusServiceUnavailable, "preferences are unavailable")
		}
		return s.prefs.Snapshot(), nil
	case "prefs.set":
		var p PrefsSet
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, refuse(http.StatusBadRequest, "preferences must be a JSON object")
		}
		if err := s.applyPrefs(p.Changes); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	case "attachment.put":
		var p AttachmentPut
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, refuse(http.StatusBadRequest, "malformed attachment chunk")
		}
		return c.putAttachment(ctx, p)
	default:
		var p AttachmentGet
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, refuse(http.StatusBadRequest, "malformed attachment request")
		}
		if s.attachments == nil {
			return nil, refuse(http.StatusServiceUnavailable, "image attachments are unavailable")
		}
		ref, data, err := s.attachments.ReadChunk(p.ThreadID, p.ID, p.Offset, AttachmentChunkBytes)
		if err != nil {
			return nil, statusError{status: badAttachmentStatus(err), err: err}
		}
		return AttachmentGetResult{Ref: ref, Data: data}, nil
	}
}

// putAttachment adds one chunk to the connection's upload and stores the image
// once every byte is in. The size is checked before anything is buffered.
func (c *conn) putAttachment(ctx context.Context, p AttachmentPut) (any, error) {
	switch {
	case p.Size <= 0:
		return nil, refuse(http.StatusBadRequest, "image is empty")
	case p.Size > contracts.MaxImageBytes:
		return nil, refuse(http.StatusRequestEntityTooLarge, "image exceeds the %d MiB limit", contracts.MaxImageBytes>>20)
	case len(p.Data) == 0 || len(p.Data) > AttachmentChunkBytes:
		return nil, refuse(http.StatusBadRequest, "attachment chunks hold 1 to %d bytes", AttachmentChunkBytes)
	}

	c.uploadMu.Lock()
	if p.Offset == 0 {
		c.upload = &upload{threadID: p.ThreadID, name: p.Name, size: p.Size, data: make([]byte, 0, p.Size)}
	}
	up := c.upload
	if up == nil || up.threadID != p.ThreadID || up.size != p.Size || len(up.data) != p.Offset || p.Offset+len(p.Data) > p.Size {
		c.upload = nil
		c.uploadMu.Unlock()
		return nil, refuse(http.StatusConflict, "attachment chunk is out of order; start the upload again")
	}
	up.data = append(up.data, p.Data...)
	received := len(up.data)
	done := received == up.size
	if done {
		c.upload = nil
	}
	c.uploadMu.Unlock()

	if !done {
		return AttachmentPutResult{Received: received}, nil
	}
	ref, err := c.srv.saveAttachment(ctx, up.threadID, up.name, up.data)
	if err != nil {
		return nil, err
	}
	return AttachmentPutResult{Received: received, Ref: &ref}, nil
}

// saveAttachment stores one complete image under an existing thread.
func (s *Server) saveAttachment(ctx context.Context, threadID contracts.ThreadID, name string, data []byte) (contracts.ImageRef, error) {
	if s.attachments == nil {
		return contracts.ImageRef{}, refuse(http.StatusServiceUnavailable, "image attachments are unavailable")
	}
	st, err := s.engine.State(ctx, threadID)
	if err != nil {
		return contracts.ImageRef{}, err
	}
	if !st.Exists {
		return contracts.ImageRef{}, refuse(http.StatusNotFound, "thread does not exist")
	}
	ref, err := s.attachments.Save(threadID, name, data)
	if err != nil {
		return contracts.ImageRef{}, statusError{status: badAttachmentStatus(err), err: err}
	}
	s.disp.auditLog("attachment.save", map[string]any{
		"threadId": string(threadID), "id": ref.ID, "mime": ref.Mime, "size": ref.Size,
	})
	return ref, nil
}

// applyPrefs validates and saves changes, then tells every client.
func (s *Server) applyPrefs(changes map[string]*string) error {
	if s.prefs == nil {
		return refuse(http.StatusServiceUnavailable, "preferences are unavailable")
	}
	for key, value := range changes {
		if !prefs.ValidKey(key) || (value != nil && !prefs.ValidValue(*value)) {
			return refuse(http.StatusBadRequest, "invalid preference")
		}
	}
	if err := s.prefs.Apply(changes); err != nil {
		return refuse(http.StatusInternalServerError, "could not save preferences")
	}
	// Every open client applies the same pairs, so a theme or layout change
	// made in one window lands in the others without a reload.
	s.NotifyAll("prefs.changed", changes)
	return nil
}
