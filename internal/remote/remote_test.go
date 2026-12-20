package remote

import (
	"os/exec"
	"testing"
)

func TestQuoteRoundTripsThroughShell(t *testing.T) {
	for _, s := range []string{"plain", "with space", "it's", `back\slash`, "$(rm -rf /)", "`id`", "semi;colon", "", "new\nline"} {
		out, err := exec.Command("sh", "-c", "printf %s "+Quote(s)).Output()
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != s {
			t.Errorf("Quote(%q) came back as %q", s, out)
		}
	}
}

func TestQuoteExpandsHome(t *testing.T) {
	out, err := exec.Command("sh", "-c", "HOME=/h; printf %s "+Quote("$HOME/.tugdb/it's")).Output()
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "/h/.tugdb/it's" {
		t.Errorf("got %q", out)
	}
}
