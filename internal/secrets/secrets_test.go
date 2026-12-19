package secrets

import "testing"

func TestEnvName(t *testing.T) {
	if got := EnvName("prod-db", "password"); got != "TUGDB_PROD_DB_PASSWORD" {
		t.Errorf("EnvName = %s", got)
	}
}

func TestEnvOverride(t *testing.T) {
	t.Setenv("TUGDB_CPANEL_PASSWORD", "s3cret")
	v, err := Keyring{}.Get(Key("cpanel", "password"))
	if err != nil || v != "s3cret" {
		t.Fatalf("Get = %q, %v", v, err)
	}
}
