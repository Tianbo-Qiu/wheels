# wheels

<p align="center"><img src="assets/wheel.svg" width="96" alt="a wheel being reinvented"></p>

Reinventing wheels.

## Network

| Wheel | What |
|---|---|
| [tcpecho](network/tcpecho) | TCP echo server and client |
| [portscan](network/portscan) | TCP port scanner for a host or subnet |
| [heartbeat](network/heartbeat) | PING/PONG heartbeat with read deadlines |
| [readloop](network/readloop) | One big Write arrives as many Reads |
| [scanwords](network/scanwords) | bufio.Scanner rebuilds words cut across Writes |
| [tlv](network/tlv) | Type-length-value messages over TCP |
| [reconnect](network/reconnect) | Reconnecting client with backoff and jitter |
| [proxy](network/proxy) | TCP proxy with io.Copy and FIN forwarding |
| [tee](network/tee) | Echo server tapped with TeeReader and MultiWriter |
| [tcping](network/tcping) | Ping over TCP: time the handshake |
| [udpecho](network/udpecho) | UDP echo server and dialed client |
| [mtuprobe](network/mtuprobe) | Find the largest unfragmented UDP datagram |
| [stopwait](network/stopwait) | Reliable byte transfer over UDP with stop-and-wait ARQ |
| [unixecho](network/unixecho) | Unix domain stream echo server with stale-socket cleanup and permissions |
| [unixgram](network/unixgram) | Unix domain datagram echo server and client with bound return socket |
| [unixpacket](network/unixpacket) | Unix domain sequenced-packet echo server and client (Linux) |
| [unixcreds](network/unixcreds) | Authenticate local Unix socket clients with Linux SO_PEERCRED |
| [httppool](network/httppool) | HTTP/1.1 connection pooling, body draining, and Transport sizing |
| [httpbounds](network/httpbounds) | HTTP client bounds on time, memory, status codes, and redirects |
