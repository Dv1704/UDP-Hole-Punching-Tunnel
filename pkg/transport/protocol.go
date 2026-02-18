package transport

import "encoding/json"

// MsgType represents the type of message being sent.
type MsgType int

const (
	MsgRegister  MsgType = iota // Sent by peer to Relay to register
	MsgPeerInfo                 // Sent by Relay to peer with other peer's info
	MsgHandshake                // Sent between peers to establish session
	MsgPunch                    // Sent for hole punching (can be empty payload)
	MsgData                     // Encrypted data payload
	MsgKeepAlive                // Heartbeat to keep NAT mapping alive
)

// Message is the main envelope for all communication.
type Message struct {
	Type    MsgType         `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// RegisterPayload is sent by a peer to the relay to identify itself.
type RegisterPayload struct {
	ID string `json:"id"` // "client" or "server"
}

// PeerInfoPayload is sent by the relay to a peer containing the other peer's address.
type PeerInfoPayload struct {
	PeerID   string `json:"peer_id"`
	PeerAddr string `json:"peer_addr"` // "IP:Port"
}

// DataPayload carries the actual encrypted content.
// In a real high-perf scenario, we might skip JSON for data packets and just use a header byte,
// but for this implementation JSON is fine for control messages,
// and we might wrap raw encrypted data for the actual tunnel to save overhead.
// For now, let's keep it uniform.
type DataPayload struct {
	SessionID string `json:"sid"`
	Data      []byte `json:"data"`
}
