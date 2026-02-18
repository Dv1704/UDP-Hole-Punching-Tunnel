# UDP Hole Punching Tunnel

A proof-of-concept secure Peer-to-Peer (P2P) UDP tunnel with SOCKS5 support, written in Go. This project demonstrates how to traverse NATs using a Relay server and establish a direct encrypted connection between a local client and a remote exit node.

## 📖 Overview

Building a secure "hole-punching" tunnel is like building a private bridge through a mountain. On both sides, you have firewalls (the mountains) that block incoming traffic. This project uses a **Relay Server** to coordinate a meeting point, allowing two peers behind NATs to "punch" a hole through their firewalls and connect directly.

Once connected, the tunnel uses **UDP** for transport and wraps all traffic in **AES-GCM encryption**. A local **SOCKS5 proxy** interface allows standard applications (like browsers) to use this secure tunnel to access the internet via the remote exit node.

## 🏗 Architecture

The system consists of three main components:

### 1. Relay Server (`cmd/relay`)
*   **Role**: The "Matchmaker".
*   **Function**: Listens on a public IP. Peers (Client and Server) register with it. It observes their public IP/Port and exchanges this information between them.
*   **Logic**: It does **not** relay the actual data traffic (except for signaling). Its job ends once the peers have each other's coordinates.

### 2. Client (`cmd/client`)
*   **Role**: The "Local Proxy".
*   **Function**: 
    1.  Starts a SOCKS5 server (default `127.0.0.1:1080`).
    2.  Registers with the Relay.
    3.  Receives the Server's coordinates and initiates UDP hole punching.
    4.  Encrypts SOCKS5 traffic and tunnels it to the Server.

### 3. Server (`cmd/server`)
*   **Role**: The "Exit Node".
*   **Function**:
    1.  Registers with the Relay.
    2.  Listens for incoming UDP packets from the Client.
    3.  Decrypts data, performs the network request (e.g., to Google.com), and encrypts the response back to the Client.

## 🚀 How Hole Punching Works

1.  **Registration**: Both Client and Server send a UDP packet to the Relay. The Relay sees their **Public IP and Port** (assigned by their NATs).
2.  **Exchange**: The Relay sends the Server's IP/Port to the Client, and the Client's IP/Port to the Server.
3.  **The Punch**:
    *   **Client** sends a packet directly to **Server**. Client's NAT opens a hole for Server. (Packet might verify dropped by Server's NAT).
    *   **Server** sends a packet directly to **Client**. Server's NAT opens a hole for Client.
    *   **Success**: Since both NATs now have "outgoing" rules for the other peer, the packet from the Server passes through the Client's open hole (and vice versa). A direct P2P link is established!
4.  **Transport**: Authenticated, encrypted data now flows directly between Client and Server, bypassing the Relay.

## 🔒 Security & Protocol

*   **Transport**: UDP (User Datagram Protocol).
*   **Encryption**: **AES-256-GCM** (Galois/Counter Mode).
    *   Provides both **Confidentiality** (encryption) and **Integrity** (authentication).
    *   Uses a pre-shared key (PSK) defined in the code.
*   **Protocol Messages**:
    *   `Register`: Peer tells Relay "I am here".
    *   `PeerInfo`: Relay tells Peer "Target is at X.X.X.X:YYYY".
    *   `KeepAlive`: Heartbeat to keep NAT mappings active.
    *   `Data`: Encrypted payload containing SOCKS5 traffic.

## 🛠 Building & Running

**Prerequisites**: Go 1.20+

### 1. Build
```bash
go build -o bin/relay ./cmd/relay
go build -o bin/server ./cmd/server
go build -o bin/client ./cmd/client
```

### 2. Run Relay (Public Server)
```bash
./bin/relay
```
*Listens on UDP `:9000`.*

### 3. Run Exit Node (Remote Server)
```bash
# Update RelayAddr in cmd/server/main.go if not running locally
./bin/server
```
*Connects to Relay, then listens for Client.*

### 4. Run Client (Local Machine)
```bash
# Update RelayAddr in cmd/client/main.go if not running locally
./bin/client
```
*Starts SOCKS5 proxy on `:1080`.*

### 5. Verify
Test the tunnel using `curl` with the SOCKS5 proxy:
```bash
curl -v -x socks5h://127.0.0.1:1080 https://ifconfig.me
```
You should see the IP address of the **Server** (Exit Node), not your local IP.

## ⚠️ Limitations & Future Work

*   **Reliability**: This POC tunnels simple TCP connections over raw UDP. It lacks TCP-over-UDP reliability features (retransmission, congestion control). Packet loss will cause connections to stall. *Recommendation: Integrate QUIC or KCP.*
*   **NAT Compatibility**: Works best with "Cone" NATs. "Symmetric" NATs (often found in enterprise cellular networks) randomize ports for different destinations, making hole punching difficult without port prediction or a TURN relay fallback.
*   **Security**: Currently uses a hardcoded PSK. A production version should use a dynamic key exchange (e.g., ECDH) authenticated by the PSK.
