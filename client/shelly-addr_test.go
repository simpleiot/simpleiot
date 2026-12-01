package client

import "testing"

func TestShellyAddr(t *testing.T) {
	for _, test := range []struct {
		ip   string
		want string
		ok   bool
	}{
		{"192.168.1.42", "192.168.1.42", true},
		{"192.168.1.42:8080", "192.168.1.42:8080", true},
		{"127.0.0.1:41234", "127.0.0.1:41234", true},
		{"fe80::1", "[fe80::1]", true},
		{"[fe80::1]:80", "[fe80::1]:80", true},
		{"", "", false},
		{"shelly.local", "", false},
		{"192.168.1.42/rpc", "", false},
		{"192.168.1.42:notaport", "", false},
		{"192.168.1.42:99999", "", false},
		{"evil.example.com@192.168.1.42", "", false},
	} {
		got, err := shellyAddr(test.ip)
		if test.ok && (err != nil || got != test.want) {
			t.Errorf("%q: got %q, %v; want %q", test.ip, got, err, test.want)
		}
		if !test.ok && err == nil {
			t.Errorf("%q: expected error, got %q", test.ip, got)
		}
	}
}

func TestShellyIdentityMatches(t *testing.T) {
	di := shellyDeviceInfo{ID: "shellyplusplugus-b0b21c12ad58", MAC: "B0B21C12AD58"}

	if !shellyIdentityMatches(di, "B0B21C12AD58") {
		t.Error("same MAC did not match")
	}
	if !shellyIdentityMatches(di, "b0b21c12ad58") {
		t.Error("MAC comparison is case sensitive")
	}
	if shellyIdentityMatches(di, "C049EF8889A0") {
		t.Error("different MAC matched")
	}
	if shellyIdentityMatches(shellyDeviceInfo{}, "") {
		t.Error("device with no MAC matched an empty id")
	}

	// a Gen1 hostname carries only the last six hex digits of the MAC
	gen1 := shellyDeviceInfo{MAC: "58BF25D93C00"}
	if !shellyIdentityMatches(gen1, "D93C00") {
		t.Error("Gen1 short id did not match the end of its MAC")
	}
	if !shellyIdentityMatches(gen1, "d93c00") {
		t.Error("Gen1 short id comparison is case sensitive")
	}
	if shellyIdentityMatches(gen1, "25D93C") {
		t.Error("short id matched the middle of the MAC")
	}
	if shellyIdentityMatches(gen1, "3C00") {
		t.Error("id shorter than six digits matched")
	}
}
