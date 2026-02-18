package main

import (
	"encoding/json"
	"fmt"
	"hole-punching/pkg/transport"
	"log"
	"net"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	RelayAddr = "127.0.0.1:9000"                   // For local testing
	LocalPort = 0                                  // Let OS choose
	Key       = "thisisasecretkeythisisasecretkey" // 32 bytes for AES-256
)

type Client struct {
	conn       *net.UDPConn
	peerAddr   *net.UDPAddr
	sessions   map[string]net.Conn
	mu         sync.Mutex
	socksReady bool
}

func main() {
	c := &Client{
		sessions: make(map[string]net.Conn),
	}
	c.Start()
}

func (c *Client) Start() {
	// 1. Setup UDP connection
	var err error
	localAddr, _ := net.ResolveUDPAddr("udp", fmt.Sprintf("0.0.0.0:%d", LocalPort))
	c.conn, err = net.ListenUDP("udp", localAddr)
	if err != nil {
		log.Fatal(err)
	}
	defer c.conn.Close()

	log.Printf("Client listening on %s", c.conn.LocalAddr().String())

	// 2. Register with Relay
	c.registerWithRelay()

	// 3. Wait for Peer Info and Hole Punch
	c.waitForPeerAndPunch()

	// 4. Start SOCKS5 Server
	go c.startSocks5()

	// 5. Read Loop
	buf := make([]byte, 4096)
	for {
		n, remote, err := c.conn.ReadFromUDP(buf)
		if err != nil {
			log.Println("Read error:", err)
			continue
		}
		if c.peerAddr != nil && remote.String() == c.peerAddr.String() {
			c.handleTunnelData(buf[:n])
		} else if remote.String() == RelayAddr {
			// Handle any late relay messages if necessary
		}
	}
}

func (c *Client) registerWithRelay() {
	relayUDP, _ := net.ResolveUDPAddr("udp", RelayAddr)
	registerMsg := transport.RegisterPayload{ID: "client"}
	payload, _ := json.Marshal(registerMsg)
	msg := transport.Message{Type: transport.MsgRegister, Payload: payload}
	msgBytes, _ := json.Marshal(msg)

	c.conn.WriteToUDP(msgBytes, relayUDP)
	log.Println("Registered with Relay...")
}

func (c *Client) waitForPeerAndPunch() {
	relayUDP, _ := net.ResolveUDPAddr("udp", RelayAddr)
	buf := make([]byte, 2048)

	for c.peerAddr == nil {
		c.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, remote, err := c.conn.ReadFromUDP(buf)
		if err != nil {
			log.Println("Retrying registration...")
			c.registerWithRelay()
			continue
		}

		if remote.String() == relayUDP.String() {
			var m transport.Message
			json.Unmarshal(buf[:n], &m)
			if m.Type == transport.MsgPeerInfo {
				var info transport.PeerInfoPayload
				json.Unmarshal(m.Payload, &info)
				log.Printf("Received peer info: %s at %s", info.PeerID, info.PeerAddr)
				c.peerAddr, _ = net.ResolveUDPAddr("udp", info.PeerAddr)
			}
		}
	}

	c.conn.SetReadDeadline(time.Time{})
	log.Println("Starting Hole Punching...")
	for i := 0; i < 5; i++ {
		punchMsg := transport.Message{Type: transport.MsgPunch}
		b, _ := json.Marshal(punchMsg)
		c.conn.WriteToUDP(b, c.peerAddr)
		time.Sleep(100 * time.Millisecond)
	}

	// Start Keepalive
	go func() {
		for {
			time.Sleep(5 * time.Second)
			ka := transport.Message{Type: transport.MsgKeepAlive}
			b, _ := json.Marshal(ka)
			c.conn.WriteToUDP(b, c.peerAddr)
		}
	}()
}

func (c *Client) startSocks5() {
	listener, err := net.Listen("tcp", "127.0.0.1:1080")
	if err != nil {
		log.Fatal(err)
	}
	log.Println("SOCKS5 Server listening on 127.0.0.1:1080")

	for {
		conn, err := listener.Accept()
		if err != nil {
			continue
		}
		go c.handleSocksConnection(conn)
	}
}

func (c *Client) handleSocksConnection(conn net.Conn) {
	// Simplified SOCKS5 Handshake
	// 1. Auth negotiation
	buf := make([]byte, 256)
	conn.Read(buf)
	conn.Write([]byte{0x05, 0x00}) // No auth

	// 2. Request
	n, err := conn.Read(buf)
	if err != nil {
		conn.Close()
		return
	}

	sid := uuid.New().String()
	c.mu.Lock()
	c.sessions[sid] = conn
	c.mu.Unlock()

	// Send the SOCKS request as the first data payload
	c.sendData(sid, buf[:n])

	go func() {
		defer func() {
			c.mu.Lock()
			delete(c.sessions, sid)
			c.mu.Unlock()
			conn.Close()
		}()

		buf := make([]byte, 4096)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			c.sendData(sid, buf[:n])
		}
	}()
}

func (c *Client) sendData(sid string, data []byte) {
	payload := transport.DataPayload{
		SessionID: sid,
		Data:      data,
	}
	b, _ := json.Marshal(payload)

	// Encrypt the payload (Marshalled JSON)
	encrypted, _ := transport.Encrypt(b, []byte(Key))

	msg := transport.Message{
		Type:    transport.MsgData,
		Payload: encrypted,
	}

	finalMsgBytes, _ := json.Marshal(msg)
	log.Printf("Sending Data packet to %s (len=%d)", c.peerAddr, len(finalMsgBytes))
	c.conn.WriteToUDP(finalMsgBytes, c.peerAddr)
}

func (c *Client) handleTunnelData(encryptedData []byte) {
	log.Printf("Received Tunnel Data (len=%d)", len(encryptedData))

	var msg transport.Message
	if err := json.Unmarshal(encryptedData, &msg); err != nil {
		return
	}

	if msg.Type == transport.MsgData {
		// Decrypt Payload
		decrypted, err := transport.Decrypt(msg.Payload, []byte(Key))
		if err != nil {
			log.Println("Decryption failed:", err)
			return
		}

		var dataPayload transport.DataPayload
		if err := json.Unmarshal(decrypted, &dataPayload); err != nil {
			return
		}

		c.mu.Lock()
		conn, ok := c.sessions[dataPayload.SessionID]
		c.mu.Unlock()

		if ok {
			conn.Write(dataPayload.Data)
		}
	}
}
