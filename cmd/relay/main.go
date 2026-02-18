package main

import (
	"encoding/json"
	"hole-punching/pkg/transport"
	"log"
	"net"
	"sync"
)

// RelayServer maintains a registry of connected peers.
type RelayServer struct {
	conn  *net.UDPConn
	peers map[string]*net.UDPAddr
	mu    sync.RWMutex
}

func NewRelayServer(port int) (*RelayServer, error) {
	addr := net.UDPAddr{
		Port: port,
		IP:   net.ParseIP("0.0.0.0"),
	}
	conn, err := net.ListenUDP("udp", &addr)
	if err != nil {
		return nil, err
	}
	return &RelayServer{
		conn:  conn,
		peers: make(map[string]*net.UDPAddr),
	}, nil
}

func (s *RelayServer) Start() {
	log.Printf("Relay server listening on %s", s.conn.LocalAddr().String())
	buf := make([]byte, 2048) // Sufficient for signaling messages

	for {
		n, remoteAddr, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			log.Printf("Error reading from UDP: %v", err)
			continue
		}

		// Make a copy of the buffer slice to avoid race conditions if handleMessage is slow
		data := make([]byte, n)
		copy(data, buf[:n])
		go s.handleMessage(data, remoteAddr)
	}
}

func (s *RelayServer) handleMessage(data []byte, remoteAddr *net.UDPAddr) {
	var msg transport.Message
	if err := json.Unmarshal(data, &msg); err != nil {
		log.Printf("Invalid message from %s: %v", remoteAddr, err)
		return
	}

	switch msg.Type {
	case transport.MsgRegister:
		var payload transport.RegisterPayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil {
			log.Printf("Invalid register payload: %v", err)
			return
		}
		s.handleRegister(payload.ID, remoteAddr)
	case transport.MsgKeepAlive:
		log.Printf("KeepAlive from %s", remoteAddr)
		// We could update a "last seen" timestamp here to timeout inactive peers
	default:
		log.Printf("Unknown message type: %d from %s", msg.Type, remoteAddr)
	}
}

func (s *RelayServer) handleRegister(id string, remoteAddr *net.UDPAddr) {
	s.mu.Lock()
	defer s.mu.Unlock()

	log.Printf("Peer registered: %s at %s", id, remoteAddr.String())
	s.peers[id] = remoteAddr

	clientAddr, hasClient := s.peers["client"]
	serverAddr, hasServer := s.peers["server"]

	if hasClient && hasServer {
		log.Println("Both peers connected! Exchanging addresses...")
		// Tell client where server is
		s.sendPeerInfo(clientAddr, "server", serverAddr)
		// Tell server where client is
		s.sendPeerInfo(serverAddr, "client", clientAddr)
	}
}

func (s *RelayServer) sendPeerInfo(recipientAddr *net.UDPAddr, peerID string, peerAddr *net.UDPAddr) {
	payload := transport.PeerInfoPayload{
		PeerID:   peerID,
		PeerAddr: peerAddr.String(),
	}
	payloadBytes, _ := json.Marshal(payload)
	msgBytes, _ := json.Marshal(transport.Message{
		Type:    transport.MsgPeerInfo,
		Payload: payloadBytes,
	})

	if _, err := s.conn.WriteToUDP(msgBytes, recipientAddr); err != nil {
		log.Printf("Failed to send peer info to %s: %v", recipientAddr, err)
	}
}

func main() {
	// Using port 9000 for relay
	server, err := NewRelayServer(9000)
	if err != nil {
		log.Fatalf("Failed to create relay server: %v", err)
	}
	server.Start()
}
