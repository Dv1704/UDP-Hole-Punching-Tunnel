package main

import (
	"encoding/json"
	"fmt"
	"hole-punching/pkg/transport"
	"io"
	"log"
	"net"
	"sync"
	"time"
)

const (
	RelayAddr = "127.0.0.1:9000" // For local testing
	LocalPort = 0                // Let OS choose
	Key       = "thisisasecretkeythisisasecretkey"
)

type Server struct {
	conn     *net.UDPConn
	peerAddr *net.UDPAddr
	sessions map[string]*VirtualConn
	mu       sync.Mutex
}

func main() {
	s := &Server{
		sessions: make(map[string]*VirtualConn),
	}
	s.Start()
}

func (s *Server) Start() {
	var err error
	localAddr, _ := net.ResolveUDPAddr("udp", fmt.Sprintf("0.0.0.0:%d", LocalPort))
	s.conn, err = net.ListenUDP("udp", localAddr)
	if err != nil {
		log.Fatal(err)
	}
	defer s.conn.Close()

	log.Printf("Server listening on %s", s.conn.LocalAddr().String())

	s.registerWithRelay()
	s.waitForPeerAndPunch()

	// Read Loop
	buf := make([]byte, 4096)
	for {
		n, remote, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			log.Println("Read error:", err)
			continue
		}
		if s.peerAddr != nil && remote.String() == s.peerAddr.String() {
			s.handleTunnelData(buf[:n])
		}
	}
}

func (s *Server) registerWithRelay() {
	relayUDP, _ := net.ResolveUDPAddr("udp", RelayAddr)
	registerMsg := transport.RegisterPayload{ID: "server"}
	payload, _ := json.Marshal(registerMsg)
	msg := transport.Message{Type: transport.MsgRegister, Payload: payload}
	msgBytes, _ := json.Marshal(msg)
	s.conn.WriteToUDP(msgBytes, relayUDP)
	log.Println("Registered with Relay...")
}

func (s *Server) waitForPeerAndPunch() {
	relayUDP, _ := net.ResolveUDPAddr("udp", RelayAddr)
	buf := make([]byte, 2048)

	for s.peerAddr == nil {
		s.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, remote, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			log.Println("Retrying registration...")
			s.registerWithRelay()
			continue
		}

		if remote.String() == relayUDP.String() {
			var m transport.Message
			json.Unmarshal(buf[:n], &m)
			if m.Type == transport.MsgPeerInfo {
				var info transport.PeerInfoPayload
				json.Unmarshal(m.Payload, &info)
				log.Printf("Received peer info: %s at %s", info.PeerID, info.PeerAddr)
				s.peerAddr, _ = net.ResolveUDPAddr("udp", info.PeerAddr)
			}
		}
	}

	s.conn.SetReadDeadline(time.Time{})
	log.Println("Starting Hole Punching...")
	for i := 0; i < 5; i++ {
		punchMsg := transport.Message{Type: transport.MsgPunch}
		b, _ := json.Marshal(punchMsg)
		s.conn.WriteToUDP(b, s.peerAddr)
		time.Sleep(100 * time.Millisecond)
	}

	go func() {
		for {
			time.Sleep(5 * time.Second)
			ka := transport.Message{Type: transport.MsgKeepAlive}
			b, _ := json.Marshal(ka)
			s.conn.WriteToUDP(b, s.peerAddr)
		}
	}()
}

func (s *Server) handleTunnelData(encryptedData []byte) {
	log.Printf("Received Tunnel Data (len=%d)", len(encryptedData))
	var msg transport.Message
	if err := json.Unmarshal(encryptedData, &msg); err != nil {
		return
	}

	if msg.Type == transport.MsgData {
		decrypted, err := transport.Decrypt(msg.Payload, []byte(Key))
		if err != nil {
			log.Println("Decryption failed:", err)
			return
		}

		var payload transport.DataPayload
		if err := json.Unmarshal(decrypted, &payload); err != nil {
			return
		}

		s.mu.Lock()
		vConn, ok := s.sessions[payload.SessionID]
		if !ok {
			// New Session!
			vConn = NewVirtualConn(payload.SessionID, s.conn, s.peerAddr)
			s.sessions[payload.SessionID] = vConn
			go s.handleSocksProxy(vConn)
		}
		s.mu.Unlock()

		vConn.writeToReadBuffer(payload.Data)
	}
}

func (s *Server) handleSocksProxy(conn *VirtualConn) {
	defer conn.Close()
	defer func() {
		s.mu.Lock()
		delete(s.sessions, conn.id)
		s.mu.Unlock()
	}()

	// SOCKS5 Handshake
	// 1. Read Version/Methods
	buf := make([]byte, 256)
	if _, err := conn.Read(buf); err != nil {
		return
	}

	// Reply No Auth (0x05 0x00)
	conn.Write([]byte{0x05, 0x00})

	// 2. Read Request
	n, err := conn.Read(buf)
	if err != nil {
		return
	}

	// Parse Request
	if n < 4 || buf[1] != 0x01 { // CMD must be CONNECT (0x01)
		return
	}

	var addr string
	switch buf[3] {
	case 0x01: // IPv4
		addr = fmt.Sprintf("%d.%d.%d.%d:%d", buf[4], buf[5], buf[6], buf[7], int(buf[8])<<8|int(buf[9]))
	case 0x03: // Domain
		len := int(buf[4])
		domain := string(buf[5 : 5+len])
		port := int(buf[5+len])<<8 | int(buf[5+len+1])
		addr = fmt.Sprintf("%s:%d", domain, port)
	default:
		return // IPv6 not implemented
	}

	log.Printf("Connecting to %s", addr)
	target, err := net.Dial("tcp", addr)
	if err != nil {
		log.Printf("Failed to connect to %s: %v", addr, err)
		return
	}
	defer target.Close()

	// Reply Success
	conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})

	// Proxy
	go func() {
		defer conn.Close()
		defer target.Close()
		buf := make([]byte, 4096)
		for { // Read from Target, Write to Tunnel (via VirtualConn)
			n, err := target.Read(buf)
			if err != nil {
				return
			}
			conn.Write(buf[:n])
		}
	}()

	buf2 := make([]byte, 4096)
	for { // Read from Tunnel (via VirtualConn), Write to Target
		n, err := conn.Read(buf2)
		if err != nil {
			return
		}
		target.Write(buf2[:n])
	}
}

// VirtualConn adapts UDP tunnel to net.Conn interface
type VirtualConn struct {
	id       string
	udpConn  *net.UDPConn
	peerAddr *net.UDPAddr
	readCh   chan []byte
	readBuf  []byte
}

func NewVirtualConn(id string, udpConn *net.UDPConn, peerAddr *net.UDPAddr) *VirtualConn {
	return &VirtualConn{
		id:       id,
		udpConn:  udpConn,
		peerAddr: peerAddr,
		readCh:   make(chan []byte, 100),
	}
}

func (v *VirtualConn) Read(b []byte) (n int, err error) {
	if len(v.readBuf) > 0 {
		n = copy(b, v.readBuf)
		v.readBuf = v.readBuf[n:]
		return n, nil
	}

	data, ok := <-v.readCh
	if !ok {
		return 0, io.EOF
	}

	n = copy(b, data)
	if n < len(data) {
		v.readBuf = data[n:]
	}
	return n, nil
}

func (v *VirtualConn) Write(b []byte) (n int, err error) {
	payload := transport.DataPayload{
		SessionID: v.id,
		Data:      b,
	}
	payloadBytes, _ := json.Marshal(payload)
	encrypted, _ := transport.Encrypt(payloadBytes, []byte(Key))
	msg := transport.Message{
		Type:    transport.MsgData,
		Payload: encrypted,
	}
	msgBytes, _ := json.Marshal(msg)
	v.udpConn.WriteToUDP(msgBytes, v.peerAddr)
	return len(b), nil
}

func (v *VirtualConn) Close() error {
	return nil
}

func (v *VirtualConn) writeToReadBuffer(data []byte) {
	select {
	case v.readCh <- data:
	default:
		log.Println("Session buffer full, dropping packet")
	}
}

// Interface compliance
func (v *VirtualConn) LocalAddr() net.Addr                { return nil }
func (v *VirtualConn) RemoteAddr() net.Addr               { return nil }
func (v *VirtualConn) SetDeadline(t time.Time) error      { return nil }
func (v *VirtualConn) SetReadDeadline(t time.Time) error  { return nil }
func (v *VirtualConn) SetWriteDeadline(t time.Time) error { return nil }

type ioReader interface {
	Read(p []byte) (n int, err error)
}
