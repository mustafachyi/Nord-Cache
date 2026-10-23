package nord

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestProcessMatchesCatalogContract(t *testing.T) {
	firstKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	secondKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))
	servers := []RawServer{
		newRawServer("1.1.1.1", "us100.nordvpn.com", 10, firstKey, "legacy_standard"),
		newRawServer("1.1.1.2", "us101.nordvpn.com", 20, secondKey, "legacy_p2p"),
		newRawServer("1.1.1.3", "special.nordvpn.com", 30, firstKey, "legacy_standard"),
	}

	result, err := Process(servers)
	if err != nil {
		t.Fatalf("Process() returned an error: %v", err)
	}

	expected := `["` + strings.TrimSuffix(firstKey, "=") + strings.TrimSuffix(secondKey, "=") + `",[["United_States","us",[["New_York",0,1,-98,16843011,12810,-2,-108,1,[["special"],[101,1,2]]]]]]]`
	if string(result) != expected {
		t.Fatalf("Process() output = %s, want %s", result, expected)
	}
}

func TestProcessIsDeterministic(t *testing.T) {
	firstKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	secondKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))
	servers := []RawServer{
		newRawServer("1.1.1.1", "us100.nordvpn.com", 10, firstKey, "legacy_standard"),
		newRawServer("1.1.1.2", "us101.nordvpn.com", 20, secondKey, "legacy_p2p"),
		newRawServer("1.1.1.3", "special.nordvpn.com", 30, firstKey, "legacy_standard"),
	}

	forward, err := Process(servers)
	if err != nil {
		t.Fatalf("Process() returned an error: %v", err)
	}

	reversed, err := Process([]RawServer{servers[2], servers[1], servers[0]})
	if err != nil {
		t.Fatalf("Process() returned an error: %v", err)
	}

	if !bytes.Equal(forward, reversed) {
		t.Fatalf("Process() output depends on input order\nforward: %s\nreverse: %s", forward, reversed)
	}
}

func TestProcessRejectsInvalidIPv4Address(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	server := newRawServer("999.1.1.1", "us100.nordvpn.com", 10, key, "legacy_standard")

	if _, err := Process([]RawServer{server}); err == nil {
		t.Fatal("Process() accepted an invalid IPv4 address")
	}
}

func TestProcessRejectsEmptyCatalog(t *testing.T) {
	if _, err := Process(nil); err == nil {
		t.Fatal("Process() accepted an empty catalog")
	}
}

func TestProcessEscapesLocationNames(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	for _, name := range []string{"New\x00York", "New\aYork", "New\vYork", "New\x7fYork", "New\U000e0001York", "New\"York", "New\\York", "New\u00a0York"} {
		t.Run(name, func(t *testing.T) {
			server := newRawServer("1.1.1.1", "us100.nordvpn.com", 10, key, "legacy_standard")
			server.Locations[0].Country.Name = name
			server.Locations[0].Country.City.Name = name
			payload, err := Process([]RawServer{server})
			if err != nil {
				t.Fatal(err)
			}
			var catalog []json.RawMessage
			if err := json.Unmarshal(payload, &catalog); err != nil {
				t.Fatalf("invalid JSON: %v", err)
			}
			var nodes []any
			if err := json.Unmarshal(catalog[1], &nodes); err != nil {
				t.Fatal(err)
			}
			country := nodes[0].([]any)
			city := country[2].([]any)[0].([]any)
			if country[0] != name || city[0] != name {
				t.Fatalf("location names changed: country = %q, city = %q", country[0], city[0])
			}
		})
	}
}

func TestProcessPreservesLeadingZeroHostname(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	server := newRawServer("1.1.1.1", "us001.nordvpn.com", 10, key, "legacy_standard")
	payload, err := Process([]RawServer{server})
	if err != nil {
		t.Fatal(err)
	}
	expected := `["` + strings.TrimSuffix(key, "=") + `",[["United_States","us",[["New_York",0,1,-118,16843009,[["us001"]]]]]]]`
	if string(payload) != expected {
		t.Fatalf("Process() output = %s, want %s", payload, expected)
	}
}

func TestProcessPreservesDuplicateServers(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	servers := []RawServer{
		newRawServer("1.1.1.2", "us100.nordvpn.com", 20, key, "legacy_standard"),
		newRawServer("1.1.1.1", "us100.nordvpn.com", 10, key, "legacy_standard"),
	}
	payload, err := Process(servers)
	if err != nil {
		t.Fatal(err)
	}
	expected := `["` + strings.TrimSuffix(key, "=") + `",[["United_States","us",[["New_York",0,1,12810,16843009,-108,1,[[100,-1,-1,"","_1"]]]]]]]`
	if string(payload) != expected {
		t.Fatalf("Process() output = %s, want %s", payload, expected)
	}
}

func FuzzWireGuardKey(f *testing.F) {
	f.Add(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)))
	f.Add("")
	f.Add(strings.Repeat("A", 44))
	f.Add(strings.Repeat("A", 42) + "==")
	f.Add(strings.Repeat("A", 42) + "\n=")
	f.Fuzz(func(t *testing.T, value string) {
		decoded, err := base64.StdEncoding.DecodeString(value)
		valid := len(value) == 44 && value[43] == '=' && err == nil && len(decoded) == 32
		if actual := isWireGuardKey(value); actual != valid {
			t.Fatalf("isWireGuardKey(%q) = %v, want %v", value, actual, valid)
		}
	})
}

func newRawServer(station string, hostname string, load int, key string, group string) RawServer {
	return RawServer{
		Station:  station,
		Hostname: hostname,
		Load:     load,
		Locations: []Location{{
			Country: Country{
				Name: "United States",
				Code: "US",
				City: City{Name: "New York"},
			},
		}},
		Groups: []Group{{Identifier: group}},
		Technologies: []Technology{{
			Metadata: []Metadata{{Name: "public_key", Value: key}},
		}},
	}
}
