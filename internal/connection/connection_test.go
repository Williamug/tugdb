package connection

import "testing"

func TestValidateDefaults(t *testing.T) {
	c := Connection{Name: "prod", Host: "db", Database: "shop", Username: "u"}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.Port != 3306 || c.TLS != TLSPreferred || c.Timeout == 0 {
		t.Fatalf("defaults not applied: %+v", c)
	}
}

func TestValidateRejects(t *testing.T) {
	bad := []Connection{
		{Name: "has space", Host: "db", Database: "d", Username: "u"},
		{Name: "x", Database: "d", Username: "u"},
		{Name: "x", Host: "db", Username: "u"},
		{Name: "x", Host: "db", Database: "d", Username: "u", TLS: "maybe"},
		{Name: "x", Socket: "/tmp/s", Database: "d", Username: "u", SSH: &SSH{Host: "h", User: "u"}},
		{Name: "x", Host: "db", Database: "d", Username: "u", SSH: &SSH{Host: "h"}},
	}
	for i, c := range bad {
		if err := c.Validate(); err == nil {
			t.Errorf("case %d: expected error for %+v", i, c)
		}
	}
}
