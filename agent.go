package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const arpStaleAfter = 3 * time.Minute

type epState struct {
	Endpoint
	IPs         []net.IP // bonded Sonos speakers can share one MAC across several IPs
	advIP       net.IP   // optional VPN/routable IPv4 advertised to the Core instead of LAN IP
	LastSeen    time.Time
	lastARPSeen time.Time
}

// candidate is a Roon-relevant device seen on the LAN that is NOT shared.
// Reported to the hub so the user can pick devices to add.
type candidate struct {
	IP, MAC, Proto, Hint string
	Names                []string // names the device announced (AirPlay)
	Count                int
	Last                 time.Time
	poked                bool
}

// querySession relays one Core query (Sonos M-SEARCH, mDNS question): it goes out to the
// LAN group from a private socket, and allowed devices' answers go back to the Core's port.
type querySession struct {
	p        *protoDef
	conn     *net.UDPConn
	coreIP   net.IP
	corePort uint16
	expires  time.Time
}

type Agent struct {
	cfg     *Config
	key     []byte
	hub     *net.UDPAddr
	lanIP   net.IP
	lanNet  *net.IPNet
	selfIP  net.IP // this host's IP reachable from the hub (e.g. Tailscale IP, or lanIP)
	selfMAC string // this host's hardware MAC, so apps/RAATServer on this machine can be shared

	tun    *net.UDPConn
	ls     map[byte]*net.UDPConn
	dd     *dedup
	sentDD *dedup // packets sent by this agent itself, so listenLoop ignores its own echoes

	mu           sync.Mutex
	eps          map[string]*epState // by MAC
	byIP         map[string]*epState
	macByIP      map[string]string
	cands        map[string]*candidate // by IP/proto
	sessions     map[string]*querySession
	ownPorts     map[uint16]bool // local ports of active querySession sockets
	gotConfig    bool
	lastNetCheck time.Time

	updating      bool
	lastUpdateTry time.Time
	updateStatus  string
	lastHubRx     time.Time
	noReplyWarned bool
	lastSrcWarn   time.Time
	lastARP       time.Time
	lastSweep     time.Time

	discIn    atomic.Uint64 // Core datagrams received from hub
	toEP      atomic.Uint64 // datagrams sent to endpoints
	repliesTx atomic.Uint64 // endpoint datagrams sent to hub
	started   time.Time
}

func NewAgent(cfg *Config) (*Agent, error) {
	a := &Agent{cfg: cfg, eps: map[string]*epState{}, byIP: map[string]*epState{}, macByIP: map[string]string{},
		cands: map[string]*candidate{}, sessions: map[string]*querySession{}, ownPorts: map[uint16]bool{},
		ls: map[byte]*net.UDPConn{}, dd: newDedup(250 * time.Millisecond), sentDD: newDedup(500 * time.Millisecond),
		started: time.Now()}
	a.key, _ = parseKey(cfg.Key)
	var err error
	if a.hub, err = net.ResolveUDPAddr("udp4", cfg.Hub); err != nil {
		return nil, err
	}
	if a.lanIP, a.lanNet, err = ifaceIPv4(cfg.Interface); err != nil {
		return nil, err
	}
	a.selfIP = localIPFor(a.hub)
	if a.selfIP == nil {
		a.selfIP = a.lanIP
	}
	a.selfMAC = localHostMAC(cfg.Interface)
	tunAddr, err := net.ResolveUDPAddr("udp4", cfg.TunnelListen)
	if err != nil {
		return nil, err
	}
	if a.tun, err = net.ListenUDP("udp4", tunAddr); err != nil {
		return nil, fmt.Errorf("tunnel listen: %w", err)
	}
	for _, p := range protocols {
		c, err := listenShared(p.Port, p.Group)
		if err != nil {
			return nil, fmt.Errorf("%s listen :%d: %w", p.Name, p.Port, err)
		}
		if err := joinGroup(c, p.Group, a.lanIP); err != nil {
			return nil, fmt.Errorf("%s join %s: %w", p.Name, p.Group, err)
		}
		if a.selfIP != nil && !a.selfIP.Equal(a.lanIP) {
			// Also listen on the VPN/tunnel interface (e.g. Tailscale utun) so local Roon/RAATServer
			// announcements on that interface are heard and shareable.
			_ = joinGroup(c, p.Group, a.selfIP)
		}
		if p.AskFromPort {
			if err := multicastOut(c, a.lanIP); err != nil {
				return nil, fmt.Errorf("%s multicast out: %w", p.Name, err)
			}
		}
		a.ls[p.ID] = c
	}
	return a, nil
}

func (a *Agent) logf(f string, v ...any) {
	log.Printf("[agent %s] "+f, append([]any{a.cfg.Site}, v...)...)
}

func (a *Agent) Run() {
	lanIP, lanNet, selfIP, selfMAC := a.netState()
	if selfIP != nil && !selfIP.Equal(lanIP) {
		a.logf("%s on %s (%s), self %s (%s), hub %s, tunnel %s", version, a.cfg.Interface, lanNet, selfIP, selfMAC, a.hub, a.cfg.TunnelListen)
	} else {
		a.logf("%s on %s (%s), hub %s, tunnel %s", version, a.cfg.Interface, lanNet, a.hub, a.cfg.TunnelListen)
	}
	a.resolve(false)
	go a.heartbeatLoop()
	go a.resolveLoop()
	for i := range protocols {
		go a.listenLoop(&protocols[i])
	}
	a.tunnelLoop()
}

func (a *Agent) netState() (lanIP net.IP, lanNet *net.IPNet, selfIP net.IP, selfMAC string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lanIP, a.lanNet, a.selfIP, a.selfMAC
}

func sameIPNet(a, b *net.IPNet) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.IP.Equal(b.IP) && string(a.Mask) == string(b.Mask)
}

func (a *Agent) acceptSource(ip net.IP, lanNet *net.IPNet, selfIP net.IP) bool {
	return (lanNet != nil && lanNet.Contains(ip)) || ip.Equal(selfIP) || a.isConfiguredAdvIP(ip)
}

func (a *Agent) maybeRefreshNet() bool {
	a.mu.Lock()
	if time.Since(a.lastNetCheck) < 3*time.Second {
		a.mu.Unlock()
		return false
	}
	a.lastNetCheck = time.Now()
	a.mu.Unlock()
	return a.refreshNet()
}

// refreshNet re-checks the LAN interface IP/subnet and route to the hub so Wi-Fi
// switches, DHCP changes, or VPN reconnects take effect without restarting the agent.
func (a *Agent) refreshNet() bool {
	a.mu.Lock()
	a.lastNetCheck = time.Now()
	a.mu.Unlock()
	newLanIP, newLanNet, err := ifaceIPv4(a.cfg.Interface)
	if err != nil {
		newLanIP, newLanNet = nil, nil
	}
	var newSelfIP net.IP
	if a.hub != nil {
		newSelfIP = localIPFor(a.hub)
	}
	if newSelfIP == nil {
		newSelfIP = newLanIP
	}
	return a.applyNetChange(newLanIP, newLanNet, newSelfIP)
}

func (a *Agent) applyNetChange(newLanIP net.IP, newLanNet *net.IPNet, newSelfIP net.IP) bool {
	a.mu.Lock()
	oldLanIP, oldLanNet, oldSelfIP := a.lanIP, a.lanNet, a.selfIP
	if newLanIP == nil {
		newLanIP, newLanNet = oldLanIP, oldLanNet
	}
	if newSelfIP == nil {
		if newLanIP != nil {
			newSelfIP = newLanIP
		} else {
			newSelfIP = oldSelfIP
		}
	}
	lanIPChanged := !newLanIP.Equal(oldLanIP)
	lanNetChanged := !sameIPNet(newLanNet, oldLanNet)
	selfIPChanged := !newSelfIP.Equal(oldSelfIP)
	if !lanIPChanged && !lanNetChanged && !selfIPChanged {
		a.mu.Unlock()
		return false
	}
	a.lanIP, a.lanNet, a.selfIP = newLanIP, newLanNet, newSelfIP
	// Drop candidates from the previous subnet or matching our own new LAN IP.
	for k, c := range a.cands {
		cip := net.ParseIP(c.IP).To4()
		if cip == nil {
			continue
		}
		if newLanIP != nil && cip.Equal(newLanIP) && !newLanIP.Equal(newSelfIP) {
			delete(a.cands, k)
			continue
		}
		if newLanNet != nil && !newLanNet.Contains(cip) && !cip.Equal(newSelfIP) && !a.isConfiguredAdvIPLocked(cip) {
			delete(a.cands, k)
		}
	}
	// Immediately drop cached endpoint IPs that belong to the old subnet or collide with our new LAN IP.
	for _, e := range a.eps {
		if len(e.IPs) == 0 {
			continue
		}
		kept := e.IPs[:0]
		for _, ip := range e.IPs {
			if newLanIP != nil && ip.Equal(newLanIP) && !e.HasMAC(a.selfMAC) {
				continue
			}
			if newLanNet != nil && !newLanNet.Contains(ip) && !ip.Equal(newSelfIP) && (e.advIP == nil || !ip.Equal(e.advIP)) {
				continue
			}
			kept = append(kept, ip)
		}
		if len(kept) == 0 {
			e.IPs = nil
		} else {
			e.IPs = kept
		}
	}
	a.rebuildIndexLocked()
	a.mu.Unlock()

	a.logf("network changed: %s %v (%v) -> %v (%v), self %v -> %v",
		a.cfg.Interface, oldLanIP, oldLanNet, newLanIP, newLanNet, oldSelfIP, newSelfIP)

	for _, p := range protocols {
		c := a.ls[p.ID]
		if c == nil {
			continue
		}
		if lanIPChanged {
			if oldLanIP != nil {
				_ = leaveGroup(c, p.Group, oldLanIP)
			}
			if newLanIP != nil {
				if err := joinGroup(c, p.Group, newLanIP); err != nil && a.cfg.Debug {
					a.logf("%s rejoin %s on %s: %v", p.Name, p.Group, newLanIP, err)
				}
				if p.AskFromPort {
					_ = multicastOut(c, newLanIP)
				}
			}
		}
		if selfIPChanged {
			if oldSelfIP != nil && !oldSelfIP.Equal(oldLanIP) && !oldSelfIP.Equal(newLanIP) {
				_ = leaveGroup(c, p.Group, oldSelfIP)
			}
			if newSelfIP != nil && !newSelfIP.Equal(newLanIP) {
				_ = joinGroup(c, p.Group, newSelfIP)
			}
		}
	}
	return true
}

func (a *Agent) isSelfSent(ip net.IP, port uint16, payload []byte) bool {
	a.mu.Lock()
	selfIP, lanIP := a.selfIP, a.lanIP
	own := a.ownPorts[port]
	a.mu.Unlock()
	if !ip.Equal(selfIP) && !ip.Equal(lanIP) {
		return false
	}
	if own {
		return true
	}
	return a.sentDD.has(ip, port, payload)
}

// listenLoop: discovery from allowed endpoints on the LAN -> hub -> Core.
// Everything else is only noted as a candidate; nothing is ever re-broadcast.
func (a *Agent) listenLoop(p *protoDef) {
	c := a.ls[p.ID]
	buf := make([]byte, 65535)
	for {
		n, src, err := c.ReadFromUDP(buf)
		if err != nil {
			log.Fatalf("[agent] %s read: %v", p.Name, err)
		}
		ip := src.IP.To4()
		if ip == nil {
			continue
		}
		// Only accept packets from our LAN subnet, from this host's own reachable IP,
		// or from a configured endpoint's explicit advertise_ip (e.g. a Tailscale peer).
		// Drops loopback (127.0.0.1), local VM/Docker bridges, and unrelated VPN peers.
		lanIP, lanNet, selfIP, _ := a.netState()
		if !a.acceptSource(ip, lanNet, selfIP) {
			if a.maybeRefreshNet() {
				lanIP, lanNet, selfIP, _ = a.netState()
			}
			if !a.acceptSource(ip, lanNet, selfIP) {
				continue
			}
		}
		// When this host reaches the hub over a separate VPN IP (e.g. Tailscale 100.64.0.3 != en0),
		// ignore our own LAN IP so local Roon/RAATServer is discovered and shared via selfIP.
		if lanIP != nil && ip.Equal(lanIP) && !ip.Equal(selfIP) {
			continue
		}
		if a.isSelfSent(ip, uint16(src.Port), buf[:n]) {
			continue
		}
		ep := a.lookupIP(ip)
		if ep == nil || !ep.Has(p.Name) {
			// lookupIP may have just refreshed lanIP (e.g. same-subnet DHCP IP change);
			// re-check so this host's own new LAN IP is never recorded as a candidate.
			lanIP, _, selfIP, _ = a.netState()
			if lanIP != nil && ip.Equal(lanIP) && !ip.Equal(selfIP) {
				continue
			}
			a.noteCandidate(p, ip, buf[:n])
			continue
		}
		if !passiveForward(p, buf[:n]) {
			continue
		}
		if a.dd.dup(ip, uint16(src.Port), buf[:n]) {
			continue
		}
		a.forward(ep, p, ip, uint16(src.Port), uint16(p.Port), buf[:n])
	}
}

func (a *Agent) forward(ep *epState, p *protoDef, ip net.IP, sport, dport uint16, pkt []byte) {
	a.mu.Lock()
	ep.LastSeen = time.Now()
	advIP := ep.advIP
	a.mu.Unlock()
	srcIP := ip
	if advIP != nil && !advIP.Equal(ip) {
		if p.ID == ProtoMDNS {
			if rw := mdnsRewrite(pkt, ip, advIP); rw != nil {
				pkt = rw
			}
		}
		srcIP = advIP
	}
	m := &Msg{Type: TypeReply, Proto: p.ID, SrcIP: srcIP, SrcPort: sport, DstPort: dport, Payload: pkt}
	if _, err := a.tun.WriteToUDP(Encode(a.key, m), a.hub); err == nil {
		a.repliesTx.Add(1)
	}
	if a.cfg.Debug {
		if !srcIP.Equal(ip) {
			a.logf("%s endpoint %s %s (as %s):%d -> hub -> core :%d (%d bytes)", p.Name, ep.Name, ip, srcIP, sport, dport, len(pkt))
		} else {
			a.logf("%s endpoint %s %s:%d -> hub -> core :%d (%d bytes)", p.Name, ep.Name, ip, sport, dport, len(pkt))
		}
	}
}

func (a *Agent) tunnelLoop() {
	buf := make([]byte, 65535)
	for {
		n, src, err := a.tun.ReadFromUDP(buf)
		if err != nil {
			log.Fatalf("[agent] tunnel read: %v", err)
		}
		a.handleTunnelPacket(src, buf[:n], time.Now())
	}
}

func (a *Agent) handleTunnelPacket(src *net.UDPAddr, pkt []byte, now time.Time) {
	if !src.IP.Equal(a.hub.IP) {
		a.mu.Lock()
		shouldWarn := a.lastSrcWarn.IsZero() || now.Sub(a.lastSrcWarn) >= 30*time.Second
		if shouldWarn {
			a.lastSrcWarn = now
		}
		a.mu.Unlock()
		if shouldWarn {
			if _, err := Decode(a.key, pkt, now); err == nil {
				a.logf("WARNING: ignoring valid hub packet from %s (configured hub is %s) — asymmetric VPN/Tailscale routing? Set hub_address to %s in hub Settings and update this agent's config", src.IP, a.hub.IP, src.IP)
			} else {
				a.logf("ignoring packet from unexpected source %s (expected hub %s)", src.IP, a.hub.IP)
			}
		}
		return
	}
	m, err := Decode(a.key, pkt, now)
	if err != nil {
		a.logf("rejected packet from hub: %v", err)
		return
	}
	a.mu.Lock()
	a.lastHubRx = now
	a.noReplyWarned = false
	a.mu.Unlock()
	switch m.Type {
	case TypeConfig:
		a.applyConfig(m.Payload)
	case TypeDiscovery:
		a.discIn.Add(1)
		a.deliverToEndpoints(m)
	}
}

// deliverToEndpoints sends a Core datagram by unicast to each allowed endpoint of that protocol.
func (a *Agent) deliverToEndpoints(m *Msg) {
	p := protoByID(m.Proto)
	if p == nil {
		return
	}
	type target struct {
		name string
		ip   net.IP
	}
	var dst []target
	a.mu.Lock()
	for _, e := range a.eps {
		if e.Has(p.Name) {
			hasAdv := false
			for _, ip := range e.IPs {
				if e.advIP != nil && ip.Equal(e.advIP) {
					hasAdv = true
				}
				dst = append(dst, target{e.Name, ip})
			}
			// If this endpoint has an explicit VPN/reachable IP (e.g. Tailscale 100.64.0.5),
			// also target it directly so unicast RAAT queries work even if it's off-LAN.
			if e.advIP != nil && !hasAdv {
				dst = append(dst, target{e.Name, e.advIP})
			}
		}
	}
	a.mu.Unlock()
	if len(dst) == 0 {
		return
	}
	lanIP, lanNet, selfIP, _ := a.netState()
	out := a.ls[p.ID]
	if p.AskFromPort {
		// Ask this LAN's group from the shared listener; allowed devices' multicast answers
		// come back through listenLoop. A question advertises nothing.
		a.sentDD.mark(lanIP, uint16(p.Port), m.Payload)
		a.sentDD.mark(selfIP, uint16(p.Port), m.Payload)
		if _, err := out.WriteToUDP(m.Payload, &net.UDPAddr{IP: p.Group, Port: p.Port}); err == nil {
			a.toEP.Add(1)
		}
		if a.cfg.Debug {
			a.logf("%s core %s:%d -> group %s from :%d (%d bytes)", p.Name, m.SrcIP, m.SrcPort, p.Group, p.Port, len(m.Payload))
		}
		return
	}
	if p.GroupQuery {
		// Sonos (firmware 98.x) ignores an M-SEARCH sent to its own address and answers only
		// one sent to the group; mDNS devices answer a question from a non-5353 port by unicast
		// to that port. So ask the group from a private socket, and forward only answers from
		// allowed devices (readSession filters). A question advertises nothing, so no
		// Core-site device becomes visible on this LAN.
		s, err := a.session(p, lanIP, m.SrcIP, m.SrcPort, false)
		if err != nil {
			a.logf("%s session: %v", p.Name, err)
			return
		}
		if _, err := s.conn.WriteToUDP(m.Payload, &net.UDPAddr{IP: p.Group, Port: p.Port}); err == nil {
			a.toEP.Add(1)
		}
		if a.cfg.Debug {
			a.logf("%s core %s:%d -> group %s (%d bytes, answers filtered to %d allowed)", p.Name, m.SrcIP, m.SrcPort, p.Group, len(m.Payload), len(dst))
		}
		return
	}
	// Roon Ready: if the Core asked from a temporary port, ask from a private socket too, so the
	// device's answer is forwarded back to that exact port (readSession). Sent to the shared
	// port instead, the answer reaches the Core at 9003, which it ignores, and after a Core
	// restart the device stays lost until it searches by itself.
	lanOut := out
	if m.SrcPort != uint16(p.Port) && lanIP != nil {
		if s, err := a.session(p, lanIP, m.SrcIP, m.SrcPort, false); err == nil {
			lanOut = s.conn
		} else {
			a.logf("%s session: %v", p.Name, err)
		}
	}
	var vpnOut *net.UDPConn
	for _, t := range dst {
		if t.ip.Equal(selfIP) {
			// Target is this same machine (e.g. Roon/RAATServer running alongside this agent):
			// bind the query socket to selfIP so replies carry selfIP, and send host-only
			// multicast (TTL=0, LOOP=1) so all local :9003 listeners receive it despite SO_REUSEPORT.
			selfOut := out
			if s, err := a.session(p, selfIP, m.SrcIP, m.SrcPort, true); err == nil {
				selfOut = s.conn
			} else {
				a.logf("%s self session: %v", p.Name, err)
			}
			a.sentDD.mark(selfIP, uint16(p.Port), m.Payload)
			if _, err := selfOut.WriteToUDP(m.Payload, &net.UDPAddr{IP: p.Group, Port: p.Port}); err == nil {
				a.toEP.Add(1)
			}
			if _, err := selfOut.WriteToUDP(m.Payload, &net.UDPAddr{IP: t.ip, Port: int(m.DstPort)}); err == nil {
				a.toEP.Add(1)
			}
			if a.cfg.Debug {
				a.logf("%s core %s:%d -> local host %s %s (%d bytes)", p.Name, m.SrcIP, m.SrcPort, t.name, t.ip, len(m.Payload))
			}
			continue
		}
		sock := lanOut
		if (lanNet == nil || !lanNet.Contains(t.ip)) && selfIP != nil && !selfIP.Equal(lanIP) {
			if vpnOut == nil {
				if s, err := a.session(p, selfIP, m.SrcIP, m.SrcPort, false); err == nil {
					vpnOut = s.conn
				} else {
					a.logf("%s vpn session: %v", p.Name, err)
					vpnOut = out
				}
			}
			sock = vpnOut
		}
		if _, err := sock.WriteToUDP(m.Payload, &net.UDPAddr{IP: t.ip, Port: int(m.DstPort)}); err == nil {
			a.toEP.Add(1)
		}
		if a.cfg.Debug {
			a.logf("%s core %s:%d -> endpoint %s %s (%d bytes)", p.Name, m.SrcIP, m.SrcPort, t.name, t.ip, len(m.Payload))
		}
	}
}

func (a *Agent) session(p *protoDef, bindIP, coreIP net.IP, corePort uint16, localLoop bool) (*querySession, error) {
	key := fmt.Sprintf("%s/%s/%v/%s:%d", p.Name, bindIP, localLoop, coreIP, corePort)
	a.mu.Lock()
	defer a.mu.Unlock()
	if s, ok := a.sessions[key]; ok {
		s.expires = time.Now().Add(15 * time.Second)
		return s, nil
	}
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: bindIP})
	if err != nil {
		return nil, err
	}
	if localLoop {
		_ = multicastLocalLoop(c, bindIP)
	} else if p.GroupQuery {
		if err := multicastOut(c, bindIP); err != nil {
			c.Close()
			return nil, err
		}
	}
	localPort := uint16(c.LocalAddr().(*net.UDPAddr).Port)
	s := &querySession{p: p, conn: c, coreIP: coreIP, corePort: corePort, expires: time.Now().Add(15 * time.Second)}
	a.sessions[key] = s
	a.ownPorts[localPort] = true
	go a.readSession(key, localPort, s)
	return s, nil
}

func (a *Agent) readSession(key string, localPort uint16, s *querySession) {
	p := s.p
	buf := make([]byte, 65535)
	for {
		s.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, src, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			a.mu.Lock()
			done := time.Now().After(s.expires)
			if done {
				delete(a.sessions, key)
				delete(a.ownPorts, localPort)
			}
			a.mu.Unlock()
			if done {
				s.conn.Close()
				return
			}
			continue
		}
		ip := src.IP.To4()
		if ip == nil {
			continue
		}
		if ep := a.lookupIP(ip); ep != nil && ep.Has(p.Name) {
			a.forward(ep, p, ip, uint16(src.Port), s.corePort, buf[:n])
		}
	}
}

func (a *Agent) noteCandidate(p *protoDef, ip net.IP, pkt []byte) {
	hint, names, ok := candidateInfo(p, pkt)
	if !ok {
		return
	}
	k := ip.String() + "/" + p.Name
	a.mu.Lock()
	c, ok := a.cands[k]
	if !ok {
		if len(a.cands) >= 64 {
			a.mu.Unlock()
			return
		}
		c = &candidate{IP: ip.String(), Proto: p.Name, Hint: hint}
		a.cands[k] = c
	}
	c.Count++
	c.Last = time.Now()
	for _, n := range names {
		if len(c.Names) < 4 && !containsStr(c.Names, n) {
			c.Names = append(c.Names, n)
		}
	}
	if c.MAC == "" {
		c.MAC = a.macByIP[c.IP]
	}
	poke := c.MAC == "" && !c.poked
	c.poked = c.poked || poke
	a.mu.Unlock()
	if poke { // make the kernel ARP for it so the MAC shows up on the next resolve
		if conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: ip, Port: 9}); err == nil {
			conn.Write([]byte{0})
			conn.Close()
		}
	}
}

func (a *Agent) applyConfig(p []byte) {
	var c struct {
		Endpoints []Endpoint   `json:"endpoints"`
		Update    *updateOffer `json:"update"`
	}
	if err := json.Unmarshal(p, &c); err != nil {
		a.logf("bad config from hub: %v", err)
		return
	}
	a.maybeUpdate(c.Update)
	a.mu.Lock()
	changed := !a.gotConfig || len(c.Endpoints) != len(a.eps)
	next := map[string]*epState{}
	var valid []Endpoint
	for _, e := range c.Endpoints {
		if err := e.Normalize(); err != nil {
			continue
		}
		k := e.Key()
		var advIP net.IP
		if e.AdvertiseIP != "" {
			advIP = net.ParseIP(e.AdvertiseIP).To4()
		}
		valid = append(valid, e)
		if old, ok := a.eps[k]; ok {
			if strings.Join(old.Protocols, ",") != strings.Join(e.Protocols, ",") ||
				old.Name != e.Name ||
				old.AdvertiseIP != e.AdvertiseIP ||
				strings.Join(old.AllMACs(), ",") != strings.Join(e.AllMACs(), ",") {
				changed = true
			}
			old.Endpoint = e
			old.advIP = advIP
			next[k] = old
		} else {
			next[k] = &epState{Endpoint: e, advIP: advIP}
			changed = true
		}
	}
	a.eps, a.gotConfig = next, true
	a.rebuildIndexLocked()
	a.mu.Unlock()
	if changed {
		for _, e := range valid {
			switch {
			case e.MAC == "":
				a.logf("allowed: %s (VPN %s) %v", e.Name, e.AdvertiseIP, e.Protocols)
			case len(e.AltMACs) > 0 && e.AdvertiseIP != "":
				a.logf("allowed: %s (%s +%d MAC, via %s) %v", e.Name, e.MAC, len(e.AltMACs), e.AdvertiseIP, e.Protocols)
			case len(e.AltMACs) > 0:
				a.logf("allowed: %s (%s +%d MAC) %v", e.Name, e.MAC, len(e.AltMACs), e.Protocols)
			case e.AdvertiseIP != "":
				a.logf("allowed: %s (%s, via %s) %v", e.Name, e.MAC, e.AdvertiseIP, e.Protocols)
			default:
				a.logf("allowed: %s (%s) %v", e.Name, e.MAC, e.Protocols)
			}
		}
		a.resolve(true)
	}
}

func (a *Agent) isConfiguredAdvIP(ip net.IP) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.isConfiguredAdvIPLocked(ip)
}

func (a *Agent) isConfiguredAdvIPLocked(ip net.IP) bool {
	for _, e := range a.eps {
		if e.advIP != nil && e.advIP.Equal(ip) {
			return true
		}
	}
	return false
}

func (a *Agent) rebuildIndexLocked() {
	a.byIP = map[string]*epState{}
	for _, e := range a.eps {
		for _, ip := range e.IPs {
			a.byIP[ip.String()] = e
		}
		if e.advIP != nil {
			a.byIP[e.advIP.String()] = e
		}
	}
	for k, c := range a.cands {
		if ep := a.byIP[c.IP]; ep != nil && ep.Has(c.Proto) {
			delete(a.cands, k)
		}
	}
}

func (a *Agent) lookupIP(ip net.IP) *epState {
	a.mu.Lock()
	e := a.byIP[ip.String()]
	stale := time.Since(a.lastARP) > 5*time.Second
	a.mu.Unlock()
	if e == nil && stale {
		a.resolve(false) // unknown sender: maybe an allowed device changed IP
		a.mu.Lock()
		e = a.byIP[ip.String()]
		a.mu.Unlock()
	}
	return e
}

func (a *Agent) resolveLoop() {
	for range time.Tick(15 * time.Second) {
		a.resolve(false)
		a.expireCandidates()
	}
}

func (a *Agent) expireCandidates() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, c := range a.cands {
		if time.Since(c.Last) > 30*time.Minute {
			delete(a.cands, k)
		}
	}
}

func ipsString(ips []net.IP) string {
	s := make([]string, len(ips))
	for i, ip := range ips {
		s[i] = ip.String()
	}
	sort.Strings(s)
	return strings.Join(s, ",")
}

// resolve maps allowed MACs to their current IPs using the neighbor table, plus this
// agent host's own MAC/IP (so Roon/RAATServer running on the same machine can be shared).
// It refreshes interface/VPN addresses first so Wi-Fi switches are picked up automatically.
// If an allowed device is missing, sweep the subnet (at most every 2 minutes) to refresh it.
func (a *Agent) resolve(forceSweep bool) {
	a.refreshNet()
	_, _, selfIP, selfMAC := a.netState()
	ents, err := readARP(a.cfg.Interface)
	if err != nil && (selfMAC == "" || selfIP == nil) {
		return
	}
	doSweep, sweepNet := a.applyARP(ents, time.Now(), forceSweep)
	if doSweep && sweepNet != nil {
		go func() {
			sweep(sweepNet)
			time.Sleep(2 * time.Second)
			a.resolve(false)
		}()
	}
}

func (a *Agent) applyARP(ents []arpEntry, now time.Time, forceSweep bool) (doSweep bool, sweepNet *net.IPNet) {
	a.mu.Lock()
	lanIP, lanNet, selfIP, selfMAC := a.lanIP, a.lanNet, a.selfIP, a.selfMAC
	if selfMAC != "" && selfIP != nil {
		filtered := make([]arpEntry, 0, len(ents)+1)
		for _, e := range ents {
			// Always replace the OS's own permanent ARP entry for lanIP with (selfIP, selfMAC),
			// so macOS Private Wi-Fi Addresses on en0 never leak as a second host entry and
			// VPN/Tailscale hosts resolve only to selfIP.
			if lanIP != nil && e.IP.Equal(lanIP) {
				continue
			}
			if e.MAC == selfMAC && e.IP.Equal(selfIP) {
				continue
			}
			filtered = append(filtered, e)
		}
		ents = append(filtered, arpEntry{IP: selfIP, MAC: selfMAC})
	}
	ipsByMAC := map[string][]net.IP{}
	macByIP := map[string]string{}
	for _, e := range ents {
		ipsByMAC[e.MAC] = append(ipsByMAC[e.MAC], e.IP)
		macByIP[e.IP.String()] = e.MAC
	}
	a.lastARP = now
	a.macByIP = macByIP
	for _, c := range a.cands {
		if c.MAC == "" {
			c.MAC = macByIP[c.IP]
		}
	}
	missing := false
	for _, e := range a.eps {
		macs := e.AllMACs()
		if len(macs) == 0 {
			// VPN-IP-only endpoint (no MAC): reached directly via e.advIP.
			e.IPs = nil
			continue
		}
		var ips []net.IP
		seenIP := map[string]bool{}
		for _, m := range macs {
			for _, ip := range ipsByMAC[m] {
				if !seenIP[ip.String()] {
					seenIP[ip.String()] = true
					ips = append(ips, ip)
				}
			}
		}
		id := e.Key()
		if len(ips) > 0 {
			e.lastARPSeen = now
			if old, cur := ipsString(e.IPs), ipsString(ips); old != cur {
				if old == "" {
					a.logf("%s (%s) found at %s", e.Name, id, cur)
				} else {
					a.logf("%s (%s) moved %s -> %s", e.Name, id, old, cur)
				}
				e.IPs = ips
			}
			continue
		}
		if len(e.IPs) > 0 {
			// Immediately drop IPs that moved to another subnet, collided with this host's LAN IP,
			// or were reassigned to another MAC.
			kept := e.IPs[:0]
			for _, ip := range e.IPs {
				if lanIP != nil && ip.Equal(lanIP) && !e.HasMAC(selfMAC) {
					continue
				}
				if owner := macByIP[ip.String()]; owner != "" && !e.HasMAC(owner) {
					continue
				}
				if lanNet != nil && !lanNet.Contains(ip) && !ip.Equal(selfIP) && (e.advIP == nil || !ip.Equal(e.advIP)) {
					continue
				}
				kept = append(kept, ip)
			}
			if len(kept) == 0 {
				a.logf("%s (%s) no longer on network", e.Name, id)
				e.IPs = nil
			} else if !e.lastARPSeen.IsZero() && now.Sub(e.lastARPSeen) >= arpStaleAfter {
				a.logf("%s (%s) no longer on network (was %s)", e.Name, id, ipsString(kept))
				e.IPs = nil
			} else {
				e.IPs = kept
			}
		}
		if e.advIP == nil {
			missing = true
		}
	}
	a.rebuildIndexLocked()
	doSweep = missing && lanNet != nil && (forceSweep || now.Sub(a.lastSweep) > 2*time.Minute)
	if doSweep {
		a.lastSweep = now
	}
	sweepNet = lanNet
	a.mu.Unlock()
	return doSweep, sweepNet
}

func (a *Agent) heartbeatLoop() {
	for {
		a.sendHeartbeat()
		time.Sleep(10 * time.Second)
	}
}

type epReport struct {
	Key         string   `json:"key,omitempty"`
	Name        string   `json:"name"`
	MAC         string   `json:"mac,omitempty"`
	AltMACs     []string `json:"alt_macs,omitempty"`
	IPs         []string `json:"ips,omitempty"`
	Protocols   []string `json:"protocols"`
	LastSeenSec int      `json:"last_seen_sec"` // -1 = never
}

type candReport struct {
	IP      string   `json:"ip"`
	MAC     string   `json:"mac,omitempty"`
	Kind    string   `json:"kind"`
	Proto   string   `json:"proto,omitempty"`
	Names   []string `json:"names,omitempty"`
	Packets int      `json:"packets"`
	AgoSec  int      `json:"last_seen_sec"`
}

func (a *Agent) report() map[string]any {
	a.mu.Lock()
	var eps []epReport
	for _, e := range a.eps {
		r := epReport{Key: e.Key(), Name: e.Name, MAC: e.MAC, AltMACs: e.AltMACs, Protocols: e.Protocols, LastSeenSec: -1}
		for _, ip := range e.IPs {
			r.IPs = append(r.IPs, ip.String())
		}
		sort.Strings(r.IPs)
		if !e.LastSeen.IsZero() {
			r.LastSeenSec = int(time.Since(e.LastSeen).Seconds())
		}
		eps = append(eps, r)
	}
	var cands []*candidate
	for _, c := range a.cands {
		cands = append(cands, c)
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].Last.After(cands[j].Last) })
	var cr []candReport
	for i, c := range cands {
		if i == 30 {
			break
		}
		cr = append(cr, candReport{IP: c.IP, MAC: c.MAC, Kind: c.Hint, Proto: c.Proto, Names: c.Names, Packets: c.Count, AgoSec: int(time.Since(c.Last).Seconds())})
	}
	lanIPStr, lanNetStr := "", ""
	if a.lanIP != nil {
		lanIPStr = a.lanIP.String()
	}
	if a.lanNet != nil {
		lanNetStr = a.lanNet.String()
	}
	a.mu.Unlock()
	sort.Slice(eps, func(i, j int) bool { return eps[i].Name < eps[j].Name })
	return map[string]any{
		"site": a.cfg.Site, "version": version, "lan_ip": lanIPStr,
		"lan_net": lanNetStr, "interface": a.cfg.Interface,
		"uptime_sec":        int(time.Since(a.started).Seconds()),
		"core_discovery_in": a.discIn.Load(),
		"sent_to_endpoints": a.toEP.Load(),
		"endpoint_pkts_out": a.repliesTx.Load(),
		"endpoints":         eps,
		"update_status":     a.updateStatus,
		"not_shared":        cr,
	}
}

func (a *Agent) checkHubReplyTimeout(now time.Time) (warn bool, waited time.Duration, never bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lastHubRx.IsZero() {
		waited = now.Sub(a.started)
		if waited >= 30*time.Second && !a.noReplyWarned {
			a.noReplyWarned = true
			return true, waited, true
		}
		return false, 0, true
	}
	waited = now.Sub(a.lastHubRx)
	if waited < 30*time.Second {
		a.noReplyWarned = false
		return false, 0, false
	}
	if !a.noReplyWarned {
		a.noReplyWarned = true
		return true, waited, false
	}
	return false, 0, false
}

func (a *Agent) sendHeartbeat() {
	p, _ := json.Marshal(a.report())
	a.tun.WriteToUDP(Encode(a.key, &Msg{Type: TypeHeartbeat, Payload: p}), a.hub)
	if warn, waited, never := a.checkHubReplyTimeout(time.Now()); warn {
		if never {
			a.logf("no reply from hub %s after %s since startup (check hub_address, VPN return path, keys, clocks)", a.hub, waited.Round(time.Second))
		} else {
			a.logf("no reply from hub %s for %s (check hub, VPN, keys, clocks)", a.hub, waited.Round(time.Second))
		}
	}
}

func containsStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
