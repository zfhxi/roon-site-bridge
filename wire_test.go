package main

import (
	"bytes"
	"net"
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
		"Version": version, "ReleaseBase": releaseBase,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := b.String()
	for _, want := range []string{"Darwin", "launchctl bootstrap", "com.roon-site-bridge.plist", "shasum -a 256", "systemctl"} {
		if !bytes.Contains([]byte(s), []byte(want)) {
			t.Fatalf("rendered agent installer missing %q", want)
		}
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
