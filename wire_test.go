package main

import (
	"bytes"
	"encoding/json"
	"html/template"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWireRoundTrip(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	in := &Msg{Type: TypeReply, Proto: ProtoRAAT, SrcIP: net.IPv4(10, 2, 0, 121), SrcPort: 38162, DstPort: 9003, Payload: []byte("SOOD\x02Q...")}
	b := Encode(key, in)
	out, err := Decode(key, b, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if out.Type != in.Type || !out.SrcIP.Equal(in.SrcIP) || out.SrcPort != in.SrcPort || out.DstPort != in.DstPort || !bytes.Equal(out.Payload, in.Payload) {
		t.Fatalf("mismatch: %+v", out)
	}
}

func TestWireRejects(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	b := Encode(key, &Msg{Type: TypeHeartbeat, Payload: []byte("{}")})
	if _, err := Decode(bytes.Repeat([]byte{8}, 32), b, time.Now()); err != errAuth {
		t.Fatalf("wrong key: got %v", err)
	}
	b[25] ^= 1
	if _, err := Decode(key, b, time.Now()); err != errAuth {
		t.Fatalf("tampered: got %v", err)
	}
	old := Encode(key, &Msg{Type: TypeHeartbeat, Time: time.Now().Add(-10 * time.Minute)})
	if _, err := Decode(key, old, time.Now()); err != errStale {
		t.Fatalf("stale: got %v", err)
	}
	if _, err := Decode(key, []byte("hello"), time.Now()); err != errShort {
		t.Fatalf("short: got %v", err)
	}
}

func TestUDPChecksum(t *testing.T) {
	p := buildIPv4UDP(net.IPv4(10, 2, 0, 121), 38162, net.IPv4(10, 1, 0, 15), 9003, []byte("abc"))
	if checksum(p[:20]) != 0 {
		t.Fatal("ip header checksum invalid")
	}
	u := p[20:]
	ps := append([]byte{10, 2, 0, 121, 10, 1, 0, 15, 0, 17, 0, byte(len(u))}, u...)
	if checksum(ps) != 0 {
		t.Fatal("udp checksum invalid")
	}
}

func TestDedup(t *testing.T) {
	d := newDedup(100 * time.Millisecond)
	ip := net.IPv4(1, 2, 3, 4)
	if d.dup(ip, 1, []byte("x")) || !d.dup(ip, 1, []byte("x")) || d.dup(ip, 2, []byte("x")) {
		t.Fatal("dedup logic")
	}
	if d.has(ip, 3, []byte("y")) {
		t.Fatal("unexpected has")
	}
	d.mark(ip, 3, []byte("y"))
	if !d.has(ip, 3, []byte("y")) {
		t.Fatal("expected has after mark")
	}
	time.Sleep(120 * time.Millisecond)
	if d.dup(ip, 1, []byte("x")) || d.has(ip, 3, []byte("y")) {
		t.Fatal("dedup window")
	}
}

func TestPassword(t *testing.T) {
	h, err := hashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !checkPassword(h, "correct horse") || checkPassword(h, "wrong") || checkPassword("garbage", "x") {
		t.Fatal("password check wrong")
	}
}

func TestSumsList(t *testing.T) {
	sums := []byte("abc123  roon-site-bridge-linux-arm64.tar.gz\nDEF456 *roon-site-bridge-linux-armv7.tar.gz\n7890ab  roon-site-bridge-darwin-arm64.tar.gz\n")
	if !sumsList(sums, "roon-site-bridge-linux-arm64.tar.gz", "ABC123") || !sumsList(sums, "roon-site-bridge-linux-armv7.tar.gz", "def456") || !sumsList(sums, "roon-site-bridge-darwin-arm64.tar.gz", "7890AB") {
		t.Fatal("expected matches")
	}
	if sumsList(sums, "roon-site-bridge-linux-arm64.tar.gz", "def456") || sumsList(sums, "roon-site-bridge-linux-amd64.tar.gz", "abc123") {
		t.Fatal("unexpected match")
	}
}

func TestUpdateOfferMatchesLocal(t *testing.T) {
	// Legacy Linux hub omits OS field -> must match linux/arm64, NOT darwin/arm64.
	legacy := &updateOffer{Version: "0.9.4", Arch: "arm64"}
	if !legacy.matchesLocal("linux", "arm64") {
		t.Fatal("legacy offer should match linux/arm64")
	}
	if legacy.matchesLocal("darwin", "arm64") {
		t.Fatal("legacy linux offer must not match darwin/arm64")
	}
	mac := &updateOffer{Version: "0.9.5", OS: "darwin", Arch: "arm64"}
	if !mac.matchesLocal("darwin", "arm64") || mac.matchesLocal("linux", "arm64") || mac.matchesLocal("darwin", "amd64") {
		t.Fatal("darwin/arm64 offer matching wrong")
	}
}

func TestAgentInstallTemplateRenders(t *testing.T) {
	var b bytes.Buffer
	err := installTmpl.Execute(&b, map[string]string{
		"Site": "Office", "SitePath": "Office", "Hub": "http://10.1.0.20:8080", "Token": "deadbeef",
		"AgentIP": "10.2.0.14", "OS": "darwin", "Arch": "arm64", "Unit": serviceUnit, "Plist": launchdPlist,
		"Version": version, "ReleaseBase": releaseBaseURL(),
	})
	if err != nil {
		t.Fatal(err)
	}
	s := b.String()
	for _, want := range []string{"Darwin", "launchctl bootstrap", "com.roon-site-bridge.plist", "shasum -a 256", "systemctl", "Installed files:", "$SERVICE_FILE"} {
		if !bytes.Contains([]byte(s), []byte(want)) {
			t.Fatalf("rendered agent installer missing %q", want)
		}
	}
	cmd := exec.Command("sh", "-n")
	cmd.Stdin = strings.NewReader(s)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("rendered agent installer failed sh -n: %v\n%s", err, out)
	}
}

func TestReleaseBaseURL(t *testing.T) {
	orig := releaseRepo
	t.Cleanup(func() { releaseRepo = orig })

	t.Setenv("RSB_REPO", "")
	if got := releaseBaseURL(); got != "https://github.com/adresner/roon-site-bridge/releases/download" {
		t.Fatalf("default releaseBaseURL = %q", got)
	}

	releaseRepo = "zfhxi/roon-site-bridge"
	if got := releaseBaseURL(); got != "https://github.com/zfhxi/roon-site-bridge/releases/download" {
		t.Fatalf("injected releaseBaseURL = %q", got)
	}

	t.Setenv("RSB_REPO", " /custom/fork/ ")
	if got := releaseBaseURL(); got != "https://github.com/custom/fork/releases/download" {
		t.Fatalf("env override releaseBaseURL = %q", got)
	}
}

func TestResolveWebListen(t *testing.T) {
	cases := []struct {
		base, env, want string
		wantErr         bool
	}{
		{"", "", ":8080", false},
		{":9000", "", ":9000", false},
		{"", "8090", ":8090", false},
		{":8080", "8090", ":8090", false},
		{"10.1.0.20:8080", "8090", "10.1.0.20:8090", false},
		{"off", "8090", ":8090", false},
		{":8080", ":8090", ":8090", false},
		{":8080", "127.0.0.1:8090", "127.0.0.1:8090", false},
		{":8080", "off", "off", false},
		{":8080", "0", "", true},
		{":8080", "70000", "", true},
		{":8080", "abc", "", true},
		{":8080", ":abc", "", true},
	}
	for _, tc := range cases {
		got, err := resolveWebListen(tc.base, tc.env)
		if tc.wantErr {
			if err == nil {
				t.Errorf("resolveWebListen(%q, %q) = %q, want error", tc.base, tc.env, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("resolveWebListen(%q, %q) = (%q, %v), want (%q, nil)", tc.base, tc.env, got, err, tc.want)
		}
	}
}

func TestLoadConfigWebPortEnv(t *testing.T) {
	raw := []byte(`{"role":"hub","core_ips":["10.1.0.15"],"web_listen":":8080"}`)
	t.Setenv(webPortEnv, "8091")
	cfg, err := LoadConfigBytes(raw, "test.json")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WebListen != ":8091" {
		t.Fatalf("got WebListen=%q, want :8091", cfg.WebListen)
	}
	t.Setenv(webPortEnv, "notaport")
	if _, err := LoadConfigBytes(raw, "test.json"); err == nil {
		t.Fatal("expected error for invalid RSB_WEB_PORT")
	}
}

func TestFragmentIPv4(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789abcdef"), 200) // 3200 bytes: a large mDNS answer
	pkt := buildIPv4UDP(net.IPv4(10, 3, 0, 56), 5353, net.IPv4(224, 0, 0, 251), 5353, payload)
	if f := fragmentIPv4(pkt, 1500); len(f) != 3 {
		t.Fatalf("got %d fragments, want 3", len(f))
	}
	var data []byte
	for i, f := range fragmentIPv4(pkt, 1500) {
		if len(f) > 1500 || checksum(f[:20]) != 0 || int(f[2])<<8|int(f[3]) != len(f) {
			t.Fatalf("fragment %d: bad size or header checksum", i)
		}
		if !bytes.Equal(f[4:6], pkt[4:6]) || !bytes.Equal(f[12:20], pkt[12:20]) {
			t.Fatalf("fragment %d: id or addresses differ", i)
		}
		flags := int(f[6])<<8 | int(f[7])
		if off := (flags & 0x1fff) * 8; off != len(data) {
			t.Fatalf("fragment %d: offset %d, want %d", i, off, len(data))
		}
		if more := flags&0x2000 != 0; more != (i < 2) {
			t.Fatalf("fragment %d: more-fragments flag %v", i, more)
		}
		data = append(data, f[20:]...)
	}
	if !bytes.Equal(data, pkt[20:]) {
		t.Fatal("reassembled data differs")
	}
	if f := fragmentIPv4(pkt[:100], 1500); len(f) != 1 || len(f[0]) != 100 {
		t.Fatal("small packet must pass unchanged")
	}
}

func TestAdvertiseIPConfigAndForward(t *testing.T) {
	keyHex := "0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20"
	good := []byte(`{"role":"hub","core_ips":["192.168.22.249"],"sites":[{"name":"MBP","agent":"100.64.0.3:9005","key":"` + keyHex + `","endpoints":[{"name":"iPhone 16","mac":"b6:c1:8f:73:0b:d4","protocols":["raat"],"advertise_ip":"100.64.0.5"}]}]}`)
	cfg, err := LoadConfigBytes(good, "good.json")
	if err != nil {
		t.Fatalf("LoadConfigBytes good: %v", err)
	}
	if cfg.Sites[0].Endpoints[0].AdvertiseIP != "100.64.0.5" {
		t.Fatalf("got AdvertiseIP=%q", cfg.Sites[0].Endpoints[0].AdvertiseIP)
	}
	bad := []byte(`{"role":"hub","core_ips":["192.168.22.249"],"sites":[{"name":"MBP","agent":"100.64.0.3:9005","key":"` + keyHex + `","endpoints":[{"name":"iPhone 16","mac":"b6:c1:8f:73:0b:d4","protocols":["raat"],"advertise_ip":"not-an-ip"}]}]}`)
	if _, err := LoadConfigBytes(bad, "bad.json"); err == nil {
		t.Fatal("expected error for invalid advertise_ip")
	}

	// Verify Hub nameForIP / standInFor recognize AdvertiseIP.
	st := &siteState{cfg: Site{Name: "MBP", Endpoints: []Endpoint{
		{Name: "iPhone 16", MAC: "b6:c1:8f:73:0b:d4", Protocols: []string{"raat", "airplay"}, AdvertiseIP: "100.64.0.5", StandIn: "192.168.22.240"},
	}}}
	if got := st.nameForIP("100.64.0.5"); got != "iPhone 16" {
		t.Fatalf("nameForIP = %q, want iPhone 16", got)
	}
	if got := st.standInFor(net.IPv4(100, 64, 0, 5)); !got.Equal(net.IPv4(192, 168, 22, 240)) {
		t.Fatalf("standInFor = %v, want 192.168.22.240", got)
	}

	// Verify Agent.forward rewrites LAN SrcIP (192.168.1.8) -> AdvertiseIP (100.64.0.5).
	hubConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer hubConn.Close()
	agentConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer agentConn.Close()
	key, _ := parseKey(keyHex)
	a := &Agent{
		cfg: &Config{Site: "MBP"},
		key: key,
		hub: hubConn.LocalAddr().(*net.UDPAddr),
		tun: agentConn,
		eps: map[string]*epState{},
	}
	ep := &epState{
		Endpoint: Endpoint{Name: "iPhone 16", MAC: "b6:c1:8f:73:0b:d4", Protocols: []string{"raat"}, AdvertiseIP: "100.64.0.5"},
		IPs:      []net.IP{net.IPv4(192, 168, 1, 8)},
		advIP:    net.IPv4(100, 64, 0, 5).To4(),
	}
	a.eps[ep.MAC] = ep
	a.rebuildIndexLocked()
	if !a.isConfiguredAdvIP(net.IPv4(100, 64, 0, 5)) || a.isConfiguredAdvIP(net.IPv4(100, 64, 0, 9)) {
		t.Fatal("isConfiguredAdvIP mismatch")
	}
	if a.byIP["100.64.0.5"] != ep || a.byIP["192.168.1.8"] != ep {
		t.Fatal("rebuildIndexLocked should index both LAN IP and AdvertiseIP")
	}
	a.forward(ep, protoByID(ProtoRAAT), net.IPv4(192, 168, 1, 8), 58987, 51234, []byte("SOOD\x02R"))
	hubConn.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 1024)
	n, _, err := hubConn.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("hub recv: %v", err)
	}
	msg, err := Decode(key, buf[:n], time.Now())
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if !msg.SrcIP.Equal(net.IPv4(100, 64, 0, 5)) || msg.SrcPort != 58987 || msg.DstPort != 51234 {
		t.Fatalf("forwarded msg = %+v, want SrcIP=100.64.0.5 SrcPort=58987 DstPort=51234", msg)
	}
}

func TestAgentObservability(t *testing.T) {
	var logs bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(origOut) })

	key := bytes.Repeat([]byte{9}, 32)
	start := time.Now().Add(-35 * time.Second)
	a := &Agent{
		cfg:     &Config{Site: "MBP"},
		key:     key,
		hub:     &net.UDPAddr{IP: net.IPv4(192, 168, 22, 249), Port: 9005},
		started: start,
		eps:     map[string]*epState{},
	}

	// 1. Valid packet arriving from asymmetric VPN IP (100.64.0.2 instead of 192.168.22.249):
	// should log an actionable hub_address warning once, then rate-limit.
	now := time.Now()
	validPkt := Encode(key, &Msg{Type: TypeConfig, Time: now, Payload: []byte(`{"endpoints":[]}`)})
	wrongSrc := &net.UDPAddr{IP: net.IPv4(100, 64, 0, 2), Port: 9005}
	a.handleTunnelPacket(wrongSrc, validPkt, now)
	a.handleTunnelPacket(wrongSrc, validPkt, now.Add(5*time.Second)) // rate-limited
	got := logs.String()
	if !strings.Contains(got, "ignoring valid hub packet from 100.64.0.2 (configured hub is 192.168.22.249)") ||
		!strings.Contains(got, "Set hub_address to 100.64.0.2") {
		t.Fatalf("unexpected mismatch log: %q", got)
	}
	if strings.Count(got, "ignoring valid hub packet") != 1 {
		t.Fatalf("expected rate-limited single log, got %q", got)
	}
	if !a.lastHubRx.IsZero() {
		t.Fatal("mismatched source packet must not update lastHubRx")
	}

	// After 30s rate-limit window, an unauthenticated packet from another IP logs a generic warning.
	logs.Reset()
	a.handleTunnelPacket(&net.UDPAddr{IP: net.IPv4(10, 0, 0, 9), Port: 9005}, []byte("garbage"), now.Add(31*time.Second))
	if !strings.Contains(logs.String(), "ignoring packet from unexpected source 10.0.0.9") {
		t.Fatalf("expected generic unexpected source log, got %q", logs.String())
	}

	// 2. checkHubReplyTimeout must trigger when lastHubRx is zero after >=30s since startup.
	if warn, _, never := a.checkHubReplyTimeout(start.Add(20 * time.Second)); warn || !never {
		t.Fatalf("unexpected warn at 20s: warn=%v never=%v", warn, never)
	}
	if warn, _, never := a.checkHubReplyTimeout(start.Add(35 * time.Second)); !warn || !never {
		t.Fatalf("expected initial timeout warn at 35s: warn=%v never=%v", warn, never)
	}
	// Must not repeat while still unheard.
	if warn, _, _ := a.checkHubReplyTimeout(start.Add(45 * time.Second)); warn {
		t.Fatal("expected single warning until hub replies")
	}
	// Once a valid packet from the configured hub arrives, timeout resets.
	a.handleTunnelPacket(&net.UDPAddr{IP: net.IPv4(192, 168, 22, 249), Port: 9005}, validPkt, start.Add(50*time.Second))
	if a.lastHubRx.IsZero() || a.noReplyWarned {
		t.Fatal("valid hub packet should record lastHubRx and clear noReplyWarned")
	}
	if warn, _, never := a.checkHubReplyTimeout(start.Add(70 * time.Second)); warn || never {
		t.Fatalf("unexpected warn 20s after reply: warn=%v never=%v", warn, never)
	}
	if warn, _, never := a.checkHubReplyTimeout(start.Add(85 * time.Second)); !warn || never {
		t.Fatalf("expected post-reply timeout warn at 35s: warn=%v never=%v", warn, never)
	}
}

func TestAgentWiFiSwitchAndStaleARP(t *testing.T) {
	_, net0, _ := net.ParseCIDR("192.168.0.0/24")
	_, net1, _ := net.ParseCIDR("192.168.1.0/24")
	selfMAC := "a4:83:e7:11:22:33"
	privMAC := "e2:89:29:22:75:c4"
	speakerMAC := "11:22:33:44:55:66"
	t0 := time.Now()

	a := &Agent{
		cfg:     &Config{Site: "MBP", Interface: "en0"},
		lanIP:   net.IPv4(192, 168, 0, 239).To4(),
		lanNet:  net0,
		selfIP:  net.IPv4(100, 64, 0, 3).To4(),
		selfMAC: selfMAC,
		eps: map[string]*epState{
			selfMAC:    {Endpoint: Endpoint{Name: "MacBook Pro", MAC: selfMAC, Protocols: []string{"raat"}}},
			privMAC:    {Endpoint: Endpoint{Name: "Old Private MAC", MAC: privMAC, Protocols: []string{"raat"}}, IPs: []net.IP{net.IPv4(192, 168, 0, 239).To4()}, lastARPSeen: t0},
			speakerMAC: {Endpoint: Endpoint{Name: "Holo Red", MAC: speakerMAC, Protocols: []string{"raat"}}},
		},
		byIP:    map[string]*epState{},
		macByIP: map[string]string{},
		cands: map[string]*candidate{
			"192.168.0.88/raat": {IP: "192.168.0.88", Proto: "raat"},
			"192.168.1.88/raat": {IP: "192.168.1.88", Proto: "raat"},
			"100.64.0.9/raat":   {IP: "100.64.0.9", Proto: "raat"},
		},
	}

	// 1. OS ARP lists our own en0 with a Private Wi-Fi MAC; applyARP must replace it with
	// (selfIP, selfMAC) and clear the stale Private-MAC endpoint's colliding LAN IP.
	a.applyARP([]arpEntry{
		{IP: net.IPv4(192, 168, 0, 239).To4(), MAC: privMAC},
		{IP: net.IPv4(192, 168, 0, 50).To4(), MAC: speakerMAC},
	}, t0, false)
	if got := ipsString(a.eps[selfMAC].IPs); got != "100.64.0.3" {
		t.Fatalf("self endpoint IPs = %q, want 100.64.0.3", got)
	}
	if len(a.eps[privMAC].IPs) != 0 {
		t.Fatalf("stale private-MAC endpoint should clear colliding lanIP, got %v", a.eps[privMAC].IPs)
	}
	if got := ipsString(a.eps[speakerMAC].IPs); got != "192.168.0.50" {
		t.Fatalf("speaker IPs = %q, want 192.168.0.50", got)
	}

	// 2. Switch Wi-Fi to 192.168.1.88/24 (Tailscale selfIP unchanged at 100.64.0.3).
	changed := a.applyNetChange(net.IPv4(192, 168, 1, 88).To4(), net1, net.IPv4(100, 64, 0, 3).To4())
	if !changed {
		t.Fatal("expected applyNetChange to report change")
	}
	if got := ipsString(a.eps[selfMAC].IPs); got != "100.64.0.3" {
		t.Fatalf("self endpoint should keep 100.64.0.3 across Wi-Fi switch, got %q", got)
	}
	if len(a.eps[speakerMAC].IPs) != 0 {
		t.Fatalf("old-subnet speaker IP should clear immediately on subnet switch, got %v", a.eps[speakerMAC].IPs)
	}
	if _, exists := a.cands["192.168.0.88/raat"]; exists {
		t.Fatal("old-subnet candidate should be pruned on Wi-Fi switch")
	}
	if _, exists := a.cands["192.168.1.88/raat"]; exists {
		t.Fatal("new own lanIP candidate should be pruned on Wi-Fi switch")
	}

	// 3. Speaker appears on new subnet, then disappears: keep IP briefly (before sweep),
	// clear after arpStaleAfter.
	a.applyARP([]arpEntry{{IP: net.IPv4(192, 168, 1, 60).To4(), MAC: speakerMAC}}, t0.Add(time.Minute), false)
	if got := ipsString(a.eps[speakerMAC].IPs); got != "192.168.1.60" {
		t.Fatalf("speaker on new subnet = %q, want 192.168.1.60", got)
	}
	a.applyARP(nil, t0.Add(2*time.Minute), false)
	if got := ipsString(a.eps[speakerMAC].IPs); got != "192.168.1.60" {
		t.Fatalf("idle speaker should not flicker before arpStaleAfter, got %q", got)
	}
	a.applyARP(nil, t0.Add(time.Minute+arpStaleAfter+time.Second), false)
	if len(a.eps[speakerMAC].IPs) != 0 {
		t.Fatalf("speaker missing past arpStaleAfter should clear, got %v", a.eps[speakerMAC].IPs)
	}

	// 4. Direct LAN / site-to-site VPN mode (selfIP == lanIP): even when en0 uses a Private
	// Wi-Fi MAC in ARP, the host resolves only under its stable selfMAC.
	a.applyNetChange(net.IPv4(192, 168, 1, 88).To4(), net1, net.IPv4(192, 168, 1, 88).To4())
	a.applyARP([]arpEntry{
		{IP: net.IPv4(192, 168, 1, 88).To4(), MAC: "9e:54:7e:2a:bb:c5"},
	}, t0.Add(10*time.Minute), false)
	if got := ipsString(a.eps[selfMAC].IPs); got != "192.168.1.88" {
		t.Fatalf("direct-LAN self endpoint IPs = %q, want 192.168.1.88", got)
	}
	if got := a.macByIP["192.168.1.88"]; got != selfMAC {
		t.Fatalf("macByIP[192.168.1.88] = %q, want %q", got, selfMAC)
	}
}

func TestVPNOnlyAndMultiMACConfigAndAgent(t *testing.T) {
	keyHex := "0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20"
	raw := []byte(`{"role":"hub","core_ips":["192.168.22.249"],"sites":[{"name":"MBP","agent":"100.64.0.3:9005","key":"` + keyHex + `","endpoints":[` +
		`{"name":"iPhone VPN","protocols":["raat"],"advertise_ip":"100.64.0.5"},` +
		`{"name":"iPad","mac":"E2:89:29:22:75:C4","alt_macs":["9e:54:7e:2a:bb:c5","e2:89:29:22:75:c4"],"protocols":["raat","airplay"]},` +
		`{"name":"Promoted","alt_macs":["aa:bb:cc:dd:ee:01","aa:bb:cc:dd:ee:02"],"protocols":["raat"]}` +
		`]}]}`)
	cfg, err := LoadConfigBytes(raw, "multi.json")
	if err != nil {
		t.Fatalf("LoadConfigBytes valid: %v", err)
	}
	eps := cfg.Sites[0].Endpoints
	if eps[0].Key() != "ip:100.64.0.5" || eps[0].MAC != "" || eps[0].AdvertiseIP != "100.64.0.5" {
		t.Fatalf("vpn-only endpoint = %+v", eps[0])
	}
	if eps[1].MAC != "e2:89:29:22:75:c4" || len(eps[1].AltMACs) != 1 || eps[1].AltMACs[0] != "9e:54:7e:2a:bb:c5" {
		t.Fatalf("multi-mac endpoint = %+v", eps[1])
	}
	if eps[2].MAC != "aa:bb:cc:dd:ee:01" || len(eps[2].AltMACs) != 1 || eps[2].AltMACs[0] != "aa:bb:cc:dd:ee:02" {
		t.Fatalf("promoted alt_macs endpoint = %+v", eps[2])
	}

	// Reject neither MAC nor advertise_ip, duplicate MAC across alt_macs, and duplicate advertise_ip.
	for _, tc := range []struct {
		name string
		eps  string
	}{
		{"neither", `[{"name":"Empty","protocols":["raat"]}]`},
		{"dup-alt-mac", `[{"name":"A","mac":"e2:89:29:22:75:c4","alt_macs":["9e:54:7e:2a:bb:c5"],"protocols":["raat"]},{"name":"B","mac":"9e:54:7e:2a:bb:c5","protocols":["raat"]}]`},
		{"dup-adv-ip", `[{"name":"A","advertise_ip":"100.64.0.5","protocols":["raat"]},{"name":"B","mac":"11:22:33:44:55:66","advertise_ip":"100.64.0.5","protocols":["raat"]}]`},
	} {
		bad := []byte(`{"role":"hub","core_ips":["192.168.22.249"],"sites":[{"name":"MBP","agent":"100.64.0.3:9005","key":"` + keyHex + `","endpoints":` + tc.eps + `}]}`)
		if _, err := LoadConfigBytes(bad, tc.name+".json"); err == nil {
			t.Errorf("case %s: expected LoadConfigBytes error", tc.name)
		}
	}

	// Agent applyConfig + applyARP + report for VPN-only and multi-MAC endpoints.
	_, net0, _ := net.ParseCIDR("192.168.0.0/24")
	_, net1, _ := net.ParseCIDR("192.168.1.0/24")
	a := &Agent{
		cfg:       &Config{Site: "MBP", Interface: "nonexistent0"},
		lanIP:     net.IPv4(192, 168, 0, 10).To4(),
		lanNet:    net0,
		selfIP:    net.IPv4(100, 64, 0, 3).To4(),
		selfMAC:   "a4:83:e7:00:00:01",
		lastSweep: time.Now(), // prevent background sweep goroutine during unit test
		eps:       map[string]*epState{},
		byIP:      map[string]*epState{},
		macByIP:   map[string]string{},
		cands:     map[string]*candidate{},
	}
	payload, _ := json.Marshal(map[string]any{"endpoints": eps[:2]})
	a.applyConfig(payload)
	if a.byIP["100.64.0.5"] == nil || a.byIP["100.64.0.5"].Name != "iPhone VPN" {
		t.Fatalf("vpn-only endpoint not indexed by advIP: %+v", a.byIP)
	}

	t0 := time.Now()
	// Wi-Fi 1: iPad appears with primary MAC.
	doSweep, _ := a.applyARP([]arpEntry{{IP: net.IPv4(192, 168, 0, 20).To4(), MAC: "e2:89:29:22:75:c4"}}, t0, false)
	if doSweep {
		t.Fatal("vpn-only endpoint must not trigger LAN sweep")
	}
	if got := ipsString(a.eps[eps[1].Key()].IPs); got != "192.168.0.20" {
		t.Fatalf("iPad Wi-Fi 1 IP = %q, want 192.168.0.20", got)
	}

	// Wi-Fi 2: iPad appears with alt MAC on new subnet -> same endpoint resolves seamlessly.
	a.applyNetChange(net.IPv4(192, 168, 1, 10).To4(), net1, net.IPv4(100, 64, 0, 3).To4())
	a.applyARP([]arpEntry{{IP: net.IPv4(192, 168, 1, 30).To4(), MAC: "9e:54:7e:2a:bb:c5"}}, t0.Add(time.Minute), false)
	if got := ipsString(a.eps[eps[1].Key()].IPs); got != "192.168.1.30" {
		t.Fatalf("iPad Wi-Fi 2 alt-MAC IP = %q, want 192.168.1.30", got)
	}
	if a.byIP["192.168.1.30"] != a.eps[eps[1].Key()] {
		t.Fatal("byIP did not point to merged multi-MAC endpoint")
	}

	// Verify report emits Key for VPN-only endpoint and AltMACs for multi-MAC endpoint.
	rep := a.report()
	epReps := rep["endpoints"].([]epReport)
	if len(epReps) != 2 {
		t.Fatalf("report endpoints len = %d, want 2", len(epReps))
	}
	byName := map[string]epReport{}
	for _, r := range epReps {
		byName[r.Name] = r
	}
	if byName["iPhone VPN"].Key != "ip:100.64.0.5" || byName["iPhone VPN"].MAC != "" {
		t.Fatalf("vpn-only epReport = %+v", byName["iPhone VPN"])
	}
	if len(byName["iPad"].AltMACs) != 1 || byName["iPad"].AltMACs[0] != "9e:54:7e:2a:bb:c5" {
		t.Fatalf("multi-mac epReport = %+v", byName["iPad"])
	}
}

func TestWebDeviceVPNOnlyAndMerge(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	keyHex := "0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20"
	initCfg := `{"role":"hub","core_ips":["192.168.22.249"],"sites":[{"name":"MBP","agent":"100.64.0.3:9005","key":"` + keyHex + `","endpoints":[]}]}`
	if err := os.WriteFile(cfgPath, []byte(initCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	tunConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer tunConn.Close()
	agentAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9005}
	key, _ := parseKey(keyHex)
	st := &siteState{
		cfg:  Site{Name: "MBP", Agent: "100.64.0.3:9005", Key: keyHex, Endpoints: []Endpoint{}},
		key:  key,
		addr: agentAddr,
	}
	autoUpdate := false
	h := &Hub{
		cfg:     &Config{Role: "hub", CoreIPs: []string{"192.168.22.249"}, AgentAutoUpdate: &autoUpdate, Sites: []Site{st.cfg}},
		cfgPath: cfgPath,
		sites:   []*siteState{st},
		tun:     tunConn,
		events:  newEventLog(50),
		si:      newStandInMgr(&Hub{}),
		started: time.Now(),
	}
	h.si.h = h
	w := &webUI{h: h, tmpl: map[string]*template.Template{}}
	funcs := template.FuncMap{
		"ago": fmtAgo, "since": func(t time.Time) string { return "now" },
		"clock": func(t time.Time) string { return "00:00:00" }, "proto": protoLabel,
		"join": strings.Join, "contains": strings.Contains,
		"has": func(list []string, s string) bool {
			for _, x := range list {
				if x == s {
					return true
				}
			}
			return false
		},
	}
	for _, page := range []string{"dashboard", "device"} {
		w.tmpl[page] = template.Must(template.New("layout.html").Funcs(funcs).ParseFS(webFS, "web/layout.html", "web/"+page+".html"))
	}
	sess := &session{csrf: "tok"}

	post := func(handler func(http.ResponseWriter, *http.Request, *session), vals url.Values) *httptest.ResponseRecorder {
		vals.Set("csrf", "tok")
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		handler(rec, req, sess)
		return rec
	}

	// 1. Add VPN-IP-only device (blank MAC, advertise_ip=100.64.0.5).
	rec := post(w.deviceSave, url.Values{
		"site": {"MBP"}, "name": {"iPhone 16"}, "mac": {""}, "advertise_ip": {"100.64.0.5"}, "protocols": {"raat"},
	})
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "Shared+iPhone+16") {
		t.Fatalf("vpn-only save failed: code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	if eps := st.endpoints(); len(eps) != 1 || eps[0].Key() != "ip:100.64.0.5" {
		t.Fatalf("unexpected endpoints after vpn-only save: %+v", eps)
	}

	// 2. Toggle AirPlay on and pause/resume VPN-IP-only device by key.
	post(w.deviceToggle, url.Values{"site": {"MBP"}, "key": {"ip:100.64.0.5"}, "proto": {"airplay"}})
	if !st.endpoints()[0].Has("airplay") {
		t.Fatal("deviceToggle by key failed for vpn-only endpoint")
	}
	post(w.devicePause, url.Values{"site": {"MBP"}, "key": {"ip:100.64.0.5"}, "paused": {"1"}})
	if !st.endpoints()[0].Paused {
		t.Fatal("devicePause by key failed for vpn-only endpoint")
	}

	// 3. Add a MAC device, then merge a second MAC into it.
	post(w.deviceSave, url.Values{
		"site": {"MBP"}, "name": {"MacBook Pro"}, "mac": {"e2:89:29:22:75:c4"}, "protocols": {"raat"},
	})
	rec = post(w.deviceMerge, url.Values{
		"site": {"MBP"}, "target": {"e2:89:29:22:75:c4"}, "mac": {"9e:54:7e:2a:bb:c5"}, "proto": {"airplay"},
	})
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "Merged+9e%3A54%3A7e%3A2a%3Abb%3Ac5+into+MacBook+Pro") {
		t.Fatalf("merge failed: code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	var mbp Endpoint
	for _, e := range st.endpoints() {
		if e.Name == "MacBook Pro" {
			mbp = e
		}
	}
	if !mbp.HasMAC("9e:54:7e:2a:bb:c5") || !mbp.Has("airplay") {
		t.Fatalf("merged endpoint = %+v", mbp)
	}

	// 4. Verify NotShared hides merged alt MAC and VPN-IP-only advertise_ip, and templates render cleanly.
	st.mu.Lock()
	st.report = agentReport{
		Endpoints: []epReport{{Key: "ip:100.64.0.5", Name: "iPhone 16", LastSeenSec: 5}},
		NotShared: []candReport{
			{IP: "192.168.1.30", MAC: "9e:54:7e:2a:bb:c5", Kind: "Roon", Proto: "raat"},
			{IP: "100.64.0.5", MAC: "", Kind: "Roon", Proto: "raat"},
			{IP: "192.168.1.99", MAC: "aa:bb:cc:dd:ee:99", Kind: "Roon", Proto: "raat"},
		},
	}
	st.mu.Unlock()
	sv := w.sites()
	if len(sv[0].NotShared) != 1 || sv[0].NotShared[0].MAC != "aa:bb:cc:dd:ee:99" {
		t.Fatalf("expected merged alt MAC and VPN IP to be hidden from NotShared, got %+v", sv[0].NotShared)
	}

	// Render dashboard and device (add + merge + edit) pages to verify templates.
	for _, u := range []string{
		"/",
		"/device?site=MBP&mac=aa:bb:cc:dd:ee:99&kind=Roon&ip=192.168.1.99",
		"/device?site=MBP&key=ip:100.64.0.5&edit=1",
		"/device?site=MBP&key=e2:89:29:22:75:c4&edit=1",
	} {
		req := httptest.NewRequest(http.MethodGet, u, nil)
		rr := httptest.NewRecorder()
		if u == "/" {
			w.dashboard(rr, req, sess)
		} else {
			w.devicePage(rr, req, sess)
		}
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s -> %d: %s", u, rr.Code, rr.Body.String())
		}
	}
	// Verify merge UI appears on add page for a new MAC.
	req := httptest.NewRequest(http.MethodGet, "/device?site=MBP&mac=aa:bb:cc:dd:ee:99&kind=Roon", nil)
	rr := httptest.NewRecorder()
	w.devicePage(rr, req, sess)
	if !strings.Contains(rr.Body.String(), "/device/merge") || !strings.Contains(rr.Body.String(), "MacBook Pro") {
		t.Fatal("expected merge form on /device page for new MAC")
	}

	// 5. Delete VPN-IP-only device by key.
	post(w.deviceDelete, url.Values{"site": {"MBP"}, "key": {"ip:100.64.0.5"}})
	if len(st.endpoints()) != 1 || st.endpoints()[0].Name != "MacBook Pro" {
		t.Fatalf("delete by key failed, remaining = %+v", st.endpoints())
	}
}

func TestIsSupervisedEnv(t *testing.T) {
	envOf := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	cases := []struct {
		name string
		goos string
		ppid int
		env  map[string]string
		want bool
	}{
		{"linux-systemd", "linux", 1, map[string]string{"INVOCATION_ID": "abc123"}, true},
		{"linux-notify", "linux", 1, map[string]string{"NOTIFY_SOCKET": "/run/systemd/notify"}, true},
		{"linux-nohup", "linux", 1, map[string]string{}, false},
		{"linux-manual", "linux", 1234, map[string]string{}, false},
		{"darwin-launchd", "darwin", 1, map[string]string{"XPC_SERVICE_NAME": "com.roon-site-bridge"}, true},
		{"darwin-nohup-zero", "darwin", 1, map[string]string{"XPC_SERVICE_NAME": "0"}, false},
		{"darwin-terminal-app", "darwin", 1, map[string]string{"XPC_SERVICE_NAME": "application.com.apple.Terminal.123"}, false},
		{"darwin-non-ppid1", "darwin", 555, map[string]string{"XPC_SERVICE_NAME": "com.roon-site-bridge"}, false},
		{"force-exec-override", "linux", 1, map[string]string{"INVOCATION_ID": "abc", "RSB_FORCE_EXEC": "1"}, false},
	}
	for _, tc := range cases {
		if got := isSupervisedEnv(tc.goos, tc.ppid, envOf(tc.env)); got != tc.want {
			t.Errorf("%s: isSupervisedEnv = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRestartProcessInPlace(t *testing.T) {
	switch os.Getenv("RSB_TEST_REEXEC") {
	case "1":
		os.Setenv("RSB_TEST_REEXEC", "2")
		os.Setenv("RSB_TEST_ORIG_PID", strings.TrimSpace(os.Getenv("RSB_TEST_ORIG_PID")))
		if os.Getenv("RSB_TEST_ORIG_PID") == "" {
			os.Setenv("RSB_TEST_ORIG_PID", strconv.Itoa(os.Getpid()))
		}
		restartProcess("", "unit test")
		t.Fatal("restartProcess returned unexpectedly")
	case "2":
		if got, want := strconv.Itoa(os.Getpid()), os.Getenv("RSB_TEST_ORIG_PID"); got != want {
			t.Fatalf("PID changed across syscall.Exec: got %s, want %s", got, want)
		}
		os.Stdout.WriteString("REEXEC_OK\n")
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestRestartProcessInPlace$")
	// Strip supervisor vars so the child runs unsupervised like nohup.
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "INVOCATION_ID=") || strings.HasPrefix(kv, "NOTIFY_SOCKET=") || strings.HasPrefix(kv, "XPC_SERVICE_NAME=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "RSB_TEST_REEXEC=1")
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("subprocess failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "REEXEC_OK") {
		t.Fatalf("expected REEXEC_OK in output, got:\n%s", out)
	}
}
