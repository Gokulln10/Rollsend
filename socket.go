package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
)

// One connection carries one file. Pairing credentials are in the first
// message, never in the URL. The default upgrader checks the browser origin.
func (s *receiver) stream(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{HandshakeTimeout: 5 * time.Second}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	defer func() {
		conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	}()
	conn.SetReadLimit(4096)
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var start struct {
		media
		Token, Destination, Transfer, Batch string
		Offset                              int64
	}
	send := func(value any) error {
		conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteJSON(value)
	}
	fail := func(code int, message string) {
		send(struct {
			Code  int
			Error string
		}{code, message})
	}
	kind, data, err := conn.ReadMessage()
	if err != nil || kind != websocket.TextMessage || json.Unmarshal(data, &start) != nil {
		fail(400, "Invalid stream metadata")
		return
	}
	if start.Token != s.token {
		fail(401, "Scan the current QR code to reconnect.")
		return
	}
	if start.Transfer == "" || !digest.MatchString(start.Sample) || start.Hash != "" {
		fail(400, "Invalid stream identifier")
		return
	}
	start.batch = parseBatch(start.Batch, start.Size)
	conn.SetReadLimit(1 << 20)
	body := &socketBody{conn: conn}
	in := &incoming{
		body: body, control: conn, offset: start.Offset, length: start.Size - start.Offset,
		ready:    func() error { return send(reply{Status: "ready"}) },
		checksum: body.checksum,
	}
	out, code, msg := s.transfer(start.media, start.Transfer, start.Destination, false, in)
	if code != 0 {
		fail(code, msg)
		return
	}
	send(out)
}

type socketBody struct {
	conn  *websocket.Conn
	frame io.Reader
}

// Expose binary messages as one continuous stream to the same bounded
// receiver used for File uploads. Frame boundaries never define resume points.
func (b *socketBody) Read(p []byte) (int, error) {
	for {
		if b.frame == nil {
			kind, r, err := b.conn.NextReader()
			if err != nil {
				return 0, err
			}
			if kind != websocket.BinaryMessage {
				return 0, errors.New("expected file data")
			}
			b.frame = r
		}
		n, err := b.frame.Read(p)
		if err == io.EOF {
			b.frame = nil
			if n == 0 {
				continue
			}
			err = nil
		}
		return n, err
	}
}

func (b *socketBody) checksum() (string, error) {
	if b.frame != nil {
		var extra [1]byte
		if n, err := b.frame.Read(extra[:]); n != 0 || err != io.EOF {
			return "", errors.New("unexpected trailing data")
		}
	}
	b.conn.SetReadLimit(64)
	kind, data, err := b.conn.ReadMessage()
	if err != nil || kind != websocket.TextMessage || !digest.Match(data) {
		return "", errors.New("missing full-file checksum")
	}
	return string(data), nil
}
